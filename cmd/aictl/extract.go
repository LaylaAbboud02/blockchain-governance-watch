package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aiprobe"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// extractCmd runs the isolated extraction pilot commands:
//
//	aictl extract-sample -out sample.json            # stratified chunks to annotate (no call)
//	aictl extract-run -sample sample.json            # dry run: calls and cost estimate
//	aictl extract-run -sample sample.json -execute [-max-usd 0.10]
//	aictl extract-score -sample sample.json          # precision, recall, validity, cost
//	aictl extract-check -sample sample.json -exclude eval/questions.json,docs/phase2/dev-questions.draft.json [-out checked.json]
func extractCmd(ctx context.Context, name string, args []string, out io.Writer, pool *pgxpool.Pool, cfg config.Config, aiCfg ai.Config) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	samplePath := fs.String("sample", "", "sample file")
	outPath := fs.String("out", "", "sample file to write (extract-sample; extract-check: with evidence sources filled in)")
	configs := fs.String("config", "A,B", "configurations to sample")
	limit := fs.Int("limit", 20, "documents per site, as in the embedding pilot sample")
	maxTokens := fs.Int("max-tokens", 450, "largest chunk to sample (estimated tokens)")
	execute := fs.Bool("execute", false, "submit the pilot jobs (default: dry run)")
	maxUSD := fs.Float64("max-usd", 0, "with a real provider: the most this run may cost")
	details := fs.String("details", "", "extract-score: write per-chunk matches and discrepancies to this JSON file")
	exclude := fs.String("exclude", "", "extract-check: comma-separated JSON files whose URLs and version IDs the sample must not use")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch name {
	case "extract-sample":
		if *outPath == "" {
			return errors.New("-out is required")
		}
		versions, err := extract.SampleVersions(ctx, pool, *limit)
		if err != nil {
			return err
		}
		s, err := extract.BuildSample(ctx, pool, versions, split(*configs), extract.DefaultStrata, *maxTokens)
		if err != nil {
			return err
		}
		data, err := extract.MarshalSample(s)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*outPath, append(data, '\n'), 0o600); err != nil {
			return err
		}
		return write(out, fmt.Sprintf("Wrote %d sample chunks from %d versions to %s (expected edges empty: annotate by hand).\n", len(s.Items), len(versions), *outPath))
	}
	s, err := extract.LoadSample(*samplePath)
	if err != nil {
		return err
	}
	switch name {
	case "extract-check":
		ex := extract.Exclusions{URLs: map[string]bool{}, Versions: map[int64]bool{}}
		for _, path := range split(*exclude) {
			e, err := extract.LoadExclusions(path)
			if err != nil {
				return err
			}
			for u := range e.URLs {
				ex.URLs[u] = true
			}
			for v := range e.Versions {
				ex.Versions[v] = true
			}
		}
		rep, err := extract.CheckSample(ctx, pool, &s, ex)
		if err != nil {
			return err
		}
		if *outPath != "" {
			data, err := extract.MarshalSample(s)
			if err != nil {
				return err
			}
			if err := os.WriteFile(*outPath, append(data, '\n'), 0o600); err != nil {
				return err
			}
		}
		if err := write(out, rep.Format()); err != nil {
			return err
		}
		if len(rep.Problems) > 0 {
			return fmt.Errorf("the sample has %d problems", len(rep.Problems))
		}
		return nil
	case "extract-run":
		var est float64
		var refs []extract.ChunkRef
		for _, it := range s.Items {
			c, _, err := extract.Resolve(ctx, pool, it.Ref)
			if err != nil {
				return fmt.Errorf("%s: %w", it.ID, err)
			}
			in := 0
			for _, m := range extract.BuildMessages(c) {
				in += ai.EstimateTokens(m.Content)
			}
			est += aiCfg.Extract.CostUSD(in*5/4, 800)
			refs = append(refs, it.Ref)
		}
		report := fmt.Sprintf("%d chunks; model %s (%s, reasoning %q, routing %v); estimated at most $%.4f\n",
			len(refs), aiCfg.Extract.Model, aiCfg.Provider, aiCfg.Extract.Reasoning, aiCfg.Extract.Route.Providers, est)
		if !*execute {
			return write(out, report+"Dry run: nothing was submitted. Add -execute to submit the jobs.\n")
		}
		if aiCfg.Provider != "mock" {
			if *maxUSD <= 0 || est > *maxUSD {
				return fmt.Errorf("a real provider needs -max-usd at least the estimate $%.4f", est)
			}
			if err := aiprobe.Eligible(ctx, out, aiCfg); err != nil {
				return err
			}
		}
		redisOpt := asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB}
		client := asynq.NewClient(redisOpt)
		defer func() { _ = client.Close() }()
		insp := asynq.NewInspector(redisOpt)
		defer func() { _ = insp.Close() }()
		runner := &aijobs.Runner{Store: aijobs.NewStore(pool), Client: client, Inspector: insp,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Timeouts: aijobs.DefaultTimeouts}
		created, reset := 0, 0
		for _, ref := range refs {
			_, isNew, wasReset, err := runner.SubmitOrReset(ctx, aijobs.NewJob{Kind: extract.JobKind, Queue: aijobs.QueueIndex, Payload: ref,
				MaxAttempts: aiCfg.MaxAttempts, DedupeKey: extract.DedupeKey(ref, aiCfg.Extract.Model), CreatedBy: "aictl"})
			if err != nil {
				return err
			}
			switch {
			case isNew:
				created++
			case wasReset:
				reset++
			}
		}
		return write(out, report+fmt.Sprintf("Submitted %d new pilot jobs, resubmitted %d failed or canceled ones (%d already queued or done).\n",
			created, reset, len(refs)-created-reset))
	case "extract-score":
		results := map[string]extract.PilotResult{}
		pending := 0
		for _, it := range s.Items {
			var state string
			var raw []byte
			err := pool.QueryRow(ctx, `SELECT state, coalesce(result, 'null') FROM ai_jobs WHERE dedupe_key = $1`,
				extract.DedupeKey(it.Ref, aiCfg.Extract.Model)).Scan(&state, &raw)
			if err != nil || state != aijobs.StateSucceeded {
				pending++
				continue
			}
			var r extract.PilotResult
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			results[it.ID] = r
		}
		sc, err := extract.ScoreSample(ctx, pool, s, results)
		if err != nil {
			return err
		}
		if *details != "" {
			data, err := json.MarshalIndent(sc.Details, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(*details, append(data, '\n'), 0o600); err != nil {
				return err
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Model %s, prompt %s: %d chunks, %d results (%d missing or unfinished)\n", aiCfg.Extract.Model, extract.PromptVersion, sc.Chunks, sc.Responses, pending)
		fmt.Fprintf(&b, "Schema-valid responses: %d of %d\nEdges proposed %d, accepted %d\n", sc.SchemaValid, sc.Responses, sc.Proposed, sc.Accepted)
		fmt.Fprintf(&b, "Precision %.2f (%d of %d), recall %.2f (%d of %d)\n", sc.Precision(), sc.Total.TP, sc.Total.TP+sc.Total.FP,
			sc.Recall(), sc.Total.TP, sc.Total.TP+sc.Total.FN)
		types := make([]string, 0, len(sc.ByType))
		for t := range sc.ByType {
			types = append(types, t)
		}
		sort.Strings(types)
		for _, t := range types {
			x := sc.ByType[t]
			fmt.Fprintf(&b, "  %-12s TP %d  FP %d  FN %d\n", t, x.TP, x.FP, x.FN)
		}
		fmt.Fprintf(&b, "Optional (ambiguous) expected edges, excluded from the counts above: %d of %d matched\n", sc.OptionalMatched, sc.OptionalExpected)
		types = types[:0]
		for t := range sc.OptionalByType {
			types = append(types, t)
		}
		sort.Strings(types)
		for _, t := range types {
			fmt.Fprintf(&b, "  %-12s matched %d of %d\n", t, sc.OptionalByType[t].Matched, sc.OptionalByType[t].Expected)
		}
		fmt.Fprintf(&b, "Rejected by reason: %v\nChunks with required expected edges and none correct: %v\n", sc.RejectedByReason, sc.MissedChunks)
		fmt.Fprintf(&b, "Latency p50 %d ms; tokens in %d, out %d; cost $%.6f\n", sc.LatencyP50MS, sc.InputTokens, sc.OutputTokens, sc.CostUSD)
		return write(out, b.String())
	}
	return fmt.Errorf("unknown command %q", name)
}
