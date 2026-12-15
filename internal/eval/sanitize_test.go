package eval

import (
	"encoding/json"
	"strings"
	"testing"
)

// roundTrip writes results as a results file would and reads them back.
func roundTrip(t *testing.T, rs []Result) []Result {
	t.Helper()
	out := make([]Result, len(rs))
	for i, r := range rs {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestSanitizeRemovesTextAndKeepsEveryMetric(t *testing.T) {
	g := graphFixtureResult(t, "https://bips.dev/9000/", "https://bips.dev/9001/")
	g.Question, g.ExpectedAnswer = "Who wrote BIP 9001?", "Alice and Bob."
	g.ExpectedFacts = []Fact{{ID: "F1", Fact: "Alice wrote BIP 9001."}}
	g.Missing, g.Reason = []string{"the second author"}, "partly supported"
	g.Claims = json.RawMessage(`[{"excerpt":"quoted text","speaker":"alice"}]`)
	rag := g
	rag.Mode, rag.AnswerMode, rag.PromptVersion, rag.JobID, rag.Graph, rag.GraphRaw = "rag", "rag", "answer_v2", 40, nil, nil
	rag.Answer = "Alice wrote it [1]."
	rag.Citations = []Citation{{N: 1, URL: "https://bips.dev/9001/", Snippet: "Author: Alice"}}
	q2 := rag
	q2.ID, q2.Category, q2.JobID, q2.Answerable, q2.PredAnswerable = "Q2", "unanswerable", 42, false, false
	g2 := g
	g2.ID, g2.Category, g2.JobID, g2.Answerable = "Q2", "unanswerable", 43, false

	R, G := []Result{rag, q2}, []Result{g, g2}
	var texts []string
	for _, r := range append(append([]Result{}, R...), G...) {
		texts = append(texts, r.Answer, r.Question, r.ExpectedAnswer, r.Reason, "quoted text", "Alice wrote BIP 9001.", "the second author")
		for _, c := range r.Citations {
			texts = append(texts, c.Snippet, c.Fact)
		}
		if r.Graph != nil {
			for _, e := range r.Graph.Entities {
				texts = append(texts, e.Name, e.Text)
			}
		}
	}
	sanitize := func(rs []Result) []Result {
		out := make([]Result, len(rs))
		for i, r := range rs {
			out[i] = Sanitize(r)
			data, _ := json.Marshal(out[i])
			for _, s := range texts {
				if s != "" && strings.Contains(string(data), s) {
					t.Errorf("%s: sanitized result still contains %q", r.ID, s)
				}
			}
		}
		return roundTrip(t, out)
	}
	sR, sG := sanitize(R), sanitize(G)
	R, G = roundTrip(t, R), roundTrip(t, G)

	grades := Grades{GradeKey("Q1", "rag", "B"): 1, GradeKey("Q1", "graph", "B"): 0.5, GradeKey("Q2", "rag", "B"): 1, GradeKey("Q2", "graph", "B"): 0}
	for _, c := range []struct{ a, b []Result }{{R, sR}, {G, sG}} {
		want := FormatSummary(Summarize(c.a, grades), c.a[0].Mode, c.a[0].Config)
		if got := FormatSummary(Summarize(c.b, grades), c.b[0].Mode, c.b[0].Config); got != want {
			t.Errorf("summary differs:\n%s\nwant\n%s", got, want)
		}
	}
	arms := func(r, g []Result) []Arm {
		return []Arm{{Name: "RAG", Results: r, Grades: grades}, {Name: "GraphRAG", Results: g, Grades: grades}}
	}
	if got, want := FormatComparison(arms(sR, sG)), FormatComparison(arms(R, G)); got != want {
		t.Errorf("comparison differs:\n%s\nwant\n%s", got, want)
	}
	if got, want := CheckArm(arms(sR, sG)[1], "graph", "B", "answer_graph_v1", 2), CheckArm(arms(R, G)[1], "graph", "B", "answer_graph_v1", 2); strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("checks differ: %v, want %v", got, want)
	}
	if d := HitDifferences(sR, sG); strings.Join(d, ";") != strings.Join(HitDifferences(R, G), ";") {
		t.Errorf("hit differences differ: %v", d)
	}
	if e := sG[0].Graph.Entities[0]; e.Key == "" || e.Type == "" || e.Via == "" || e.Name != "" || e.Text != "" {
		t.Errorf("entity %+v", e)
	}
	if c := sR[0].Citations[0]; c.N != 1 || c.URL == "" || c.Snippet != "" {
		t.Errorf("citation %+v", c)
	}
	// The original is not modified.
	if G[0].Graph.Entities[0].Name == "" && g.Graph.Entities[0].Name != "" {
		t.Error("Sanitize changed its input")
	}
}
