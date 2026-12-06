// Package eval runs evaluation questions against the application's API and
// computes the assignment's metrics per category (Part B): Recall@5 (an
// expected source URL among the first five ranked retrieval results), the
// fraction of expected source URLs retrieved, refusal accuracy on
// unanswerable questions, and manual correctness grades (1 correct, 0.5
// partial, 0 incorrect), reported strictly and with partial credit.
package eval

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Fact is one gradable fact of a question.
type Fact struct {
	ID   string `json:"id"`
	Fact string `json:"fact"`
}

// Question is one evaluation question (the eval/questions.json format).
// Only Question (the text) is ever sent to the application; the rest is
// gold data for scoring and manual grading.
type Question struct {
	ID              string   `json:"id"`
	Category        string   `json:"category"`
	Question        string   `json:"question"`
	ExpectedAnswer  string   `json:"expected_answer"`
	Answerable      bool     `json:"answerable"`
	ExpectedSources []string `json:"expected_sources"`
	// ExpectedFacts are mandatory for a correct answer; OptionalFacts are
	// allowed context, never required.
	ExpectedFacts []Fact `json:"expected_facts"`
	OptionalFacts []Fact `json:"optional_facts"`
	// ContextualEvidence and AbsenceCheck explain a refusal (unanswerable
	// questions only); they are not retrieval targets.
	ContextualEvidence []json.RawMessage `json:"contextual_evidence"`
	AbsenceCheck       json.RawMessage   `json:"absence_check"`
}

// RequiredDistribution is the assignment's question mix (Part B).
var RequiredDistribution = map[string]int{"single_fact": 10, "multi_source": 6, "multi_hop": 8, "listing": 2, "unanswerable": 4}

// ValidateDataset checks a full evaluation set: the required distribution,
// unique IDs, at least one expected source and one mandatory fact for every
// answerable question, and no expected sources (but refusal context) for
// every unanswerable one.
func ValidateDataset(qs []Question) error {
	var errs []error
	counts := map[string]int{}
	ids := map[string]bool{}
	for _, q := range qs {
		counts[q.Category]++
		if q.ID == "" || ids[q.ID] {
			errs = append(errs, fmt.Errorf("question ID %q is empty or repeated", q.ID))
		}
		ids[q.ID] = true
		if strings.TrimSpace(q.Question) == "" {
			errs = append(errs, fmt.Errorf("%s: empty question", q.ID))
		}
		if (q.Category == "unanswerable") == q.Answerable {
			errs = append(errs, fmt.Errorf("%s: category %s but answerable=%v", q.ID, q.Category, q.Answerable))
		}
		if q.Answerable && (len(q.ExpectedSources) == 0 || len(q.ExpectedFacts) == 0) {
			errs = append(errs, fmt.Errorf("%s: an answerable question needs expected sources and mandatory facts", q.ID))
		}
		if !q.Answerable && (len(q.ExpectedSources) != 0 || len(q.ContextualEvidence) == 0 && len(q.AbsenceCheck) == 0) {
			errs = append(errs, fmt.Errorf("%s: an unanswerable question has no expected sources and keeps refusal context", q.ID))
		}
	}
	for c, n := range RequiredDistribution {
		if counts[c] != n {
			errs = append(errs, fmt.Errorf("category %s has %d questions, want %d", c, counts[c], n))
		}
	}
	if len(qs) != 30 {
		errs = append(errs, fmt.Errorf("%d questions, want 30", len(qs)))
	}
	return errors.Join(errs...)
}

// LoadQuestions reads {"questions": [...]} or a bare array.
func LoadQuestions(path string) ([]Question, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var wrapped struct {
		Questions []Question `json:"questions"`
	}
	if err := json.Unmarshal(data, &wrapped); err == nil && wrapped.Questions != nil {
		return wrapped.Questions, nil
	}
	var bare []Question
	if err := json.Unmarshal(data, &bare); err != nil {
		return nil, fmt.Errorf("reading questions: %w", err)
	}
	return bare, nil
}

// Hit is one ranked retrieval result as recorded.
type Hit struct {
	Rank        int     `json:"rank"`
	URL         string  `json:"url"`
	ChunkID     int64   `json:"chunk_id"`
	Provenance  string  `json:"provenance"`
	KeywordRank int     `json:"keyword_rank,omitempty"`
	VectorRank  int     `json:"vector_rank,omitempty"`
	FusedScore  float64 `json:"fused_score"`
	InContext   bool    `json:"in_context"`
}

// Citation is one citation of an answer as recorded.
type Citation struct {
	N       int    `json:"n"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Result is one question's run.
type Result struct {
	ID              string     `json:"id"`
	Category        string     `json:"category"`
	Question        string     `json:"question"`
	ExpectedAnswer  string     `json:"expected_answer"`
	Answerable      bool       `json:"answerable"`
	ExpectedSources []string   `json:"expected_sources"`
	ExpectedFacts   []Fact     `json:"expected_facts"`
	OptionalFacts   []Fact     `json:"optional_facts,omitempty"`
	Mode            string     `json:"mode"`
	Config          string     `json:"config"`
	JobID           int64      `json:"job_id,omitempty"`
	Status          string     `json:"status"`
	Error           string     `json:"error,omitempty"`
	Hits            []Hit      `json:"hits"`
	Answer          string     `json:"answer"`
	PredAnswerable  bool       `json:"predicted_answerable"`
	Partial         bool       `json:"partial"`
	Missing         []string   `json:"missing,omitempty"`
	Citations       []Citation `json:"citations"`
	// Claims are the answer's claims with their stored, verified excerpts
	// and forum speakers, for manual grading.
	Claims             json.RawMessage `json:"claims,omitempty"`
	UnverifiedExcerpts int             `json:"unverified_excerpts"`
	RecallAt5          *bool           `json:"recall_at_5"`           // null for questions without expected sources
	SourceFraction     *float64        `json:"expected_url_fraction"` // of expected URLs among all ranked results
	ContextFraction    *float64        `json:"expected_url_fraction_in_context"`
	DurationMS         int64           `json:"duration_ms"`
	Usage              Usage           `json:"usage"`
	At                 time.Time       `json:"at"`
}

// Usage as reported by the job.
type Usage struct {
	InputTokens     int     `json:"input_tokens"`
	OutputTokens    int     `json:"output_tokens"`
	ReasoningTokens int     `json:"reasoning_tokens"`
	CostUSD         float64 `json:"cost_usd"`
}

// Client calls the API.
type Client struct {
	BaseURL        string
	User, Password string
	HTTP           *http.Client
	// Wait is the server-side wait per request; Timeout bounds one question.
	Wait, Timeout time.Duration
}

type jobView struct {
	JobID      int64  `json:"job_id"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	ErrorClass string `json:"error_class"`
	Result     *struct {
		Answer struct {
			Answerable         bool            `json:"answerable"`
			Text               string          `json:"answer"`
			Citations          []Citation      `json:"citations"`
			Partial            bool            `json:"partial"`
			Missing            []string        `json:"missing"`
			Claims             json.RawMessage `json:"claims"`
			UnverifiedExcerpts int             `json:"unverified_excerpts"`
		} `json:"answer"`
		Retrieval struct {
			Hits []struct {
				URL         string  `json:"url"`
				ChunkID     int64   `json:"chunk_id"`
				Provenance  string  `json:"provenance"`
				KeywordRank int     `json:"keyword_rank"`
				VectorRank  int     `json:"vector_rank"`
				FusedScore  float64 `json:"fused_score"`
				InContext   bool    `json:"in_context"`
			} `json:"hits"`
		} `json:"retrieval"`
		Usage Usage `json:"usage"`
	} `json:"result"`
}

func (c *Client) call(ctx context.Context, method, path string, body any) (jobView, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return jobView{}, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return jobView{}, err
	}
	req.SetBasicAuth(c.User, c.Password)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return jobView{}, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return jobView{}, err
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusAccepted {
		return jobView{}, fmt.Errorf("%s %s: HTTP %d: %s", method, path, res.StatusCode, strings.TrimSpace(string(data)))
	}
	var v jobView
	if err := json.Unmarshal(data, &v); err != nil {
		return jobView{}, fmt.Errorf("decoding the job: %w", err)
	}
	return v, nil
}

// Ask runs one question through POST /ask and GET /ask/{id} until it ends.
// With resumeJob > 0 it follows that already submitted job instead of
// asking again (no second paid answer after an interruption). submitted,
// when not nil, is called with the new job's ID as soon as it exists.
func (c *Client) Ask(ctx context.Context, q Question, mode, config string, resumeJob int64, submitted func(jobID int64) error) Result {
	r := Result{ID: q.ID, Category: q.Category, Question: q.Question, ExpectedAnswer: q.ExpectedAnswer, Answerable: q.Answerable,
		ExpectedSources: q.ExpectedSources, ExpectedFacts: q.ExpectedFacts, OptionalFacts: q.OptionalFacts, Mode: mode, Config: config, At: time.Now().UTC()}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	wait := "?wait=" + strconv.Itoa(int(c.Wait.Seconds()))
	var v jobView
	var err error
	if resumeJob > 0 {
		v, err = c.call(ctx, http.MethodGet, "/ask/"+strconv.FormatInt(resumeJob, 10)+wait, nil)
	} else {
		v, err = c.call(ctx, http.MethodPost, "/ask"+wait, map[string]string{"question": q.Question, "mode": mode, "config": config})
		if err == nil && submitted != nil && v.JobID > 0 {
			err = submitted(v.JobID)
		}
	}
	for err == nil && v.Status != "succeeded" && v.Status != "failed" && v.Status != "canceled" {
		v, err = c.call(ctx, http.MethodGet, "/ask/"+strconv.FormatInt(v.JobID, 10)+wait, nil)
	}
	r.DurationMS = time.Since(start).Milliseconds()
	r.JobID, r.Status = v.JobID, v.Status
	switch {
	case err != nil:
		r.Status, r.Error = "error", err.Error()
	case v.Status != "succeeded" || v.Result == nil:
		r.Error = strings.TrimSpace(v.ErrorClass + ": " + v.Error)
	default:
		for i, h := range v.Result.Retrieval.Hits {
			r.Hits = append(r.Hits, Hit{Rank: i + 1, URL: h.URL, ChunkID: h.ChunkID, Provenance: h.Provenance, KeywordRank: h.KeywordRank,
				VectorRank: h.VectorRank, FusedScore: h.FusedScore, InContext: h.InContext})
		}
		a := v.Result.Answer
		r.Answer, r.PredAnswerable, r.Citations, r.Usage = a.Text, a.Answerable, a.Citations, v.Result.Usage
		r.Partial, r.Missing, r.Claims, r.UnverifiedExcerpts = a.Partial, a.Missing, a.Claims, a.UnverifiedExcerpts
		if string(r.Claims) == "null" {
			r.Claims = nil
		}
	}
	Score(&r)
	return r
}

// Score computes the retrieval metrics of a result.
func Score(r *Result) {
	if len(r.ExpectedSources) == 0 {
		r.RecallAt5, r.SourceFraction, r.ContextFraction = nil, nil, nil
		return
	}
	norm := func(u string) string { return strings.TrimRight(strings.ToLower(u), "/") }
	want := map[string]bool{}
	for _, u := range r.ExpectedSources {
		want[norm(u)] = true
	}
	top5, all, ctx := false, map[string]bool{}, map[string]bool{}
	for _, h := range r.Hits {
		u := norm(h.URL)
		if !want[u] {
			continue
		}
		if h.Rank <= 5 {
			top5 = true
		}
		all[u] = true
		if h.InContext {
			ctx[u] = true
		}
	}
	f := float64(len(all)) / float64(len(want))
	c := float64(len(ctx)) / float64(len(want))
	r.RecallAt5, r.SourceFraction, r.ContextFraction = &top5, &f, &c
}

// Grades are manual correctness grades by question ID and config/mode key.
type Grades map[string]float64

// GradeKey identifies one graded answer.
func GradeKey(id, mode, config string) string { return id + "|" + mode + "|" + config }

// LoadGrades reads a grading CSV (header: id, mode, config, ..., grade):
// grade 1, 0.5 or 0; empty grades are skipped.
func LoadGrades(path string) (Grades, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, fmt.Errorf("reading grades: %v", err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.TrimSpace(h)] = i
	}
	for _, k := range []string{"id", "mode", "config", "grade"} {
		if _, ok := col[k]; !ok {
			return nil, fmt.Errorf("grades CSV lacks the %q column", k)
		}
	}
	g := Grades{}
	for _, row := range rows[1:] {
		v := strings.TrimSpace(row[col["grade"]])
		if v == "" {
			continue
		}
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || (x != 0 && x != 0.5 && x != 1) {
			return nil, fmt.Errorf("question %s: grade %q is not 1, 0.5 or 0", row[col["id"]], v)
		}
		g[GradeKey(row[col["id"]], row[col["mode"]], row[col["config"]])] = x
	}
	return g, nil
}

// WriteGradingSheet writes a CSV for manual grading of results.
func WriteGradingSheet(w io.Writer, results []Result) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "category", "mode", "config", "question", "expected_answer", "mandatory_facts", "optional_facts",
		"system_answer", "cited_urls", "grade", "notes"})
	facts := func(fs []Fact) string {
		parts := make([]string, len(fs))
		for i, f := range fs {
			parts[i] = f.ID + ": " + f.Fact
		}
		return strings.Join(parts, "\n")
	}
	for _, r := range results {
		var urls []string
		for _, c := range r.Citations {
			urls = append(urls, c.URL)
		}
		_ = cw.Write([]string{r.ID, r.Category, r.Mode, r.Config, r.Question, r.ExpectedAnswer, facts(r.ExpectedFacts), facts(r.OptionalFacts),
			r.Answer, strings.Join(urls, " "), "", ""})
	}
	cw.Flush()
	return cw.Error()
}

// Row is one category's metrics.
type Row struct {
	Category      string
	N             int
	RecallAt5     float64 // over questions with expected sources
	RecallN       int
	URLFraction   float64
	Refusal       float64 // unanswerable questions correctly refused
	RefusalN      int
	FalseRefusals int // answerable questions refused
	Graded        int
	Strict        float64 // share graded 1
	Partial       float64 // mean grade
	Errors        int
	LatencyP50MS  int64
	CostUSD       float64
}

// Summarize computes the metrics per category (and "all") of one mode and
// configuration.
func Summarize(results []Result, grades Grades) []Row {
	by := map[string][]Result{}
	for _, r := range results {
		by[r.Category] = append(by[r.Category], r)
		by["all"] = append(by["all"], r)
	}
	var cats []string
	for c := range by {
		if c != "all" {
			cats = append(cats, c)
		}
	}
	sort.Strings(cats)
	cats = append(cats, "all")
	var rows []Row
	for _, c := range cats {
		rs := by[c]
		row := Row{Category: c, N: len(rs)}
		var lat []int64
		var gsum, recall, frac float64
		var strict int
		for _, r := range rs {
			lat = append(lat, r.DurationMS)
			row.CostUSD += r.Usage.CostUSD
			if r.Status != "succeeded" {
				row.Errors++
			}
			if r.RecallAt5 != nil {
				row.RecallN++
				if *r.RecallAt5 {
					recall++
				}
				frac += *r.SourceFraction
			}
			if !r.Answerable {
				row.RefusalN++
				if r.Status == "succeeded" && !r.PredAnswerable {
					row.Refusal++
				}
			} else if r.Status == "succeeded" && !r.PredAnswerable {
				row.FalseRefusals++
			}
			if g, ok := grades[GradeKey(r.ID, r.Mode, r.Config)]; ok {
				row.Graded++
				gsum += g
				if g == 1 {
					strict++
				}
			}
		}
		if row.RecallN > 0 {
			row.RecallAt5, row.URLFraction = recall/float64(row.RecallN), frac/float64(row.RecallN)
		}
		if row.RefusalN > 0 {
			row.Refusal /= float64(row.RefusalN)
		}
		if row.Graded > 0 {
			row.Strict, row.Partial = float64(strict)/float64(row.Graded), gsum/float64(row.Graded)
		}
		slices.Sort(lat)
		if len(lat) > 0 {
			row.LatencyP50MS = lat[len(lat)/2]
		}
		rows = append(rows, row)
	}
	return rows
}

// FormatSummary renders rows as a Markdown table ("n/a" where a metric
// does not apply).
func FormatSummary(rows []Row, mode, config string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Mode %s, chunk configuration %s\n\n", mode, config)
	b.WriteString("| Category | n | Recall@5 | Expected URLs retrieved | Refusal accuracy | False refusals | Graded | Strict correct | Partial credit | Errors | p50 latency (s) | Cost (USD) |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	pct := func(x float64, n int) string {
		if n == 0 {
			return "n/a"
		}
		return fmt.Sprintf("%.0f%% (%d)", math.Round(x*100), n)
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %d | %d | %s | %s | %d | %.1f | %.4f |\n", r.Category, r.N,
			pct(r.RecallAt5, r.RecallN), pct(r.URLFraction, r.RecallN), pct(r.Refusal, r.RefusalN), r.FalseRefusals, r.Graded,
			pct(r.Strict, r.Graded), pct(r.Partial, r.Graded), r.Errors, float64(r.LatencyP50MS)/1000, r.CostUSD)
	}
	return b.String()
}

// ReadResults reads a JSONL results file.
func ReadResults(path string) ([]Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Result
	for i, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r Result
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, errors.New("no results")
	}
	return out, nil
}

// Journal makes a run resumable: the results already recorded, and the jobs
// submitted for questions without a result yet, by question ID.
type Journal struct {
	Done map[string]bool
	Jobs map[string]int64
}

// JobRecord is one line of a run's job journal (<results>.jobs).
type JobRecord struct {
	ID     string `json:"id"`
	Mode   string `json:"mode"`
	Config string `json:"config"`
	JobID  int64  `json:"job_id"`
}

// ReadJournal reads the results file and its job journal for one mode and
// configuration; missing files are an empty journal.
func ReadJournal(resultsPath, mode, config string) (Journal, error) {
	j := Journal{Done: map[string]bool{}, Jobs: map[string]int64{}}
	rs, err := ReadResults(resultsPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return j, err
	}
	for _, r := range rs {
		if r.Mode == mode && r.Config == config {
			j.Done[r.ID] = true
		}
	}
	data, err := os.ReadFile(resultsPath + ".jobs")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return j, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec JobRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return j, fmt.Errorf("job journal %s.jobs: %w", resultsPath, err)
		}
		if rec.Mode == mode && rec.Config == config && rec.JobID > 0 {
			j.Jobs[rec.ID] = rec.JobID
		}
	}
	return j, nil
}
