package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aiprobe"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// graphCmd runs the graph commands:
//
//	aictl graph-populate                                             # deterministic graph of every version, no call
//	aictl graph-extract [-sites bips,forkcast] [-limit N]          # dry run: calls, cost, paced duration
//	aictl graph-extract -skip-done -batch-max-usd 0.60              # dry run of the next bounded batch
//	aictl graph-extract ... -execute [-max-usd 0.50]                # submit one job per version
//	aictl graph-verify [-since RFC3339] [-budget 4.50]              # integrity, provenance, coverage, audit, spending
//	aictl graph-rebuild [-execute]                                  # identity corrections from the cache, never a model call
//	aictl graph-entities -out cases.json [-csv review.csv] [-sample s.json -prompt extract_v3]
func graphCmd(ctx context.Context, name string, args []string, out io.Writer, pool *pgxpool.Pool, cfg config.Config, aiCfg ai.Config) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	sites := fs.String("sites", "", "comma-separated sites (default: all production sites)")
	limit := fs.Int("limit", 0, "graph-extract: at most this many versions per site (0: all)")
	avgOut := fs.Int("avg-out", 250, "graph-extract: expected output tokens per call, for the cost estimate")
	execute := fs.Bool("execute", false, "graph-extract: submit the jobs (default: dry run)")
	maxUSD := fs.Float64("max-usd", 0, "graph-extract with a real provider: the most this run may reserve")
	outPath := fs.String("out", "", "graph-entities: all cases (JSON)")
	csvPath := fs.String("csv", "", "graph-entities: the 20 selected review cases (CSV, with blank verdict columns)")
	samplePath := fs.String("sample", "", "graph-entities: also observe the model edges of this extraction sample's pilot jobs")
	prompt := fs.String("prompt", extract.PromptVersion, "graph-entities: prompt version of the sample's pilot jobs")
	skipDone := fs.Bool("skip-done", false, "graph-extract: leave out versions whose job already succeeded")
	batchMax := fs.Float64("batch-max-usd", 0, "graph-extract: bound the batch's worst-case reservation (versions in site order)")
	since := fs.String("since", "", "graph-verify: audit model calls settled since this RFC 3339 time")
	budget := fs.Float64("budget", 0, "graph-verify: fail when the ledger exceeds this amount (0: AI_BUDGET_USD)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch name {
	case "graph-extract":
		p, err := graph.BuildPlan(ctx, pool, aiCfg, graph.PlanOptions{Sites: split(*sites), Limit: *limit, AvgOut: *avgOut,
			SkipDone: *skipDone, BatchMaxUSD: *batchMax})
		if err != nil {
			return err
		}
		report := p.Format(aiCfg)
		if !*execute {
			return write(out, report+"Dry run: nothing was submitted. Add -execute to submit the jobs.\n")
		}
		if !p.CacheTable {
			return errors.New("the graph migration is not applied: run the migrate service first")
		}
		if aiCfg.Provider != "mock" {
			if *maxUSD <= 0 || p.MaxUSD > *maxUSD {
				return fmt.Errorf("a real provider needs -max-usd at least the reservation bound $%.4f", p.MaxUSD)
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
		created, reset, err := graph.Submit(ctx, runner, p.Payloads, aiCfg.MaxAttempts, "aictl")
		if err != nil {
			return err
		}
		return write(out, report+fmt.Sprintf("Submitted %d new extraction jobs, resubmitted %d failed or canceled ones (%d already queued or done).\n",
			created, reset, len(p.Payloads)-created-reset))
	case "graph-populate":
		return populate(ctx, out, pool, aiCfg, split(*sites))
	case "graph-verify":
		limit := *budget
		if limit <= 0 {
			limit = aiCfg.BudgetUSD
		}
		rep, err := graph.Verify(ctx, pool, *since, limit)
		if err != nil {
			return err
		}
		if err := write(out, rep.Format()); err != nil {
			return err
		}
		if len(rep.Failures) > 0 {
			return fmt.Errorf("graph verification failed: %s", strings.Join(rep.Failures, "; "))
		}
		return nil
	case "graph-rebuild":
		return rebuild(ctx, out, pool, aiCfg, *execute)
	case "graph-entities":
		if *outPath == "" {
			return errors.New("-out is required")
		}
		obs, versions, err := observe(ctx, pool, split(*sites))
		if err != nil {
			return err
		}
		if *samplePath != "" {
			if err := observeSample(ctx, pool, obs, *samplePath, aiCfg.Extract.Model, *prompt); err != nil {
				return err
			}
		}
		cases := obs.Cases()
		data, err := json.MarshalIndent(cases, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*outPath, append(data, '\n'), 0o600); err != nil {
			return err
		}
		merged := 0
		for _, c := range cases {
			if c.Decision == "merged" {
				merged++
			}
		}
		msg := fmt.Sprintf("Observed %d versions: %d merges of differing spellings, %d near misses kept separate; wrote %s\n",
			versions, merged, len(cases)-merged, *outPath)
		if *csvPath != "" {
			sel := graph.SelectReview(cases, 20, 8)
			if err := writeReviewCSV(*csvPath, sel); err != nil {
				return err
			}
			msg += fmt.Sprintf("Selected %d review cases to %s\n", len(sel), *csvPath)
		}
		return write(out, msg)
	}
	return fmt.Errorf("unknown command %q", name)
}

// observe runs the deterministic extraction (structured fields and
// numbered mentions in stored configuration-B chunks) over the latest
// versions, in memory: nothing is written.
func observe(ctx context.Context, pool *pgxpool.Pool, sites []string) (*graph.Observations, int, error) {
	ids, err := index.Eligible(ctx, pool, sites)
	if err != nil {
		return nil, 0, err
	}
	obs := graph.NewObservations()
	for _, id := range ids {
		var site, url, title string
		var blocksJSON, fieldsJSON []byte
		if err := pool.QueryRow(ctx, `SELECT p.site, p.url, v.title, v.blocks, v.fields FROM document_versions v JOIN pages p ON p.id = v.page_id WHERE v.id = $1`,
			id).Scan(&site, &url, &title, &blocksJSON, &fieldsJSON); err != nil {
			return nil, 0, err
		}
		var blocks []document.Block
		var fields map[string]any
		if err := json.Unmarshal(blocksJSON, &blocks); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(fieldsJSON, &fields); err != nil {
			return nil, 0, err
		}
		obs.Add(url, extract.FromDocument(site, url, title, fields, blocks))
		docKey := extract.DocumentKey(site, url, fields)
		rows, err := pool.Query(ctx, `SELECT evidence_text, source_spans FROM chunks WHERE document_version_id = $1 AND chunk_config = $2 AND chunker_version = $3 AND kind = 'content'`,
			id, graph.Config, chunk.Version)
		if err != nil {
			return nil, 0, err
		}
		for rows.Next() {
			var ev string
			var spansJSON []byte
			if err := rows.Scan(&ev, &spansJSON); err != nil {
				rows.Close()
				return nil, 0, err
			}
			var spans []chunk.Span
			if err := json.Unmarshal(spansJSON, &spans); err != nil {
				rows.Close()
				return nil, 0, err
			}
			c := extract.Chunk{Site: site, URL: url, Title: title, Evidence: ev, DocKey: docKey}
			for _, s := range spans {
				if s.Kind == "forum_quote" {
					c.QuoteRanges = append(c.QuoteRanges, [2]int{s.EvStart, s.EvEnd})
				}
			}
			obs.Add(url, extract.Mentions(c))
			obs.AddMentionForms(c.Evidence)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
	}
	return obs, len(ids), nil
}

// observeSample adds the model edges of a sample's succeeded pilot jobs.
func observeSample(ctx context.Context, pool *pgxpool.Pool, obs *graph.Observations, path, model, prompt string) error {
	s, err := extract.LoadSample(path)
	if err != nil {
		return err
	}
	for _, it := range s.Items {
		var raw []byte
		err := pool.QueryRow(ctx, `SELECT coalesce(result, 'null') FROM ai_jobs WHERE dedupe_key = $1 AND state = 'succeeded'`,
			extract.DedupeKey(it.Ref, model, prompt)).Scan(&raw)
		if err != nil {
			continue // not run or unfinished
		}
		var r extract.PilotResult
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		obs.Add(it.URL, r.Edges)
	}
	return nil
}

func writeReviewCSV(path string, cases []graph.Case) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"id", "decision", "category", "type", "keys", "names", "rule", "example_urls", "owner_verdict (correct/incorrect)", "owner_note"})
	for _, c := range cases {
		_ = w.Write([]string{c.ID, c.Decision, c.Category, c.Type, strings.Join(c.Keys, " | "), strings.Join(c.Names, " | "), c.Rule, strings.Join(c.URLs, " "), "", ""})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// populate writes the deterministic graph (structured and mention edges)
// of every current version, without any model call or cache lookup. It is
// idempotent, and a version whose graph already holds model evidence is
// left as it is (enriched).
func populate(ctx context.Context, out io.Writer, pool *pgxpool.Pool, aiCfg ai.Config, sites []string) error {
	ids, err := index.Eligible(ctx, pool, sites)
	if err != nil {
		return err
	}
	x := &graph.Extractor{Pool: pool, Cfg: aiCfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var written, enriched, obsolete, notIndexed, evidence, structured, mentions int
	for _, id := range ids {
		res, err := x.ExtractVersion(ctx, 0, graph.Payload{VersionID: id, Config: graph.Config, Chunker: chunk.Version, Deterministic: true}, nil)
		var e *ai.Error
		switch {
		case errors.As(err, &e) && e.Class == ai.ClassInvalid && strings.Contains(e.Message, "no stored"):
			notIndexed++
			continue
		case err != nil:
			return fmt.Errorf("version %d: %w", id, err)
		case res.Skipped == "enriched":
			enriched++
		case res.Skipped == "obsolete":
			obsolete++
		default:
			written++
			evidence += res.Write.Evidence
			structured += res.Structured
			mentions += res.Mentions
		}
	}
	return write(out, fmt.Sprintf("Deterministic graph: %d versions written (%d structured, %d mention edges, %d evidence rows); %d already enriched by model extraction (kept); %d obsolete; %d not indexed\n",
		written, structured, mentions, evidence, enriched, obsolete, notIndexed))
}

// rebuild applies the current identity rules to the stored graph: it lists
// the nodes the rules would key differently and the current versions that
// hold them (dry run), and with execute rewrites those versions from the
// extraction cache (graph.Rebuild), then moves the contributor labels that
// now belong to another node. It runs only in the mock configuration, so no
// provider key is loaded, and the extractor is cache-only: a missing cached
// response fails that version instead of calling a model.
func rebuild(ctx context.Context, out io.Writer, pool *pgxpool.Pool, aiCfg ai.Config, execute bool) error {
	if aiCfg.Provider != "mock" {
		return fmt.Errorf("graph-rebuild runs only with AI_PROVIDER=mock (it never calls a model); provider is %q", aiCfg.Provider)
	}
	drift, err := graph.IdentityDrift(ctx, pool)
	if err != nil {
		return err
	}
	versions, err := graph.AffectedVersions(ctx, pool, drift)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Identity rules: contributor initials (ER26), %s\n", extract.UpgradeAliasVersion)
	for _, d := range drift {
		if d.Alias != "" {
			fmt.Fprintf(&b, "  %s %s: label %q -> %s\n", d.Type, d.Key, d.Alias, d.NewKey)
		} else {
			fmt.Fprintf(&b, "  %s %s -> %s\n", d.Type, d.Key, d.NewKey)
		}
	}
	fmt.Fprintf(&b, "Nodes or labels not under the current rules: %d; current versions to rebuild from the cache: %d\n", len(drift), len(versions))
	if !execute {
		b.WriteString("Dry run: nothing was changed. Add -execute to rebuild these versions (cache only, no model call).\n")
		return write(out, b.String())
	}
	x := &graph.Extractor{Pool: pool, Cfg: aiCfg, CacheOnly: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	results, err := graph.Rebuild(ctx, x, versions)
	failed, hits, evidence := 0, 0, 0
	for _, r := range results {
		line, _ := json.Marshal(r)
		b.Write(append(line, '\n'))
		if r.Error != "" {
			failed++
		}
		hits += r.Result.CacheHits
		evidence += r.Result.Write.Evidence
	}
	if err != nil {
		_ = write(out, b.String())
		return err
	}
	moved, kept, err := graph.MoveStaleContributorAliases(ctx, pool)
	if err != nil {
		_ = write(out, b.String())
		return err
	}
	for _, d := range moved {
		fmt.Fprintf(&b, "label %q moved from %s to %s\n", d.Alias, d.Key, d.NewKey)
	}
	for _, d := range kept {
		fmt.Fprintf(&b, "label %q kept on %s: %s does not hold it\n", d.Alias, d.Key, d.NewKey)
	}
	after, err := graph.IdentityDrift(ctx, pool)
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "Rebuilt %d of %d versions from the cache (%d cached responses reused, 0 model calls, %d evidence rows written); %d failed; nodes or labels not under the current rules now: %d\n",
		len(results)-failed, len(versions), hits, evidence, failed, len(after))
	if err := write(out, b.String()); err != nil {
		return err
	}
	if failed > 0 || len(after) > 0 {
		return fmt.Errorf("rebuild incomplete: %d versions failed, %d nodes or labels still drift", failed, len(after))
	}
	return nil
}
