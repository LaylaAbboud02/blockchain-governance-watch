//go:build integration

package rag

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

type counter struct {
	ai.Mock
	embeds atomic.Int64
}

func (c *counter) Embed(ctx context.Context, r ai.EmbedRequest) (ai.EmbedResponse, error) {
	c.embeds.Add(int64(len(r.Inputs)))
	return c.Mock.Embed(ctx, r)
}

type env struct {
	pool   *pgxpool.Pool
	cfg    ai.Config
	prov   *counter
	ledger *aijobs.Ledger
	ix     *index.Indexer
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	cfg, err := ai.LoadConfig(func(k string) string { return map[string]string{"AI_EMBED_DIMS": "256"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	prov := &counter{}
	ledger := aijobs.NewLedger(pool, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return env{pool: pool, cfg: cfg, prov: prov, ledger: ledger,
		ix: &index.Indexer{Pool: pool, Provider: prov, Ledger: ledger, Cfg: cfg, Logger: logger}}
}

// add stores a page with one version per document and returns the page ID
// and version IDs.
func (e env) add(t *testing.T, site, url string, docs ...document.Document) (int64, []int64) {
	t.Helper()
	ctx := context.Background()
	var pageID, fetchID int64
	if err := e.pool.QueryRow(ctx, `
		WITH c AS (INSERT INTO crawls (site) VALUES ($1) RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT id, $2, 'done' FROM c RETURNING id),
		p AS (INSERT INTO pages (site, url) VALUES ($1, $2) RETURNING id),
		f AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		      SELECT cu.id, p.id, 200, now(), '\x3c703e'::bytea FROM cu, p RETURNING id, page_id)
		SELECT page_id, id FROM f`, site, url).Scan(&pageID, &fetchID); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, d := range docs {
		ids = append(ids, e.version(t, pageID, fetchID, i+1, d))
	}
	return pageID, ids
}

func (e env) version(t *testing.T, pageID, fetchID int64, n int, d document.Document) int64 {
	t.Helper()
	blocks, _ := json.Marshal(d.Blocks)
	fields, _ := json.Marshal(d.Fields)
	var id int64
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		VALUES ($1, $2, $3, $4, $5, encode(sha256(convert_to($7, 'UTF8')), 'hex'), $6, now()) RETURNING id`,
		pageID, n, d.Title, blocks, fields, fetchID, d.Title+string(blocks)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e env) index(t *testing.T, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		for _, c := range []string{"A", "B"} {
			if _, err := e.ix.IndexVersion(context.Background(), 0, index.Payload{Chunker: chunk.Version, VersionID: id, Config: c, Space: e.cfg.EmbeddingSpace()}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func doc(title string, paras ...string) document.Document {
	d := document.Document{Title: title, Fields: map[string]any{}}
	for _, p := range paras {
		d.Blocks = append(d.Blocks, document.Block{Type: document.BlockParagraph, Text: p})
	}
	return d
}

func urls(r Result, onlyContext bool) []string {
	var out []string
	for _, h := range r.Hits {
		if !onlyContext || h.InContext {
			out = append(out, h.URL+"#"+h.Kind)
		}
	}
	return out
}

func TestRetrievalEligibilityAndIsolation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	page, v := e.add(t, "bips", "https://bips.dev/341/", doc("BIP 341: Taproot", "Taproot spends use Schnorr signatures and tapscript."))
	_, removed := e.add(t, "bips", "https://bips.dev/900/", doc("BIP 900", "Taproot removed page with Schnorr signatures."))
	_, forum := e.add(t, "bitcointalk", "https://bitcointalk.org/index.php?topic=5", doc("Taproot thread", "Is Taproot with Schnorr signatures safe?"))
	e.index(t, v[0], removed[0], forum[0])
	if _, err := e.pool.Exec(ctx, `UPDATE pages SET removed_at = now(), removed_fetch_id = (SELECT max(id) FROM fetches) WHERE url = 'https://bips.dev/900/'`); err != nil {
		t.Fatal(err)
	}
	q := Query{Text: "taproot schnorr signatures", Vector: ai.MockVector("taproot schnorr signatures", 256), Space: e.cfg.EmbeddingSpace(), Dims: 256, Config: "A"}
	res, err := Retrieve(ctx, e.pool, q)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(urls(res, false), " ")
	if strings.Contains(got, "bips.dev/900") || !strings.Contains(got, "bips.dev/341/#content") || !strings.Contains(got, "topic=5") {
		t.Fatalf("hits %s", got)
	}
	for _, h := range res.Hits {
		if h.KeywordRank == 0 && h.VectorRank == 0 || h.FusedScore <= 0 {
			t.Errorf("hit without ranks %+v", h)
		}
	}
	// Site filter.
	q.Sites = []string{"bitcointalk"}
	if res, _ := Retrieve(ctx, e.pool, q); strings.Contains(strings.Join(urls(res, false), " "), "bips.dev") || len(res.Hits) == 0 {
		t.Errorf("site filter: %v", urls(res, false))
	}
	q.Sites = nil
	// Another embedding space never matches; the keyword branch still works.
	other := q
	other.Space = "openrouter:other@azure/d256"
	if res, _ := Retrieve(ctx, e.pool, other); res.VectorCount != 0 || res.KeywordCount == 0 {
		t.Errorf("foreign space: %d vector, %d keyword", res.VectorCount, res.KeywordCount)
	}
	// A new version supersedes the old one at once, even before it is indexed.
	var fetchID int64
	if err := e.pool.QueryRow(ctx, `SELECT max(id) FROM fetches`).Scan(&fetchID); err != nil {
		t.Fatal(err)
	}
	v2 := e.version(t, page, fetchID, 2, doc("BIP 341: Taproot", "Rewritten without the earlier wording about key paths."))
	res, _ = Retrieve(ctx, e.pool, q)
	if strings.Contains(strings.Join(urls(res, false), " "), "bips.dev/341/") {
		t.Errorf("obsolete version still retrieved: %v", urls(res, false))
	}
	e.index(t, v2)
	q.Text, q.Vector = "rewritten key paths", ai.MockVector("rewritten key paths", 256)
	res, _ = Retrieve(ctx, e.pool, q)
	if len(res.Hits) == 0 || res.Hits[0].VersionID != v2 {
		t.Errorf("new version not retrieved first: %+v", res.Hits)
	}
	// Configurations never mix.
	var mixed int
	for _, h := range res.Hits {
		var cfg string
		_ = e.pool.QueryRow(ctx, `SELECT chunk_config FROM chunks WHERE id = $1`, h.ChunkID).Scan(&cfg)
		if cfg != "A" {
			mixed++
		}
	}
	if mixed != 0 {
		t.Errorf("%d hits from another configuration", mixed)
	}
}

// TestKeywordBranchMatchesNaturalQuestions is the regression test for the
// pilot's empty keyword branch: a full question must reach chunks that hold
// only some of its words, and chunks covering more of them rank higher.
func TestKeywordBranchMatchesNaturalQuestions(t *testing.T) {
	e := newEnv(t)
	_, v := e.add(t, "bips", "https://bips.dev/39/", doc("BIP 39: Mnemonic code",
		"To create a binary seed from the mnemonic, we use the PBKDF2 function with a mnemonic sentence as the password.",
		"The iteration count is set to 2048 and HMAC-SHA512 is used as the pseudo-random function."))
	_, other := e.add(t, "bitcointalk", "https://bitcointalk.org/index.php?topic=9", doc("Seeds", "A seed phrase is a backup."))
	e.index(t, v[0], other[0])
	q := Query{Text: "In BIP 39, how many PBKDF2 iterations turn a mnemonic sentence into a seed, and which pseudo-random function is used?",
		Config: "B"} // keyword branch only
	res, err := Retrieve(context.Background(), e.pool, q)
	if err != nil {
		t.Fatal(err)
	}
	if res.KeywordCount < 2 || len(res.Hits) < 2 || res.Hits[0].URL != "https://bips.dev/39/" || res.Hits[0].KeywordRank != 1 {
		t.Fatalf("keyword branch: %d candidates, hits %v", res.KeywordCount, urls(res, false))
	}
	// Operator syntax in a question is ordinary text; stop words only match nothing.
	for _, text := range []string{`"seed" -backup OR phrase`, "what is the"} {
		if _, err := Retrieve(context.Background(), e.pool, Query{Text: text, Config: "B"}); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestContextSelectionBudgetAndDeduplication(t *testing.T) {
	res := Result{Hits: []Hit{
		{ChunkID: 1, ContentHash: "a", Evidence: "alpha beta gamma", Tokens: 100},
		{ChunkID: 2, ContentHash: "b", Evidence: "beta", Tokens: 10},           // contained in 1
		{ChunkID: 3, ContentHash: "c", Evidence: "delta epsilon", Tokens: 950}, // over budget
		{ChunkID: 4, ContentHash: "d", Evidence: "zeta", Tokens: 50},
	}}
	selectContext(&res, Query{FinalK: 10, ContextTokens: 1000})
	var ids []int64
	for _, h := range res.Context() {
		ids = append(ids, h.ChunkID)
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 4 || res.Deduplicated != 1 || res.ContextTokens != 150 {
		t.Errorf("context %v, dedup %d, tokens %d", ids, res.Deduplicated, res.ContextTokens)
	}
}
