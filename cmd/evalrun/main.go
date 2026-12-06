// Command evalrun runs the evaluation questions against the application's
// API and reports the metrics per category (assignment Part B).
//
//	EVAL_API_USER=… EVAL_API_PASSWORD=… evalrun run -questions eval/questions.json -config A -out results-A.jsonl
//	evalrun grades -results results-A.jsonl -out grades-A.csv     # sheet for manual grading
//	evalrun summarize -results results-A.jsonl -grades grades-A.csv
//
// Credentials come from the environment, never from flags. Every question
// becomes a real ask job: with a real provider it costs money, so it needs
// the pilot or evaluation authorization.
package main

import (
	"context"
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
		return errors.New("usage: evalrun run|grades|summarize [flags]")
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
	return fmt.Errorf("unknown command %q", args[0])
}
