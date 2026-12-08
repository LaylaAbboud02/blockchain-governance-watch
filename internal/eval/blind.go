package eval

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Blinded grading package (M3, docs/phase2/m3-evaluation-plan.md §7): the
// answers of several arms under random per-question labels, with the mode,
// configuration, prompt and graph fields removed. The AI-proposed-grades
// sheet (all answers) and the owner's hand-check sheet (pre-registered
// questions only) are separate files; the key that maps labels back to
// arms is written apart from both.

// BlindAnswer is one answer as the graders see it.
type BlindAnswer struct {
	Label           string       `json:"label"`
	ID              string       `json:"id"`
	Category        string       `json:"category"`
	Question        string       `json:"question"`
	ExpectedAnswer  string       `json:"expected_answer"`
	ExpectedFacts   []Fact       `json:"expected_facts"`
	OptionalFacts   []Fact       `json:"optional_facts,omitempty"`
	ExpectedSources []string     `json:"expected_sources"`
	Answer          string       `json:"answer"`
	Answerable      bool         `json:"predicted_answerable"`
	Partial         bool         `json:"partial"`
	Missing         []string     `json:"missing,omitempty"`
	Citations       []BlindCite  `json:"citations"`
	Claims          []BlindClaim `json:"claims"`
}

// BlindCite is a citation without its graph fields.
type BlindCite struct {
	N       int    `json:"n"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// BlindClaim is a claim with its stored excerpts.
type BlindClaim struct {
	Text      string         `json:"text"`
	Citations []int          `json:"citations"`
	Support   []BlindSupport `json:"support"`
}

// BlindSupport is one stored excerpt of a claim.
type BlindSupport struct {
	N        int    `json:"n"`
	Excerpt  string `json:"excerpt"`
	Verified bool   `json:"verified"`
	Speaker  string `json:"speaker,omitempty"`
	Quoted   bool   `json:"quoted,omitempty"`
}

// KeyRow maps a label back to its arm.
type KeyRow struct {
	Label, ID, Mode, Config string
	JobID                   int64
}

// Blind assigns every question's answers (one per arm, all arms with the
// same question set) to labels <ID>-X, <ID>-Y, ... in a seeded random
// order, and returns the blinded answers (sorted by label) and the key.
func Blind(arms [][]Result, seed uint64) ([]BlindAnswer, []KeyRow, error) {
	if len(arms) < 2 || len(arms) > 4 {
		return nil, nil, errors.New("blinding needs 2 to 4 arms")
	}
	by := make([]map[string]Result, len(arms))
	for i, rs := range arms {
		by[i] = map[string]Result{}
		for _, r := range rs {
			if _, dup := by[i][r.ID]; dup {
				return nil, nil, fmt.Errorf("arm %d: %s recorded twice", i+1, r.ID)
			}
			by[i][r.ID] = r
		}
		if len(by[i]) != len(by[0]) {
			return nil, nil, fmt.Errorf("arm %d has %d questions, arm 1 has %d", i+1, len(by[i]), len(by[0]))
		}
	}
	var ids []string
	for id := range by[0] {
		for i := range by {
			if _, ok := by[i][id]; !ok {
				return nil, nil, fmt.Errorf("%s is missing in arm %d", id, i+1)
			}
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	var answers []BlindAnswer
	var key []KeyRow
	for _, id := range ids {
		order := rng.Perm(len(arms))
		for slot, arm := range order {
			r := by[arm][id]
			label := fmt.Sprintf("%s-%c", id, 'X'+rune(slot))
			a, err := blindAnswer(label, r)
			if err != nil {
				return nil, nil, err
			}
			answers = append(answers, a)
			key = append(key, KeyRow{Label: label, ID: r.ID, Mode: r.Mode, Config: r.Config, JobID: r.JobID})
		}
	}
	sort.Slice(answers, func(i, j int) bool { return answers[i].Label < answers[j].Label })
	sort.Slice(key, func(i, j int) bool { return key[i].Label < key[j].Label })
	return answers, key, nil
}

func blindAnswer(label string, r Result) (BlindAnswer, error) {
	a := BlindAnswer{Label: label, ID: r.ID, Category: r.Category, Question: r.Question, ExpectedAnswer: r.ExpectedAnswer,
		ExpectedFacts: r.ExpectedFacts, OptionalFacts: r.OptionalFacts, ExpectedSources: r.ExpectedSources, Answer: r.Answer,
		Answerable: r.PredAnswerable, Partial: r.Partial, Missing: r.Missing, Citations: []BlindCite{}, Claims: []BlindClaim{}}
	if a.ExpectedSources == nil {
		a.ExpectedSources = []string{}
	}
	for _, c := range r.Citations {
		a.Citations = append(a.Citations, BlindCite{N: c.N, URL: c.URL, Snippet: c.Snippet})
	}
	if len(r.Claims) > 0 {
		// Only the listed fields are kept: unknown fields are dropped.
		if err := json.Unmarshal(r.Claims, &a.Claims); err != nil {
			return a, fmt.Errorf("%s: claims: %w", r.ID, err)
		}
	}
	return a, nil
}

// HandcheckLabels returns the labels of the given question IDs.
func HandcheckLabels(key []KeyRow, ids []string) ([]string, error) {
	var out []string
	for _, id := range ids {
		n := 0
		for _, k := range key {
			if k.ID == id {
				out = append(out, k.Label)
				n++
			}
		}
		if n == 0 {
			return nil, fmt.Errorf("hand-check question %s has no answer", id)
		}
	}
	sort.Strings(out)
	return out, nil
}

var sheetHeader = []string{"label", "id", "category", "question", "expected_answer", "mandatory_facts", "optional_facts",
	"system_answer", "predicted_answerable", "partial", "missing", "cited_urls", "grade", "notes"}

// WriteBlindSheet writes a grading sheet of the given answers (labels
// filtered by keep, all when nil) with blank grade and notes.
func WriteBlindSheet(w io.Writer, answers []BlindAnswer, keep []string) error {
	cw := csv.NewWriter(w)
	_ = cw.Write(sheetHeader)
	facts := func(fs []Fact) string {
		parts := make([]string, len(fs))
		for i, f := range fs {
			parts[i] = f.ID + ": " + f.Fact
		}
		return strings.Join(parts, "\n")
	}
	for _, a := range answers {
		if keep != nil && !slices.Contains(keep, a.Label) {
			continue
		}
		var urls []string
		for _, c := range a.Citations {
			urls = append(urls, c.URL)
		}
		_ = cw.Write([]string{a.Label, a.ID, a.Category, a.Question, a.ExpectedAnswer, facts(a.ExpectedFacts), facts(a.OptionalFacts),
			a.Answer, strconv.FormatBool(a.Answerable), strconv.FormatBool(a.Partial), strings.Join(a.Missing, "\n"), strings.Join(urls, " "), "", ""})
	}
	cw.Flush()
	return cw.Error()
}

// WriteKey writes the label key.
func WriteKey(w io.Writer, key []KeyRow) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"label", "id", "mode", "config", "job_id"})
	for _, k := range key {
		_ = cw.Write([]string{k.Label, k.ID, k.Mode, k.Config, strconv.FormatInt(k.JobID, 10)})
	}
	cw.Flush()
	return cw.Error()
}

// ReadKey reads a label key.
func ReadKey(path string) ([]KeyRow, error) {
	rows, err := readCSV(path, "label", "id", "mode", "config", "job_id")
	if err != nil {
		return nil, err
	}
	var out []KeyRow
	for _, r := range rows {
		job, err := strconv.ParseInt(r["job_id"], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("key %s: job_id: %w", r["label"], err)
		}
		out = append(out, KeyRow{Label: r["label"], ID: r["id"], Mode: r["mode"], Config: r["config"], JobID: job})
	}
	return out, nil
}

// WritePackage writes the blinded grading package into dir, never
// overwriting a file: answers.jsonl, ai-proposed-grades.csv (every
// answer), owner-handcheck.csv (the hand-check questions only) and, in
// keyDir, key.csv.
func WritePackage(dir, keyDir string, answers []BlindAnswer, key []KeyRow, handcheck []string) error {
	labels, err := HandcheckLabels(key, handcheck)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return err
	}
	write := func(path string, f func(io.Writer) error) error {
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("creating %s (never overwritten): %w", path, err)
		}
		if err := f(out); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	steps := []struct {
		path string
		f    func(io.Writer) error
	}{
		{filepath.Join(dir, "answers.jsonl"), func(w io.Writer) error {
			enc := json.NewEncoder(w)
			for _, a := range answers {
				if err := enc.Encode(a); err != nil {
					return err
				}
			}
			return nil
		}},
		{filepath.Join(dir, "ai-proposed-grades.csv"), func(w io.Writer) error { return WriteBlindSheet(w, answers, nil) }},
		{filepath.Join(dir, "owner-handcheck.csv"), func(w io.Writer) error { return WriteBlindSheet(w, answers, labels) }},
		{filepath.Join(keyDir, "key.csv"), func(w io.Writer) error { return WriteKey(w, key) }},
	}
	for _, s := range steps {
		if err := write(s.path, s.f); err != nil {
			return err
		}
	}
	return nil
}

// LoadBlindGrades reads a blinded grade sheet (label and grade columns):
// grade 1, 0.5 or 0; rows with an empty grade are skipped.
func LoadBlindGrades(path string) (map[string]float64, error) {
	rows, err := readCSV(path, "label", "grade")
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, r := range rows {
		v := strings.TrimSpace(r["grade"])
		if v == "" {
			continue
		}
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || (x != 0 && x != 0.5 && x != 1) {
			return nil, fmt.Errorf("%s: grade %q is not 1, 0.5 or 0", r["label"], v)
		}
		if _, dup := out[r["label"]]; dup {
			return nil, fmt.Errorf("%s graded twice", r["label"])
		}
		out[r["label"]] = x
	}
	return out, nil
}

// Unblind maps blinded grades back to question, mode and configuration
// (the grades CSV format of LoadGrades).
func Unblind(w io.Writer, key []KeyRow, grades map[string]float64) error {
	byLabel := map[string]KeyRow{}
	for _, k := range key {
		byLabel[k.Label] = k
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "mode", "config", "label", "grade"})
	var labels []string
	for l := range grades {
		if _, ok := byLabel[l]; !ok {
			return fmt.Errorf("label %s is not in the key", l)
		}
		labels = append(labels, l)
	}
	sort.Strings(labels)
	for _, l := range labels {
		k := byLabel[l]
		_ = cw.Write([]string{k.ID, k.Mode, k.Config, l, strconv.FormatFloat(grades[l], 'f', -1, 64)})
	}
	cw.Flush()
	return cw.Error()
}

// AgreementReport compares two graders on the labels both graded.
type AgreementReport struct {
	N         int
	Exact     int
	FullPoint int // 0 against 1
	Confusion [3][3]int
	Kappa     float64 // linearly weighted Cohen's kappa
	Labels    []string
	Disagree  []string
}

// Agreement computes exact agreement, the confusion table (rows: a, columns
// b; grades 0, 0.5, 1) and linearly weighted Cohen's kappa.
func Agreement(a, b map[string]float64) AgreementReport {
	var r AgreementReport
	idx := func(g float64) int { return int(g * 2) }
	for l, ga := range a {
		gb, ok := b[l]
		if !ok {
			continue
		}
		r.Labels = append(r.Labels, l)
		r.N++
		r.Confusion[idx(ga)][idx(gb)]++
		switch {
		case ga == gb:
			r.Exact++
		case math.Abs(ga-gb) == 1:
			r.FullPoint++
			r.Disagree = append(r.Disagree, fmt.Sprintf("%s: %v vs %v", l, ga, gb))
		default:
			r.Disagree = append(r.Disagree, fmt.Sprintf("%s: %v vs %v", l, ga, gb))
		}
	}
	sort.Strings(r.Labels)
	sort.Strings(r.Disagree)
	if r.N == 0 {
		return r
	}
	n := float64(r.N)
	var rowM, colM [3]float64
	for i := range 3 {
		for j := range 3 {
			rowM[i] += float64(r.Confusion[i][j])
			colM[j] += float64(r.Confusion[i][j])
		}
	}
	var po, pe float64
	for i := range 3 {
		for j := range 3 {
			w := 1 - math.Abs(float64(i-j))/2
			po += w * float64(r.Confusion[i][j]) / n
			pe += w * rowM[i] * colM[j] / (n * n)
		}
	}
	if pe == 1 {
		r.Kappa = 1 // both graders gave one identical grade throughout
	} else {
		r.Kappa = (po - pe) / (1 - pe)
	}
	return r
}

// FormatAgreement renders an agreement report.
func FormatAgreement(r AgreementReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Answers graded by both: %d\nExact agreement: %d/%d\n0-versus-1 disagreements: %d\nLinearly weighted Cohen's kappa: %.3f\n\n",
		r.N, r.Exact, r.N, r.FullPoint, r.Kappa)
	b.WriteString("| A \\ B | 0 | 0.5 | 1 |\n|---|---:|---:|---:|\n")
	for i, g := range []string{"0", "0.5", "1"} {
		fmt.Fprintf(&b, "| %s | %d | %d | %d |\n", g, r.Confusion[i][0], r.Confusion[i][1], r.Confusion[i][2])
	}
	if len(r.Disagree) > 0 {
		b.WriteString("\nDisagreements: " + strings.Join(r.Disagree, "; ") + "\n")
	}
	return b.String()
}

func readCSV(path string, required ...string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.TrimSpace(h)] = i
	}
	for _, k := range required {
		if _, ok := col[k]; !ok {
			return nil, fmt.Errorf("%s lacks the %q column", path, k)
		}
	}
	var out []map[string]string
	for _, row := range rows[1:] {
		m := map[string]string{}
		for k, i := range col {
			if i < len(row) {
				m[k] = row[i]
			}
		}
		out = append(out, m)
	}
	return out, nil
}
