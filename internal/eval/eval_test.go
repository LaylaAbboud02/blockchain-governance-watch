package eval

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskRecordsRetrievalAnswerAndMetrics(t *testing.T) {
	calls, posts := 0, 0
	var submitted int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(401)
			return
		}
		calls++
		if r.Method == "POST" { // first: not finished yet
			posts++
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": 3, "status": "running"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"job_id": 3, "status": "succeeded", "result": map[string]any{
			"answer": map[string]any{"answerable": true, "answer": "x [1]", "citations": []map[string]any{{"n": 1, "url": "https://bips.dev/341/", "snippet": "s"}}},
			"retrieval": map[string]any{"hits": []map[string]any{
				{"url": "https://forkcast.org/a", "chunk_id": 1, "fused_score": 0.03, "in_context": true},
				{"url": "https://bips.dev/340/", "chunk_id": 2, "fused_score": 0.02, "in_context": true},
				{"url": "https://bips.dev/341", "chunk_id": 3, "fused_score": 0.01, "in_context": false}}},
			"usage": map[string]any{"input_tokens": 100, "cost_usd": 0.001}}})
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, User: "u", Password: "p", HTTP: srv.Client(), Wait: time.Second, Timeout: 10 * time.Second}
	r := c.Ask(context.Background(), Question{ID: "Q1", Category: "multi_hop", Answerable: true,
		ExpectedSources: []string{"https://bips.dev/341/", "https://bips.dev/999/"}}, "rag", "A", 0, func(id int64) error { submitted = id; return nil })
	if submitted != 3 || calls != 2 || r.Status != "succeeded" || len(r.Hits) != 3 || r.Hits[2].Rank != 3 || r.Usage.CostUSD != 0.001 {
		t.Fatalf("result %+v (%d calls)", r, calls)
	}
	if !*r.RecallAt5 || *r.SourceFraction != 0.5 || *r.ContextFraction != 0 {
		t.Errorf("metrics %v %v %v", *r.RecallAt5, *r.SourceFraction, *r.ContextFraction)
	}
	// Resuming follows the submitted job: no second question is asked.
	r = c.Ask(context.Background(), Question{ID: "Q1"}, "rag", "A", 3, func(int64) error { t.Error("resubmitted"); return nil })
	if posts != 1 || r.Status != "succeeded" || r.JobID != 3 {
		t.Errorf("resume: %d posts, %+v", posts, r)
	}
}

func TestJournalSkipsRecordedAndFollowsSubmittedJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "res.jsonl")
	if j, err := ReadJournal(path, "rag", "A"); err != nil || len(j.Done)+len(j.Jobs) != 0 {
		t.Fatalf("missing files: %+v %v", j, err)
	}
	lines := `{"id":"Q1","mode":"rag","config":"A","status":"succeeded"}` + "\n" + `{"id":"Q2","mode":"rag","config":"B","status":"succeeded"}` + "\n"
	jobs := `{"id":"Q1","mode":"rag","config":"A","job_id":7}` + "\n" + `{"id":"Q3","mode":"rag","config":"A","job_id":9}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".jobs", []byte(jobs), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := ReadJournal(path, "rag", "A")
	if err != nil || !j.Done["Q1"] || j.Done["Q2"] || j.Jobs["Q3"] != 9 {
		t.Errorf("journal %+v %v", j, err)
	}
}

func TestSummarizePerCategory(t *testing.T) {
	yes, no := true, false
	one, half := 1.0, 0.5
	rs := []Result{
		{ID: "Q1", Category: "single_fact", Answerable: true, ExpectedSources: []string{"u"}, RecallAt5: &yes, SourceFraction: &one, Status: "succeeded", PredAnswerable: true, Mode: "rag", Config: "A"},
		{ID: "Q2", Category: "single_fact", Answerable: true, ExpectedSources: []string{"u"}, RecallAt5: &no, SourceFraction: &half, Status: "succeeded", PredAnswerable: false, Mode: "rag", Config: "A"},
		{ID: "Q3", Category: "unanswerable", Answerable: false, Status: "succeeded", PredAnswerable: false, Mode: "rag", Config: "A"},
		{ID: "Q4", Category: "unanswerable", Answerable: false, Status: "succeeded", PredAnswerable: true, Mode: "rag", Config: "A"},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "g.csv")
	f, _ := os.Create(path)
	if err := WriteGradingSheet(f, rs); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	setGrades(t, path, map[string]string{"Q1": "1", "Q2": "0.5"})
	g, err := LoadGrades(path)
	if err != nil || len(g) != 2 {
		t.Fatalf("grades %v %v", g, err)
	}
	rows := Summarize(rs, g)
	byCat := map[string]Row{}
	for _, r := range rows {
		byCat[r.Category] = r
	}
	sf, un := byCat["single_fact"], byCat["unanswerable"]
	if sf.RecallAt5 != 0.5 || sf.URLFraction != 0.75 || sf.FalseRefusals != 1 || sf.Strict != 0.5 || sf.Partial != 0.75 || sf.RefusalN != 0 {
		t.Errorf("single_fact %+v", sf)
	}
	if un.RecallN != 0 || un.RefusalN != 2 || un.Refusal != 0.5 {
		t.Errorf("unanswerable %+v", un)
	}
	md := FormatSummary(rows, "rag", "A")
	if !strings.Contains(md, "| unanswerable | 2 | n/a | n/a | 50% (2) |") {
		t.Errorf("summary:\n%s", md)
	}
	if err := os.WriteFile(path, []byte("id,mode,config,grade\nQ1,rag,A,0.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadGrades(path); err == nil {
		t.Error("grade 0.7 accepted")
	}
}

// setGrades fills the grade column of a grading sheet by question ID.
func setGrades(t *testing.T, path string, grades map[string]string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(f).ReadAll()
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	for _, r := range rows[1:] {
		if g, ok := grades[r[col["id"]]]; ok {
			r[col["grade"]] = g
		}
	}
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := csv.NewWriter(out)
	if err := w.WriteAll(rows); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()
}

// TestFrozenDatasetLoadsAndValidates loads the committed eval/questions.json.
func TestFrozenDatasetLoadsAndValidates(t *testing.T) {
	qs, err := LoadQuestions("../../eval/questions.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateDataset(qs); err != nil {
		t.Fatal(err)
	}
	mandatory, optional, context := 0, 0, 0
	for _, q := range qs {
		mandatory += len(q.ExpectedFacts)
		optional += len(q.OptionalFacts)
		context += len(q.ContextualEvidence)
	}
	if mandatory != 76 || optional != 7 || context != 13 {
		t.Errorf("facts: %d mandatory, %d optional; %d contextual evidence records", mandatory, optional, context)
	}
	broken := append([]Question(nil), qs...)
	broken[0].Category = "listing"
	broken[29].ExpectedSources = []string{"https://bips.dev/1/"}
	if err := ValidateDataset(broken); err == nil || !strings.Contains(err.Error(), "single_fact has 9") || !strings.Contains(err.Error(), "unanswerable question") {
		t.Errorf("broken set: %v", err)
	}
}

// TestOnlyTheQuestionTextReachesTheApplication: the request body carries
// the question, mode and configuration and nothing from the gold data.
func TestOnlyTheQuestionTextReachesTheApplication(t *testing.T) {
	qs, err := LoadQuestions("../../eval/questions.json")
	if err != nil {
		t.Fatal(err)
	}
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		_ = json.NewEncoder(w).Encode(map[string]any{"job_id": 1, "status": "succeeded", "result": map[string]any{
			"answer": map[string]any{"answerable": false, "answer": "x"}, "retrieval": map[string]any{"hits": []any{}}}})
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, User: "u", Password: "p", HTTP: srv.Client(), Wait: time.Second, Timeout: 5 * time.Second}
	for _, q := range qs {
		c.Ask(context.Background(), q, "rag", "B", 0, nil)
	}
	for i, b := range bodies {
		q := qs[i]
		if len(b) != 3 || b["question"] != q.Question || b["mode"] != "rag" || b["config"] != "B" {
			t.Fatalf("%s: request body %v", q.ID, b)
		}
		raw, _ := json.Marshal(b)
		for _, gold := range append([]string{q.ExpectedAnswer}, factTexts(q)...) {
			if len(gold) > 12 && strings.Contains(string(raw), gold) {
				t.Errorf("%s: gold text in the request: %q", q.ID, gold)
			}
		}
	}
	if len(bodies) != 30 {
		t.Errorf("%d requests", len(bodies))
	}
}

func factTexts(q Question) []string {
	var out []string
	for _, f := range append(q.ExpectedFacts, q.OptionalFacts...) {
		out = append(out, f.Fact)
	}
	return out
}

// TestMetricsOnTheFrozenDataset scores synthetic results for all 30
// questions: perfect retrieval and refusals, then a mixed case.
func TestMetricsOnTheFrozenDataset(t *testing.T) {
	qs, err := LoadQuestions("../../eval/questions.json")
	if err != nil {
		t.Fatal(err)
	}
	run := func(hit func(q Question) []Hit, answerable func(q Question) bool) []Row {
		var rs []Result
		for _, q := range qs {
			r := Result{ID: q.ID, Category: q.Category, Answerable: q.Answerable, ExpectedSources: q.ExpectedSources,
				Status: "succeeded", Hits: hit(q), PredAnswerable: answerable(q), Mode: "rag", Config: "A"}
			Score(&r)
			rs = append(rs, r)
		}
		return Summarize(rs, nil)
	}
	byCat := func(rows []Row) map[string]Row {
		m := map[string]Row{}
		for _, r := range rows {
			m[r.Category] = r
		}
		return m
	}
	// Perfect: every expected source first; refusals exactly on unanswerable.
	perfect := byCat(run(func(q Question) []Hit {
		var hs []Hit
		for i, u := range q.ExpectedSources {
			hs = append(hs, Hit{Rank: i + 1, URL: u, InContext: true})
		}
		return hs
	}, func(q Question) bool { return q.Answerable }))
	all := perfect["all"]
	if all.N != 30 || all.RecallN != 26 || all.RefusalN != 4 || all.Refusal != 1 || all.FalseRefusals != 0 {
		t.Fatalf("perfect totals %+v", all)
	}
	for _, c := range []string{"single_fact", "multi_source", "multi_hop", "listing"} {
		if r := perfect[c]; r.RecallAt5 != 1 || r.N != RequiredDistribution[c] {
			t.Errorf("%s: %+v", c, r)
		}
	}
	if u := perfect["unanswerable"]; u.RecallN != 0 || u.Refusal != 1 {
		t.Errorf("unanswerable recall must be n/a: %+v", u)
	}
	// Nothing retrieved, everything refused: recall 0, refusal accuracy 1,
	// and all 26 answerable questions counted as false refusals.
	none := byCat(run(func(Question) []Hit { return nil }, func(Question) bool { return false }))["all"]
	if none.RecallAt5 != 0 || none.Refusal != 1 || none.FalseRefusals != 26 {
		t.Errorf("empty run %+v", none)
	}
	// An expected source at rank 6 is not a Recall@5 hit but counts in the URL share.
	far := byCat(run(func(q Question) []Hit {
		if len(q.ExpectedSources) == 0 {
			return nil
		}
		hs := []Hit{{Rank: 1, URL: "a"}, {Rank: 2, URL: "b"}, {Rank: 3, URL: "c"}, {Rank: 4, URL: "d"}, {Rank: 5, URL: "e"}}
		return append(hs, Hit{Rank: 6, URL: q.ExpectedSources[0]})
	}, func(q Question) bool { return q.Answerable }))["all"]
	if far.RecallAt5 != 0 || far.URLFraction <= 0 {
		t.Errorf("rank 6: %+v", far)
	}
}
