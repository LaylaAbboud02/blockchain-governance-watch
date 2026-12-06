//go:build integration

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/api"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/rag"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

// ragStack is the API and an in-process ai-worker (both queues) on the test
// database and Redis, with the offline mock provider.
type ragStack struct {
	t      *testing.T
	pool   *pgxpool.Pool
	runner *aijobs.Runner
	cfg    ai.Config
	url    string
}

func newRAGStack(t *testing.T) *ragStack {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	redis := testenv.ResetRedis(t)
	client, insp := asynq.NewClient(redis), asynq.NewInspector(redis)
	t.Cleanup(func() { _ = client.Close(); _ = insp.Close() })
	cfg, err := ai.LoadConfig(func(k string) string { return map[string]string{"AI_EMBED_DIMS": "256"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	prov := &ai.Mock{Respond: rag.ExtractiveMock}
	ledger := aijobs.NewLedger(pool, 1)
	runner := &aijobs.Runner{Store: aijobs.NewStore(pool), Client: client, Inspector: insp, Logger: testLogger(),
		Policy: queue.RetryPolicy{Base: 100 * time.Millisecond}, Timeouts: aijobs.DefaultTimeouts}
	runner.Register(index.JobKind, (&index.Indexer{Pool: pool, Provider: prov, Ledger: ledger, Cfg: cfg, Logger: testLogger()}).Handler())
	(&rag.Service{Pool: pool, Provider: prov, Ledger: ledger, Cfg: cfg, MaxAttempts: 2}).Register(runner)
	mux := asynq.NewServeMux()
	mux.Handle(aijobs.TaskType, runner)
	srv := asynq.NewServer(redis, asynq.Config{Concurrency: 2, Queues: map[string]int{aijobs.QueueQuery: 2, aijobs.QueueIndex: 1},
		RetryDelayFunc: runner.RetryDelay, LogLevel: asynq.ErrorLevel, TaskCheckInterval: 50 * time.Millisecond})
	if err := srv.Start(mux); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	accounts, err := api.NewAccounts(apiCreds)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := httptest.NewServer(api.NewRouter(api.Deps{Logger: testLogger(), Accounts: accounts, AI: runner,
		AISettings: api.AISettings{ChunkConfig: "A", PollInterval: 50 * time.Millisecond}}))
	t.Cleanup(httpSrv.Close)
	return &ragStack{t: t, pool: pool, runner: runner, cfg: cfg, url: httpSrv.URL}
}

// store adds a version of a page (creating the page) and returns its ID.
func (s *ragStack) store(url string, version int, d document.Document) int64 {
	s.t.Helper()
	ctx := context.Background()
	blocks, _ := json.Marshal(d.Blocks)
	fields, _ := json.Marshal(d.Fields)
	var id int64
	err := s.pool.QueryRow(ctx, `
		WITH p AS (INSERT INTO pages (site, url) VALUES ('bips', $1) ON CONFLICT (url) DO UPDATE SET url = EXCLUDED.url RETURNING id),
		c AS (INSERT INTO crawls (site) VALUES ('bips') RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT id, $1, 'done' FROM c RETURNING id),
		f AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		      SELECT cu.id, p.id, 200, now(), '\x3c703e'::bytea FROM cu, p RETURNING id, page_id)
		INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		SELECT f.page_id, $2, $3, $4, $5, encode(sha256(convert_to($6, 'UTF8')), 'hex'), f.id, now() FROM f RETURNING id`,
		url, version, d.Title, blocks, fields, d.Title+string(blocks)).Scan(&id)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// index submits indexing jobs for everything the plan finds (as
// "aictl index -execute") and waits until they are done.
func (s *ragStack) index() {
	s.t.Helper()
	ctx := context.Background()
	plan, err := index.BuildPlan(ctx, s.pool, s.cfg, index.Scope{Configs: []string{"A"}})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, _, err := index.Submit(ctx, s.runner, plan.Payloads, 3, "e2e"); err != nil {
		s.t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		var open int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM ai_jobs WHERE kind = 'index_version' AND state NOT IN ('succeeded', 'failed', 'canceled')`).Scan(&open); err != nil {
			s.t.Fatal(err)
		}
		if open == 0 {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatal("indexing jobs did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *ragStack) request(method, path, body, lastEventID string) *http.Response {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.SetBasicAuth(apiCreds.ViewerUser, apiCreds.ViewerPassword)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

type streamEvent struct{ id, kind, data string }

// ask submits a question and follows its event stream to the end.
func (s *ragStack) ask(question string) (jobID int64, events []streamEvent) {
	s.t.Helper()
	res := s.request("POST", "/ask", `{"question": "`+question+`"}`, "")
	var job struct {
		JobID     int64  `json:"job_id"`
		EventsURL string `json:"events_url"`
	}
	if res.StatusCode != http.StatusAccepted || json.NewDecoder(res.Body).Decode(&job) != nil {
		s.t.Fatalf("POST /ask: %d", res.StatusCode)
	}
	_ = res.Body.Close()
	return job.JobID, s.events(job.EventsURL, "")
}

func (s *ragStack) events(path, last string) []streamEvent {
	s.t.Helper()
	res := s.request("GET", path, "", last)
	defer func() { _ = res.Body.Close() }()
	var out []streamEvent
	var cur streamEvent
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "" && cur.kind != "":
			out = append(out, cur)
			cur = streamEvent{}
		case strings.HasPrefix(line, "id: "):
			cur.id = line[4:]
		case strings.HasPrefix(line, "event: "):
			cur.kind = line[7:]
		case strings.HasPrefix(line, "data: "):
			cur.data = line[6:]
		}
	}
	return out
}

type answerResult struct {
	Answer rag.Answer `json:"answer"`
}

func TestAskEndToEndAndChangedPageReindexing(t *testing.T) {
	s := newRAGStack(t)
	s.store("https://bips.dev/341/", 1, document.Document{Title: "BIP 341: Taproot", Fields: map[string]any{"bip": 341},
		Blocks: []document.Block{{Type: document.BlockParagraph, Text: "Taproot outputs are spent with Schnorr signatures."}}})
	s.index()

	id, evs := s.ask("How are taproot outputs spent?")
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.kind)
	}
	got := strings.Join(kinds, ",")
	for _, want := range []string{"queued", "started", "retrieving", "retrieved", "generating", "validating", "succeeded"} {
		if !strings.Contains(got, want) {
			t.Fatalf("events %s lack %s", got, want)
		}
	}
	var res answerResult
	if err := json.Unmarshal([]byte(evs[len(evs)-1].data), &res); err != nil {
		t.Fatal(err)
	}
	a := res.Answer
	if !a.Answerable || len(a.Citations) == 0 || a.Citations[0].URL != "https://bips.dev/341/" || a.Citations[0].Version != 1 ||
		!strings.Contains(a.Text, "Schnorr") {
		t.Fatalf("first answer %+v", a)
	}
	// Reconnection replays only the missed events; the job is not rerun.
	replay := s.events("/ask/"+strconv.FormatInt(id, 10)+"/events", evs[1].id)
	if len(replay) != len(evs)-2 || replay[len(replay)-1].kind != "succeeded" {
		t.Errorf("replay after %s: %d events", evs[1].id, len(replay))
	}
	var attempts int
	if err := s.pool.QueryRow(context.Background(), `SELECT attempts FROM ai_jobs WHERE id = $1`, id).Scan(&attempts); err != nil || attempts != 1 {
		t.Errorf("job ran %d times", attempts)
	}

	// The page changes: only the new version is indexed, and the answer
	// changes with it; the old version is never cited again.
	s.store("https://bips.dev/341/", 2, document.Document{Title: "BIP 341: Taproot", Fields: map[string]any{"bip": 341},
		Blocks: []document.Block{{Type: document.BlockParagraph, Text: "Taproot outputs are spent with MuSig2 aggregated Schnorr signatures or a script path."}}})
	s.index()
	_, evs = s.ask("How are taproot outputs spent?")
	if err := json.Unmarshal([]byte(evs[len(evs)-1].data), &res); err != nil {
		t.Fatal(err)
	}
	a = res.Answer
	if !a.Answerable || !strings.Contains(a.Text, "MuSig2") {
		t.Fatalf("answer after the change %+v", a)
	}
	for _, c := range a.Citations {
		if c.Version != 2 {
			t.Errorf("citation of version %d after the change", c.Version)
		}
	}
	// The finished result is also recoverable without the stream.
	res2 := s.request("GET", "/ask/"+strconv.FormatInt(id, 10), "", "")
	body, _ := io.ReadAll(res2.Body)
	_ = res2.Body.Close()
	if res2.StatusCode != 200 || !strings.Contains(string(body), `"status":"succeeded"`) {
		t.Errorf("GET /ask/%d: %d %s", id, res2.StatusCode, body)
	}
}
