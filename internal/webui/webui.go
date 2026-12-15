// Package webui implements the server-rendered web UI (Milestone 7): login
// with admin and viewer views, the live dashboard, admin crawl and
// dead-letter actions, search and the document viewer. Go html/template,
// a little vanilla JavaScript for polling, and CSS; no frontend library.
//
// The web UI is a backend-for-frontend (D-14, D-18, D-69): the browser
// talks only to it, and it calls the REST API server-side with the
// logged-in user's credentials, which it keeps in memory. It never reads
// the database or the queue itself, and the API enforces every role again.
package webui

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:embed templates static
var assets embed.FS

// Options configure a Server.
type Options struct {
	Logger     *slog.Logger
	APIBaseURL string
	// Client is the HTTP client for API calls; redirects are disabled on a
	// copy of it.
	Client *http.Client
	// CookieSecure declares HTTPS (WEB_COOKIE_SECURE): the session cookie
	// is Secure and logins are accepted from any host. Otherwise logins
	// are accepted only on a loopback host.
	CookieSecure bool
	// Session limits; zero values use the defaults.
	SessionIdle   time.Duration
	SessionMaxAge time.Duration
	MaxSessions   int
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time
}

// Server is the web UI.
type Server struct {
	logger       *slog.Logger
	api          *apiClient
	sessions     *sessionStore
	login        *loginTokens
	cookieSecure bool
	pages        map[string]*template.Template
}

// New parses the embedded templates and returns a Server.
func New(o Options) (*Server, error) {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SessionIdle == 0 {
		o.SessionIdle = DefaultSessionIdle
	}
	if o.SessionMaxAge == 0 {
		o.SessionMaxAge = DefaultSessionMaxAge
	}
	if o.MaxSessions == 0 {
		o.MaxSessions = DefaultMaxSessions
	}
	api, err := newAPIClient(o.APIBaseURL, o.Client)
	if err != nil {
		return nil, err
	}
	login, err := newLoginTokens()
	if err != nil {
		return nil, fmt.Errorf("creating the login token key: %w", err)
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	return &Server{
		logger:       o.Logger,
		api:          api,
		sessions:     newSessionStore(o.SessionIdle, o.SessionMaxAge, o.MaxSessions, o.Now),
		login:        login,
		cookieSecure: o.CookieSecure,
		pages:        pages,
	}, nil
}

// parsePages parses each page template together with the shared layout
// and partials, so pages can define the same block names without clashing.
func parsePages() (map[string]*template.Template, error) {
	pageFiles, err := fs.Glob(assets, "templates/pages/*.html")
	if err != nil {
		return nil, fmt.Errorf("listing page templates: %w", err)
	}
	pages := make(map[string]*template.Template, len(pageFiles))
	for _, file := range pageFiles {
		name := strings.TrimSuffix(strings.TrimPrefix(file, "templates/pages/"), ".html")
		tmpl, err := template.New(name).Funcs(templateFuncs).ParseFS(assets, "templates/layout.html", "templates/partials/*.html", file)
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
	r.Use(securityHeaders)
	// Refuses cross-origin state-changing requests (Sec-Fetch-Site /
	// Origin), in addition to the CSRF tokens of every form.
	r.Use(http.NewCrossOriginProtection().Handler)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusNotFound, "Page not found", "There is no page at this address.")
	})

	r.Get("/healthz", handleHealthz)
	r.Get("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServerFS(static)))
	r.Get("/login", s.loginPage)
	r.Post("/login", s.loginSubmit)

	r.Group(func(r chi.Router) {
		r.Use(s.requireSession)
		r.Post("/logout", s.logout)
		r.Get("/", s.dashboard)
		r.Get("/live/dashboard", s.dashboardLive)
		r.Get("/crawls/{id}", s.crawlPage)
		r.Get("/live/crawls/{id}", s.crawlLive)
		r.Get("/search", s.searchPage)
		r.Get("/ask", s.askPage)
		r.Post("/ask", s.askSubmit)
		r.Get("/ask/{id}", s.askResultPage)
		r.Get("/ask/{id}/events", s.askEvents)
		r.Get("/graph", s.graphPage)
		r.Get("/graph/nodes/{id}", s.graphNodePage)
		r.Get("/documents/{id}", s.documentPage)
		r.Get("/documents/{id}/versions/{version}", s.documentPage)
		r.Get("/pages/{id}/raw", s.rawPage)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAdmin)
			r.Post("/crawls", s.createCrawl)
			r.Get("/dlq", s.dlqPage)
			r.Post("/dlq/{id}/retry", s.retryDLQ)
		})
	})
	return r
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

// securityHeaders: scripts, styles and images only from this origin (no
// inline script, nothing loaded from scraped content or a CDN), forms post
// only here, no framing, and private pages are not cached.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; "+
			"connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

type sessionKey struct{}

// sessionFrom returns the request's session (set by requireSession).
func sessionFrom(r *http.Request) sessionView {
	v, _ := r.Context().Value(sessionKey{}).(sessionView)
	return v
}

// requireSession lets a request through only with a live session. Pages
// redirect to the login page; polling endpoints answer 401, so the page's
// script can say that the session expired.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sess sessionView
		ok := false
		if c, err := r.Cookie(sessionCookieName); err == nil {
			sess, ok = s.sessions.get(c.Value)
		}
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/live/") {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("session expired\n"))
				return
			}
			if _, err := r.Cookie(sessionCookieName); err == nil {
				s.clearCookie(w, sessionCookieName, "/")
				http.Redirect(w, r, "/login?reason=expired", http.StatusSeeOther)
				return
			}
			target := "/login"
			if r.Method == http.MethodGet && r.URL.Path != "/" {
				target += "?next=" + urlQueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess)))
	})
}

// requireAdmin refuses viewers (403); the API refuses them too.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sessionFrom(r).IsAdmin() {
			s.logger.Warn("viewer refused on an admin page", "user", sessionFrom(r).User, "method", r.Method, "path", r.URL.Path)
			s.renderError(w, r, http.StatusForbidden, "Admins only", "This action needs the admin role. You are logged in as a viewer.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkCSRF validates the form token of a state-changing request.
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if !validCSRF(sessionFrom(r), r.PostFormValue("csrf")) {
		s.logger.Warn("CSRF token missing or invalid", "method", r.Method, "path", r.URL.Path)
		s.renderError(w, r, http.StatusForbidden, "Form expired", "The form could not be verified. Reload the page and try again.")
		return false
	}
	return true
}

// cred returns the session's API credentials.
func cred(r *http.Request) *credentials {
	sess := sessionFrom(r)
	return &credentials{User: sess.User, Password: sess.Password}
}

// page is the data of every page.
type page struct {
	Title   string
	Nav     string
	Session *sessionView
	Flash   *flash
	Data    any
}

// render executes a page into a buffer first, so a template error produces
// a clean 500 response instead of a half-written page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title, nav string, data any) {
	p := page{Title: title, Nav: nav, Data: data}
	if sess := sessionFrom(r); sess.ID != "" {
		p.Session = &sess
		p.Flash = s.sessions.popFlash(sess.ID)
	}
	s.execute(w, r, status, name, "layout", p)
}

// execute runs one template of a page.
func (s *Server) execute(w http.ResponseWriter, r *http.Request, status int, name, tmplName string, data any) {
	tmpl, ok := s.pages[name]
	if !ok {
		s.logger.Error("unknown page template", "page", name)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, tmplName, data); err != nil {
		s.logger.Error("rendering page failed", "page", name, "template", tmplName,
			"request_id", middleware.GetReqID(r.Context()), "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		s.logger.Warn("writing page failed", "page", name, "error", err)
	}
}

type errorData struct {
	Heading string
	Message string
	Setup   bool
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, heading, message string) {
	s.render(w, r, status, "error", heading, "", errorData{Heading: heading, Message: message})
}

// apiFailed answers a failed API call: an API that no longer accepts the
// session's credentials ends the session; missing API accounts show the
// setup message; other failures a clear error page. Details are logged,
// never shown.
func (s *Server) apiFailed(w http.ResponseWriter, r *http.Request, err error) {
	sess := sessionFrom(r)
	switch {
	case isAPIError(err, http.StatusUnauthorized, ""):
		s.logger.Warn("API refused the session's credentials; session ended", "user", sess.User)
		s.sessions.destroy(sess.ID)
		s.clearCookie(w, sessionCookieName, "/")
		http.Redirect(w, r, "/login?reason=revoked", http.StatusSeeOther)
	case isAPIError(err, http.StatusServiceUnavailable, "auth_not_configured"):
		s.render(w, r, http.StatusServiceUnavailable, "error", "Setup needed", "", errorData{Heading: "API accounts are not configured", Setup: true})
	case isAPIError(err, http.StatusForbidden, ""):
		s.renderError(w, r, http.StatusForbidden, "Not allowed", "The API refused this action for your role.")
	case isAPIError(err, http.StatusNotFound, ""):
		s.renderError(w, r, http.StatusNotFound, "Not found", "The API has no such item.")
	case errors.Is(err, errAPIUnavailable):
		s.logger.Warn("API call failed", "path", r.URL.Path, "request_id", middleware.GetReqID(r.Context()), "error", err)
		s.renderError(w, r, http.StatusBadGateway, "REST API unavailable", "The web UI could not reach the REST API. Check that the api service is running, then reload.")
	default:
		s.logger.Error("API call failed", "path", r.URL.Path, "request_id", middleware.GetReqID(r.Context()), "error", err)
		s.renderError(w, r, http.StatusBadGateway, "Something went wrong", "The REST API answered with an error. See the web service log.")
	}
}

// setCookie sets an HttpOnly, SameSite=Lax cookie (Secure over HTTPS).
func (s *Server) setCookie(w http.ResponseWriter, name, value, path string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
}

func (s *Server) clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, MaxAge: -1,
		HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
}

// loginAllowed: credentials may be sent only over HTTPS (CookieSecure) or
// to a loopback host, where they never cross a network.
func (s *Server) loginAllowed(r *http.Request) bool {
	return s.cookieSecure || isLoopbackHost(r.Host)
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
