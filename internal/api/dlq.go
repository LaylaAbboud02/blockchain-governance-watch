package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dlq"
)

// dlqResponse is the body of GET /dlq (API-7): one page of the dead-letter
// queue, the archived tasks of both crawl queues joined with PostgreSQL
// (D-57; plain-HTTP tasks first, then browser tasks, each oldest first).
type dlqResponse struct {
	pageMeta
	Items []dlqEntry `json:"items"`
}

type dlqEntry struct {
	Queue      string `json:"queue"`
	TaskID     string `json:"task_id"`
	CrawlURLID int64  `json:"crawl_url_id"` // 0 if the task is unreadable
	// Attempts is the number of runs the task had, out of MaxAttempts.
	Attempts    int        `json:"attempts"`
	MaxAttempts int        `json:"max_attempts"`
	LastError   string     `json:"last_error"`
	ArchivedAt  *time.Time `json:"archived_at"`
	// Status is how the PostgreSQL row relates to the archived task
	// (consistent, awaiting-reconciliation, stale-task, unexpected-state,
	// missing-row, unreadable-task); Note explains any other than
	// consistent. Only consistent entries can be retried, and only for
	// local sites (D-58).
	Status string       `json:"status"`
	Note   string       `json:"note,omitempty"`
	Row    *dlqCrawlURL `json:"crawl_url"`
}

type dlqCrawlURL struct {
	CrawlID   int64  `json:"crawl_id"`
	Site      string `json:"site"`
	URL       string `json:"url"`
	State     string `json:"state"`
	LastError string `json:"last_error"`
}

// listDLQ is GET /dlq (API-7, admin). Read-only, with internal/dlq.
func (s *server) listDLQ(w http.ResponseWriter, r *http.Request) {
	p, err := parsePagination(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	pg, err := dlq.List(r.Context(), s.Inspector, s.Store, p.Page, p.PageSize)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := dlqResponse{pageMeta: p.meta(pg.Total), Items: make([]dlqEntry, len(pg.Entries))}
	for i, e := range pg.Entries {
		d := dlqEntry{Queue: e.Queue, TaskID: e.TaskID, CrawlURLID: e.CrawlURLID, Attempts: e.Attempts(),
			MaxAttempts: e.MaxAttempts(), LastError: e.LastErr, Status: string(e.Status), Note: e.Note}
		if !e.LastFailedAt.IsZero() {
			t := e.LastFailedAt
			d.ArchivedAt = &t
		}
		if e.Row != nil {
			d.Row = &dlqCrawlURL{CrawlID: e.Row.CrawlID, Site: e.Row.Site, URL: e.Row.URL, State: e.Row.State, LastError: e.Row.LastError}
		}
		resp.Items[i] = d
	}
	writeJSON(w, r, http.StatusOK, resp)
}

// retryResponse is the body of a successful POST /dlq/{id}/retry.
type retryResponse struct {
	CrawlURLID    int64  `json:"crawl_url_id"`
	CrawlID       int64  `json:"crawl_id"`
	URL           string `json:"url"`
	Site          string `json:"site"`
	State         string `json:"state"` // always "queued"
	Attempts      int    `json:"archived_attempts"`
	ArchivedError string `json:"archived_error"`
	PreviousError string `json:"previous_error"`
}

// retryDLQ is POST /dlq/{id}/retry (API-7, admin): the admin retry of
// crawlctl (dlq.Retry, D-58) for one crawl URL ID. Every eligibility rule
// applies unchanged; in particular every real site, bips.dev included, is
// refused (409) and nothing is changed. Each attempt is logged with the
// admin's user name (not a durable audit history, as in D-58).
func (s *server) retryDLQ(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	log := s.Logger.With("action", "dlq retry", "user", principalName(r), "crawl_url_id", id)
	res, err := dlq.Retry(r.Context(), s.Inspector, s.Enqueuer, s.Store,
		dlq.RetryOptions{Registry: s.Registry, MaxRetry: s.MaxRetry, TaskTimeouts: s.TaskTimeouts}, id)
	switch {
	case errors.Is(err, dlq.ErrNotEligible):
		log.Warn("admin retry not done", "refused", true, "error", err.Error())
		writeError(w, r, http.StatusConflict, "not_eligible", err.Error())
		return
	case err != nil && res.CrawlURLID != 0:
		// The PostgreSQL step was done; the queue step was not. The
		// dispatcher's reconciliation recovers it (D-58).
		log.Error("admin retry incomplete", "refused", false, "error", err.Error())
		writeError(w, r, http.StatusInternalServerError, "retry_incomplete",
			"the crawl URL was reset in PostgreSQL but not enqueued; the dispatcher's reconciliation enqueues it (see the API log)")
		return
	case err != nil:
		log.Error("admin retry not done", "refused", false, "error", err.Error())
		writeError(w, r, http.StatusInternalServerError, "internal_error", "internal error; see the API log")
		return
	}
	log.Info("admin retry", "crawl_id", res.CrawlID, "site", res.Site, "url", res.URL,
		"archived_attempts", res.Attempts, "archived_error", res.ArchivedError, "previous_error", res.PreviousError)
	writeJSON(w, r, http.StatusOK, retryResponse{CrawlURLID: res.CrawlURLID, CrawlID: res.CrawlID, URL: res.URL,
		Site: res.Site, State: "queued", Attempts: res.Attempts, ArchivedError: res.ArchivedError, PreviousError: res.PreviousError})
}
