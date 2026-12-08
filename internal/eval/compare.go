package eval

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// Arm is one evaluated run (mode and configuration) with optional grades.
type Arm struct {
	Name    string
	Results []Result
	Grades  Grades
}

// CheckArm checks one arm of a paired run: one succeeded result per
// question, the expected mode, configuration, prompt and citation
// validation version, and (mode graph) a consistent graph context.
func CheckArm(a Arm, mode, config, prompt string, validation int) []string {
	var p []string
	seen := map[string]bool{}
	for _, r := range a.Results {
		id := a.Name + " " + r.ID
		if seen[r.ID] {
			p = append(p, id+": recorded twice")
		}
		seen[r.ID] = true
		if r.Status != "succeeded" {
			p = append(p, fmt.Sprintf("%s: status %s %s", id, r.Status, r.Error))
			continue
		}
		if r.Mode != mode || r.Config != config || r.AnswerMode != mode {
			p = append(p, fmt.Sprintf("%s: mode %s/%s (answer %s), want %s/%s", id, r.Mode, r.Config, r.AnswerMode, mode, config))
		}
		if r.PromptVersion != prompt {
			p = append(p, fmt.Sprintf("%s: prompt %q, want %q", id, r.PromptVersion, prompt))
		}
		if r.ValidationVersion != validation {
			p = append(p, fmt.Sprintf("%s: validation version %d, want %d", id, r.ValidationVersion, validation))
		}
		if mode == "graph" {
			switch {
			case r.Graph == nil:
				p = append(p, id+": no graph context")
			case !r.Graph.Consistent:
				p = append(p, id+": graph context inconsistent: "+r.Graph.Problem)
			}
		}
	}
	return p
}

// CheckFresh checks that every job ID of the given arms is distinct and
// above minJobID (the highest ask job before the run), and that none
// appears among the historical results.
func CheckFresh(minJobID int64, historical []Result, arms ...Arm) []string {
	var p []string
	old := map[int64]bool{}
	for _, r := range historical {
		old[r.JobID] = true
	}
	seen := map[int64]string{}
	for _, a := range arms {
		for _, r := range a.Results {
			id := a.Name + " " + r.ID
			switch {
			case r.JobID <= minJobID:
				p = append(p, fmt.Sprintf("%s: job %d is not above the run's baseline %d", id, r.JobID, minJobID))
			case old[r.JobID]:
				p = append(p, fmt.Sprintf("%s: job %d is a historical job", id, r.JobID))
			}
			if prev, ok := seen[r.JobID]; ok {
				p = append(p, fmt.Sprintf("%s: job %d already used by %s", id, r.JobID, prev))
			}
			seen[r.JobID] = id
		}
	}
	return p
}

// HitDifferences lists the questions whose ranked chunk hits (chunk IDs in
// rank order) differ between two arms; ranking does not depend on the
// context budget, so the arms should agree.
func HitDifferences(a, b []Result) []string {
	byID := map[string]Result{}
	for _, r := range b {
		byID[r.ID] = r
	}
	var out []string
	for _, r := range a {
		o, ok := byID[r.ID]
		if !ok {
			out = append(out, r.ID+": missing in the other arm")
			continue
		}
		if !slices.Equal(chunkIDs(r.Hits), chunkIDs(o.Hits)) {
			out = append(out, fmt.Sprintf("%s: %d vs %d ranked hits, first difference at rank %d", r.ID, len(r.Hits), len(o.Hits), firstDiff(r.Hits, o.Hits)))
		}
	}
	return out
}

func chunkIDs(hs []Hit) []int64 {
	out := make([]int64, len(hs))
	for i, h := range hs {
		out[i] = h.ChunkID
	}
	return out
}

func firstDiff(a, b []Hit) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		if a[i].ChunkID != b[i].ChunkID {
			return i + 1
		}
	}
	return min(len(a), len(b)) + 1
}

// SignTest is the exact two-sided sign test over paired grades: wins of
// the second arm, losses, ties, and the p-value over the non-tied pairs.
type SignTest struct {
	Wins, Losses, Ties int
	P                  float64
}

// PairedGrades compares the grades of arm b against arm a per question.
func PairedGrades(a, b Arm) SignTest {
	var s SignTest
	gb := map[string]float64{}
	for _, r := range b.Results {
		if g, ok := b.Grades[GradeKey(r.ID, r.Mode, r.Config)]; ok {
			gb[r.ID] = g
		}
	}
	for _, r := range a.Results {
		ga, ok := a.Grades[GradeKey(r.ID, r.Mode, r.Config)]
		g, ok2 := gb[r.ID]
		if !ok || !ok2 {
			continue
		}
		switch {
		case g > ga:
			s.Wins++
		case g < ga:
			s.Losses++
		default:
			s.Ties++
		}
	}
	s.P = signP(s.Wins, s.Losses)
	return s
}

func signP(w, l int) float64 {
	n := w + l
	if n == 0 {
		return 1
	}
	k := min(w, l)
	sum := 0.0
	for i := 0; i <= k; i++ {
		sum += binom(n, i)
	}
	return math.Min(1, 2*sum/math.Pow(2, float64(n)))
}

func binom(n, k int) float64 {
	r := 1.0
	for i := 1; i <= k; i++ {
		r = r * float64(n-k+i) / float64(i)
	}
	return r
}

// FormatComparison renders the per-category comparison of the arms (the
// first two are the paired arms; a third, if any, is historical) and the
// per-question paired table of the first two.
func FormatComparison(arms []Arm) string {
	var b strings.Builder
	rows := make([][]Row, len(arms))
	for i, a := range arms {
		rows[i] = Summarize(a.Results, a.Grades)
	}
	names := make([]string, len(arms))
	for i, a := range arms {
		names[i] = a.Name
	}
	head := strings.Join(names, " / ")
	cats := []string{}
	for _, r := range rows[0] {
		cats = append(cats, r.Category)
	}
	find := func(i int, c string) (Row, bool) {
		for _, r := range rows[i] {
			if r.Category == c {
				return r, true
			}
		}
		return Row{}, false
	}
	pct := func(x float64, n int) string {
		if n == 0 {
			return "n/a"
		}
		return fmt.Sprintf("%.0f%%", math.Round(x*100))
	}
	cell := func(c string, f func(Row) string) string {
		var parts []string
		for i := range arms {
			r, ok := find(i, c)
			if !ok {
				parts = append(parts, "–")
				continue
			}
			parts = append(parts, f(r))
		}
		return strings.Join(parts, " / ")
	}
	fmt.Fprintf(&b, "Per category (%s)\n\n", head)
	b.WriteString("| Category | n | Recall@5 (chunks) | Expected URLs retrieved | Expected URLs in chunk context | Refusal accuracy (automatic) | False refusals | Partial answers | Strict correct | Partial credit | p50 latency (s) | p90 latency (s) | Cost (USD) |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, c := range cats {
		r0, _ := find(0, c)
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", c, r0.N,
			cell(c, func(r Row) string { return pct(r.RecallAt5, r.RecallN) }),
			cell(c, func(r Row) string { return pct(r.URLFraction, r.RecallN) }),
			cell(c, func(r Row) string { return pct(r.ContextFraction, r.RecallN) }),
			cell(c, func(r Row) string { return pct(r.Refusal, r.RefusalN) }),
			cell(c, func(r Row) string { return fmt.Sprint(r.FalseRefusals) }),
			cell(c, func(r Row) string { return fmt.Sprint(r.PartialAnswers) }),
			cell(c, func(r Row) string {
				if r.Graded == 0 {
					return "ungraded"
				}
				return fmt.Sprintf("%.0f/%d", r.Strict*float64(r.Graded), r.Graded)
			}),
			cell(c, func(r Row) string {
				if r.Graded == 0 {
					return "ungraded"
				}
				return fmt.Sprintf("%.1f/%d", r.Partial*float64(r.Graded), r.Graded)
			}),
			cell(c, func(r Row) string { return fmt.Sprintf("%.1f", float64(r.LatencyP50MS)/1000) }),
			cell(c, func(r Row) string { return fmt.Sprintf("%.1f", float64(r.LatencyP90MS)/1000) }),
			cell(c, func(r Row) string { return fmt.Sprintf("%.4f", r.CostUSD) }))
	}
	if len(arms) >= 2 {
		st := PairedGrades(arms[0], arms[1])
		if st.Wins+st.Losses+st.Ties > 0 {
			fmt.Fprintf(&b, "\nPaired grades, %s against %s: %d better, %d worse, %d equal; exact two-sided sign test p = %.3f (descriptive, n = %d)\n",
				arms[1].Name, arms[0].Name, st.Wins, st.Losses, st.Ties, st.P, st.Wins+st.Losses+st.Ties)
		}
		b.WriteString(formatPairs(arms[0], arms[1]))
	}
	return b.String()
}

func formatPairs(a, g Arm) string {
	var b strings.Builder
	byID := map[string]Result{}
	for _, r := range g.Results {
		byID[r.ID] = r
	}
	flag := func(p *bool) string {
		if p == nil {
			return "n/a"
		}
		if *p {
			return "yes"
		}
		return "no"
	}
	frac := func(p *float64) string {
		if p == nil {
			return "n/a"
		}
		return fmt.Sprintf("%.2f", *p)
	}
	grade := func(arm Arm, r Result) string {
		if x, ok := arm.Grades[GradeKey(r.ID, r.Mode, r.Config)]; ok {
			return fmt.Sprint(x)
		}
		return "–"
	}
	fmt.Fprintf(&b, "\nPer question (%s / %s)\n\n", a.Name, g.Name)
	b.WriteString("| ID | Category | Recall@5 | Answerable | Partial | Chunk-context URL share | Graph evidence hit | Combined coverage | Graph-only | Entities | Facts | Neighbourhood | Cited edges | Grade | Cost (USD) | Latency (s) |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---:|---:|---:|---:|---|---|---|\n")
	for _, r := range a.Results {
		o, ok := byID[r.ID]
		if !ok {
			continue
		}
		ent, facts, nb, cited := 0, 0, 0, 0
		if o.Graph != nil {
			ent, facts, nb, cited = len(o.Graph.Entities), o.Graph.FactsInContext, o.Graph.NeighborhoodEdges, len(o.Graph.CitedEdges)
		}
		fmt.Fprintf(&b, "| %s | %s | %s / %s | %v / %v | %v / %v | %s / %s | %s | %s | %s | %d | %d | %d | %d | %s / %s | %.4f / %.4f | %.1f / %.1f |\n",
			r.ID, r.Category, flag(r.RecallAt5), flag(o.RecallAt5), r.PredAnswerable, o.PredAnswerable, r.Partial, o.Partial,
			frac(r.ContextFraction), frac(o.ContextFraction), flag(o.GraphEvidenceHit), frac(o.CombinedContextFraction), frac(o.GraphOnlyFraction),
			ent, facts, nb, cited, grade(a, r), grade(g, o), r.Usage.CostUSD, o.Usage.CostUSD, float64(r.DurationMS)/1000, float64(o.DurationMS)/1000)
	}
	return b.String()
}
