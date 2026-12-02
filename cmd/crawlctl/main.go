// Command crawlctl submits crawl runs and shows their progress, until the
// authenticated API's POST /crawls exists (D-28).
//
//	crawlctl submit [-mode full|incremental] [-recheck-known] [-max-pages N] [-max-depth N] URL [URL...]
//	                               start one crawl run with these seed URLs (one site)
//	crawlctl status CRAWL_ID       show a crawl run's status, limits and URL counts
//	crawlctl stop-site -reason TEXT SITE
//	                               stop every request to a site, from every worker (D-51)
//	crawlctl resume-site -note TEXT SITE
//	                               resume a stopped site (D-53); only a person does this
//	crawlctl dlq list [-page N] [-page-size N]
//	                               list the dead-letter queue (archived crawl tasks) with
//	                               their PostgreSQL state; read-only
//	crawlctl dlq retry CRAWL_URL_ID
//	                               retry one failed crawl URL of a local site from the
//	                               dead-letter queue (D-58); real sites are refused
//
// Without flags a crawl is a full crawl with its site's limits (bips.dev: 250
// pages, depth 1). An incremental crawl sends If-None-Match/If-Modified-Since
// from each page's latest successful fetch, and a 304 creates no new version.
//
// In Docker Compose (tools profile):
//
//	docker compose run --rm crawlctl submit http://fixture-server:8080/
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dlq"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/export"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

const usage = `usage:
  crawlctl submit [-mode full|incremental] [-recheck-known] [-max-pages N] [-max-depth N] URL [URL...]
                                 start one crawl run with these seed URLs (one site);
                                 mode defaults to full; limits default to the site's
                                 (bips.dev: 250 pages, depth 1)
  crawlctl status CRAWL_ID       show a crawl run's status, limits and URL counts,
                                 and its site's stop if it has one
  crawlctl stop-site -reason TEXT SITE
                                 stop every request to SITE (for example bips) from every
                                 worker; its crawl URLs wait until it is resumed
  crawlctl resume-site -note TEXT SITE
                                 resume a stopped site after the cause is understood;
                                 robots.txt is fetched again before any page
  crawlctl pilot-set -budget N -stage TEXT SITE URL [URL...]
                                 configure a pilot stage of a pilot-only plain-HTTP site
                                 (Site C, D-77): at most N requests in total, only to
                                 robots.txt and these URLs; refused if a stage already exists
  crawlctl pilot-set -scope -budget N -stage TEXT SITE
                                 configure a scope-mode stage (D-78; the only mode for a
                                 browser site, Site B): at most N requests in total (at most
                                 robots.txt + the site's page limit x requests per page) to
                                 URLs inside the site's page scope and, for a browser site,
                                 its resource scope
  crawlctl pilot-status SITE     show the pilot stage: budget, requests released, URLs
  crawlctl pilot-clear -note TEXT SITE
                                 remove the pilot stage; the pilot-only site then sends
                                 nothing until a new stage is set
  crawlctl dlq list [-page N] [-page-size N]
                                 list the dead-letter queue: archived crawl tasks with
                                 URL, crawl, last error, attempts and PostgreSQL state,
                                 oldest first (page size 1-100, default 20); read-only
  crawlctl dlq retry CRAWL_URL_ID
                                 retry one archived crawl URL: only if its PostgreSQL row
                                 is failed and its site is local and not stopped; real
                                 sites (bips.dev) are always refused
  crawlctl export -out DIR [-per-site N] [-sites a,b,c] [-source-commit SHA]
                                 write the sample data export (DEL-3, D-86): N validated
                                 real documents per site (default 100) with version history,
                                 change classification, links and a manifest with SHA-256s;
                                 read-only (one REPEATABLE READ READ ONLY transaction);
                                 DIR must be new or empty and outside any Git repository;
                                 then verified as export-verify does. Private: scraped content
  crawlctl export-verify DIR     check an export offline (no database): file hashes, schema,
                                 recomputed content hashes, version history, counts, rules
`

// errUsage reports invalid arguments; main prints the usage text.
var errUsage = errors.New("invalid arguments")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "crawlctl:", err)
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, usage)
		}
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errUsage
	}
	opts := submit.Defaults()
	var text string // stop-site reason or resume-site note
	page, pageSize := 1, dlq.DefaultPageSize
	var retryID int64
	var budget int64
	var scope bool
	var exp exportFlags
	switch args[0] {
	case "export-verify":
		if len(args) != 2 {
			return fmt.Errorf("%w: export-verify needs one directory", errUsage)
		}
		return exportVerify(args[1], out)
	case "export":
		fs := flag.NewFlagSet("export", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&exp.out, "out", "", "new or empty directory outside any Git repository (required)")
		fs.IntVar(&exp.perSite, "per-site", export.DefaultPerSite, "documents per site")
		fs.StringVar(&exp.sites, "sites", "", "comma-separated site names; default: every real site")
		fs.StringVar(&exp.commit, "source-commit", "", "commit the exporter was built from, for the manifest")
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if fs.NArg() != 0 || strings.TrimSpace(exp.out) == "" || exp.perSite < 1 {
			return fmt.Errorf("%w: export needs -out DIR and -per-site >= 1", errUsage)
		}
	case "pilot-set", "pilot-status", "pilot-clear":
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		if args[0] == "pilot-set" {
			fs.Int64Var(&budget, "budget", 0, "most requests in the stage, robots.txt included")
			fs.StringVar(&text, "stage", "", "stage label and authorization (required)")
			fs.BoolVar(&scope, "scope", false, "full-crawl mode: any URL in the site's page scope, no URL list (D-78)")
		}
		if args[0] == "pilot-clear" {
			fs.StringVar(&text, "note", "", "why (required)")
		}
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		switch {
		case args[0] == "pilot-set" && (budget < 1 || strings.TrimSpace(text) == ""):
			return fmt.Errorf("%w: pilot-set needs -budget >= 1 and -stage", errUsage)
		case args[0] == "pilot-set" && scope && fs.NArg() != 1:
			return fmt.Errorf("%w: pilot-set -scope takes a site and no URLs", errUsage)
		case args[0] == "pilot-set" && !scope && fs.NArg() < 2:
			return fmt.Errorf("%w: pilot-set needs a site and at least one URL (or -scope)", errUsage)
		case args[0] != "pilot-set" && fs.NArg() != 1:
			return fmt.Errorf("%w: %s needs one site name", errUsage, args[0])
		case args[0] == "pilot-clear" && strings.TrimSpace(text) == "":
			return fmt.Errorf("%w: pilot-clear needs -note", errUsage)
		}
		return pilotCommand(context.Background(), args[0], fs.Args(), budget, scope, text, os.Getenv("REDIS_ADDR"), out)
	case "dlq":
		if args[1] == "retry" {
			if len(args) != 3 {
				return fmt.Errorf("%w: dlq retry needs one crawl URL ID", errUsage)
			}
			id, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil || id <= 0 {
				return fmt.Errorf("%w: invalid crawl URL ID %q", errUsage, args[2])
			}
			retryID = id
			break
		}
		if args[1] != "list" {
			return fmt.Errorf("%w: unknown dlq command %q", errUsage, args[1])
		}
		fs := flag.NewFlagSet("dlq list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.IntVar(&page, "page", 1, "page to show, from 1")
		fs.IntVar(&pageSize, "page-size", dlq.DefaultPageSize, "entries per page")
		if err := fs.Parse(args[2:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if fs.NArg() != 0 || page < 1 || pageSize < 1 || pageSize > dlq.MaxPageSize {
			return fmt.Errorf("%w: dlq list needs -page >= 1 and -page-size 1-%d", errUsage, dlq.MaxPageSize)
		}
	case "status":
		if len(args) != 2 {
			return errUsage
		}
	case "stop-site", "resume-site":
		name := map[string]string{"stop-site": "reason", "resume-site": "note"}[args[0]]
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&text, name, "", "why (required)")
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if fs.NArg() != 1 || strings.TrimSpace(text) == "" {
			return fmt.Errorf("%w: %s needs -%s and one site name", errUsage, args[0], name)
		}
		args = append(args[:1], fs.Args()...)
	case "submit":
		fs := flag.NewFlagSet("submit", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&opts.Mode, "mode", store.ModeFull, "full, or incremental (conditional requests)")
		fs.BoolVar(&opts.RecheckKnown, "recheck-known", false, "incremental only: also request every page the site already has a document for (D-73)")
		fs.IntVar(&opts.MaxPages, "max-pages", submit.SiteDefault, "most crawl URLs in the run, seeds included")
		fs.IntVar(&opts.MaxDepth, "max-depth", submit.SiteDefault, "deepest link level to follow; seeds are 0")
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if fs.NArg() == 0 {
			return errUsage
		}
		args = append(args[:1], fs.Args()...)
	default:
		return errUsage
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer pool.Close()
	st := store.New(pool)

	switch args[0] {
	case "export":
		return runExport(ctx, pool, exp, out)
	case "dlq":
		if retryID > 0 {
			return dlqRetry(ctx, cfg, st, retryID, out)
		}
		return dlqList(ctx, cfg.RedisAddr, st, page, pageSize, out)
	case "stop-site", "resume-site":
		return siteCommand(ctx, args[0], args[1], text, cfg.RedisAddr, st, out)
	case "submit":
		registry, err := production.Registry()
		if err != nil {
			return err
		}
		// A real site is never submitted without a crawler contact: the
		// workers would refuse every request to it (D-50, D-54).
		if site, _, err := submit.Validate(registry, args[1:]); err == nil && site.NeedsContact() &&
			strings.TrimSpace(cfg.CrawlerContact) == "" {
			return fmt.Errorf("%w: site %q", sites.ErrContactRequired, site.Name)
		}
		crawlID, ids, site, co, err := submit.Crawl(ctx, st, registry, args[1:], opts)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "crawl %d (%s) started for site %s with %d seed URL(s), max %d pages, max depth %d\n",
			crawlID, co.Mode, site.Name, len(ids), co.MaxPages, co.MaxDepth)
		return err
	default: // status
		crawlID, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || crawlID <= 0 {
			return fmt.Errorf("invalid crawl ID %q", args[1])
		}
		sum, err := st.GetCrawlSummary(ctx, crawlID)
		if err != nil {
			return err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "crawl %d  site %s  status %s  created %s\n", sum.ID, sum.Site, sum.Status, sum.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"))
		fmt.Fprintf(&b, "  mode %s  max pages %d  max depth %d  recheck known %v\n", sum.Options.Mode, sum.Options.MaxPages, sum.Options.MaxDepth, sum.Options.RecheckKnown)
		states := make([]string, 0, len(sum.States))
		for s := range sum.States {
			states = append(states, s)
		}
		slices.Sort(states)
		for _, s := range states {
			fmt.Fprintf(&b, "  %-8s %d\n", s, sum.States[s])
		}
		stop, stopped, err := st.ActiveSiteStop(ctx, sum.Site)
		if err != nil {
			return err
		}
		if stopped {
			writeStop(&b, stop)
			if sum.States[store.StatePending] > 0 {
				b.WriteString("  pending URLs wait until the site is resumed (crawlctl resume-site)\n")
			}
		}
		_, err = io.WriteString(out, b.String())
		return err
	}
}

// exportFlags are the export command's options.
type exportFlags struct {
	out, sites, commit string
	perSite            int
}

// runExport writes the sample data export and verifies what was written.
// It only reads the database (export.Build uses a read-only transaction).
func runExport(ctx context.Context, pool *pgxpool.Pool, f exportFlags, out io.Writer) error {
	registry, err := production.Registry()
	if err != nil {
		return err
	}
	opts := export.Options{Registry: registry, PerSite: f.perSite, SourceCommit: strings.TrimSpace(f.commit)}
	for _, name := range strings.Split(f.sites, ",") {
		if name = strings.TrimSpace(name); name != "" {
			opts.Sites = append(opts.Sites, name)
		}
	}
	e, err := export.Build(ctx, pool, opts)
	if err != nil {
		return err
	}
	if err := export.Write(f.out, e); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "export written to %s (schema %d)\n", f.out, e.Manifest.SchemaVersion)
	for _, s := range e.Manifest.Sites {
		fmt.Fprintf(&b, "  %-12s %d of %d eligible (%d in the database, %d excluded), %d multi-version, %d reproducible from raw; %s sha256 %s\n",
			s.Site, s.Selected, s.Eligible, s.DocumentsInDatabase, len(s.Excluded), s.MultiVersion, s.ReproducibleFromRaw, s.File, s.SHA256)
	}
	fmt.Fprintf(&b, "  version changes: %v; excluded by rule: %v\n", e.Manifest.Totals.Changes, e.Manifest.Totals.ExcludedByRule)
	fmt.Fprintf(&b, "  %s\n", export.Notice)
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	return exportVerify(f.out, out)
}

// exportVerify checks an export directory offline.
func exportVerify(dir string, out io.Writer) error {
	rep, err := export.Verify(dir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(rep.Sites))
	for name := range rep.Sites {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprintf("%s %d", name, rep.Sites[name])
	}
	_, err = fmt.Fprintf(out, "export verified: %d documents (%s), %d versions, version changes %v\n",
		rep.Documents, strings.Join(parts, ", "), rep.Versions, rep.Changes)
	return err
}

func writeStop(b *strings.Builder, s store.SiteStop) {
	fmt.Fprintf(b, "  SITE STOPPED since %s (%s): %s\n", s.StoppedAt.UTC().Format("2006-01-02T15:04:05Z"), s.Kind, s.Reason)
	if s.URL != "" {
		fmt.Fprintf(b, "    triggered by %s (HTTP %d)\n", s.URL, s.StatusCode)
	}
	keys := make([]string, 0, len(s.Evidence))
	for k := range s.Evidence {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "    %s: %s\n", k, s.Evidence[k])
	}
}

// dlqList prints one page of the dead-letter queue. It only reads Asynq
// (through its inspector) and PostgreSQL.
func dlqList(ctx context.Context, redisAddr string, st *store.Store, page, pageSize int, out io.Writer) error {
	if redisAddr == "" {
		return errors.New("REDIS_ADDR is required")
	}
	insp := asynq.NewInspector(asynq.RedisClientOpt{Addr: redisAddr, DB: queue.RedisDB})
	defer func() { _ = insp.Close() }()
	p, err := dlq.List(ctx, insp, st, page, pageSize)
	if err != nil {
		return err
	}
	return dlq.Write(out, p)
}

// dlqRetry retries one dead-letter entry (D-58). Every attempt is logged to
// stderr as one JSON line: the retry, or why it was refused or failed. The
// line holds IDs, the site, the URL and error text, never configuration
// values or credentials. It is not a durable audit history.
func dlqRetry(ctx context.Context, cfg config.Config, st *store.Store, id int64, out io.Writer) (err error) {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "crawlctl", "action", "dlq retry")
	defer func() {
		if err != nil {
			logger.Warn("admin retry not done", "crawl_url_id", id, "refused", errors.Is(err, dlq.ErrNotEligible), "error", err.Error())
		}
	}()
	if cfg.RedisAddr == "" {
		return errors.New("REDIS_ADDR is required")
	}
	registry, err := production.Registry()
	if err != nil {
		return err
	}
	redisOpt := asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB}
	insp := asynq.NewInspector(redisOpt)
	defer func() { _ = insp.Close() }()
	client := asynq.NewClient(redisOpt)
	defer func() { _ = client.Close() }()
	r, err := dlq.Retry(ctx, insp, client, st, dlq.RetryOptions{
		Registry: registry, MaxRetry: cfg.CrawlMaxRetry,
		TaskTimeouts: queue.NewTaskTimeouts(cfg.FetchTimeout, cfg.RenderTimeout),
	}, id)
	if err != nil {
		return err
	}
	logger.Info("admin retry", "crawl_url_id", r.CrawlURLID, "crawl_id", r.CrawlID, "site", r.Site, "url", r.URL,
		"archived_attempts", r.Attempts, "archived_error", r.ArchivedError, "previous_error", r.PreviousError)
	_, err = fmt.Fprintf(out, "crawl URL %d queued again with a fresh task (up to %d attempts)\n"+
		"  url             %s\n"+
		"  crawl           %d (site %s), running again until this URL finishes\n"+
		"  archived after  %d attempt(s): %s\n",
		r.CrawlURLID, cfg.CrawlMaxRetry+1, r.URL, r.CrawlID, r.Site, r.Attempts, cmp.Or(r.ArchivedError, "(none)"))
	return err
}

// siteCommand stops or resumes a site by name.
func siteCommand(ctx context.Context, cmd, name, text, redisAddr string, st *store.Store, out io.Writer) error {
	registry, err := production.Registry()
	if err != nil {
		return err
	}
	site, ok := registry.Lookup(name)
	if !ok {
		return fmt.Errorf("unknown site %q", name)
	}
	if redisAddr == "" {
		return errors.New("REDIS_ADDR is required")
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, DB: queue.RedisDB})
	defer func() { _ = rdb.Close() }()
	stops := sitestop.New(st, rdb, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var b strings.Builder
	if cmd == "stop-site" {
		stop, created, err := stops.Stop(ctx, site.Name, text)
		if err != nil {
			return err
		}
		if !created {
			b.WriteString("site was already stopped; its existing stop is kept:\n")
		} else {
			fmt.Fprintf(&b, "site %s stopped\n", site.Name)
		}
		writeStop(&b, stop)
	} else {
		if err := stops.Resume(ctx, site, text); err != nil {
			return err
		}
		fmt.Fprintf(&b, "site %s resumed; its waiting crawl URLs are queued again by the dispatcher\n", site.Name)
	}
	_, err = io.WriteString(out, b.String())
	return err
}

// pilotCommand configures, shows or clears the pilot stage of a pilot-only
// site (D-77). pilot-set validates every URL with the site's checks (origin,
// live-fetch gate, page scope), adds the site's robots.txt URL (it counts
// against the budget too) and refuses a budget below the number of URLs;
// it never replaces an existing stage.
func pilotCommand(ctx context.Context, cmd string, args []string, budget int64, scope bool, text, redisAddr string, out io.Writer) error {
	registry, err := production.Registry()
	if err != nil {
		return err
	}
	site, ok := registry.Lookup(args[0])
	if !ok {
		return fmt.Errorf("unknown site %q", args[0])
	}
	if !site.PilotOnly {
		return fmt.Errorf("site %q is not pilot-only; pilot stages apply only to pilot-only sites", site.Name)
	}
	if redisAddr == "" {
		return errors.New("REDIS_ADDR is required")
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, DB: queue.RedisDB})
	defer func() { _ = rdb.Close() }()
	limiter := ratelimit.New(rdb, 0)

	switch {
	case cmd == "pilot-set" && scope:
		// Full-crawl mode (D-78): the fetcher's page-scope (and, for a
		// browser site, resource-scope) checks decide which URLs; the budget
		// bounds the whole crawl: robots.txt plus, per page, the page and,
		// for a browser site, its render request limit (D-80).
		if limit := site.MaxCrawlRequests(); budget > limit {
			return fmt.Errorf("budget %d exceeds the site's page limit %d x %d request(s) per page plus robots.txt (%d)",
				budget, site.Limits.MaxPages, site.PageRequests(), limit)
		}
		if err := limiter.SetPilotScope(ctx, site.Host, budget, text); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "full-crawl stage set for %s: budget %d request(s) to URLs inside the site's page scope\n", site.Name, budget)
		return err
	case cmd == "pilot-set" && site.Method == sites.FetchBrowser:
		// A rendered page loads scripts and data files that a URL list
		// would have to name in advance; browser sites use scope mode only.
		return fmt.Errorf("site %q is rendered in a browser: use pilot-set -scope with a budget", site.Name)
	case cmd == "pilot-set":
		urls := []string{site.RobotsURL()}
		for _, raw := range args[1:] {
			norm, err := site.CheckPage(raw)
			if err != nil {
				return err
			}
			if !slices.Contains(urls, norm) {
				urls = append(urls, norm)
			}
		}
		if budget < int64(len(urls)) {
			return fmt.Errorf("budget %d is below the %d authorized requests (robots.txt and %d URL(s))", budget, len(urls), len(urls)-1)
		}
		if err := limiter.SetPilot(ctx, site.Host, budget, text, urls); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "pilot stage set for %s: budget %d request(s), %d authorized URL(s) incl. robots.txt\n", site.Name, budget, len(urls))
		return err
	case cmd == "pilot-clear":
		if err := limiter.ClearPilot(ctx, site.Host); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "pilot stage cleared for %s (%s); it sends nothing until a new stage is set\n", site.Name, text)
		return err
	default:
		p, ok, err := limiter.Pilot(ctx, site.Host)
		if err != nil {
			return err
		}
		if !ok {
			_, err = fmt.Fprintf(out, "no pilot stage for %s: every request is refused\n", site.Name)
			return err
		}
		slices.Sort(p.URLs)
		if p.Mode == ratelimit.PilotModeScope {
			_, err = fmt.Fprintf(out, "pilot stage %q for %s (scope mode): %d of %d request(s) released\n", p.Stage, site.Name, p.Released, p.Budget)
			return err
		}
		_, err = fmt.Fprintf(out, "pilot stage %q for %s: %d of %d request(s) released\n  %s\n", p.Stage, site.Name, p.Released, p.Budget, strings.Join(p.URLs, "\n  "))
		return err
	}
}
