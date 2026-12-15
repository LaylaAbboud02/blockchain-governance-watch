//go:build integration

package graph

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

// scripted answers extraction requests: a TARGETS and a concept for the
// summary chunk, nothing elsewhere; it can fail one call or truncate.
type scripted struct {
	ai.Mock
	calls     atomic.Int64
	failCall  int64  // this call fails (retryable)
	truncate  string // a user message containing this is cut at the output cap
	dependsOn bool   // also return a supported model DEPENDS_ON (the policy drops it)
}

func (s *scripted) Chat(ctx context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	n := s.calls.Add(1)
	if n == s.failCall {
		return ai.ChatResponse{}, &ai.Error{Class: ai.ClassRetryable, Message: "temporary failure"}
	}
	user := req.Messages[1].Content
	resp := ai.ChatResponse{Content: `{"edges":[]}`, FinishReason: "stop", Provider: "mock", Model: req.Model,
		Usage: ai.Usage{InputTokens: 900, OutputTokens: 60}}
	switch {
	case s.truncate != "" && strings.Contains(user, s.truncate):
		resp.Content, resp.FinishReason = `{"edges":[{"type":"DISC`, "length"
	case s.dependsOn && strings.Contains(user, "builds on EIP-7732"):
		resp.Content = `{"edges":[{"type":"DEPENDS_ON","source":{"type":"Proposal","name":"EIP 7805"},"target":{"type":"Proposal","name":"EIP 7732"},"stage":"","state":"","role":"","evidence":"EIP-7805 builds on EIP-7732."},
			{"type":"DISCUSSES","source":{"type":"DeveloperCall","name":"this"},"target":{"type":"Concept","name":"ePBS"},"stage":"","state":"","role":"","evidence":"We looked at EIP-7732 again. EIP-7805 builds on EIP-7732."}]}`
	case strings.Contains(user, "Glamstadom scope"):
		resp.Content = `{"edges":[{"type":"DISCUSSES","source":{"type":"DeveloperCall","name":"this"},"target":{"type":"Upgrade","name":"Glamstadom"},"stage":"","state":"","role":"","evidence":"We should settle the Glamstadom scope soon."},
			{"type":"DISCUSSES","source":{"type":"DeveloperCall","name":"this"},"target":{"type":"Upgrade","name":"Glamsterdam"},"stage":"","state":"","role":"","evidence":"Glamsterdam devnets come first."}]}`
	case strings.Contains(user, "moved to SFI"):
		resp.Content = `{"edges":[
			{"type":"TARGETS","source":{"type":"Proposal","name":"EIP 7805"},"target":{"type":"Upgrade","name":"Glamsterdam"},"stage":"scheduled","state":"","role":"","evidence":"FOCIL (EIP-7805) moved to SFI for Glamsterdam"},
			{"type":"DISCUSSES","source":{"type":"DeveloperCall","name":"this"},"target":{"type":"Concept","name":"inclusion lists"},"stage":"","state":"","role":"","evidence":"Client teams debated inclusion lists and EIP-7732."},
			{"type":"DEPENDS_ON","source":{"type":"Proposal","name":"EIP 7805"},"target":{"type":"Proposal","name":"EIP 7732"},"stage":"","state":"","role":"","evidence":"not in the chunk"}]}`
	}
	return resp, nil
}

type fixture struct {
	pool *pgxpool.Pool
	ix   *index.Indexer
	x    *Extractor
	prov *scripted
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	cfg, err := ai.LoadConfig(func(k string) string { return map[string]string{"AI_EMBED_DIMS": "64"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ledger := aijobs.NewLedger(pool, 1)
	prov := &scripted{}
	return fixture{pool: pool, prov: prov,
		ix: &index.Indexer{Pool: pool, Provider: &ai.Mock{}, Ledger: ledger, Cfg: cfg, Logger: logger},
		x:  &Extractor{Pool: pool, Provider: prov, Ledger: ledger, Cfg: cfg, Logger: logger}}
}

// page stores a page; addVersion adds its next version and indexes it (B).
func (f fixture) page(t *testing.T, site, url string) int64 {
	t.Helper()
	var pageID int64
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO pages (site, url) VALUES ($1, $2) RETURNING id`, site, url).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	return pageID
}

func (f fixture) addVersion(t *testing.T, pageID int64, d document.Document) int64 {
	t.Helper()
	ctx := context.Background()
	blocks, _ := json.Marshal(d.Blocks)
	fields, _ := json.Marshal(d.Fields)
	var id int64
	err := f.pool.QueryRow(ctx, `
		WITH p AS (SELECT site, url FROM pages WHERE id = $1),
		c AS (INSERT INTO crawls (site) SELECT site FROM p RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT c.id, p.url, 'done' FROM c, p RETURNING id),
		fe AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body) SELECT cu.id, $1, 200, now(), '\x3c703e'::bytea FROM cu RETURNING id)
		INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		SELECT $1, coalesce((SELECT max(version) FROM document_versions WHERE page_id = $1), 0) + 1, $2, $3::jsonb, $4,
		       encode(sha256(convert_to($2 || $3::text, 'UTF8')), 'hex'), fe.id, now() FROM fe RETURNING id`,
		pageID, d.Title, string(blocks), fields).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ix.IndexVersion(ctx, 0, index.Payload{VersionID: id, Config: Config, Chunker: chunk.Version, Space: f.ix.Cfg.EmbeddingSpace()}, nil); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f fixture) extract(t *testing.T, versionID int64) (Result, error) {
	t.Helper()
	return f.x.ExtractVersion(context.Background(), 0, Payload{VersionID: versionID, Config: Config, Chunker: chunk.Version,
		Model: f.x.Cfg.Extract.Model, Prompt: extract.PromptVersion, Policy: PolicyVersion}, nil)
}

func callDoc(extraTranscript string) document.Document {
	return document.Document{Title: "AllCoreDevs - Consensus #166", Fields: map[string]any{"series": "acdc", "call_number": 166, "call_date": "2025-10-02"},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Summary (AI-generated by Forkcast)"},
			{Type: document.BlockList, Items: []string{"FOCIL (EIP-7805) moved to SFI for Glamsterdam", "Client teams debated inclusion lists and EIP-7732."}},
			{Type: document.BlockHeading, Level: 2, Text: "Transcript"},
			{Type: document.BlockParagraph, Text: "[00:01:02] Łukasz Rozmej (Nethermind): We looked at EIP-7732 again. " + extraTranscript},
			{Type: document.BlockParagraph, Text: "[00:02:03] stokes: Okay, thanks."},
		}}
}

type evidenceRow struct {
	typ, src, dst, method, text, kind string
	quoted                            bool
	start, end                        *int
	chunkText                         *string
}

func evidence(t *testing.T, pool *pgxpool.Pool) []evidenceRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT e.type, s.key, d.key, x.method, x.supporting_text, x.source_kind, x.quoted, x.span_start, x.span_end, c.evidence_text
		FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id JOIN graph_nodes s ON s.id = e.source_id JOIN graph_nodes d ON d.id = e.target_id
		LEFT JOIN chunks c ON c.id = x.chunk_id ORDER BY e.type, s.key, d.key, x.method`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []evidenceRow
	for rows.Next() {
		var r evidenceRow
		if err := rows.Scan(&r.typ, &r.src, &r.dst, &r.method, &r.text, &r.kind, &r.quoted, &r.start, &r.end, &r.chunkText); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func count(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestExtractionBuildsCachesAndUpdatesTheGraph(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acdc/166/")
	v1 := f.addVersion(t, pageID, callDoc("And EIP-4844 blobs."))

	res, err := f.extract(t, v1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Chunks < 2 || res.ModelCalls != res.Chunks || res.CacheHits != 0 || res.ModelEdges != 2 || res.Rejected != 1 || res.Structured != 2 {
		t.Fatalf("first run %+v", res)
	}
	// Every chunk-level piece of evidence is the stored chunk text at its span.
	evs := evidence(t, f.pool)
	keys := map[string]bool{}
	for _, e := range evs {
		keys[e.typ+" "+e.src+" "+e.dst+" "+e.method] = true
		if e.chunkText != nil && (e.start == nil || (*e.chunkText)[*e.start:*e.end] != e.text) {
			t.Errorf("evidence %q is not the chunk text at its span", e.text)
		}
	}
	for _, k := range []string{
		"TARGETS EIP-7805 ethereum:glamsterdam model",
		"DISCUSSES forkcast:acdc/166 EIP-7805 mention",
		"DISCUSSES forkcast:acdc/166 EIP-7732 mention",
		"DISCUSSES forkcast:acdc/166 EIP-4844 mention",
		"DISCUSSES forkcast:acdc/166 concept:inclusion-list model",
		"PARTICIPATED_IN forkcast-speaker:lukasz rozmej forkcast:acdc/166 structured",
		"PARTICIPATED_IN forkcast-speaker:stokes forkcast:acdc/166 structured",
	} {
		if !keys[k] {
			t.Errorf("missing %s in %v", k, keys)
		}
	}
	if keys["DEPENDS_ON EIP-7805 EIP-7732 model"] {
		t.Error("an edge with invented evidence was stored")
	}
	var stage string
	var mentions int
	if err := f.pool.QueryRow(ctx, `SELECT v.stage FROM graph_edge_view v JOIN graph_nodes s ON s.id = v.source_id WHERE v.type = 'TARGETS' AND s.key = 'EIP-7805'`).Scan(&stage); err != nil || stage != "scheduled" {
		t.Errorf("stage %q %v", stage, err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT v.mention_count FROM graph_edge_view v JOIN graph_nodes d ON d.id = v.target_id WHERE v.type = 'DISCUSSES' AND d.key = 'EIP-7732'`).Scan(&mentions); err != nil || mentions != 2 {
		t.Errorf("EIP-7732 mention_count %d %v (one in the summary, one in the transcript)", mentions, err)
	}
	// The call node carries its fields; the speaker keeps its spelling as an alias.
	if n := count(t, f.pool, `SELECT count(*) FROM graph_nodes WHERE key = 'forkcast:acdc/166' AND page_id = $1 AND props->>'date' = '2025-10-02'`, pageID); n != 1 {
		t.Error("call node without its page or date")
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_aliases a JOIN graph_nodes n ON n.id = a.node_id WHERE n.key = 'forkcast-speaker:lukasz rozmej' AND a.alias = 'Łukasz Rozmej (Nethermind)'`); n != 1 {
		t.Error("original spelling not kept as an alias")
	}
	edges, evCount := count(t, f.pool, `SELECT count(*) FROM graph_edges`), count(t, f.pool, `SELECT count(*) FROM graph_evidence`)

	// A re-run is idempotent and pays nothing: every response is cached.
	f.prov.calls.Store(0)
	res, err = f.extract(t, v1)
	if err != nil || res.ModelCalls != 0 || res.CacheHits != res.Chunks || f.prov.calls.Load() != 0 {
		t.Fatalf("re-run %+v %v", res, err)
	}
	if count(t, f.pool, `SELECT count(*) FROM graph_edges`) != edges || count(t, f.pool, `SELECT count(*) FROM graph_evidence`) != evCount {
		t.Error("re-run changed the graph")
	}

	// A new version drops EIP-4844 from the transcript: only the changed
	// chunk is sent; the old version's evidence goes, and so do the edge and
	// the mention-only node left without evidence.
	v2 := f.addVersion(t, pageID, callDoc("Nothing else."))
	res, err = f.extract(t, v2)
	if err != nil {
		t.Fatal(err)
	}
	if res.ModelCalls != 1 || res.CacheHits != res.Chunks-1 || res.Write.RemovedEvidence != evCount || res.Write.RemovedEdges != 1 || res.Write.RemovedNodes != 1 {
		t.Fatalf("new version %+v", res)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_nodes WHERE key = 'EIP-4844'`); n != 0 {
		t.Error("EIP-4844 survived without evidence")
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_evidence WHERE document_version_id <> $1`, v2); n != 0 {
		t.Errorf("%d pieces of old-version evidence left", n)
	}
	// The old version's job, run late, never overwrites the new graph.
	if res, err := f.extract(t, v1); err != nil || res.Skipped != "obsolete" {
		t.Errorf("late old-version job %+v %v", res, err)
	}
}

func TestExtractionResumesFromTheCacheAndRecordsTruncation(t *testing.T) {
	f := newFixture(t)
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acdc/167/")
	v := f.addVersion(t, pageID, callDoc("A very dense passage."))
	f.prov.failCall, f.prov.truncate = 2, "A very dense passage."
	if _, err := f.extract(t, v); err == nil {
		t.Fatal("the failed call did not fail the job")
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_evidence`); n != 0 {
		t.Errorf("a failed job wrote %d pieces of evidence", n)
	}
	cached := count(t, f.pool, `SELECT count(*) FROM graph_extractions`)
	if cached != 1 {
		t.Fatalf("cached %d responses before the failure", cached)
	}
	res, err := f.extract(t, v) // the retry
	if err != nil {
		t.Fatal(err)
	}
	if res.CacheHits != 1 || res.ModelCalls != res.Chunks-1 || res.Truncated != 1 {
		t.Errorf("resumed %+v", res)
	}
	// The truncated chunk still has its deterministic mention edges.
	if n := count(t, f.pool, `SELECT count(*) FROM graph_evidence x JOIN chunks c ON c.id = x.chunk_id
		WHERE x.method = 'mention' AND c.evidence_text LIKE '%dense passage%'`); n == 0 {
		t.Error("no mention evidence for the truncated chunk")
	}
	// Every call is in the ledger: the answered ones, and the failed one,
	// which keeps its estimate (an uncertain failure, D-98).
	if n := count(t, f.pool, `SELECT count(*) FROM ai_usage WHERE operation = 'extract' AND state = 'settled'`); n != res.Chunks+1 {
		t.Errorf("%d settled extraction calls, want %d", n, res.Chunks+1)
	}
}

func TestForumQuotationsAndContributorIdentity(t *testing.T) {
	f := newFixture(t)
	pageID := f.page(t, "bitcointalk", "https://bitcointalk.org/index.php?topic=5")
	v := f.addVersion(t, pageID, document.Document{Title: "Covenants", Fields: map[string]any{"topic_id": 5, "post_dates": []any{"2024-05-01"}},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Post 1 by Łukasz, May 1, 2024, 10:00:00 AM"},
			{Type: document.BlockParagraph, Text: "What about BIP 119?"},
			{Type: document.BlockHeading, Level: 2, Text: "Post 2 by lukasz, May 2, 2024, 10:00:00 AM"},
			{Type: document.BlockParagraph, Text: "Quote from: Łukasz on May 1, 2024"},
			{Type: document.BlockQuote, Text: "What about BIP 119? And BIP 118."},
			{Type: document.BlockParagraph, Text: "I prefer BIP 118."},
		}})
	if _, err := f.extract(t, v); err != nil {
		t.Fatal(err)
	}
	var quoted bool
	var dated string
	if err := f.pool.QueryRow(context.Background(), `SELECT v.quoted_only, (SELECT max(evidence_date)::text FROM graph_evidence WHERE edge_id = v.id)
		FROM graph_edge_view v JOIN graph_nodes d ON d.id = v.target_id WHERE v.type = 'DISCUSSES' AND d.key = 'BIP-118'`).Scan(&quoted, &dated); err != nil {
		t.Fatal(err)
	}
	if quoted || dated != "2024-05-02" {
		t.Errorf("BIP 118 quoted_only %v date %s: the poster's own text mentions it on May 2", quoted, dated)
	}
	// "Łukasz" and "lukasz" are one BitcoinTalk user; starter and poster roles.
	if n := count(t, f.pool, `SELECT count(*) FROM graph_nodes WHERE type = 'Contributor'`); n != 1 {
		t.Errorf("%d contributor nodes", n)
	}
	var role string
	if err := f.pool.QueryRow(context.Background(), `SELECT role FROM graph_edge_view WHERE type = 'PARTICIPATED_IN'`).Scan(&role); err != nil || role != "thread_starter" {
		t.Errorf("role %q %v", role, err)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_aliases`); n < 2 {
		t.Errorf("aliases %d", n)
	}
	// No relationship other than DISCUSSES and participation comes from a forum chunk.
	if n := count(t, f.pool, `SELECT count(*) FROM graph_edges WHERE type NOT IN ('DISCUSSES', 'PARTICIPATED_IN')`); n != 0 {
		t.Errorf("%d other edges from a forum thread", n)
	}
}

func TestEvidenceConstraintsRejectBrokenProvenance(t *testing.T) {
	f := newFixture(t)
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acdc/168/")
	v := f.addVersion(t, pageID, callDoc(""))
	// Model evidence without its model and prompt is refused by the schema.
	_, err := Write(context.Background(), f.pool, VersionGraph{PageID: pageID, VersionID: v, URL: "u",
		Doc: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/168", Name: "c"},
		Evidence: []Evidence{{Edge: extract.Edge{Type: extract.Discusses, Method: extract.MethodModel, SourceKind: "editorial_ai",
			Source: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/168"}, Target: extract.Node{Type: "Proposal", Key: "EIP-1", Name: "EIP 1"},
			Evidence: "x", Field: "blocks[0]", EvStart: -1, EvEnd: -1}}}})
	if err == nil || errors.Is(err, ErrObsolete) {
		t.Errorf("model evidence without provenance accepted: %v", err)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_nodes`); n != 0 {
		t.Errorf("a failed write left %d nodes", n)
	}
}

// D-102: the deterministic pass populates the graph without any call; the
// later model extraction enriches it (every deterministic edge kept, model
// edges filtered by the production policy); a deterministic pass never
// replaces an enriched graph; a failed model job leaves the deterministic
// graph untouched.
func TestDeterministicPassThenModelEnrichment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acdc/166/")
	v := f.addVersion(t, pageID, callDoc("EIP-7805 builds on EIP-7732."))
	det := func() (Result, error) {
		return f.x.ExtractVersion(ctx, 0, Payload{VersionID: v, Config: Config, Chunker: chunk.Version, Deterministic: true}, nil)
	}
	res, err := det()
	if err != nil || !res.Deterministic || res.ModelCalls != 0 || res.CacheHits != 0 || f.prov.calls.Load() != 0 {
		t.Fatalf("deterministic pass %+v %v (%d calls)", res, err, f.prov.calls.Load())
	}
	detEvidence := count(t, f.pool, `SELECT count(*) FROM graph_evidence WHERE method <> 'model'`)
	if detEvidence == 0 || count(t, f.pool, `SELECT count(*) FROM graph_evidence WHERE method = 'model'`) != 0 {
		t.Fatalf("deterministic evidence %d", detEvidence)
	}
	// A model job that fails (the provider refuses every call) writes
	// nothing: the deterministic graph stays.
	f.prov.failCall = 1
	if _, err := f.extract(t, v); err == nil {
		t.Fatal("the failing call did not fail the job")
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_evidence`); n != detEvidence {
		t.Errorf("a failed model job changed the graph: %d pieces of evidence, want %d", n, detEvidence)
	}
	f.prov.failCall = 0
	f.prov.dependsOn = true
	res, err = f.extract(t, v)
	if err != nil {
		t.Fatal(err)
	}
	if res.Policy != PolicyVersion || res.PolicyDropped[DropModelDependsOn] != 1 || res.ModelEdges == 0 {
		t.Errorf("model pass %+v", res)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_evidence WHERE method <> 'model'`); n != detEvidence {
		t.Errorf("deterministic evidence after enrichment: %d, want %d", n, detEvidence)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM graph_edges e JOIN graph_evidence x ON x.edge_id = e.id WHERE e.type = 'DEPENDS_ON' AND x.method = 'model'`); n != 0 {
		t.Errorf("%d model DEPENDS_ON in the graph", n)
	}
	enriched := count(t, f.pool, `SELECT count(*) FROM graph_evidence`)
	// The deterministic pass again: refused, the enriched graph is kept.
	res, err = det()
	if err != nil || res.Skipped != "enriched" || count(t, f.pool, `SELECT count(*) FROM graph_evidence`) != enriched {
		t.Errorf("deterministic pass over an enriched graph: %+v %v", res, err)
	}
	// A job for another policy is refused before any work.
	if _, err := f.x.ExtractVersion(ctx, 0, Payload{VersionID: v, Config: Config, Chunker: chunk.Version, Model: f.x.Cfg.Extract.Model,
		Prompt: extract.PromptVersion, Policy: "graph_policy_v0"}, nil); ai.ClassOf(err) != ai.ClassInvalid {
		t.Errorf("unknown policy: %v", err)
	}
}

func TestVerifyPassesAndDetectsIntegrityFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acdc/166/")
	v := f.addVersion(t, pageID, callDoc("EIP-7805 builds on EIP-7732."))
	f.prov.dependsOn = true
	res, err := f.extract(t, v)
	if err != nil {
		t.Fatal(err)
	}
	// The scripted provider is not Azure: audit only calls after now.
	since := time.Now().Add(time.Minute).Format(time.RFC3339)
	rep, err := Verify(ctx, f.pool, since, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Failures) != 0 || !strings.Contains(rep.Format(), "All checks passed") {
		t.Fatalf("clean graph failed verification (%+v):\n%s", res, rep.Format())
	}
	// The mock calls are served by another provider ("mock"): the audit fails.
	if rep, _ := Verify(ctx, f.pool, "", 1); !strings.Contains(strings.Join(rep.Failures, ";"), "provider other than Azure") {
		t.Errorf("audit of non-Azure calls passed:\n%s", rep.Format())
	}
	// A corrupted span, a devnet upgrade and an exceeded budget all fail.
	if _, err := f.pool.Exec(ctx, `UPDATE graph_evidence SET supporting_text = supporting_text || 'x' WHERE id = (SELECT min(id) FROM graph_evidence WHERE chunk_id IS NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO graph_nodes (type, key, name) VALUES ('Upgrade', 'ethereum:glamsterdam-devnet-5', 'glamsterdam-devnet-5')`); err != nil {
		t.Fatal(err)
	}
	rep, err = Verify(ctx, f.pool, since, 0.0000001)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(rep.Failures, "; ")
	for _, want := range []string{"chunk spans not equal", "devnet or testnet upgrade", "spending"} {
		if !strings.Contains(got, want) {
			t.Errorf("failures %q lack %q", got, want)
		}
	}
}

func TestBatchesAreBoundedAndSkipDoneVersions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var vs []int64
	for _, u := range []string{"https://forkcast.org/calls/acdc/166/", "https://forkcast.org/calls/acdc/167/"} {
		vs = append(vs, f.addVersion(t, f.page(t, "forkcast", u), callDoc("")))
	}
	all, err := BuildPlan(ctx, f.pool, f.x.Cfg, PlanOptions{Sites: []string{"forkcast"}, AvgOut: 200})
	if err != nil || len(all.Payloads) != 2 || all.MaxUSD <= 0 {
		t.Fatalf("plan %+v %v", all, err)
	}
	// A bound that fits one version takes one; the other is left for later.
	one, err := BuildPlan(ctx, f.pool, f.x.Cfg, PlanOptions{Sites: []string{"forkcast"}, AvgOut: 200, SkipDone: true, BatchMaxUSD: all.MaxUSD * 0.6})
	if err != nil || len(one.Payloads) != 1 || one.Remaining != 1 || one.MaxUSD > all.MaxUSD*0.6 || one.Payloads[0].Policy != PolicyVersion {
		t.Fatalf("bounded plan %+v %v", one, err)
	}
	if _, err := BuildPlan(ctx, f.pool, f.x.Cfg, PlanOptions{Sites: []string{"forkcast"}, BatchMaxUSD: 1e-9}); err == nil {
		t.Error("a bound below one version was accepted")
	}
	// The first version's job succeeded: the next batch skips it.
	if _, err := f.pool.Exec(ctx, `INSERT INTO ai_jobs (kind, queue, state, payload, max_attempts, dedupe_key) VALUES ($1, 'ai-index', 'succeeded', $2, 1, $3)`,
		JobKind, one.Payloads[0], DedupeKey(one.Payloads[0])); err != nil {
		t.Fatal(err)
	}
	next, err := BuildPlan(ctx, f.pool, f.x.Cfg, PlanOptions{Sites: []string{"forkcast"}, SkipDone: true, BatchMaxUSD: all.MaxUSD * 0.6})
	if err != nil || next.Done != 1 || len(next.Payloads) != 1 || next.Payloads[0].VersionID == one.Payloads[0].VersionID || next.Remaining != 0 {
		t.Errorf("next batch %+v %v", next, err)
	}
	_ = vs
}

// TestRebuildAppliesIdentityRulesFromTheCache reproduces a graph written
// under the old identity rules (an affiliation stripped after an initial;
// an upgrade transcription variant as its own node), then rebuilds it from
// the extraction cache: no model call, the same evidence, the corrected
// keys, the labels kept on the right nodes; a cache miss changes nothing.
func TestRebuildAppliesIdentityRulesFromTheCache(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pageID := f.page(t, "forkcast", "https://forkcast.org/calls/acde/224/")
	doc := document.Document{Title: "AllCoreDevs - Execution #224", Fields: map[string]any{"series": "acde", "call_number": 224, "call_date": "2025-11-06"},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Summary (AI-generated by Forkcast)"},
			{Type: document.BlockList, Items: []string{"Glamsterdam scoping continued."}},
			{Type: document.BlockHeading, Level: 2, Text: "Transcript"},
			{Type: document.BlockParagraph, Text: "[00:01:02] Karim T. (matkt): We should settle the Glamstadom scope soon. Glamsterdam devnets come first."},
			{Type: document.BlockParagraph, Text: "[00:02:03] Karim T.: Agreed."},
		}}
	v := f.addVersion(t, pageID, doc)
	if _, err := f.extract(t, v); err != nil {
		t.Fatal(err)
	}
	ev := func() []string {
		var out []string
		for _, e := range evidence(t, f.pool) {
			out = append(out, e.method+"|"+e.kind+"|"+e.text)
		}
		return out
	}
	want := ev()
	// Under the current rules: two speakers, the canonical upgrade.
	if n := count(t, f.pool, `SELECT count(*) FROM graph_nodes WHERE key IN ('forkcast-speaker:karim t.', 'forkcast-speaker:karim t. (matkt)', 'ethereum:glamsterdam')`); n != 3 {
		t.Fatalf("current rules: %d of 3 nodes", n)
	}
	// Rewrite the stored graph as the old rules wrote it.
	for _, q := range []string{
		`INSERT INTO graph_nodes (type, key, name, props) VALUES ('Upgrade', 'ethereum:glamstadom', 'Glamstadom', '{"ecosystem":"ethereum"}')`,
		`INSERT INTO graph_edges (type, source_id, target_id) SELECT 'DISCUSSES', source_id, (SELECT id FROM graph_nodes WHERE key = 'ethereum:glamstadom')
		 FROM graph_edges WHERE target_id = (SELECT id FROM graph_nodes WHERE key = 'ethereum:glamsterdam')`,
		`UPDATE graph_evidence SET edge_id = (SELECT e.id FROM graph_edges e JOIN graph_nodes d ON d.id = e.target_id WHERE d.key = 'ethereum:glamstadom')
		 WHERE supporting_text LIKE '%Glamstadom%'`,
		`UPDATE graph_aliases SET node_id = (SELECT id FROM graph_nodes WHERE key = 'ethereum:glamstadom') WHERE alias = 'Glamstadom'`,
		`UPDATE graph_evidence SET edge_id = (SELECT e.id FROM graph_edges e JOIN graph_nodes s ON s.id = e.source_id WHERE s.key = 'forkcast-speaker:karim t.')
		 WHERE edge_id = (SELECT e.id FROM graph_edges e JOIN graph_nodes s ON s.id = e.source_id WHERE s.key = 'forkcast-speaker:karim t. (matkt)')`,
		`DELETE FROM graph_edges WHERE source_id = (SELECT id FROM graph_nodes WHERE key = 'forkcast-speaker:karim t. (matkt)')`,
		`UPDATE graph_aliases SET node_id = (SELECT id FROM graph_nodes WHERE key = 'forkcast-speaker:karim t.') WHERE alias = 'Karim T. (matkt)'`,
		`DELETE FROM graph_nodes WHERE key = 'forkcast-speaker:karim t. (matkt)'`,
	} {
		if _, err := f.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	drift, err := IdentityDrift(ctx, f.pool)
	if err != nil || len(drift) != 2 {
		t.Fatalf("drift %+v %v", drift, err)
	}
	versions, err := AffectedVersions(ctx, f.pool, drift)
	if err != nil || len(versions) != 1 || versions[0] != v {
		t.Fatalf("affected %v %v", versions, err)
	}
	calls := f.prov.calls.Load()
	x := &Extractor{Pool: f.pool, Cfg: f.x.Cfg, Logger: f.x.Logger, CacheOnly: true} // no provider, no ledger

	// A cache miss fails the version and leaves it unchanged.
	if _, err := f.pool.Exec(ctx, `UPDATE graph_extractions SET prompt_version = 'moved_aside'`); err != nil {
		t.Fatal(err)
	}
	res, err := Rebuild(ctx, x, versions)
	if err != nil || len(res) != 1 || !strings.Contains(res[0].Error, ErrCacheMiss.Error()) {
		t.Fatalf("cache miss: %+v %v", res, err)
	}
	if d, _ := IdentityDrift(ctx, f.pool); len(d) != 2 {
		t.Errorf("a failed rebuild changed the graph: drift %+v", d)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE graph_extractions SET prompt_version = $1`, extract.PromptVersion); err != nil {
		t.Fatal(err)
	}

	res, err = Rebuild(ctx, x, versions)
	if err != nil || res[0].Error != "" || res[0].Result.ModelCalls != 0 || res[0].Result.CacheHits == 0 {
		t.Fatalf("rebuild %+v %v", res, err)
	}
	if f.prov.calls.Load() != calls {
		t.Error("a cache-only rebuild called the model")
	}
	moved, kept, err := MoveStaleContributorAliases(ctx, f.pool)
	if err != nil || len(moved) != 1 || len(kept) != 0 || moved[0].Alias != "Karim T. (matkt)" {
		t.Fatalf("aliases moved %+v kept %+v %v", moved, kept, err)
	}
	if d, _ := IdentityDrift(ctx, f.pool); len(d) != 0 {
		t.Errorf("drift after the rebuild %+v", d)
	}
	if got := ev(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("evidence changed:\n%v\nwant\n%v", got, want)
	}
	for q, n := range map[string]int{
		`SELECT count(*) FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id JOIN graph_nodes d ON d.id = e.target_id WHERE d.key = 'ethereum:glamsterdam'`:     2,
		`SELECT count(*) FROM graph_nodes WHERE key = 'ethereum:glamstadom'`:                                                                                             0,
		`SELECT count(*) FROM graph_aliases a JOIN graph_nodes n ON n.id = a.node_id WHERE n.key = 'ethereum:glamsterdam' AND a.alias = 'Glamstadom'`:                    1,
		`SELECT count(*) FROM graph_aliases a JOIN graph_nodes n ON n.id = a.node_id WHERE n.key = 'forkcast-speaker:karim t. (matkt)' AND a.alias = 'Karim T. (matkt)'`: 1,
		`SELECT count(*) FROM graph_aliases a JOIN graph_nodes n ON n.id = a.node_id WHERE n.key = 'forkcast-speaker:karim t.' AND a.alias = 'Karim T.'`:                 1,
		`SELECT count(*) FROM graph_edges e JOIN graph_nodes s ON s.id = e.source_id WHERE e.type = 'PARTICIPATED_IN' AND s.key LIKE 'forkcast-speaker:karim t.%'`:       2,
		`SELECT count(*) FROM graph_extractions`: count(t, f.pool, `SELECT count(*) FROM graph_extractions`),
	} {
		if got := count(t, f.pool, q); got != n {
			t.Errorf("%s = %d, want %d", q, got, n)
		}
	}
	if rep, err := Verify(ctx, f.pool, "", 1); err != nil || strings.Contains(rep.Format(), "FAIL nodes not under") {
		t.Errorf("verify %v\n%s", err, rep.Format())
	}
}
