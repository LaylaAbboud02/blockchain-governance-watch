package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/rag"
)

// fakeAI is an in-memory job store; onSubmit lets a test finish jobs.
type fakeAI struct {
	mu       sync.Mutex
	jobs     map[int64]*aijobs.Job
	events   map[int64][]aijobs.Event
	submits  []aijobs.NewJob
	onSubmit func(f *fakeAI, id int64)
}

func newFakeAI() *fakeAI {
	return &fakeAI{jobs: map[int64]*aijobs.Job{}, events: map[int64][]aijobs.Event{}}
}

func (f *fakeAI) Submit(_ context.Context, j aijobs.NewJob) (int64, bool, error) {
	f.mu.Lock()
	id := int64(len(f.jobs) + 1)
	payload, _ := json.Marshal(j.Payload)
	f.jobs[id] = &aijobs.Job{ID: id, Kind: j.Kind, Queue: j.Queue, State: aijobs.StateQueued, Payload: payload,
		MaxAttempts: j.MaxAttempts, CreatedBy: j.CreatedBy, CreatedAt: t0, UpdatedAt: t0}
	f.submits = append(f.submits, j)
	hook := f.onSubmit
	f.mu.Unlock()
	f.event(id, "queued", `{}`)
	if hook != nil {
		hook(f, id)
	}
	return id, true, nil
}

func (f *fakeAI) Get(_ context.Context, id int64) (aijobs.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j, ok := f.jobs[id]
	if !ok {
		return aijobs.Job{}, aijobs.ErrNotFound
	}
	return *j, nil
}

func (f *fakeAI) Events(_ context.Context, id int64, after int) ([]aijobs.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []aijobs.Event
	for _, e := range f.events[id] {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeAI) event(id int64, kind, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events[id] = append(f.events[id], aijobs.Event{Seq: len(f.events[id]) + 1, Kind: kind, Data: json.RawMessage(data)})
}

func (f *fakeAI) succeed(id int64, result string) {
	f.mu.Lock()
	f.jobs[id].State, f.jobs[id].Result = aijobs.StateSucceeded, json.RawMessage(result)
	f.mu.Unlock()
	f.event(id, "succeeded", result)
}

// Sample results of finished jobs (valid against openapi.json).
const (
	sampleAsk    = `{"question":"Who wrote BIP 341?","config":"A","embedding_space":"mock:m@azure/d4","model":"m","answer":{"mode":"rag","answerable":true,"answer":"Pieter Wuille [1]","claims":[{"text":"Pieter Wuille","citations":[1]}],"citations":[{"n":1,"evidence_id":"E1","chunk_id":1,"document_id":1,"document_version_id":1,"version":1,"url":"https://bips.dev/341/","title":"BIP 341","site":"bips","heading_path":["Metadata"],"provenance":"structured_metadata","snippet":"authors: Pieter Wuille"}],"removed_citations":0,"unsupported_claims":0,"generation_attempts":1,"prompt_version":"answer_v1"},"retrieval":{"hits":[],"keyword_candidates":0,"vector_candidates":0,"context_tokens":0,"deduplicated":0},"usage":{"input_tokens":1,"output_tokens":1,"reasoning_tokens":0,"cost_usd":0,"query_embedding_cached":false},"timings_ms":{"retrieval":1,"generation":1}}`
	sampleSearch = `{"query":"bip","config":"A","embedding_space":"mock:m@azure/d4","retrieval":{"hits":[{"chunk_id":1,"document_id":1,"document_version_id":1,"version":1,"url":"https://bips.dev/341/","site":"bips","title":"BIP 341","heading_path":["Abstract"],"kind":"content","provenance":"spec_text","snippet":"x","token_estimate":3,"keyword_rank":1,"keyword_score":0.1,"fused_score":0.016,"in_context":true}],"keyword_candidates":1,"vector_candidates":0,"context_tokens":3,"deduplicated":0},"usage":{"input_tokens":0,"output_tokens":0,"reasoning_tokens":0,"cost_usd":0,"query_embedding_cached":true},"duration_ms":2}`
)

// finishedAI holds a finished ask job (1) and search job (2) of the admin,
// and finishes every new job at once.
func finishedAI(creds *Credentials) *fakeAI {
	f := newFakeAI()
	f.onSubmit = func(f *fakeAI, id int64) {
		if f.jobs[id].Kind == rag.KindAsk {
			f.succeed(id, sampleAsk)
		} else {
			f.succeed(id, sampleSearch)
		}
	}
	user := ""
	if creds != nil {
		user = creds.AdminUser
	}
	for _, k := range []string{rag.KindAsk, rag.KindSearch} {
		_, _, _ = f.Submit(context.Background(), aijobs.NewJob{Kind: k, Queue: aijobs.QueueQuery, Payload: rag.Request{Query: "q"}, CreatedBy: user})
	}
	return f
}

func newAIAPI(t *testing.T, ai *fakeAI) *testAPI {
	a := newTestAPI(t, &testCreds)
	accounts, _ := NewAccounts(testCreds)
	a.handler = NewRouter(Deps{Store: a.store, Inspector: a.inspector, Enqueuer: noEnqueue{}, Accounts: accounts,
		AI: ai, AISettings: AISettings{PollInterval: 5 * time.Millisecond, Heartbeat: 20 * time.Millisecond}})
	return a
}

func decodeJob(t *testing.T, rec *httptest.ResponseRecorder) jobView {
	t.Helper()
	var v jobView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}
	return v
}

func TestAIRequestValidation(t *testing.T) {
	a := newAIAPI(t, newFakeAI())
	cases := []struct{ method, target, body string }{
		{"GET", "/search/hybrid", ""},
		{"GET", "/search/hybrid?q=x&site=bips-fixtures", ""},
		{"GET", "/search/hybrid?q=x&config=C", ""},
		{"GET", "/search/hybrid?q=x&wait=31", ""},
		{"GET", "/search/hybrid?q=" + strings.Repeat("a", rag.MaxQuestionLen+1), ""},
		{"POST", "/ask", `{"question": ""}`},
		{"POST", "/ask", `{"question": "x", "unknown": 1}`},
		{"POST", "/ask", `{"question": "x", "mode": "other"}`},
		{"POST", "/ask", `{"question": "x", "mode": "graph", "depth": 4}`},
		{"POST", "/ask", `{"question": "x", "mode": "graph", "depth": -1}`},
		{"POST", "/ask", `{"question": "x", "depth": 2}`},
		{"GET", "/ask/abc", ""},
	}
	for _, c := range cases {
		if rec := a.asViewer(t, c.method, c.target, c.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s %s: %d %s", c.method, c.target, c.body, rec.Code, rec.Body)
		}
	}
	// Mode graph is submitted as an ask job with its depth.
	ai := newFakeAI()
	g := newAIAPI(t, ai)
	if rec := g.asViewer(t, "POST", "/ask", `{"question": "Who authored what BIP 342 requires?", "mode": "graph", "depth": 3, "config": "B"}`); rec.Code != http.StatusAccepted {
		t.Errorf("graph mode: %d %s", rec.Code, rec.Body)
	} else if req := ai.submits[0].Payload.(rag.Request); req.Mode != "graph" || req.Depth != 3 || ai.submits[0].Kind != rag.KindAsk {
		t.Errorf("graph request %+v", req)
	}
	if rec := g.asViewer(t, "POST", "/ask", `{"question": "x"}`); rec.Code != http.StatusAccepted || ai.submits[1].Payload.(rag.Request).Mode != "rag" {
		t.Errorf("default mode: %d %+v", rec.Code, ai.submits[1].Payload)
	}
	if rec := a.do(t, "POST", "/ask", "", "", `{"question": "x"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous ask: %d", rec.Code)
	}
	noAI := newTestAPI(t, &testCreds)
	accounts, _ := NewAccounts(testCreds)
	noAI.handler = NewRouter(Deps{Store: noAI.store, Inspector: noAI.inspector, Enqueuer: noEnqueue{}, Accounts: accounts})
	if rec := noAI.asViewer(t, "GET", "/search/hybrid?q=x", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without AI jobs: %d", rec.Code)
	}
}

func TestHybridSearchWaitsForTheJob(t *testing.T) {
	ai := newFakeAI()
	ai.onSubmit = func(f *fakeAI, id int64) {
		go func() { time.Sleep(20 * time.Millisecond); f.succeed(id, `{"retrieval":{"hits":[]}}`) }()
	}
	a := newAIAPI(t, ai)
	rec := a.asViewer(t, "GET", "/search/hybrid?q=taproot&site=bips&config=B", "")
	v := decodeJob(t, rec)
	if rec.Code != http.StatusOK || v.Status != "succeeded" || string(v.Result) != `{"retrieval":{"hits":[]}}` {
		t.Fatalf("%d %+v", rec.Code, v)
	}
	sub := ai.submits[0]
	req := sub.Payload.(rag.Request)
	if sub.Queue != aijobs.QueueQuery || sub.Kind != rag.KindSearch || sub.CreatedBy != testCreds.ViewerUser ||
		req.Config != "B" || len(req.Sites) != 1 || req.Sites[0] != "bips" {
		t.Errorf("submitted %+v %+v", sub, req)
	}
	// Not finished within the wait: 202 with the status URL.
	ai.onSubmit = nil
	rec = a.asViewer(t, "GET", "/search/hybrid?q=taproot&wait=0", "")
	if v := decodeJob(t, rec); rec.Code != http.StatusAccepted || v.StatusURL != "/search/hybrid/2" || v.Result != nil {
		t.Errorf("unfinished: %d %+v", rec.Code, v)
	}
	if req := ai.submits[1].Payload.(rag.Request); req.Config != "A" {
		t.Errorf("default configuration %q", req.Config)
	}
}

func TestAskJobsAreVisibleOnlyToTheirOwner(t *testing.T) {
	ai := newFakeAI()
	a := newAIAPI(t, ai)
	rec := a.asAdmin(t, "POST", "/ask", `{"question": "Who authored BIP 341?"}`)
	v := decodeJob(t, rec)
	if rec.Code != http.StatusAccepted || v.EventsURL != "/ask/1/events" || v.StatusURL != "/ask/1" {
		t.Fatalf("%d %+v", rec.Code, v)
	}
	if rec := a.asViewer(t, "GET", "/ask/1", ""); rec.Code != http.StatusNotFound {
		t.Errorf("viewer reads the admin's job: %d", rec.Code)
	}
	if rec := a.asViewer(t, "GET", "/ask/1/events", ""); rec.Code != http.StatusNotFound {
		t.Errorf("viewer streams the admin's job: %d", rec.Code)
	}
	a.asViewer(t, "POST", "/ask", `{"question": "mine"}`)
	if rec := a.asViewer(t, "GET", "/ask/2", ""); rec.Code != http.StatusAccepted {
		t.Errorf("own job: %d", rec.Code)
	}
	if rec := a.asAdmin(t, "GET", "/ask/2", ""); rec.Code != http.StatusAccepted {
		t.Errorf("admin reads any job: %d", rec.Code)
	}
	// A search job is not an ask job.
	a.asViewer(t, "GET", "/search/hybrid?q=x&wait=0", "")
	if rec := a.asViewer(t, "GET", "/ask/3", ""); rec.Code != http.StatusNotFound {
		t.Errorf("search job through /ask: %d", rec.Code)
	}
	ai.succeed(2, `{"answer":{"answer":"x [1]"}}`)
	if v := decodeJob(t, a.asViewer(t, "GET", "/ask/2", "")); v.Status != "succeeded" || !strings.Contains(string(v.Result), "x [1]") {
		t.Errorf("recovered result %+v", v)
	}
}

// sse reads a stream into (id, event, data) triples and comments.
func sse(t *testing.T, body string) (events [][3]string, comments int) {
	sc := bufio.NewScanner(strings.NewReader(body))
	var cur [3]string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if cur != ([3]string{}) {
				events = append(events, cur)
			}
			cur = [3]string{}
		case strings.HasPrefix(line, ":"):
			comments++
		case strings.HasPrefix(line, "id: "):
			cur[0] = line[4:]
		case strings.HasPrefix(line, "event: "):
			cur[1] = line[7:]
		case strings.HasPrefix(line, "data: "):
			cur[2] = line[6:]
		}
	}
	return events, comments
}

func TestAskEventsReplayReconnectAndEnd(t *testing.T) {
	ai := newFakeAI()
	a := newAIAPI(t, ai)
	a.asViewer(t, "POST", "/ask", `{"question": "q"}`)
	ai.event(1, "retrieving", `{}`)
	go func() {
		time.Sleep(60 * time.Millisecond) // long enough for heartbeats
		ai.event(1, "generating", `{"attempt": 1}`)
		ai.succeed(1, `{"answer": {"answer": "done [1]"}}`)
	}()
	rec := a.asViewer(t, "GET", "/ask/1/events", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	evs, comments := sse(t, rec.Body.String())
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e[1])
	}
	if strings.Join(kinds, ",") != "queued,retrieving,generating,succeeded" || comments == 0 {
		t.Fatalf("events %v, %d heartbeats\n%s", kinds, comments, rec.Body)
	}
	if last := evs[len(evs)-1]; last[0] != "4" || last[2] != `{"answer":{"answer":"done [1]"}}` {
		t.Errorf("final event %v", last)
	}
	// Reconnecting with Last-Event-ID replays only what was missed, and the
	// stream of a finished job ends at once.
	req := httptest.NewRequest("GET", "/ask/1/events", nil)
	req.SetBasicAuth(testCreds.ViewerUser, testCreds.ViewerPassword)
	req.Header.Set("Last-Event-ID", "2")
	rr := httptest.NewRecorder()
	a.handler.ServeHTTP(rr, req)
	evs, _ = sse(t, rr.Body.String())
	if len(evs) != 2 || evs[0][1] != "generating" || evs[1][1] != "succeeded" {
		t.Errorf("after reconnect: %v", evs)
	}
}
