//go:build integration

package index

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai/openrouter"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

// counting wraps the mock provider and counts embedded inputs.
type counting struct {
	ai.Mock
	inputs atomic.Int64
	dims   int // when set, the vectors have this many dimensions (a bad response)
}

func (c *counting) Embed(ctx context.Context, req ai.EmbedRequest) (ai.EmbedResponse, error) {
	c.inputs.Add(int64(len(req.Inputs)))
	if c.dims > 0 {
		req.Dimensions = c.dims
	}
	return c.Mock.Embed(ctx, req)
}

type fixture struct {
	pool *pgxpool.Pool
	ix   *Indexer
	prov *counting
}

func newFixture(t *testing.T, budget float64) fixture {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	cfg, err := ai.LoadConfig(func(k string) string {
		return map[string]string{"AI_EMBED_DIMS": "64", "AI_EMBED_BATCH": "3"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	prov := &counting{}
	ix := &Indexer{Pool: pool, Provider: prov, Ledger: aijobs.NewLedger(pool, budget), Cfg: cfg,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return fixture{pool: pool, ix: ix, prov: prov}
}

// page stores a page and returns the IDs of its versions (one per document).
func (f fixture) page(t *testing.T, site, url string, docs ...document.Document) []int64 {
	t.Helper()
	ctx := context.Background()
	var pageID, fetchID int64
	err := f.pool.QueryRow(ctx, `
		WITH c AS (INSERT INTO crawls (site) VALUES ($1) RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT id, $2, 'done' FROM c RETURNING id),
		p AS (INSERT INTO pages (site, url) VALUES ($1, $2) RETURNING id),
		f AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		      SELECT cu.id, p.id, 200, now(), '\x3c703e'::bytea FROM cu, p RETURNING id, page_id)
		SELECT page_id, id FROM f`, site, url).Scan(&pageID, &fetchID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, d := range docs {
		blocks, _ := json.Marshal(d.Blocks)
		fields, _ := json.Marshal(d.Fields)
		var id int64
		if err := f.pool.QueryRow(ctx, `INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
			VALUES ($1, $2, $3, $4, $5, encode(sha256(convert_to($7, 'UTF8')), 'hex'), $6, now()) RETURNING id`,
			pageID, i+1, d.Title, blocks, fields, fetchID, d.Title+string(blocks)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func bipDoc(extra string) document.Document {
	return document.Document{Title: "BIP 341: Taproot", Fields: map[string]any{"bip": 341, "status": "Final"},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Abstract"},
			{Type: document.BlockParagraph, Text: "Taproot improves privacy and efficiency."},
			{Type: document.BlockHeading, Level: 2, Text: "Specification"},
			{Type: document.BlockParagraph, Text: "Schnorr signatures as specified in BIP 340. " + extra},
		}}
}

func (f fixture) run(t *testing.T, id int64, cfg string) Result {
	t.Helper()
	res, err := f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version, VersionID: id, Config: cfg, Space: f.ix.Cfg.EmbeddingSpace()}, nil)
	if err != nil {
		t.Fatalf("IndexVersion %d %s: %v", id, cfg, err)
	}
	return res
}

func TestIndexingCachesAndReindexesOnlyChangedVersions(t *testing.T) {
	f := newFixture(t, 1)
	ctx := context.Background()
	bip := f.page(t, "bips", "https://bips.dev/341/", bipDoc(""))
	f.page(t, "bips-fixtures", "http://fixture-server:8080/9/", bipDoc("fixture"))
	removed := f.page(t, "bips", "https://bips.dev/999/", bipDoc("gone"))
	if _, err := f.pool.Exec(ctx, `UPDATE pages SET removed_at = now(), removed_fetch_id = (SELECT max(id) FROM fetches) WHERE id = (SELECT page_id FROM document_versions WHERE id = $1)`, removed[0]); err != nil {
		t.Fatal(err)
	}

	eligible, err := Eligible(ctx, f.pool, nil)
	if err != nil || len(eligible) != 1 || eligible[0] != bip[0] {
		t.Fatalf("eligible %v, %v: only the live production page", eligible, err)
	}
	plan, err := BuildPlan(ctx, f.pool, f.ix.Cfg, Scope{Configs: []string{"A", "B"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Payloads) != 2 || plan.Total.Documents != 2 || plan.Total.UncachedTexts == 0 {
		t.Fatalf("plan %+v", plan.Total)
	}

	a := f.run(t, bip[0], "A")
	if a.NewChunks != a.Chunks || a.Embedded != a.Chunks || a.CacheHits != 0 {
		t.Fatalf("first run %+v", a)
	}
	b := f.run(t, bip[0], "B")
	if b.CacheHits == 0 {
		t.Errorf("config B reused nothing from A (identical texts, such as the metadata chunk): %+v", b)
	}
	before := f.prov.inputs.Load()
	again := f.run(t, bip[0], "A")
	if again.NewChunks != 0 || again.Embedded != 0 || f.prov.inputs.Load() != before {
		t.Errorf("rerun embedded or stored again: %+v", again)
	}
	plan, err = BuildPlan(ctx, f.pool, f.ix.Cfg, Scope{Configs: []string{"A", "B"}})
	if err != nil || len(plan.Payloads) != 0 || plan.Total.UncachedTexts != 0 {
		t.Fatalf("after indexing, plan still has work: %+v %v", plan.Total, err)
	}

	// A new version changes one paragraph: only that version is indexed, and
	// only its changed text is embedded.
	var v2 int64
	blocks, _ := json.Marshal(bipDoc("It also defines Tapscript.").Blocks)
	if err := f.pool.QueryRow(ctx, `INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		SELECT page_id, 2, title, $2, fields, repeat('c', 64), fetch_id, now() FROM document_versions WHERE id = $1 RETURNING id`, bip[0], blocks).Scan(&v2); err != nil {
		t.Fatal(err)
	}
	plan, err = BuildPlan(ctx, f.pool, f.ix.Cfg, Scope{Configs: []string{"A"}})
	if err != nil || len(plan.Payloads) != 1 || plan.Payloads[0].VersionID != v2 {
		t.Fatalf("plan after the new version: %+v %v", plan.Payloads, err)
	}
	before = f.prov.inputs.Load()
	r2 := f.run(t, v2, "A")
	if r2.Embedded == 0 || r2.CacheHits == 0 || f.prov.inputs.Load()-before != int64(r2.Embedded) {
		t.Errorf("new version: %+v", r2)
	}
	// The old version is obsolete now: a late job for it does nothing.
	if old := f.run(t, bip[0], "B"); old.Skipped != "obsolete" {
		t.Errorf("job for the old version: %+v", old)
	}
	var vectors int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE space = $1 AND dims = 64`, f.ix.Cfg.EmbeddingSpace()).Scan(&vectors); err != nil || vectors == 0 {
		t.Errorf("stored vectors %d, %v", vectors, err)
	}
	var settled, open int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'settled'), count(*) FILTER (WHERE state = 'reserved') FROM ai_usage`).Scan(&settled, &open); err != nil || settled == 0 || open != 0 {
		t.Errorf("usage ledger: %d settled, %d open, %v", settled, open, err)
	}
}

func TestIndexingStopsAtTheBudget(t *testing.T) {
	f := newFixture(t, 0.000001)
	f.ix.Cfg.Embed.PriceInPerMTok = 1000 // make any batch exceed the budget
	id := f.page(t, "bips", "https://bips.dev/341/", bipDoc(""))
	_, err := f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version, VersionID: id[0], Config: "A", Space: f.ix.Cfg.EmbeddingSpace()}, nil)
	if ai.ClassOf(err) != ai.ClassBudget || f.prov.inputs.Load() != 0 {
		t.Errorf("over budget: %v, %d inputs sent", err, f.prov.inputs.Load())
	}
}

// limited rejects any input over maxBytes like the provider's input-length
// check (HTTP 400 for the whole request).
type limited struct {
	counting
	maxBytes int
}

func (l *limited) Embed(ctx context.Context, req ai.EmbedRequest) (ai.EmbedResponse, error) {
	for i, in := range req.Inputs {
		if len(in) > l.maxBytes {
			return ai.EmbedResponse{}, &ai.Error{Class: ai.ClassInvalid, Status: 400, Message: fmt.Sprintf("input[%d] too long", i)}
		}
	}
	return l.counting.Embed(ctx, req)
}

// TestDenseInputsAreBounded is the regression test for the two BitcoinTalk
// topics whose code chunks were estimated within the input limit but
// exceeded it natively: the dense input is cut to the byte bound and the
// job succeeds; the chunk's evidence and cache key are unchanged.
func TestDenseInputsAreBounded(t *testing.T) {
	f := newFixture(t, 1)
	f.ix.Cfg.EmbedMaxTokens = 200 // budget 180 tokens: inputs of at most 360 bytes
	prov := &limited{maxBytes: 360}
	f.ix.Provider = prov
	dense := strings.Repeat("(a)[0]=0x6a09e667f3bcc908UL;", 22) // 616 bytes, estimated 154 tokens
	id := f.page(t, "bips", "https://bips.dev/9/", document.Document{Title: "Code", Fields: map[string]any{},
		Blocks: []document.Block{{Type: document.BlockParagraph, Text: "Short prose."}, {Type: document.BlockCode, Text: dense}}})
	res := f.run(t, id[0], "A")
	if res.Bounded == 0 || res.Unembeddable != 0 {
		t.Fatalf("result %+v", res)
	}
	var missing int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM chunks c LEFT JOIN embeddings e ON e.space = $1 AND e.text_hash = c.embedding_hash
		WHERE c.document_version_id = $2 AND c.chunk_config = 'A' AND e.text_hash IS NULL`, f.ix.Cfg.EmbeddingSpace(), id[0]).Scan(&missing); err != nil || missing != 0 {
		t.Errorf("%d chunks without a vector (%v)", missing, err)
	}
	var evidence string
	if err := f.pool.QueryRow(context.Background(), `SELECT evidence_text FROM chunks WHERE document_version_id = $1 AND chunk_config = 'A' AND evidence_text LIKE '%0x6a09%'`,
		id[0]).Scan(&evidence); err != nil || !strings.Contains(evidence, dense) {
		t.Errorf("stored evidence was cut: %v", err)
	}
}

func TestIndexingRejectsWrongDimensions(t *testing.T) {
	f := newFixture(t, 1)
	f.prov.dims = 32 // the provider returns 32 dimensions instead of 64
	id := f.page(t, "bips", "https://bips.dev/341/", bipDoc(""))
	_, err := f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version, VersionID: id[0], Config: "A", Space: f.ix.Cfg.EmbeddingSpace()}, nil)
	if ai.ClassOf(err) != ai.ClassBadResponse {
		t.Errorf("wrong dimensions: %v", err)
	}
	var vectors int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM embeddings`).Scan(&vectors); err != nil || vectors != 0 {
		t.Errorf("%d vectors stored from a bad response", vectors)
	}
	// A job planned for another chunker version is refused (an old or new
	// worker must never index with different chunks and report success).
	_, err = f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version - 1, VersionID: id[0], Config: "A", Space: f.ix.Cfg.EmbeddingSpace()}, nil)
	if ai.ClassOf(err) != ai.ClassInvalid || !strings.Contains(err.Error(), "chunker version") {
		t.Errorf("other chunker version: %v", err)
	}
	// A job for another embedding space is refused before any call.
	_, err = f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version, VersionID: id[0], Config: "A", Space: "other"}, nil)
	if ai.ClassOf(err) != ai.ClassInvalid {
		t.Errorf("other space: %v", err)
	}
}

// TestConcurrentIndexingNeverEmbedsTwice runs both configurations of many
// versions at once, all sharing texts (the worst case of Batch A's
// duplicate-embedding finding): every distinct text is embedded exactly once.
func TestConcurrentIndexingNeverEmbedsTwice(t *testing.T) {
	f := newFixture(t, 1)
	var ids []int64
	for i := range 12 {
		v := f.page(t, "bips", "https://bips.dev/"+string(rune('a'+i))+"/", sharedDoc("Unique text "+string(rune('a'+i))+" about deployments."))
		ids = append(ids, v[0])
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(ids)*2)
	for _, id := range ids {
		for _, c := range []string{"A", "B"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := f.ix.IndexVersion(context.Background(), 0, Payload{Chunker: chunk.Version, VersionID: id, Config: c, Space: f.ix.Cfg.EmbeddingSpace()}, nil)
				errs <- err
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var distinct, stored int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(DISTINCT embedding_hash), (SELECT count(*) FROM embeddings) FROM chunks`).Scan(&distinct, &stored); err != nil {
		t.Fatal(err)
	}
	if stored != distinct {
		t.Errorf("%d vectors stored for %d distinct texts", stored, distinct)
	}
	t.Logf("distinct texts %d, embedded inputs %d", distinct, f.prov.inputs.Load())
	if got := f.prov.inputs.Load(); got != int64(distinct) {
		t.Errorf("embedded %d inputs for %d distinct texts", got, distinct)
	}
}

func sharedDoc(unique string) document.Document {
	return document.Document{Title: "BIP", Fields: map[string]any{}, Blocks: []document.Block{
		{Type: document.BlockParagraph, Text: "Shared paragraph about soft forks."},
		{Type: document.BlockParagraph, Text: unique}}}
}

// TestClaimsSurviveCrashesAndLongCalls: an expired claim (its job crashed)
// is taken over; a live claim makes the job retry no sooner than its expiry,
// so a crashed job's claims never exhaust another job's attempts; and the
// claim lifetime exceeds the longest provider call.
func TestClaimsSurviveCrashesAndLongCalls(t *testing.T) {
	if claimTTL <= openrouter.RequestTimeout+30*time.Second {
		t.Fatalf("claim lifetime %s must exceed the provider request timeout %s with a margin", claimTTL, openrouter.RequestTimeout)
	}
	f := newFixture(t, 1)
	ctx := context.Background()
	id := f.page(t, "bips", "https://bips.dev/341/", bipDoc(""))
	payload := Payload{Chunker: chunk.Version, VersionID: id[0], Config: "A", Space: f.ix.Cfg.EmbeddingSpace()}
	// Chunk the version, then put claims on two of its texts: one expired
	// (a crashed job's), one live for 3 s (a job still running or just crashed).
	plan, err := BuildPlan(ctx, f.pool, f.ix.Cfg, Scope{Configs: []string{"A"}})
	if err != nil || len(plan.Payloads) != 1 {
		t.Fatal(err)
	}
	v, err := f.ix.loadVersion(ctx, id[0])
	if err != nil {
		t.Fatal(err)
	}
	chunks := chunk.Split(v.Doc, chunk.ConfigA)
	if _, err := f.ix.writeChunks(ctx, v, chunk.ConfigA, chunks); err != nil {
		t.Fatal(err)
	}
	space := f.ix.Cfg.EmbeddingSpace()
	expired, live := chunks[0].EmbeddingHash(), chunks[1].EmbeddingHash()
	if _, err := f.pool.Exec(ctx, `INSERT INTO embedding_claims (space, text_hash, claimed_until) VALUES
		($1, $2, now() - interval '1 minute'), ($1, $3, now() + interval '3 seconds')`, space, expired, live); err != nil {
		t.Fatal(err)
	}
	f.ix.ClaimWait = time.Second
	_, err = f.ix.IndexVersion(ctx, 0, payload, nil)
	after := ai.RetryAfterOf(err)
	if ai.ClassOf(err) != ai.ClassRetryable || after < time.Second || after > 5*time.Second {
		t.Fatalf("waiting on a live claim: %v (Retry-After %s)", err, after)
	}
	var have bool
	if err := f.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM embeddings WHERE space = $1 AND text_hash = $2)`, space, expired).Scan(&have); err != nil || !have {
		t.Errorf("the expired claim was not taken over: %v", err)
	}
	time.Sleep(after)
	if _, err := f.ix.IndexVersion(ctx, 0, payload, nil); err != nil {
		t.Fatalf("after the live claim expired: %v", err)
	}
	var claims, missing int
	if err := f.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM embedding_claims),
		(SELECT count(*) FROM chunks c LEFT JOIN embeddings e ON e.space = $1 AND e.text_hash = c.embedding_hash WHERE e.text_hash IS NULL)`,
		space).Scan(&claims, &missing); err != nil || claims != 0 || missing != 0 {
		t.Errorf("%d claims left, %d chunks without a vector, %v", claims, missing, err)
	}
}
