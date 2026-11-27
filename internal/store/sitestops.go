package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Site stop kinds (D-51).
const (
	StopForbidden  = "forbidden"   // HTTP 403
	StopChallenge  = "challenge"   // a bot challenge or CAPTCHA
	StopAuth       = "auth"        // 401, 407, 511: a login or authentication wall
	StopLegal      = "legal"       // 451
	StopRetryAfter = "retry_after" // a Retry-After longer than the crawler waits
	StopThrottled  = "throttled"   // consecutive 429 / 5xx responses
	StopManual     = "manual"      // stopped by a person (crawlctl stop-site)
)

// SiteStop is a site-wide stop: no request is sent to the site while it is
// active (D-51).
type SiteStop struct {
	ID         int64
	Site       string
	Kind       string
	Reason     string
	URL        string // the request that triggered it; empty for a manual stop
	StatusCode int    // 0 for a manual stop
	Evidence   map[string]string
	StoppedAt  time.Time
}

// StopSite records an active stop for s.Site. If the site already has one,
// nothing is written and the existing stop is returned with created false:
// workers that detect a problem at the same time record exactly one stop.
func (s *Store) StopSite(ctx context.Context, stop SiteStop) (SiteStop, bool, error) {
	evidence, err := json.Marshal(stop.Evidence)
	if err != nil {
		return SiteStop{}, false, fmt.Errorf("encoding stop evidence: %w", err)
	}
	if stop.Evidence == nil {
		evidence = []byte("{}")
	}
	// The active stop may be resumed between a conflicting insert and the
	// lookup; try again then (bounded: resumes are manual).
	for range 3 {
		var id int64
		var at time.Time
		err := s.pool.QueryRow(ctx, `
			INSERT INTO site_stops (site, kind, reason, url, status_code, evidence)
			VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, 0), $6)
			ON CONFLICT (site) WHERE cleared_at IS NULL DO NOTHING
			RETURNING id, stopped_at`,
			stop.Site, stop.Kind, stop.Reason, stop.URL, stop.StatusCode, evidence,
		).Scan(&id, &at)
		if err == nil {
			stop.ID, stop.StoppedAt = id, at
			return stop, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return SiteStop{}, false, fmt.Errorf("recording the stop of site %q: %w", stop.Site, err)
		}
		active, ok, err := s.ActiveSiteStop(ctx, stop.Site)
		if err != nil {
			return SiteStop{}, false, err
		}
		if ok {
			return active, false, nil
		}
	}
	return SiteStop{}, false, fmt.Errorf("recording the stop of site %q: the active stop kept changing", stop.Site)
}

// ActiveSiteStop returns the site's active stop, if it has one.
func (s *Store) ActiveSiteStop(ctx context.Context, site string) (SiteStop, bool, error) {
	var st SiteStop
	var evidence []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, site, kind, reason, COALESCE(url, ''), COALESCE(status_code, 0), evidence, stopped_at
		FROM site_stops WHERE site = $1 AND cleared_at IS NULL`, site,
	).Scan(&st.ID, &st.Site, &st.Kind, &st.Reason, &st.URL, &st.StatusCode, &evidence, &st.StoppedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SiteStop{}, false, nil
	}
	if err != nil {
		return SiteStop{}, false, fmt.Errorf("checking for a stop of site %q: %w", site, err)
	}
	if err := json.Unmarshal(evidence, &st.Evidence); err != nil {
		return SiteStop{}, false, fmt.Errorf("decoding the stop evidence of site %q: %w", site, err)
	}
	return st, true, nil
}

// ClearSiteStop ends the site's active stop, keeping it as history with
// note. It returns false if the site had no active stop. Callers resume
// through sitestop.Stops.Resume, which clears the shared Redis state first
// (D-53).
func (s *Store) ClearSiteStop(ctx context.Context, site, note string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE site_stops SET cleared_at = now(), cleared_note = $2
		WHERE site = $1 AND cleared_at IS NULL`, site, note)
	if err != nil {
		return false, fmt.Errorf("clearing the stop of site %q: %w", site, err)
	}
	return tag.RowsAffected() == 1, nil
}

// ParkCrawlURL moves a queued crawl URL back to pending because its site is
// stopped (D-52). The dispatcher does not claim it again until the stop is
// cleared. It returns false if the row was not queued, which leaves it
// unchanged.
func (s *Store) ParkCrawlURL(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE crawl_urls SET state = 'pending', updated_at = now()
		WHERE id = $1 AND state = 'queued'`, id)
	if err != nil {
		return false, fmt.Errorf("parking crawl URL %d: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}
