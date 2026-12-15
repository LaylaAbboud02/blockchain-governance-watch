package index

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The changed-page demonstration (D-105) indexes, extracts and answers over
// the local benchmark site's synthetic demo pages (internal/benchsite demo
// mode), never over the production corpus. Its site is added only through
// EnableDemoSite, and only when all three conditions hold:
//
//  1. AI_DEMO_SITE=bench-fixtures (the explicit flag);
//  2. BGW_DATA_ENV starts with "bgw-demo" (the demonstration's own Compose
//     project and data environment, scripts/demo/changed-page.env);
//  3. the database holds no page of a production site.
//
// Any failed condition is an error naming it, never a silent fallback. While
// enabled, the demo site REPLACES the production sites as the default, and
// condition 3 is checked again every time the sites are listed, so synthetic
// content can never be mixed into a database with real pages.
const (
	DemoSite      = "bench-fixtures"
	DemoEnvPrefix = "bgw-demo"
)

var demoEnabled atomic.Bool

// EnableDemoSite reads AI_DEMO_SITE and BGW_DATA_ENV through getenv. With
// AI_DEMO_SITE unset it changes nothing and returns false.
func EnableDemoSite(ctx context.Context, pool *pgxpool.Pool, getenv func(string) string) (bool, error) {
	site := strings.TrimSpace(getenv("AI_DEMO_SITE"))
	if site == "" {
		return false, nil
	}
	if site != DemoSite {
		return false, fmt.Errorf("AI_DEMO_SITE=%q: the only demonstration site is %s", site, DemoSite)
	}
	if env := getenv("BGW_DATA_ENV"); !strings.HasPrefix(env, DemoEnvPrefix) {
		return false, fmt.Errorf("AI_DEMO_SITE is set but BGW_DATA_ENV=%q does not start with %s: the demonstration runs only in its own data environment", env, DemoEnvPrefix)
	}
	if err := checkDemoDatabase(ctx, pool); err != nil {
		return false, err
	}
	demoEnabled.Store(true)
	return true, nil
}

// DemoSiteEnabled reports whether EnableDemoSite enabled the demo site.
func DemoSiteEnabled() bool { return demoEnabled.Load() }

// DisableDemoSite turns the demo site off again (tests).
func DisableDemoSite() { demoEnabled.Store(false) }

// ErrProductionPages is returned when the demo site is enabled on a
// database that holds pages of a production site.
var ErrProductionPages = errors.New("the database holds pages of a production site: the demonstration site is refused here")

func checkDemoDatabase(ctx context.Context, pool *pgxpool.Pool) error {
	var real bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pages WHERE site = ANY($1))`, Sites).Scan(&real); err != nil {
		return fmt.Errorf("checking the database for production pages: %w", err)
	}
	if real {
		return ErrProductionPages
	}
	return nil
}

// DefaultSites are the sites indexed, extracted and searched when none is
// given: the production sites, or only the demo site while it is enabled
// (after checking the database again).
func DefaultSites(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	if !demoEnabled.Load() {
		return Sites, nil
	}
	if err := checkDemoDatabase(ctx, pool); err != nil {
		return nil, err
	}
	return []string{DemoSite}, nil
}

// Indexed reports whether a site's pages are indexed and extracted: a
// production site, or the demo site while it is enabled.
func Indexed(site string) bool {
	return isProductionSite(site) || demoEnabled.Load() && site == DemoSite
}
