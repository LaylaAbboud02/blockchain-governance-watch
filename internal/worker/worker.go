// Package worker processes crawl tasks: it loads the crawl URL from
// PostgreSQL, fetches it through the site's fetcher, extracts a document with
// the site adapter and records the outcome (T3-1, T3-3, T3-4).
//
// Processing is at-least-once and idempotent: a duplicate or concurrent run
// finds the row already done or failed and writes nothing (D-25). Outcomes
// map to the queue like this (D-24, D-37):
//
//	success                   -> done (document or listing page, links, discovered URLs); task completes
//	304 to a conditional req. -> done, unchanged: fetch metadata, no version, discovery from the latest link set
//	                             (plain-HTTP sites only: browser sites are never fetched conditionally, D-80)
//	unusable 304              -> one unconditional no-cache request; a second 304 fails the URL
//	permanent failure         -> failed (with the fetch if a response arrived); SkipRetry, task archived
//	                             (includes an explicit robots.txt Disallow: no request is sent)
//	retryable, attempts left  -> last_error recorded; error returned, Asynq retries with backoff
//	                             (includes robots.txt unavailable and a busy rate limit, honoring their delay)
//	Retry-After over 6 hours  -> failed (with the fetch); SkipRetry, task archived (never retried early)
//	retryable, final attempt  -> failed (with the fetch if a response arrived); error returned, task archived
//	database error            -> nothing marked; error returned, Asynq retries (never treated as permanent)
//	site stopped (D-51, D-52) -> nothing sent; queued -> pending; task completes (no retry used, never archived);
//	                             the dispatcher claims the row again once a person resumes the site
//
// A task acts only on a queued row. A pending row belongs to the dispatcher
// (it was parked by a stop, or is about to be claimed); a task that finds
// one does nothing, so a leftover task never fetches a parked URL (D-52).
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Store is the part of *store.Store the worker uses.
type Store interface {
	GetCrawlURL(ctx context.Context, id int64) (store.CrawlURL, error)
	LatestRepresentation(ctx context.Context, pageURL string) (store.Representation, bool, error)
	CompleteCrawlURL(ctx context.Context, o store.Outcome) (store.Completion, error)
	Fail(ctx context.Context, id int64, reason string) (bool, error)
	RecordAttemptError(ctx context.Context, id int64, reason string) error
	ActiveSiteStop(ctx context.Context, site string) (store.SiteStop, bool, error)
	ParkCrawlURL(ctx context.Context, id int64) (bool, error)
}

// Fetcher is the part of *fetch.Fetcher the worker uses.
type Fetcher interface {
	FetchWith(ctx context.Context, site sites.Site, rawURL string, o fetch.FetchOptions) (*fetch.Result, error)
}

// Attempt describes the current run of a task in Asynq's terms: Asynq runs a
// task at most MaxRetry+1 times, and the run with Retried == MaxRetry is the last.
type Attempt struct {
	Retried  int // retries before this run (asynq.GetRetryCount)
	MaxRetry int // asynq.GetMaxRetry
}

// Number is the 1-based attempt number.
func (a Attempt) Number() int { return a.Retried + 1 }

// Max is the total number of attempts allowed.
func (a Attempt) Max() int { return a.MaxRetry + 1 }

// Last reports whether Asynq archives the task if this run returns an error.
func (a Attempt) Last() bool { return a.Retried >= a.MaxRetry }

// attemptFromContext reads Asynq's retry counters. Outside Asynq (no
// counters) a run is treated as the last one, so nothing is retried forever.
func attemptFromContext(ctx context.Context) Attempt {
	retried, ok1 := asynq.GetRetryCount(ctx)
	maxRetry, ok2 := asynq.GetMaxRetry(ctx)
	if !ok1 || !ok2 {
		return Attempt{}
	}
	return Attempt{Retried: retried, MaxRetry: maxRetry}
}

// Handler processes crawl tasks. It is safe for concurrent use.
type Handler struct {
	store    Store
	registry *sites.Registry
	fetcher  Fetcher
	logger   *slog.Logger
	attempt  func(context.Context) Attempt
}

// NewHandler returns a crawl task handler. registry must be the production
// registry in the services; tests pass registries with local test sites.
func NewHandler(st Store, registry *sites.Registry, fetcher Fetcher, logger *slog.Logger) *Handler {
	return &Handler{store: st, registry: registry, fetcher: fetcher, logger: logger, attempt: attemptFromContext}
}

// ProcessTask implements asynq.Handler.
func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	id, err := queue.ParseTask(t)
	if err != nil {
		h.logger.Error("discarding malformed crawl task", "error", err)
		return fmt.Errorf("%v: %w", err, asynq.SkipRetry)
	}
	a := h.attempt(ctx)
	log := h.logger.With("crawl_url_id", id, "attempt", a.Number(), "max_attempts", a.Max())

	cu, err := h.store.GetCrawlURL(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		log.Warn("crawl URL no longer exists; nothing to do")
		return nil
	}
	if err != nil {
		return fmt.Errorf("loading crawl URL %d: %w", id, err)
	}
	log = log.With("url", cu.URL, "site", cu.Site)
	if cu.State == store.StateDone || cu.State == store.StateFailed {
		log.Info("crawl URL already finished; duplicate task ignored", "state", cu.State)
		return nil
	}
	if cu.State != store.StateQueued {
		log.Info("crawl URL is not queued (waiting for the dispatcher); task ignored", "state", cu.State)
		return nil
	}

	site, ok := h.registry.Lookup(cu.Site)
	if !ok {
		return h.failWithoutFetch(ctx, log, cu.ID, fmt.Sprintf("unknown site %q", cu.Site))
	}
	// Checked before any robots.txt or rate-limit work; the fetcher checks
	// again immediately before each request.
	stop, stopped, err := h.store.ActiveSiteStop(ctx, cu.Site)
	if err != nil {
		return fmt.Errorf("checking the stop of site %q: %w", cu.Site, err)
	}
	if stopped {
		return h.park(ctx, log, cu.ID, fmt.Sprintf("%s (%s)", stop.Reason, stop.Kind))
	}

	// Incremental crawls validate against the page's latest successful fetch
	// from any crawl run, if it has validators and is a usable
	// representation (a document page needs a version) (D-48). Not for
	// browser sites (D-80): their HTML is a shell whose validators say
	// nothing about the data its scripts load, so every page is rendered
	// again and the content hash of the extracted document decides whether
	// a new version is stored.
	var rep *store.Representation
	listing := site.IsListing != nil && site.IsListing(cu.URL)
	if cu.Mode == store.ModeIncremental && site.Method != sites.FetchBrowser {
		r, ok, err := h.store.LatestRepresentation(ctx, cu.URL)
		if err != nil {
			return fmt.Errorf("loading the stored representation of %s: %w", cu.URL, err)
		}
		// A removed page (D-73) is requested unconditionally: only its
		// current response may restore it.
		if ok && !r.Removed && (listing || r.HasVersion) && (r.ETag != "" || r.LastModified != "") {
			rep = &r
		}
	}
	opts := fetch.FetchOptions{}
	if rep != nil {
		opts.Conditional = fetch.Conditional{ETag: rep.ETag, LastModified: rep.LastModified}
	}
	return h.fetchAndRecord(ctx, log, site, cu, a, listing, rep, opts, false)
}

// fetchAndRecord fetches the page (robots.txt and the rate limit apply to
// every request, recovery requests included) and records the outcome.
// recovering is true for the unconditional request after an unusable 304.
func (h *Handler) fetchAndRecord(ctx context.Context, log *slog.Logger, site sites.Site, cu store.CrawlURL, a Attempt,
	listing bool, rep *store.Representation, opts fetch.FetchOptions, recovering bool) error {
	start := time.Now()
	opts.CrawlID = cu.CrawlID // scopes the browser's script cache (D-84)
	res, err := h.fetcher.FetchWith(ctx, site, cu.URL, opts)
	if err != nil {
		var fe *fetch.Error
		if !errors.As(err, &fe) {
			return fmt.Errorf("fetching %s: %w", cu.URL, err)
		}
		if fe.Browser != nil {
			// A failed render is accounted for too (D-84).
			log = log.With(browserAttrs(fe.Browser)...)
		}
		if fe.Kind == fetch.KindStopped {
			// Stopped before the request, or by its response (D-51).
			return h.park(ctx, log, cu.ID, err.Error())
		}
		if !fe.Retryable {
			// Including an explicit robots.txt Disallow: nothing was sent.
			return h.failWithoutFetch(ctx, log, cu.ID, err.Error())
		}
		// Including robots.txt unavailable and the rate limit being busy:
		// nothing was sent, and the retry waits at least fe.RetryAfter (D-45).
		return h.retryOrGiveUp(ctx, log, cu.ID, a, nil, err.Error(), fe.RetryAfter)
	}
	log = log.With("status", res.StatusCode, "final_url", res.FinalURL, "fetch_ms", time.Since(start).Milliseconds(),
		"conditional", res.Conditional)
	if res.Browser != nil {
		log = log.With(browserAttrs(res.Browser)...)
	}

	switch res.Outcome {
	case fetch.OK:
		found, children, err := discoverLinks(site, cu, res)
		if err != nil {
			return h.completeFailed(ctx, log, cu.ID, res, "invalid page: "+err.Error(), true)
		}
		out := store.Outcome{CrawlURLID: cu.ID, Fetch: toFetch(res), Links: found, Children: children}
		if listing {
			// Links only: no document version (D-44).
			out.Listing = true
		} else {
			doc, err := site.Extract(res.RequestedURL, res.Body)
			if err != nil {
				// The page was fetched but is not a valid document (T4-5).
				return h.completeFailed(ctx, log, cu.ID, res, "invalid document: "+err.Error(), true)
			}
			out.Document = &doc
		}
		return h.completeOK(ctx, log, out)
	case fetch.NotModified:
		if res.Conditional && rep != nil {
			err := h.completeNotModified(ctx, log, site, cu, listing, rep, res)
			if !errors.Is(err, store.ErrNoRepresentation) {
				return err
			}
		}
		// A 304 with nothing usable to compare against: an unconditional
		// request, or a representation that is no longer valid. Never mark
		// it done; fetch once more, unconditionally and bypassing caches.
		if recovering {
			return h.completeFailed(ctx, log, cu.ID, res,
				"HTTP 304 without a usable stored version, even after an unconditional request", true)
		}
		log.Warn("unexpected HTTP 304; fetching again unconditionally")
		return h.fetchAndRecord(ctx, log, site, cu, a, listing, nil, fetch.FetchOptions{NoCache: true}, true)
	case fetch.Permanent:
		return h.completeFailed(ctx, log, cu.ID, res, res.Reason, true)
	case fetch.Retryable:
		return h.retryOrGiveUp(ctx, log, cu.ID, a, res, res.Reason, res.RetryAfter)
	default:
		return fmt.Errorf("unexpected fetch outcome %q", res.Outcome)
	}
}

// completeNotModified records a 304 to a conditional request: the fetch
// metadata, no new version, and discovery from the page's latest link set
// (D-48). It returns store.ErrNoRepresentation if that representation is no
// longer valid; nothing is written then.
func (h *Handler) completeNotModified(ctx context.Context, log *slog.Logger, site sites.Site, cu store.CrawlURL,
	listing bool, rep *store.Representation, res *fetch.Result) error {
	f := toFetch(res)
	// A 304 may omit validators; it confirms the ones that were sent.
	if f.ETag == "" {
		f.ETag = rep.ETag
	}
	if f.LastModified == "" {
		f.LastModified = rep.LastModified
	}
	c, err := h.store.CompleteCrawlURL(ctx, store.Outcome{
		CrawlURLID:  cu.ID,
		Fetch:       f,
		NotModified: &store.NotModified{RepresentationFetchID: rep.FetchID, Listing: listing},
		Links:       rep.Links,
		Children:    children(site, cu, rep.Links),
	})
	if errors.Is(err, store.ErrNoRepresentation) {
		return err
	}
	if err != nil {
		return fmt.Errorf("storing crawl URL %d: %w", cu.ID, err)
	}
	if c.Result == store.ResultAlreadyTerminal {
		log.Info("crawl URL finished by another run; nothing written")
		return nil
	}
	log.Info("crawl URL done", "result", c.Result, "page_id", c.PageID, "version", c.Version,
		"links", c.LinksStored, "children_added", c.ChildrenAdded,
		"children_too_deep", c.ChildrenTooDeep, "children_over_limit", c.ChildrenOverLimit, "restored", c.Restored)
	return nil
}

// browserAttrs is the accounting of a browser page, rendered or failed
// (D-84): the network releases counted for it, and its resource requests
// answered live or from the script cache. Diagnostic only: the limiter's
// counter and the pilot stage stay the authoritative request count.
func browserAttrs(b *fetch.BrowserStats) []any {
	return []any{"releases", b.Releases, "live_resources", b.Live, "cache_hits", b.CacheHits, "resource_limit", b.Limit,
		"scripts_stored", b.Stored, "scripts_not_storable", b.NotStorable, "script_cache_control", b.ScriptCacheControl}
}

func toFetch(r *fetch.Result) store.Fetch {
	return store.Fetch{
		StatusCode:   r.StatusCode,
		FetchedAt:    r.FetchedAt,
		ContentType:  r.ContentType,
		ETag:         r.ETag,
		LastModified: r.LastModified,
		Body:         r.Body,
		InitialBody:  r.InitialBody,
	}
}

// discoverLinks returns the page's links to store and the discovered URLs to
// add to the crawl (D-42). Only internal links the site adapter follows, and
// that belong to the site (the domain limit, T2-8), become children; depth
// and page limits are applied by the store. Sites without a link extractor
// discover nothing.
func discoverLinks(site sites.Site, cu store.CrawlURL, res *fetch.Result) ([]store.Link, []store.Child, error) {
	if site.Links == nil {
		return nil, nil, nil
	}
	found, err := site.Links(res.RequestedURL, res.FinalURL, res.Body)
	if err != nil {
		return nil, nil, err
	}
	out := make([]store.Link, 0, len(found))
	for _, l := range found {
		out = append(out, store.Link{TargetURL: l.URL, Text: l.Text, Internal: l.Internal, Follow: int(l.Follow)})
	}
	return out, children(site, cu, out), nil
}

// children returns the crawl URLs to add for a page's links: followed
// internal links on the site's own origin, one level deeper, or at the same
// depth for pagination. Used for fetched pages and for 304s alike.
func children(site sites.Site, cu store.CrawlURL, links []store.Link) []store.Child {
	var out []store.Child
	for _, l := range links {
		follow := sites.FollowKind(l.Follow)
		if follow == sites.RecordOnly || !l.Internal {
			continue
		}
		norm, err := site.CheckURL(l.TargetURL)
		if err != nil || !site.PageInScope(norm) {
			continue // not on the site's origin or outside its scope (D-76): recorded, never crawled
		}
		depth := cu.Depth + 1
		if follow == sites.FollowSameDepth {
			depth = cu.Depth
		}
		out = append(out, store.Child{URL: norm, Depth: depth})
	}
	return out
}

func (h *Handler) completeOK(ctx context.Context, log *slog.Logger, o store.Outcome) error {
	c, err := h.store.CompleteCrawlURL(ctx, o)
	if err != nil {
		return fmt.Errorf("storing crawl URL %d: %w", o.CrawlURLID, err)
	}
	if c.Result == store.ResultAlreadyTerminal {
		log.Info("crawl URL finished by another run; nothing written")
		return nil
	}
	log.Info("crawl URL done", "result", c.Result, "page_id", c.PageID, "version", c.Version,
		"links", c.LinksStored, "children_added", c.ChildrenAdded,
		"children_too_deep", c.ChildrenTooDeep, "children_over_limit", c.ChildrenOverLimit, "restored", c.Restored)
	return nil
}

// completeFailed stores the response as the failed fetch and marks the row
// failed. permanent selects SkipRetry; otherwise this is the final attempt
// and a plain error lets Asynq archive the exhausted task.
func (h *Handler) completeFailed(ctx context.Context, log *slog.Logger, id int64, res *fetch.Result, reason string, permanent bool) error {
	c, err := h.store.CompleteCrawlURL(ctx, store.Outcome{CrawlURLID: id, Fetch: toFetch(res), FailureReason: reason,
		Redirected: res.FinalURL != res.RequestedURL})
	if err != nil {
		return fmt.Errorf("storing failed crawl URL %d: %w", id, err)
	}
	if c.Result == store.ResultAlreadyTerminal {
		log.Info("crawl URL finished by another run; nothing written")
		return nil
	}
	log.Warn("crawl URL failed", "reason", reason, "permanent", permanent, "page_removed", c.Removed)
	if permanent {
		return fmt.Errorf("%s: %w", reason, asynq.SkipRetry)
	}
	return errors.New(reason)
}

// failWithoutFetch marks the row failed when no response was received, and
// archives the task immediately.
func (h *Handler) failWithoutFetch(ctx context.Context, log *slog.Logger, id int64, reason string) error {
	changed, err := h.store.Fail(ctx, id, reason)
	if err != nil {
		return fmt.Errorf("failing crawl URL %d: %w", id, err)
	}
	if !changed {
		log.Info("crawl URL finished by another run; nothing written")
		return nil
	}
	log.Warn("crawl URL failed", "reason", reason, "permanent", true)
	return fmt.Errorf("%s: %w", reason, asynq.SkipRetry)
}

// park moves a crawl URL of a stopped site back to pending and completes the
// task: no retry is used and nothing is archived, and the dispatcher creates a
// new task once the site is resumed (D-52). A row that is no longer queued
// is left as it is.
func (h *Handler) park(ctx context.Context, log *slog.Logger, id int64, reason string) error {
	changed, err := h.store.ParkCrawlURL(ctx, id)
	if err != nil {
		return fmt.Errorf("parking crawl URL %d: %w", id, err)
	}
	if !changed {
		log.Info("crawl URL no longer queued; nothing to park")
		return nil
	}
	log.Warn("site stopped; crawl URL waits for the site to be resumed", "reason", reason)
	return nil
}

// retryOrGiveUp handles a retryable failure. res is nil when no response arrived.
func (h *Handler) retryOrGiveUp(ctx context.Context, log *slog.Logger, id int64, a Attempt, res *fetch.Result, reason string, retryAfter time.Duration) error {
	if retryAfter > queue.MaxRetryAfter {
		// Retrying sooner would ignore the server; waiting longer is not
		// scheduled. Fail explicitly and archive the task (D-39).
		tooLong := fmt.Sprintf("%s: server asked to retry after %s (Retry-After), longer than the %s the crawler waits; not retried",
			reason, retryAfter.Round(time.Second), queue.MaxRetryAfter)
		if res != nil {
			return h.completeFailed(ctx, log, id, res, tooLong, true)
		}
		return h.failWithoutFetch(ctx, log, id, tooLong)
	}
	if a.Last() {
		final := fmt.Sprintf("gave up after %d attempts: %s", a.Number(), reason)
		if res != nil {
			return h.completeFailed(ctx, log, id, res, final, false)
		}
		changed, err := h.store.Fail(ctx, id, final)
		if err != nil {
			return fmt.Errorf("failing crawl URL %d: %w", id, err)
		}
		if !changed {
			log.Info("crawl URL finished by another run; nothing written")
			return nil
		}
		log.Warn("crawl URL failed", "reason", final, "permanent", false)
		return errors.New(final)
	}

	if err := h.store.RecordAttemptError(ctx, id, reason); err != nil {
		// The retry still happens; only the diagnostic is lost.
		log.Error("recording attempt error", "error", err)
	}
	log.Info("crawl URL attempt failed; will retry", "reason", reason, "retry_after", retryAfter)
	err := errors.New(reason)
	if retryAfter > 0 {
		return &queue.RetryAfterError{Err: err, After: retryAfter}
	}
	return err
}
