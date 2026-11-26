// Package webui implements the server-rendered web UI (Go html/template,
// minimal vanilla JavaScript and CSS).
//
// The web UI never reads the database or queue itself: it gets all data from
// the REST API over HTTP, so the API stays independent of the UI (D-14).
package webui

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:embed templates static
var assets embed.FS

// apiTimeout bounds each call from the web UI to the REST API.
const apiTimeout = 2 * time.Second

// Server renders the web UI pages.
type Server struct {
	logger     *slog.Logger
	apiBaseURL string
	client     *http.Client
	pages      map[string]*template.Template
}

// New parses the embedded templates and returns a Server that talks to the
// REST API at apiBaseURL.
func New(logger *slog.Logger, apiBaseURL string, client *http.Client) (*Server, error) {
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	return &Server{
		logger:     logger,
		apiBaseURL: strings.TrimRight(apiBaseURL, "/"),
		client:     client,
		pages:      pages,
	}, nil
}

// parsePages parses each page template together with the shared layout, so
// pages can define the same block names without clashing.
func parsePages() (map[string]*template.Template, error) {
	pageFiles, err := fs.Glob(assets, "templates/pages/*.html")
	if err != nil {
		return nil, fmt.Errorf("listing page templates: %w", err)
	}
	pages := make(map[string]*template.Template, len(pageFiles))
	for _, file := range pageFiles {
		name := strings.TrimSuffix(strings.TrimPrefix(file, "templates/pages/"), ".html")
		tmpl, err := template.ParseFS(assets, "templates/layout.html", file)
		if err != nil {
			return nil, fmt.Errorf("parsing template %s: %w", file, err)
		}
		pages[name] = tmpl
	}
	return pages, nil
}

// Routes returns the web UI's HTTP handler.
func (s *Server) Routes() http.Handler {
	static, err := fs.Sub(assets, "static")
	if err != nil {
		// The static directory is embedded at build time, so this cannot fail at run time.
		panic(fmt.Sprintf("webui: static assets missing: %v", err))
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)

	r.Get("/", s.handleIndex)
	r.Get("/healthz", handleHealthz)
	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServerFS(static)))
	return r
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

type indexData struct {
	APIStatus string
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	if err := s.checkAPIHealth(r.Context()); err != nil {
		s.logger.Warn("API health check failed", "error", err)
		status = "unreachable"
	}
	s.render(w, r, "index", indexData{APIStatus: status})
}

// checkAPIHealth calls the REST API's public health endpoint.
func (s *Server) checkAPIHealth(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiBaseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("API returned status %d", resp.StatusCode)
	}
	return nil
}

// render executes a page into a buffer first, so a template error produces a
// clean 500 response instead of a half-written page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, data any) {
	tmpl, ok := s.pages[page]
	if !ok {
		s.logger.Error("unknown page template", "page", page)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		s.logger.Error("rendering page failed", "page", page,
			"request_id", middleware.GetReqID(r.Context()), "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := buf.WriteTo(w); err != nil {
		s.logger.Warn("writing page failed", "page", page, "error", err)
	}
}
