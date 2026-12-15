// Command evalrun runs the evaluation questions against the application's
// API and reports the metrics per category (assignment Part B).
//
//	EVAL_API_USER=… EVAL_API_PASSWORD=… evalrun run -questions eval/questions.json -config A -out results-A.jsonl
//	evalrun grades -results results-A.jsonl -out grades-A.csv     # sheet for manual grading
//	evalrun summarize -results results-A.jsonl -grades grades-A.csv
//	evalrun validate -questions eval/questions.json             # the full frozen set
//	evalrun compare -r results-R.jsonl -g results-G.jsonl -min-job-id N [-m1 results-B.jsonl] [-grades-r …]
//	evalrun blind -results R.jsonl,G.jsonl -seed S -handcheck Q01,… -dir grading -key-dir private
//	evalrun unblind -key key.csv -grades graded.csv -out grades.csv
//	evalrun agreement -a ai.csv -b owner.csv
//	evalrun sanitize -in results-R.jsonl -out results-R.sanitized.jsonl   # text-free copy for Git (D-106)
//	evalrun columns -in grades-A.approved.csv -out grades-A.csv -keep id,mode,config,grade
//
// Credentials come from the environment, never from flags. Every question
// becomes a real ask job: with a real provider it costs money, so it needs
// the pilot or evaluation authorization.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/eval"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "evalrun:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: evalrun run|grades|summarize|validate|compare|blind|unblind|agreement|sanitize|columns [flags]")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "run":
		questions := fs.String("questions", "eval/questions.json", "questions file")
		api := fs.String("api", "http://127.0.0.1:8080", "API base URL")
		config := fs.String("config", "A", "chunk configuration: A or B")
		mode := fs.String("mode", "rag", "answer mode")
		ids := fs.String("ids", "", "comma-separated question IDs (default: all)")
		outPath := fs.String("out", "", "results file (JSON lines, appended)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		user, pass := os.Getenv("EVAL_API_USER"), os.Getenv("EVAL_API_PASSWORD")
		if user == "" || pass == "" || *outPath == "" {
			return errors.New("EVAL_API_USER, EVAL_API_PASSWORD and -out are required")
		}
		qs, err := eval.LoadQuestions(*questions)
		if err != nil {
			return err
		}
		if *ids == "" { // a full run must use a complete, valid set
			if err := eval.ValidateDataset(qs); err != nil {
				return fmt.Errorf("invalid evaluation set %s: %w", *questions, err)
			}
		}
		// Resumable: questions already recorded for this mode and
		// configuration are skipped, and a question whose job was submitted
		// before an interruption follows that job instead of asking again.
		journal, err := eval.ReadJournal(*outPath, *mode, *config)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		jf, err := os.OpenFile(*outPath+".jobs", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = jf.Close() }()
		jobs := json.NewEncoder(jf)
		c := &eval.Client{BaseURL: *api, User: user, Password: pass, HTTP: &http.Client{Timeout: 45 * time.Second},
			Wait: 30 * time.Second, Timeout: 5 * time.Minute}
		want := map[string]bool{}
		for _, id := range strings.Split(*ids, ",") {
			if id = strings.TrimSpace(id); id != "" {
				want[id] = true
			}
		}
		enc := json.NewEncoder(f)
		n, skipped := 0, 0
		for _, q := range qs {
			if len(want) > 0 && !want[q.ID] {
				continue
			}
			if journal.Done[q.ID] {
				skipped++
				continue
			}
			r := c.Ask(ctx, q, *mode, *config, journal.Jobs[q.ID], func(id int64) error {
				if err := jobs.Encode(eval.JobRecord{ID: q.ID, Mode: *mode, Config: *config, JobID: id}); err != nil {
					return err
				}
				return jf.Sync()
			})
			if r.Status == "error" && ctx.Err() != nil {
				break // interrupted: not recorded, resumed from the journal
			}
			if err := enc.Encode(r); err != nil {
				return err
			}
			n++
			recall := "n/a"
			if r.RecallAt5 != nil {
				recall = fmt.Sprint(*r.RecallAt5)
			}
			if _, err := fmt.Fprintf(out, "%s %-13s %-9s recall@5=%-5s answerable=%-5v %5d ms %s\n", r.ID, r.Category, r.Status,
				recall, r.PredAnswerable, r.DurationMS, r.Error); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		_, err = fmt.Fprintf(out, "%d questions recorded in %s (%d already recorded, skipped)\n", n, *outPath, skipped)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		return err
	case "grades":
		results := fs.String("results", "", "results file")
		outPath := fs.String("out", "", "grading CSV to write")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rs, err := eval.ReadResults(*results)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("creating %s (never overwritten): %w", *outPath, err)
		}
		if err := eval.WriteGradingSheet(f, rs); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	case "summarize":
		results := fs.String("results", "", "results file")
		gradesPath := fs.String("grades", "", "grading CSV (optional)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rs, err := eval.ReadResults(*results)
		if err != nil {
			return err
		}
		grades := eval.Grades{}
		if *gradesPath != "" {
			if grades, err = eval.LoadGrades(*gradesPath); err != nil {
				return err
			}
		}
		_, err = io.WriteString(out, eval.FormatSummary(eval.Summarize(rs, grades), rs[0].Mode, rs[0].Config))
		return err
	}
	return m3(args[0], fs, args[1:], out)
}

// m3 runs the paired-evaluation commands (docs/phase2/m3-evaluation-plan.md).
func m3(cmd string, fs *flag.FlagSet, args []string, out io.Writer) error {
	switch cmd {
	case "validate":
		questions := fs.String("questions", "eval/questions.json", "questions file")
		if err := fs.Parse(args); err != nil {
			return err
		}
		qs, err := eval.LoadQuestions(*questions)
		if err != nil {
			return err
		}
		if err := eval.ValidateDataset(qs); err != nil {
			return fmt.Errorf("invalid evaluation set %s: %w", *questions, err)
		}
		var ids []string
		for _, q := range qs {
			ids = append(ids, q.ID)
		}
		_, err = fmt.Fprintln(out, strings.Join(ids, " "))
		return err
	case "compare":
		rPath := fs.String("r", "", "results of the RAG arm")
		gPath := fs.String("g", "", "results of the GraphRAG arm")
		m1Path := fs.String("m1", "", "historical results shown as a third, labelled column (optional)")
		grR := fs.String("grades-r", "", "grades of the RAG arm (optional)")
		grG := fs.String("grades-g", "", "grades of the GraphRAG arm (optional)")
		grM1 := fs.String("grades-m1", "", "grades of the historical results (optional)")
		minJob := fs.Int64("min-job-id", -1, "highest ask job ID before the run: every result's job must be above it")
		config := fs.String("config", "B", "chunk configuration of both arms")
		promptR := fs.String("prompt-r", "answer_v2", "answer prompt of the RAG arm")
		promptG := fs.String("prompt-g", "answer_graph_v1", "answer prompt of the GraphRAG arm")
		validation := fs.Int("validation", 2, "citation validation version of both arms")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *rPath == "" || *gPath == "" || *minJob < 0 {
			return errors.New("-r, -g and -min-job-id are required")
		}
		arm := func(name, path, grades string) (eval.Arm, error) {
			a := eval.Arm{Name: name, Grades: eval.Grades{}}
			var err error
			if a.Results, err = eval.ReadResults(path); err != nil {
				return a, fmt.Errorf("%s: %w", path, err)
			}
			if grades != "" {
				if a.Grades, err = eval.LoadGrades(grades); err != nil {
					return a, err
				}
			}
			return a, nil
		}
		r, err := arm("RAG", *rPath, *grR)
		if err != nil {
			return err
		}
		g, err := arm("GraphRAG", *gPath, *grG)
		if err != nil {
			return err
		}
		arms := []eval.Arm{r, g}
		var historical []eval.Result
		if *m1Path != "" {
			m, err := arm("M1 B (historical, validation v1)", *m1Path, *grM1)
			if err != nil {
				return err
			}
			historical = m.Results
			arms = append(arms, m)
		}
		problems := eval.CheckArm(r, "rag", *config, *promptR, *validation)
		problems = append(problems, eval.CheckArm(g, "graph", *config, *promptG, *validation)...)
		problems = append(problems, eval.CheckFresh(*minJob, historical, r, g)...)
		if len(r.Results) != len(g.Results) {
			problems = append(problems, fmt.Sprintf("%d RAG results, %d GraphRAG results", len(r.Results), len(g.Results)))
		}
		diffs := eval.HitDifferences(r.Results, g.Results)
		var b strings.Builder
		fmt.Fprintf(&b, "Checks: %d RAG and %d GraphRAG results; fresh jobs above %d; mode, configuration %s, prompts, validation v%d, graph context\n",
			len(r.Results), len(g.Results), *minJob, *config, *validation)
		if len(problems) == 0 {
			b.WriteString("All checks passed.\n")
		} else {
			b.WriteString("PROBLEMS:\n- " + strings.Join(problems, "\n- ") + "\n")
		}
		if len(diffs) == 0 {
			b.WriteString("Ranked chunk hits identical in both arms for every question.\n\n")
		} else {
			b.WriteString("Ranked chunk hits differ:\n- " + strings.Join(diffs, "\n- ") + "\n\n")
		}
		b.WriteString(eval.FormatComparison(arms))
		if _, err := io.WriteString(out, b.String()); err != nil {
			return err
		}
		if len(problems) > 0 {
			return fmt.Errorf("%d check(s) failed", len(problems))
		}
		return nil
	case "blind":
		results := fs.String("results", "", "comma-separated results files, one per arm")
		seed := fs.Uint64("seed", 0, "label seed (record it; required)")
		handcheck := fs.String("handcheck", "", "comma-separated question IDs of the owner's hand-check")
		dir := fs.String("dir", "", "directory for the graders' files")
		keyDir := fs.String("key-dir", "", "directory for the label key, kept apart from the graders' files")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *results == "" || *seed == 0 || *handcheck == "" || *dir == "" || *keyDir == "" || *keyDir == *dir {
			return errors.New("-results, -seed, -handcheck, -dir and a separate -key-dir are required")
		}
		var arms [][]eval.Result
		for _, p := range strings.Split(*results, ",") {
			rs, err := eval.ReadResults(strings.TrimSpace(p))
			if err != nil {
				return err
			}
			arms = append(arms, rs)
		}
		answers, key, err := eval.Blind(arms, *seed)
		if err != nil {
			return err
		}
		if err := eval.WritePackage(*dir, *keyDir, answers, key, strings.Split(*handcheck, ",")); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%d blinded answers in %s (key in %s)\n", len(answers), *dir, *keyDir)
		return err
	case "unblind":
		keyPath := fs.String("key", "", "label key")
		grades := fs.String("grades", "", "blinded grade sheet")
		outPath := fs.String("out", "", "grades CSV to write (id, mode, config, grade)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		key, err := eval.ReadKey(*keyPath)
		if err != nil {
			return err
		}
		g, err := eval.LoadBlindGrades(*grades)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("creating %s (never overwritten): %w", *outPath, err)
		}
		if err := eval.Unblind(f, key, g); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	case "sanitize":
		in := fs.String("in", "", "results file")
		outPath := fs.String("out", "", "sanitized results file to write (never overwritten)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *in == "" || *outPath == "" {
			return errors.New("-in and -out are required")
		}
		rs, err := eval.ReadResults(*in)
		if err != nil {
			return err
		}
		var b strings.Builder
		for _, r := range rs {
			line, err := json.Marshal(eval.Sanitize(r))
			if err != nil {
				return err
			}
			b.Write(line)
			b.WriteByte('\n')
		}
		f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("creating %s (never overwritten): %w", *outPath, err)
		}
		if _, err := f.WriteString(b.String()); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%d results sanitized into %s\n", len(rs), *outPath)
		return err
	case "columns":
		in := fs.String("in", "", "CSV file")
		outPath := fs.String("out", "", "CSV file to write (never overwritten)")
		keep := fs.String("keep", "", "comma-separated columns to keep, in this order")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if *in == "" || *outPath == "" || *keep == "" {
			return errors.New("-in, -out and -keep are required")
		}
		n, err := projectCSV(*in, *outPath, strings.Split(*keep, ","))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%d rows with columns %s written to %s\n", n, *keep, *outPath)
		return err
	case "agreement":
		a := fs.String("a", "", "first grade sheet (blinded)")
		b := fs.String("b", "", "second grade sheet (blinded)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		ga, err := eval.LoadBlindGrades(*a)
		if err != nil {
			return err
		}
		gb, err := eval.LoadBlindGrades(*b)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, eval.FormatAgreement(eval.Agreement(ga, gb)))
		return err
	}
	return fmt.Errorf("unknown command %q", cmd)
}

// projectCSV writes the given columns of a CSV file (header included) to a
// new file, so grade sheets can be published without answers or notes.
func projectCSV(in, outPath string, keep []string) (int, error) {
	f, err := os.Open(in)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", in, err)
	}
	if len(rows) == 0 {
		return 0, fmt.Errorf("%s is empty", in)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.TrimSpace(h)] = i
	}
	idx := make([]int, len(keep))
	for i, k := range keep {
		j, ok := col[strings.TrimSpace(k)]
		if !ok {
			return 0, fmt.Errorf("%s has no column %q", in, k)
		}
		idx[i] = j
	}
	var b strings.Builder
	w := csv.NewWriter(&b)
	for _, r := range rows {
		out := make([]string, len(idx))
		for i, j := range idx {
			out[i] = r[j]
		}
		if err := w.Write(out); err != nil {
			return 0, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return 0, err
	}
	o, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, fmt.Errorf("creating %s (never overwritten): %w", outPath, err)
	}
	if _, err := o.WriteString(b.String()); err != nil {
		_ = o.Close()
		return 0, err
	}
	return len(rows) - 1, o.Close()
}
