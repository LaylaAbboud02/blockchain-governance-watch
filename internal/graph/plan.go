package graph

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
)

// SitePlan is one site's share of an extraction plan.
type SitePlan struct {
	Versions, NotIndexed, Chunks, Cached int
	InputTokens                          int // estimated, of the uncached chunks
}

// Plan is a dry run of production extraction: no call is made.
type Plan struct {
	Payloads   []Payload
	BySite     map[string]*SitePlan
	CacheTable bool // false when the graph migration is not applied (nothing is cached)
	// Calls is the number of model requests (uncached content chunks).
	Calls, InputTokens int
	// ExpectedUSD uses avgOut output tokens per call and the estimated
	// input; MaxUSD is what the ledger reserves (input +25%, the output cap).
	ExpectedUSD, MaxUSD float64
	AvgOutputTokens     int
	RPM                 int
	// Done counts versions whose job for this model, prompt and policy
	// already succeeded (skipped with SkipDone); Remaining counts versions
	// left out of a bounded batch.
	Done, Remaining int
}

// PlanOptions select what a plan covers.
type PlanOptions struct {
	Sites  []string // default: every production site, in this order
	Limit  int      // at most this many versions per site (0: all)
	AvgOut int      // expected output tokens per call, for the estimate
	// SkipDone leaves out versions whose extraction job already succeeded.
	SkipDone bool
	// BatchMaxUSD (> 0) bounds a batch: versions are taken in site order
	// while the batch's worst-case reservation stays at most this amount.
	BatchMaxUSD float64
}

// Hours is the paced duration at the model's requests per minute.
func (p Plan) Hours() float64 {
	if p.RPM <= 0 {
		return 0
	}
	return float64(p.Calls) / float64(p.RPM) / 60
}

// BuildPlan plans extraction of the latest version of every page of the
// sites, from stored configuration-B chunks: in site order, versions by
// page; done versions skipped and the batch bounded when asked.
func BuildPlan(ctx context.Context, pool *pgxpool.Pool, cfg ai.Config, opt PlanOptions) (Plan, error) {
	p := Plan{BySite: map[string]*SitePlan{}, AvgOutputTokens: opt.AvgOut, RPM: cfg.Extract.RPM}
	avgOut, limit := opt.AvgOut, opt.Limit
	sites := opt.Sites
	if len(sites) == 0 {
		var err error
		if sites, err = index.DefaultSites(ctx, pool); err != nil {
			return p, err
		}
	}
	var ids []int64
	for _, s := range sites {
		x, err := index.Eligible(ctx, pool, []string{s})
		if err != nil {
			return p, err
		}
		ids = append(ids, x...)
	}
	if err := pool.QueryRow(ctx, `SELECT to_regclass('graph_extractions') IS NOT NULL`).Scan(&p.CacheTable); err != nil {
		return p, err
	}
	full := false
	for _, id := range ids {
		if full {
			p.Remaining++
			continue
		}
		payload := Payload{VersionID: id, Config: Config, Chunker: chunk.Version, Model: cfg.Extract.Model, Prompt: extract.PromptVersion, Policy: PolicyVersion}
		if opt.SkipDone {
			var done bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ai_jobs WHERE dedupe_key = $1 AND state = 'succeeded')`,
				DedupeKey(payload)).Scan(&done); err != nil {
				return p, err
			}
			if done {
				p.Done++
				continue
			}
		}
		v, err := loadVersion(ctx, pool, id)
		if err != nil {
			return p, err
		}
		sp := p.BySite[v.site]
		if sp == nil {
			sp = &SitePlan{}
			p.BySite[v.site] = sp
		}
		if limit > 0 && sp.Versions+sp.NotIndexed >= limit {
			continue
		}
		chunks, err := loadChunks(ctx, pool, id, Config)
		if err != nil {
			return p, err
		}
		if len(chunks) == 0 {
			sp.NotIndexed++
			continue
		}
		var batchMax float64
		docKey := extract.DocumentKey(v.site, v.url, v.fields)
		var hashes []string
		tokens := map[string]int{}
		for _, sc := range chunks {
			if sc.kind != "content" {
				continue
			}
			c := extract.Chunk{Site: v.site, URL: v.url, Title: v.title, HeadingPath: sc.headingPath, Provenance: sc.provenance, Evidence: sc.evidence, DocKey: docKey}
			for _, s := range sc.spans {
				if s.Kind == "forum_quote" {
					c.QuoteRanges = append(c.QuoteRanges, [2]int{s.EvStart, s.EvEnd})
				}
			}
			msgs := extract.BuildMessages(c)
			h := InputHash(msgs)
			if _, dup := tokens[h]; dup {
				continue // the same input twice in one version is sent once
			}
			in := 0
			for _, m := range msgs {
				in += ai.EstimateTokens(m.Content)
			}
			tokens[h] = in
			hashes = append(hashes, h)
			sp.Chunks++
		}
		cached := map[string]bool{}
		if p.CacheTable && len(hashes) > 0 {
			rows, err := pool.Query(ctx, `SELECT input_hash FROM graph_extractions WHERE input_hash = ANY($1) AND model = $2 AND prompt_version = $3`,
				hashes, cfg.Extract.Model, extract.PromptVersion)
			if err != nil {
				return p, err
			}
			hs, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return p, err
			}
			for _, h := range hs {
				cached[h] = true
			}
		}
		for _, h := range hashes {
			if !cached[h] {
				batchMax += cfg.Extract.CostUSD(tokens[h]*5/4, extract.MaxOutputTokens)
			}
		}
		if opt.BatchMaxUSD > 0 && p.MaxUSD+batchMax > opt.BatchMaxUSD {
			if len(p.Payloads) == 0 {
				return p, fmt.Errorf("version %d alone may reserve $%.4f, more than the batch bound $%.4f", id, batchMax, opt.BatchMaxUSD)
			}
			full = true
			p.Remaining++
			sp.Chunks -= len(hashes)
			continue
		}
		sp.Versions++
		p.Payloads = append(p.Payloads, payload)
		for _, h := range hashes {
			if cached[h] {
				sp.Cached++
				continue
			}
			sp.InputTokens += tokens[h]
			p.Calls++
			p.InputTokens += tokens[h]
			p.ExpectedUSD += cfg.Extract.CostUSD(tokens[h], avgOut)
			p.MaxUSD += cfg.Extract.CostUSD(tokens[h]*5/4, extract.MaxOutputTokens)
		}
	}
	return p, nil
}

// Format is the plan as a report.
func (p Plan) Format(cfg ai.Config) string {
	var b strings.Builder
	sites := make([]string, 0, len(p.BySite))
	for s := range p.BySite {
		sites = append(sites, s)
	}
	sort.Strings(sites)
	fmt.Fprintf(&b, "Graph extraction plan: configuration %s, chunker %d, model %s, prompt %s (dry run, no calls)\n",
		Config, chunk.Version, cfg.Extract.Model, extract.PromptVersion)
	if !p.CacheTable {
		b.WriteString("The graph migration is not applied here: nothing counts as cached.\n")
	}
	for _, s := range sites {
		x := p.BySite[s]
		fmt.Fprintf(&b, "  %-12s versions %5d (not indexed %d)  content chunks %6d  cached %6d  est. input tokens %9d\n",
			s, x.Versions, x.NotIndexed, x.Chunks, x.Cached, x.InputTokens)
	}
	fmt.Fprintf(&b, "Policy %s; versions in this plan %d; already done %d; left for later batches %d\n", PolicyVersion, len(p.Payloads), p.Done, p.Remaining)
	fmt.Fprintf(&b, "Model calls %d; estimated input %d tokens\n", p.Calls, p.InputTokens)
	fmt.Fprintf(&b, "Expected cost $%.4f (at %d output tokens per call); ledger reservations up to $%.4f\n", p.ExpectedUSD, p.AvgOutputTokens, p.MaxUSD)
	fmt.Fprintf(&b, "Paced duration at %d requests/min: %.1f h\n", p.RPM, p.Hours())
	return b.String()
}

// Submit queues one job per planned version (idempotent by dedupe key;
// failed or canceled jobs are resubmitted and resume from the cache).
func Submit(ctx context.Context, r *aijobs.Runner, payloads []Payload, maxAttempts int, by string) (created, reset int, err error) {
	for _, pl := range payloads {
		_, isNew, wasReset, err := r.SubmitOrReset(ctx, aijobs.NewJob{Kind: JobKind, Queue: aijobs.QueueIndex, Payload: pl,
			MaxAttempts: maxAttempts, DedupeKey: DedupeKey(pl), CreatedBy: by})
		if err != nil {
			return created, reset, err
		}
		if isNew {
			created++
		}
		if wasReset {
			reset++
		}
	}
	return created, reset, nil
}
