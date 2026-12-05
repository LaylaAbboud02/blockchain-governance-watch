package eval

import (
	"context"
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
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(401)
			return
		}
		calls++
		if r.Method == "POST" { // first: not finished yet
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
		ExpectedSources: []string{"https://bips.dev/341/", "https://bips.dev/999/"}}, "rag", "A")
	if calls != 2 || r.Status != "succeeded" || len(r.Hits) != 3 || r.Hits[2].Rank != 3 || r.Usage.CostUSD != 0.001 {
		t.Fatalf("result %+v (%d calls)", r, calls)
	}
	if !*r.RecallAt5 || *r.SourceFraction != 0.5 || *r.ContextFraction != 0 {
		t.Errorf("metrics %v %v %v", *r.RecallAt5, *r.SourceFraction, *r.ContextFraction)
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
	sheet, _ := os.ReadFile(path)
	graded := strings.Replace(string(sheet), "Q1,single_fact,rag,A,,,,,,", "Q1,single_fact,rag,A,,,,,1,", 1)
	graded = strings.Replace(graded, "Q2,single_fact,rag,A,,,,,,", "Q2,single_fact,rag,A,,,,,0.5,", 1)
	if err := os.WriteFile(path, []byte(graded), 0o600); err != nil {
		t.Fatal(err)
	}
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
