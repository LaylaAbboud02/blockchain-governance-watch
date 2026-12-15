// Package api implements the REST API (Milestone 6): authenticated crawl,
// raw page, document, version, search and dead-letter endpoints, and the
// public health check. Its contract is the embedded OpenAPI document
// (openapi.json), served at GET /openapi.json.
//
// The API reuses the crawler's packages instead of duplicating them: crawl
// submission is internal/submit, the dead-letter queue internal/dlq, and
// every read is a query of internal/store. It never fetches a website.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dlq"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Store is the part of *store.Store the API uses.
type Store interface {
	Ping(ctx context.Context) error
	GetBacklog(ctx context.Context) (store.Backlog, error)

	CreateCrawlWithURLs(ctx context.Context, site string, urls []string, opts store.CrawlOptions) (int64, []int64, error)
	ActiveSiteStop(ctx context.Context, site string) (store.SiteStop, bool, error)
	ListCrawls(ctx context.Context, limit, offset int) ([]store.CrawlSummary, int, error)
	GetCrawlSummary(ctx context.Context, crawlID int64) (store.CrawlSummary, error)
	CrawlErrors(ctx context.Context, crawlID int64, limit, offset int) ([]store.CrawlURLError, int, error)

	GetFetch(ctx context.Context, pageID, fetchID int64) (store.StoredFetch, error)
	ListDocuments(ctx context.Context, f store.DocumentFilter, limit, offset int) ([]store.DocumentVersion, int, error)
	GetDocument(ctx context.Context, pageID int64, version int) (store.DocumentVersion, error)
	ListVersions(ctx context.Context, pageID int64, limit, offset int) ([]store.DocumentVersion, int, error)
	Search(ctx context.Context, q store.SearchQuery) ([]store.SearchHit, int, error)

	GetCrawlURL(ctx context.Context, id int64) (store.CrawlURL, error)
	RequeueFailed(ctx context.Context, id int64) (store.Requeued, error)
}

// Inspector is the part of *asynq.Inspector the API uses: queue and worker
// statistics, the dead-letter listing and admin retry.
type Inspector interface {
	dlq.Inspector
	dlq.RetryInspector
	Servers() ([]*asynq.ServerInfo, error)
}

// Deps are the API's dependencies.
type Deps struct {
	Logger    *slog.Logger
	Store     Store
	Inspector Inspector
	Enqueuer  dlq.Enqueuer
	// RedisPing checks that Redis answers (health check).
	RedisPing func(ctx context.Context) error
	// Registry is the code-defined site list (production.Registry).
	Registry *sites.Registry
	Accounts Accounts
	// MaxRetry and TaskTimeouts configure tasks created by an admin retry,
	// as the dispatcher creates them (CRAWL_MAX_RETRY, queue.NewTaskTimeouts).
	MaxRetry     int
	TaskTimeouts queue.TaskTimeouts
	// AI submits and reads search and ask jobs (nil: those routes answer 503).
	AI         AIJobs
	AISettings AISettings
	// Graph reads the knowledge graph (nil: the graph endpoints answer 503).
	Graph GraphReader
}

type server struct {
	Deps
}

// NewRouter returns the API's HTTP handler.
func NewRouter(d Deps) http.Handler {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	d.AISettings = d.AISettings.withDefaults()
	s := &server{Deps: d}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusNotFound, "not_found", "no such endpoint")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed for this endpoint")
	})

	// Public: the only route without authentication (T5-2).
	r.Get("/health", s.health)

	viewer := r.With(d.Accounts.require(RoleViewer))
	admin := r.With(d.Accounts.require(RoleAdmin))

	viewer.Get("/openapi.json", serveOpenAPI)
	viewer.Get("/me", s.getMe)
	viewer.Get("/sites", s.listSites)

	admin.Post("/crawls", s.createCrawl)
	viewer.Get("/crawls", s.listCrawls)
	viewer.Get("/crawls/{id}", s.getCrawl)
	viewer.Get("/crawls/{id}/errors", s.listCrawlErrors)

	viewer.Get("/pages/{id}/raw", s.getRawPage)

	viewer.Get("/documents", s.listDocuments)
	viewer.Get("/documents/{id}", s.getDocument)
	viewer.Get("/documents/{id}/versions", s.listVersions)
	viewer.Get("/documents/{id}/versions/{version}", s.getVersion)

	viewer.Get("/search", s.search)
	viewer.Get("/search/hybrid", s.searchHybrid)
	viewer.Get("/search/hybrid/{id}", s.getSearchJob)
	viewer.Post("/ask", s.ask)
	viewer.Get("/ask/{id}", s.getAsk)
	viewer.Get("/ask/{id}/events", s.askEvents)
	viewer.Get("/graph/nodes", s.findGraphNodes)
	viewer.Get("/graph/nodes/{id}/neighbors", s.graphNeighbors)

	admin.Get("/dlq", s.listDLQ)
	admin.Post("/dlq/{id}/retry", s.retryDLQ)
	return r
}

// securityHeaders makes every response data only: never sniffed, framed or
// run as a document in the API's origin, and not cached.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// errorBody is every error response.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		// The status is already sent; the client sees a truncated body.
		slog.Default().Error("writing JSON response failed", "path", r.URL.Path,
			"request_id", middleware.GetReqID(r.Context()), "error", err)
	}
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeJSON(w, r, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// internalError logs err and answers 500 without its details.
func (s *server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.Logger.Error("request failed", "method", r.Method, "path", r.URL.Path,
		"request_id", middleware.GetReqID(r.Context()), "error", err)
	writeError(w, r, http.StatusInternalServerError, "internal_error", "internal error; see the API log")
}

// notFoundOr answers 404 for store.ErrNotFound and 500 otherwise.
func (s *server) notFoundOr(w http.ResponseWriter, r *http.Request, err error, what string) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "not_found", what+" not found")
		return
	}
	s.internalError(w, r, err)
}

func badRequest(w http.ResponseWriter, r *http.Request, message string) {
	writeError(w, r, http.StatusBadRequest, "invalid_request", message)
}

// Pagination: page is 1-based; page_size is 1..MaxPageSize.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
	// maxPage keeps offsets small enough for any query.
	maxPage = 100000
)

type pagination struct {
	Page, PageSize int
}

func (p pagination) limit() int  { return p.PageSize }
func (p pagination) offset() int { return (p.Page - 1) * p.PageSize }

// pageMeta is the pagination part of every listing.
type pageMeta struct {
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Total    int `json:"total"`
}

func (p pagination) meta(total int) pageMeta {
	return pageMeta{Page: p.Page, PageSize: p.PageSize, Total: total}
}

// parsePagination reads the page and page_size query parameters.
func parsePagination(r *http.Request) (pagination, error) {
	p := pagination{Page: 1, PageSize: DefaultPageSize}
	q := r.URL.Query()
	if v := q.Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPage {
			return p, fmt.Errorf("page must be a whole number from 1 to %d", maxPage)
		}
		p.Page = n
	}
	if v := q.Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxPageSize {
			return p, fmt.Errorf("page_size must be a whole number from 1 to %d", MaxPageSize)
		}
		p.PageSize = n
	}
	return p, nil
}

// pathID reads a positive integer path parameter.
func pathID(r *http.Request, name string) (int64, error) {
	v := chi.URLParam(r, name)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s %q must be a positive whole number", name, v)
	}
	return n, nil
}

// siteFilter reads the optional site query parameter; it must name a
// registered site.
func (s *server) siteFilter(r *http.Request) (string, error) {
	site := r.URL.Query().Get("site")
	if site == "" {
		return "", nil
	}
	if _, ok := s.Registry.Lookup(site); !ok {
		return "", fmt.Errorf("unknown site %q", site)
	}
	return site, nil
}
