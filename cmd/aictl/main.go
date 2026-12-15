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
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aiprobe"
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
		return errors.New("usage: aictl index [flags] | aictl status | aictl extract-sample|extract-run|extract-score|extract-check [flags] | aictl graph-extract|graph-entities [flags]")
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
	// The changed-page demonstration (D-105): synthetic site only, gated.
	if on, err := index.EnableDemoSite(ctx, pool, os.Getenv); err != nil {
		return fmt.Errorf("demonstration site refused: %w", err)
	} else if on {
		fmt.Fprintf(os.Stderr, "DEMONSTRATION SITE ENABLED: only the synthetic site %s is indexed and extracted\n", index.DemoSite)
	}
	switch args[0] {
	case "index":
		return indexCmd(ctx, args[1:], out, pool, cfg, aiCfg)
	case "status":
		return status(ctx, out, pool, aiCfg)
	case "extract-sample", "extract-run", "extract-score", "extract-check":
		return extractCmd(ctx, args[0], args[1:], out, pool, cfg, aiCfg)
	case "graph-extract", "graph-entities", "graph-populate", "graph-verify", "graph-rebuild":
		return graphCmd(ctx, args[0], args[1:], out, pool, cfg, aiCfg)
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
	report, err := formatPlan(plan, aiCfg)
	if err != nil {
		return err
	}
	if !*execute {
		return write(out, report+"\nDry run: nothing was submitted. Add -execute to submit the jobs.\n")
	}
	if aiCfg.Provider != "mock" {
		if err := aiprobe.Eligible(ctx, out, aiCfg); err != nil {
			return err
		}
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
	return write(out, report+fmt.Sprintf("\nSubmitted %d new indexing jobs, resubmitted %d failed or canceled ones (%d already queued or done).\n",
		created, reset, len(plan.Payloads)-created-reset))
}

// write writes s, reporting a failed write (for example a closed pipe).
func write(out io.Writer, s string) error {
	_, err := io.WriteString(out, s)
	return err
}

// table aligns rows into columns.
func table(rows [][]string, flags uint) (string, error) {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', flags)
	for _, r := range rows {
		if _, err := io.WriteString(w, strings.Join(r, "\t")+"\t\n"); err != nil {
			return "", err
		}
	}
	if err := w.Flush(); err != nil {
		return "", err
	}
	return b.String(), nil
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

func formatPlan(plan index.Plan, aiCfg ai.Config) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Embedding space: %s (price $%.4f per million input tokens)\n\n", plan.Space, aiCfg.Embed.PriceInPerMTok)
	rows := [][]string{{"config", "site", "documents", "to index", "chunks", "chunk tokens", "max chunk",
		"uncached texts", "uncached tokens", "est. USD", "unembeddable"}}
	for _, r := range append(plan.Rows, plan.Total) {
		rows = append(rows, []string{r.Config, r.Site, strconv.Itoa(r.Documents), strconv.Itoa(r.ToIndex), strconv.Itoa(r.Chunks),
			strconv.Itoa(r.ChunkTokens), strconv.Itoa(r.MaxChunkTokens), strconv.Itoa(r.UncachedTexts),
			strconv.Itoa(r.UncachedTokens), fmt.Sprintf("%.4f", r.EstimatedUSD), strconv.Itoa(r.Unembeddable)})
	}
	t, err := table(rows, tabwriter.AlignRight)
	if err != nil {
		return "", err
	}
	b.WriteString(t)
	fmt.Fprintf(&b, "\nFlags: %s\nProvenance: %s\nTokens are estimates; the embedding cache is shared by both configurations.\n",
		counts(plan.Total.Flags), counts(plan.Total.ProvenanceCount))
	return b.String(), nil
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
	var b strings.Builder
	fmt.Fprintf(&b, "Provider: %s; embedding space: %s\n\nJobs:\n", aiCfg.Provider, aiCfg.EmbeddingSpace())
	rows, err := pool.Query(ctx, `SELECT kind, state, count(*) FROM ai_jobs GROUP BY 1, 2 ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	var jobs [][]string
	for rows.Next() {
		var kind, state string
		var n int
		if err := rows.Scan(&kind, &state, &n); err != nil {
			return err
		}
		jobs = append(jobs, []string{"  " + kind, state, strconv.Itoa(n)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	t, err := table(jobs, 0)
	if err != nil {
		return err
	}
	b.WriteString(t)
	var chunks, vectors int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM chunks), (SELECT count(*) FROM embeddings WHERE space = $1)`,
		aiCfg.EmbeddingSpace()).Scan(&chunks, &vectors); err != nil {
		return err
	}
	fmt.Fprintf(&b, "\nStored chunks: %d; vectors in this space: %d\n\nUsage:\n", chunks, vectors)
	rows, err = pool.Query(ctx, `SELECT operation, provider, model, count(*), coalesce(sum(input_tokens), 0),
		coalesce(sum(output_tokens), 0), coalesce(sum(reasoning_tokens), 0), coalesce(sum(cost_usd), 0)::float8,
		count(*) FILTER (WHERE state = 'reserved'), bool_and(cost_reported OR state <> 'settled')
		FROM ai_usage GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`)
	if err != nil {
		return err
	}
	usage := [][]string{{"  operation", "provider", "model", "records", "input", "output", "reasoning", "cost USD", "open", "all costs reported"}}
	for rows.Next() {
		var op, prov, model string
		var n, in, outTok, reason, open int
		var cost float64
		var reported bool
		if err := rows.Scan(&op, &prov, &model, &n, &in, &outTok, &reason, &cost, &open, &reported); err != nil {
			return err
		}
		usage = append(usage, []string{"  " + op, prov, model, strconv.Itoa(n), strconv.Itoa(in), strconv.Itoa(outTok),
			strconv.Itoa(reason), fmt.Sprintf("%.6f", cost), strconv.Itoa(open), strconv.FormatBool(reported)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if t, err = table(usage, 0); err != nil {
		return err
	}
	b.WriteString(t)
	spent, err := aijobs.NewLedger(pool, aiCfg.BudgetUSD).Spent(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "\nBudget: $%.6f spent or reserved of $%.2f\n", spent, aiCfg.BudgetUSD)
	return write(out, b.String())
}
