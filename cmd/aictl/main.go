// Command aictl is the operator tool for AI indexing (D-95). It never calls a
// model itself: it plans and submits jobs that the ai-worker runs.
//
//	aictl index                          # dry run: documents, chunks, tokens, cache, cost
//	aictl index -config A -site bips -limit 10 -execute
//	aictl status                         # jobs, usage and budget
//
// "index" is a dry run unless -execute is given. With a real provider
// (AI_PROVIDER=openrouter) -execute also needs -max-usd, and refuses when the
// estimate exceeds it or the remaining budget. Indexing never starts on
// application launch.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "aictl:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: aictl index [flags] | aictl status")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	aiCfg, err := ai.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	switch args[0] {
	case "index":
		return indexCmd(ctx, args[1:], out, pool, cfg, aiCfg)
	case "status":
		return status(ctx, out, pool, aiCfg)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func indexCmd(ctx context.Context, args []string, out io.Writer, pool *pgxpool.Pool, cfg config.Config, aiCfg ai.Config) error {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	configs := fs.String("config", "A,B", "chunk configurations: A, B or A,B")
	sites := fs.String("site", "", "comma-separated sites (default: bips, bitcointalk, forkcast)")
	limit := fs.Int("limit", 0, "at most this many documents per site (0: all)")
	sample := fs.Bool("sample", false, "with -limit: a deterministic spread (URL-hash order) instead of the first pages")
	versions := fs.String("versions", "", "comma-separated document version IDs (a subset, e.g. for the pilot)")
	execute := fs.Bool("execute", false, "submit the jobs (default: dry run)")
	maxUSD := fs.Float64("max-usd", 0, "with a real provider: the most this run may cost")
	if err := fs.Parse(args); err != nil {
		return err
	}
	scope := index.Scope{Configs: split(*configs), Sites: split(*sites), Limit: *limit, Sample: *sample}
	for _, v := range split(*versions) {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("bad version ID %q", v)
		}
		scope.VersionIDs = append(scope.VersionIDs, id)
	}
	plan, err := index.BuildPlan(ctx, pool, aiCfg, scope)
	if err != nil {
		return err
	}
	printPlan(out, plan, aiCfg)
	if !*execute {
		fmt.Fprintln(out, "\nDry run: nothing was submitted. Add -execute to submit the jobs.")
		return nil
	}
	if aiCfg.Provider != "mock" {
		ledger := aijobs.NewLedger(pool, aiCfg.BudgetUSD)
		spent, err := ledger.Spent(ctx)
		if err != nil {
			return err
		}
		worst := plan.Total.EstimatedUSD * 1.25
		switch {
		case *maxUSD <= 0:
			return errors.New("a real provider needs -max-usd (the most this run may cost)")
		case worst > *maxUSD:
			return fmt.Errorf("estimate with 25%% headroom $%.4f exceeds -max-usd $%.4f", worst, *maxUSD)
		case spent+worst > aiCfg.BudgetUSD:
			return fmt.Errorf("estimate $%.4f exceeds the remaining budget $%.4f", worst, aiCfg.BudgetUSD-spent)
		}
	}
	if cfg.RedisAddr == "" {
		return errors.New("REDIS_ADDR is required to submit jobs")
	}
	redisOpt := asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB}
	client := asynq.NewClient(redisOpt)
	defer func() { _ = client.Close() }()
	insp := asynq.NewInspector(redisOpt)
	defer func() { _ = insp.Close() }()
	runner := &aijobs.Runner{Store: aijobs.NewStore(pool), Client: client, Inspector: insp,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	created, reset, err := index.Submit(ctx, runner, plan.Payloads, aiCfg.MaxAttempts, "aictl")
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nSubmitted %d new indexing jobs, resubmitted %d failed or canceled ones (%d already queued or done).\n",
		created, reset, len(plan.Payloads)-created-reset)
	return nil
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func printPlan(out io.Writer, plan index.Plan, aiCfg ai.Config) {
	fmt.Fprintf(out, "Embedding space: %s (price $%.4f per million input tokens)\n\n", plan.Space, aiCfg.Embed.PriceInPerMTok)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(w, "config\tsite\tdocuments\tto index\tchunks\tchunk tokens\tmax chunk\tuncached texts\tuncached tokens\test. USD\tunembeddable\t")
	rows := append(plan.Rows, plan.Total)
	for _, r := range rows {
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%.4f\t%d\t\n", r.Config, r.Site, r.Documents, r.ToIndex, r.Chunks,
			r.ChunkTokens, r.MaxChunkTokens, r.UncachedTexts, r.UncachedTokens, r.EstimatedUSD, r.Unembeddable)
	}
	_ = w.Flush()
	fmt.Fprintf(out, "\nFlags: %s\nProvenance: %s\nTokens are estimates; the embedding cache is shared by both configurations.\n",
		counts(plan.Total.Flags), counts(plan.Total.ProvenanceCount))
}

func counts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

func status(ctx context.Context, out io.Writer, pool *pgxpool.Pool, aiCfg ai.Config) error {
	fmt.Fprintf(out, "Provider: %s; embedding space: %s\n\nJobs:\n", aiCfg.Provider, aiCfg.EmbeddingSpace())
	rows, err := pool.Query(ctx, `SELECT kind, state, count(*) FROM ai_jobs GROUP BY 1, 2 ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for rows.Next() {
		var kind, state string
		var n int
		if err := rows.Scan(&kind, &state, &n); err != nil {
			return err
		}
		fmt.Fprintf(w, "  %s\t%s\t%d\n", kind, state, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = w.Flush()
	var chunks, vectors int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM chunks), (SELECT count(*) FROM embeddings WHERE space = $1)`,
		aiCfg.EmbeddingSpace()).Scan(&chunks, &vectors); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nStored chunks: %d; vectors in this space: %d\n\nUsage:\n", chunks, vectors)
	rows, err = pool.Query(ctx, `SELECT operation, provider, model, count(*), coalesce(sum(input_tokens), 0),
		coalesce(sum(output_tokens), 0), coalesce(sum(reasoning_tokens), 0), coalesce(sum(cost_usd), 0)::float8,
		count(*) FILTER (WHERE state = 'reserved'), bool_and(cost_reported OR state <> 'settled')
		FROM ai_usage GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`)
	if err != nil {
		return err
	}
	w = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  operation\tprovider\tmodel\trecords\tinput\toutput\treasoning\tcost USD\topen\tall costs reported")
	for rows.Next() {
		var op, prov, model string
		var n, in, outTok, reason, open int
		var cost float64
		var reported bool
		if err := rows.Scan(&op, &prov, &model, &n, &in, &outTok, &reason, &cost, &open, &reported); err != nil {
			return err
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%d\t%d\t%d\t%d\t%.6f\t%d\t%v\n", op, prov, model, n, in, outTok, reason, cost, open, reported)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = w.Flush()
	spent, err := aijobs.NewLedger(pool, aiCfg.BudgetUSD).Spent(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nBudget: $%.6f spent or reserved of $%.2f\n", spent, aiCfg.BudgetUSD)
	return nil
}
