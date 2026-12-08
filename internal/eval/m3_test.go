package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func graphJobFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/ask-graph-job.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func graphFixtureResult(t *testing.T, expected ...string) Result {
	t.Helper()
	var job struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(graphJobFixture(t), &job); err != nil {
		t.Fatal(err)
	}
	r := Result{ID: "Q1", Category: "multi_hop", Answerable: true, ExpectedSources: expected, Mode: "graph", Config: "B", Status: "succeeded", JobID: 41}
	if err := RecordAnswer(&r, job.Result); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAskRecordsTheGraphContextOfAGraphAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(graphJobFixture(t))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, User: "u", Password: "p", HTTP: srv.Client(), Wait: time.Second, Timeout: 5 * time.Second}
	r := c.Ask(context.Background(), Question{ID: "Q1", Category: "multi_hop", Answerable: true,
		ExpectedSources: []string{"https://bips.dev/9000/"}}, "graph", "B", 0, nil)
	if r.Status != "succeeded" || r.AnswerMode != "graph" || r.PromptVersion != "answer_graph_v1" || r.ValidationVersion != 2 ||
		r.Attempts != 1 || r.Timings != (Timings{RetrievalMS: 180, GenerationMS: 2400}) || !r.Usage.EmbeddingCached {
		t.Fatalf("answer fields %+v", r)
	}
	g := r.Graph
	if g == nil || !g.Consistent || g.Depth != 2 || g.NeighborhoodEdges != 200 || !g.Truncated || g.FactsInContext != 3 || g.FactTokens != 310 ||
		len(g.Entities) != 1 || g.Entities[0].Key != "bip-9001" || g.Entities[0].Via != "key" || len(g.CitedEdges) != 2 || g.CitedOutsideFacts != 0 {
		t.Fatalf("graph %+v", g)
	}
	// Each fact carries its edge's first evidence row: what the prompt showed.
	if len(g.Facts) != 3 || g.Facts[2].EdgeID != 7003 || g.Facts[2].EvidenceURL != "https://forkcast.org/calls/acde/9" || g.Facts[2].Method != "mention" {
		t.Errorf("facts %+v", g.Facts)
	}
	if len(r.GraphRaw) == 0 || r.Citations[0].EdgeID != 7001 {
		t.Errorf("raw graph or citation edge missing")
	}
	// bips.dev/9000 is only the evidence of a fact (its chunk was not
	// retrieved): a graph evidence hit reached only through the graph.
	if !*r.GraphEvidenceHit || *r.GraphEvidenceFraction != 1 || *r.CombinedContextFraction != 1 || *r.GraphOnlyFraction != 1 || *r.ContextFraction != 0 || *r.RecallAt5 {
		t.Errorf("metrics hit %v frac %v combined %v only %v ctx %v", *r.GraphEvidenceHit, *r.GraphEvidenceFraction, *r.CombinedContextFraction,
			*r.GraphOnlyFraction, *r.ContextFraction)
	}
}

func TestGraphEvidenceCountsOnlyTheEvidenceShownToTheModel(t *testing.T) {
	// bips.dev/9999 is the second evidence row of edge 7003: never shown.
	r := graphFixtureResult(t, "https://bips.dev/9999/")
	if *r.GraphEvidenceHit || *r.GraphEvidenceFraction != 0 {
		t.Errorf("an unshown evidence row counted: %v", *r.GraphEvidenceFraction)
	}
	// bips.dev/9001 is in chunk context and a fact's evidence: combined, not graph-only.
	r = graphFixtureResult(t, "https://bips.dev/9001/", "https://example.org/none")
	if !*r.GraphEvidenceHit || *r.GraphEvidenceFraction != 0.5 || *r.CombinedContextFraction != 0.5 || *r.GraphOnlyFraction != 0 || *r.ContextFraction != 0.5 {
		t.Errorf("metrics %v %v %v %v", *r.GraphEvidenceFraction, *r.CombinedContextFraction, *r.GraphOnlyFraction, *r.ContextFraction)
	}
	// Unanswerable questions have no retrieval or graph evidence metrics.
	r = graphFixtureResult(t)
	if r.GraphEvidenceHit != nil || r.RecallAt5 != nil || r.Graph == nil {
		t.Errorf("unanswerable scored")
	}
}

func TestInconsistentGraphContextIsFlaggedAndNotScored(t *testing.T) {
	data := bytes.Replace(graphJobFixture(t), []byte(`"facts_in_context": 3`), []byte(`"facts_in_context": 4`), 1)
	data = bytes.Replace(data, []byte(`"cited_edges": [7001, 7002]`), []byte(`"cited_edges": [7001, 7002, 8000]`), 1)
	var job struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(data, &job); err != nil {
		t.Fatal(err)
	}
	r := Result{ID: "Q1", Answerable: true, ExpectedSources: []string{"https://bips.dev/9000/"}, Mode: "graph", Config: "B", Status: "succeeded"}
	if err := RecordAnswer(&r, job.Result); err != nil {
		t.Fatal(err)
	}
	if r.Graph.Consistent || r.Graph.CitedOutsideFacts != 1 || !strings.Contains(r.Graph.Problem, "3 subgraph edges but 4 facts") || r.GraphEvidenceHit != nil {
		t.Errorf("graph %+v, hit %v", r.Graph, r.GraphEvidenceHit)
	}
	if p := CheckArm(Arm{Name: "G", Results: []Result{r}}, "graph", "B", "answer_graph_v1", 2); len(p) != 1 || !strings.Contains(p[0], "inconsistent") {
		t.Errorf("check %v", p)
	}
}

func TestPairedRunChecks(t *testing.T) {
	g := graphFixtureResult(t, "https://bips.dev/9000/")
	rag := Result{ID: "Q1", Mode: "rag", Config: "B", AnswerMode: "rag", Status: "succeeded", PromptVersion: "answer_v2", ValidationVersion: 2, JobID: 40,
		Hits: g.Hits}
	R, G := Arm{Name: "R", Results: []Result{rag}}, Arm{Name: "G", Results: []Result{g}}
	if p := append(CheckArm(R, "rag", "B", "answer_v2", 2), CheckArm(G, "graph", "B", "answer_graph_v1", 2)...); len(p) != 0 {
		t.Errorf("valid arms: %v", p)
	}
	old := rag
	old.ValidationVersion, old.PromptVersion = 0, "answer_v1"
	if p := CheckArm(Arm{Name: "R", Results: []Result{old, old}}, "rag", "B", "answer_v2", 2); len(p) != 5 {
		t.Errorf("old answer: %v", p)
	}
	if p := CheckFresh(30, nil, R, G); len(p) != 0 {
		t.Errorf("fresh: %v", p)
	}
	// A job at or below the baseline, a historical job, a reused job.
	if p := CheckFresh(40, []Result{{JobID: 41}}, R, G, Arm{Name: "X", Results: []Result{{ID: "Q2", JobID: 41}}}); len(p) != 4 {
		t.Errorf("stale jobs: %v", p)
	}
	if d := HitDifferences(R.Results, G.Results); len(d) != 0 {
		t.Errorf("identical hits: %v", d)
	}
	rag.Hits = rag.Hits[:1]
	if d := HitDifferences([]Result{rag}, G.Results); len(d) != 1 || !strings.Contains(d[0], "rank 2") {
		t.Errorf("differences: %v", d)
	}
}

func TestSignTest(t *testing.T) {
	for _, c := range []struct {
		w, l int
		p    float64
	}{{0, 0, 1}, {5, 0, 0.0625}, {4, 4, 1}, {7, 1, 0.0703125}} {
		if got := signP(c.w, c.l); math.Abs(got-c.p) > 1e-9 {
			t.Errorf("signP(%d, %d) = %v, want %v", c.w, c.l, got, c.p)
		}
	}
	a := Arm{Results: []Result{{ID: "Q1", Mode: "rag", Config: "B"}, {ID: "Q2", Mode: "rag", Config: "B"}, {ID: "Q3", Mode: "rag", Config: "B"}},
		Grades: Grades{"Q1|rag|B": 0, "Q2|rag|B": 1, "Q3|rag|B": 0.5}}
	b := Arm{Results: []Result{{ID: "Q1", Mode: "graph", Config: "B"}, {ID: "Q2", Mode: "graph", Config: "B"}, {ID: "Q3", Mode: "graph", Config: "B"}},
		Grades: Grades{"Q1|graph|B": 1, "Q2|graph|B": 0.5, "Q3|graph|B": 0.5}}
	if s := PairedGrades(a, b); s.Wins != 1 || s.Losses != 1 || s.Ties != 1 || s.P != 1 {
		t.Errorf("paired %+v", s)
	}
	out := FormatComparison([]Arm{a, b})
	if !strings.Contains(out, "1 better, 1 worse, 1 equal") || !strings.Contains(out, "| Q1 | ") {
		t.Errorf("comparison:\n%s", out)
	}
}

func TestSummaryReportsGraphDetailSeparatelyFromRecall(t *testing.T) {
	g := graphFixtureResult(t, "https://bips.dev/9000/")
	rows := Summarize([]Result{g}, nil)
	all := rows[len(rows)-1]
	if all.GraphResults != 1 || all.GraphConsistent != 1 || all.WithEntities != 1 || all.Truncated != 1 || all.MeanFacts != 3 ||
		all.MeanNeighborhood != 200 || all.GraphN != 1 || all.GraphEvidenceHit != 1 || all.EmbedCached != 1 || all.RetrievalP50MS != 180 {
		t.Errorf("row %+v", all)
	}
	out := FormatSummary(rows, "graph", "B")
	if !strings.Contains(out, "not Recall@5") || !strings.Contains(out, "not all reachable edges") {
		t.Errorf("summary:\n%s", out)
	}
}

func TestBlindPackageHidesTheArmsAndSeparatesTheSheets(t *testing.T) {
	g := graphFixtureResult(t, "https://bips.dev/9000/")
	var rag, graph []Result
	for _, id := range []string{"Q01", "Q02", "Q03"} {
		r := g
		r.ID, r.Mode, r.Question = id, "rag", "question "+id
		r.Graph, r.GraphRaw = nil, nil
		r.Citations = []Citation{{N: 1, URL: "https://bips.dev/9001/", Snippet: "s"}}
		rag = append(rag, r)
		x := g
		x.ID, x.Question = id, "question "+id
		graph = append(graph, x)
	}
	answers, key, err := Blind([][]Result{rag, graph}, 42)
	if err != nil || len(answers) != 6 || len(key) != 6 || answers[0].Label != "Q01-X" || answers[1].Label != "Q01-Y" {
		t.Fatalf("blind: %v %+v", err, key)
	}
	again, key2, _ := Blind([][]Result{rag, graph}, 42)
	if key2[0] != key[0] || again[0].Answer != answers[0].Answer {
		t.Error("the seed does not reproduce the labels")
	}
	dir, keyDir := filepath.Join(t.TempDir(), "grading"), filepath.Join(t.TempDir(), "private")
	if err := WritePackage(dir, keyDir, answers, key, []string{"Q02"}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"answers.jsonl", "ai-proposed-grades.csv", "owner-handcheck.csv"} {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{"graph", "edge_id", "answer_graph_v1", "answer_v2", `"mode"`, "rag", "job_id", "7001", `"fact":`} {
			if strings.Contains(string(data), leak) {
				t.Errorf("%s reveals the arm: %q", f, leak)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "key.csv")); err == nil {
		t.Error("the key is among the graders' files")
	}
	owner, _ := os.ReadFile(filepath.Join(dir, "owner-handcheck.csv"))
	if lines := strings.Count(string(owner), "\nQ02-"); lines != 2 || strings.Contains(string(owner), "Q01-") {
		t.Errorf("hand-check sheet:\n%s", owner)
	}
	if err := WritePackage(dir, keyDir, answers, key, []string{"Q02"}); err == nil {
		t.Error("the package was overwritten")
	}
	if err := WritePackage(t.TempDir(), t.TempDir(), answers, key, []string{"Q09"}); err == nil {
		t.Error("an unknown hand-check question was accepted")
	}
}

func TestUnblindAndAgreement(t *testing.T) {
	dir := t.TempDir()
	key := []KeyRow{{"Q01-X", "Q01", "graph", "B", 9}, {"Q01-Y", "Q01", "rag", "B", 8}}
	var kb bytes.Buffer
	if err := WriteKey(&kb, key); err != nil {
		t.Fatal(err)
	}
	keyPath, gradePath := filepath.Join(dir, "key.csv"), filepath.Join(dir, "g.csv")
	_ = os.WriteFile(keyPath, kb.Bytes(), 0o600)
	_ = os.WriteFile(gradePath, []byte("label,grade,notes\nQ01-X,1,ok\nQ01-Y,0.5,\n"), 0o600)
	k, err := ReadKey(keyPath)
	if err != nil || len(k) != 2 || k[0].JobID != 9 {
		t.Fatalf("key %v %v", k, err)
	}
	g, err := LoadBlindGrades(gradePath)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Unblind(&out, k, g); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "grades.csv")
	_ = os.WriteFile(outPath, out.Bytes(), 0o600)
	grades, err := LoadGrades(outPath)
	if err != nil || grades["Q01|graph|B"] != 1 || grades["Q01|rag|B"] != 0.5 {
		t.Errorf("unblinded %v %v", grades, err)
	}
	if err := Unblind(&out, k[:1], g); err == nil {
		t.Error("a label outside the key was accepted")
	}
	_ = os.WriteFile(gradePath, []byte("label,grade\nQ01-X,0.7\n"), 0o600)
	if _, err := LoadBlindGrades(gradePath); err == nil {
		t.Error("grade 0.7 accepted")
	}

	a := map[string]float64{"a": 1, "b": 1, "c": 0.5, "d": 0, "e": 0, "f": 1}
	b := map[string]float64{"a": 1, "b": 0.5, "c": 0.5, "d": 0, "e": 1, "f": 1, "z": 0}
	r := Agreement(a, b)
	if r.N != 6 || r.Exact != 4 || r.FullPoint != 1 || r.Confusion[2][1] != 1 || r.Confusion[0][2] != 1 || len(r.Disagree) != 2 {
		t.Errorf("agreement %+v", r)
	}
	// Linear weights: po = (4 + 0.5) / 6 = 0.75; pe from the margins
	// a = (2, 1, 3), b = (1, 2, 3): sum w_ij a_i b_j / 36 = 20/36.
	if want := (0.75 - 20.0/36) / (1 - 20.0/36); math.Abs(r.Kappa-want) > 1e-9 {
		t.Errorf("kappa %v, want %v", r.Kappa, want)
	}
	if s := FormatAgreement(r); !strings.Contains(s, "Exact agreement: 4/6") {
		t.Errorf("format: %s", s)
	}
	if Agreement(map[string]float64{"a": 1}, map[string]float64{"a": 1}).Kappa != 1 {
		t.Error("identical constant grades")
	}
}
