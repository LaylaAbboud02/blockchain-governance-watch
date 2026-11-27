// Command crawlctl submits crawl runs and shows their progress, until the
// authenticated API's POST /crawls exists (D-28).
//
//	crawlctl submit [-mode full|incremental] [-max-pages N] [-max-depth N] URL [URL...]
//	                               start one crawl run with these seed URLs (one site)
//	crawlctl status CRAWL_ID       show a crawl run's status, limits and URL counts
//
// Without flags a crawl is a full crawl with its site's limits (bips.dev: 250
// pages, depth 1). An incremental crawl sends If-None-Match/If-Modified-Since
// from each page's latest successful fetch, and a 304 creates no new version.
//
// In Docker Compose (tools profile):
//
//	docker compose run --rm crawlctl submit http://fixture-server:8080/9/
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

const usage = `usage:
  crawlctl submit [-mode full|incremental] [-max-pages N] [-max-depth N] URL [URL...]
                                 start one crawl run with these seed URLs (one site);
                                 mode defaults to full; limits default to the site's
                                 (bips.dev: 250 pages, depth 1)
  crawlctl status CRAWL_ID       show a crawl run's status, limits and URL counts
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
	if len(args) < 2 || (args[0] != "submit" && args[0] != "status") ||
		(args[0] == "status" && len(args) != 2) {
		return errUsage
	}
	opts := submit.Defaults()
	if args[0] == "submit" {
		fs := flag.NewFlagSet("submit", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&opts.Mode, "mode", store.ModeFull, "full, or incremental (conditional requests)")
		fs.IntVar(&opts.MaxPages, "max-pages", submit.SiteDefault, "most crawl URLs in the run, seeds included")
		fs.IntVar(&opts.MaxDepth, "max-depth", submit.SiteDefault, "deepest link level to follow; seeds are 0")
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if fs.NArg() == 0 {
			return errUsage
		}
		args = append(args[:1], fs.Args()...)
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
	case "submit":
		registry, err := production.Registry()
		if err != nil {
			return err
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
		fmt.Fprintf(&b, "  mode %s  max pages %d  max depth %d\n", sum.Options.Mode, sum.Options.MaxPages, sum.Options.MaxDepth)
		states := make([]string, 0, len(sum.States))
		for s := range sum.States {
			states = append(states, s)
		}
		slices.Sort(states)
		for _, s := range states {
			fmt.Fprintf(&b, "  %-8s %d\n", s, sum.States[s])
		}
		_, err = io.WriteString(out, b.String())
		return err
	}
}
