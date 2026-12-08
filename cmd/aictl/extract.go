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
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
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
	exclude := fs.String("exclude", "", "extract-check, extract-sample: comma-separated JSON files whose URLs and version IDs the sample must not use")
	prompt := fs.String("prompt", extract.PromptVersion, "extract-score: prompt version of the results to score, or none (no model output)")
	validation := fs.Bool("validation", false, "extract-sample: draw the fresh validation sample (ValidationStrata, all documents, new seed); use with -config B -limit 0 -exclude")
	mentions := fs.Bool("mentions", false, "extract-score: add the deterministic numbered-proposal mentions to the model output (combined score)")
	policy := fs.Bool("policy", false, "extract-score: filter the model edges with the production policy (graph_policy_v1) first")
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
		opt := extract.SampleOptions{Strata: extract.DefaultStrata, MaxTokens: *maxTokens}
		if *validation {
			// The fresh validation sample: every eligible document except the
			// excluded ones, configuration B, one seed, at most 2 chunks per
			// document, item IDs starting with V.
			opt = extract.SampleOptions{Strata: extract.ValidationStrata, MaxTokens: *maxTokens, Seed: "m2-validation-1", PerVersion: 2, IDPrefix: "V"}
		}
		if opt.Exclude, err = loadExclusions(*exclude); err != nil {
			return err
		}
		s, err := extract.BuildSample(ctx, pool, versions, split(*configs), opt)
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
		ex, err := loadExclusions(*exclude)
		if err != nil {
			return err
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
			est += aiCfg.Extract.CostUSD(in*5/4, extract.MaxOutputTokens)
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
				MaxAttempts: aiCfg.MaxAttempts, DedupeKey: extract.DedupeKey(ref, aiCfg.Extract.Model, extract.PromptVersion), CreatedBy: "aictl"})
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
		var pol graph.Policy
		dropped := map[string]int{}
		if *policy {
			if pol, err = graph.LoadPolicy(ctx, pool); err != nil {
				return err
			}
		}
		results := map[string]extract.PilotResult{}
		pending := 0
		for _, it := range s.Items {
			r := extract.PilotResult{SchemaValid: true, PromptVersion: "none"}
			if *prompt != "none" {
				var state string
				var raw []byte
				err := pool.QueryRow(ctx, `SELECT state, coalesce(result, 'null') FROM ai_jobs WHERE dedupe_key = $1`,
					extract.DedupeKey(it.Ref, aiCfg.Extract.Model, *prompt)).Scan(&state, &raw)
				if err != nil || state != aijobs.StateSucceeded {
					pending++
					continue
				}
				if err := json.Unmarshal(raw, &r); err != nil {
					return err
				}
			}
			if *policy {
				var d map[string]int
				r.Edges, d = pol.Filter(r.Edges, it.Site)
				for k, n := range d {
					dropped[k] += n
				}
			}
			if *mentions {
				c, _, err := extract.Resolve(ctx, pool, it.Ref)
				if err != nil {
					return fmt.Errorf("%s: %w", it.ID, err)
				}
				r.Edges = extract.Combine(extract.Mentions(c), r.Edges)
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
		fmt.Fprintf(&b, "Model %s, prompt %s, deterministic mentions %v: %d chunks, %d results (%d missing or unfinished)\n",
			aiCfg.Extract.Model, *prompt, *mentions, sc.Chunks, sc.Responses, pending)
		if *policy {
			fmt.Fprintf(&b, "Production policy %s applied to model edges; dropped: %s\n", pol.Version, graph.FormatDropped(dropped))
		}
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

// loadExclusions merges the exclusions of comma-separated JSON files.
func loadExclusions(paths string) (extract.Exclusions, error) {
	ex := extract.Exclusions{URLs: map[string]bool{}, Versions: map[int64]bool{}}
	for _, path := range split(paths) {
		e, err := extract.LoadExclusions(path)
		if err != nil {
			return ex, err
		}
		for u := range e.URLs {
			ex.URLs[u] = true
		}
		for v := range e.Versions {
			ex.Versions[v] = true
		}
	}
	return ex, nil
}
