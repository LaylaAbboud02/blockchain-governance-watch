package webui

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

// maxCredentialLength matches the API's limit (D-65).
const maxCredentialLength = 256

// loginReasons are the fixed messages the login page can show; the query
// parameter selects one, so no text from the URL is ever displayed.
var loginReasons = map[string]string{
	"expired":    "Your session has expired. Please log in again.",
	"logged_out": "You have been logged out.",
	"revoked":    "The API no longer accepts your credentials. Please log in again.",
}

type loginData struct {
	Token    string
	Next     string
	User     string
	Notice   string
	Error    string
	Setup    bool
	Insecure bool
}

// safeNext returns next if it is a path of this site (not another origin,
// not the login page), otherwise "/".
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, "\\") || strings.HasPrefix(next, "/login") || strings.HasPrefix(next, "/live/") {
		return "/"
	}
	return next
}

// loginPage is GET /login.
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if _, ok := s.sessions.get(c.Value); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	d := loginData{Next: safeNext(r.URL.Query().Get("next")), Notice: loginReasons[r.URL.Query().Get("reason")]}
	// Without credentials, GET /me answers 401 when the API's accounts are
	// set up and 503 auth_not_configured when they are not.
	if err := s.api.get(r.Context(), nil, "/me", nil, nil); isAPIError(err, http.StatusServiceUnavailable, "auth_not_configured") {
		d.Setup = true
	} else if errors.Is(err, errAPIUnavailable) {
		d.Error = "The REST API is not reachable right now, so logging in will fail. Check that the api service is running."
	}
	s.showLogin(w, r, http.StatusOK, d)
}

// showLogin renders the login form with a fresh CSRF token pair.
func (s *Server) showLogin(w http.ResponseWriter, r *http.Request, status int, d loginData) {
	nonce, token, err := s.login.issue(s.sessions.now())
	if err != nil {
		s.logger.Error("creating a login token failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	s.setCookie(w, loginCookieName, nonce, "/login", loginTokenMaxAge)
	d.Token = token
	d.Insecure = !s.loginAllowed(r)
	s.render(w, r, status, "login", "Log in", "", d)
}

// loginSubmit is POST /login: the credentials are checked by the API
// (GET /me), which also gives the role.
func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		s.showLogin(w, r, http.StatusBadRequest, loginData{Next: "/", Error: "The form could not be read."})
		return
	}
	user, password := r.PostFormValue("username"), r.PostFormValue("password")
	d := loginData{Next: safeNext(r.PostFormValue("next")), User: user}
	nonce := ""
	if c, err := r.Cookie(loginCookieName); err == nil {
		nonce = c.Value
	}
	if !s.login.valid(nonce, r.PostFormValue("csrf"), s.sessions.now()) {
		s.logger.Warn("login refused: CSRF token missing or invalid")
		d.Error = "The login form expired. Please try again."
		s.showLogin(w, r, http.StatusForbidden, d)
		return
	}
	if !s.loginAllowed(r) {
		s.logger.Warn("login refused: plain HTTP on a non-loopback host")
		d.Error = "Logins over plain HTTP are accepted only on localhost. Serve the web UI over HTTPS and set WEB_COOKIE_SECURE=true."
		s.showLogin(w, r, http.StatusForbidden, d)
		return
	}
	if user == "" || password == "" || len(user) > maxCredentialLength || len(password) > maxCredentialLength ||
		!utf8.ValidString(user) || !utf8.ValidString(password) {
		d.Error = "Enter your user name and password."
		s.showLogin(w, r, http.StatusBadRequest, d)
		return
	}
	var m me
	err := s.api.get(r.Context(), &credentials{User: user, Password: password}, "/me", nil, &m)
	switch {
	case isAPIError(err, http.StatusUnauthorized, ""):
		// The user name is not logged: people sometimes type a password there.
		s.logger.Info("login failed: invalid credentials")
		d.Error = "Invalid user name or password."
		s.showLogin(w, r, http.StatusUnauthorized, d)
		return
	case isAPIError(err, http.StatusServiceUnavailable, "auth_not_configured"):
		d.Setup = true
		s.showLogin(w, r, http.StatusServiceUnavailable, d)
		return
	case err != nil:
		s.logger.Warn("login failed: API call failed", "error", err)
		d.Error = "The REST API is not reachable right now. Please try again shortly."
		s.showLogin(w, r, http.StatusBadGateway, d)
		return
	case m.Role != RoleAdmin && m.Role != RoleViewer:
		s.logger.Error("login failed: unknown role from the API", "role", m.Role)
		d.Error = "The API returned an unknown role."
		s.showLogin(w, r, http.StatusBadGateway, d)
		return
	}
	// A login always starts a new session with a new ID; a session this
	// browser already had ends, so no old ID stays valid.
	if c, err := r.Cookie(sessionCookieName); err == nil {
		s.sessions.destroy(c.Value)
	}
	sess, err := s.sessions.create(m.User, password, m.Role)
	if err != nil {
		s.logger.Error("creating a session failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	s.logger.Info("login", "user", m.User, "role", m.Role)
	s.clearCookie(w, loginCookieName, "/login")
	// The cookie lives as long as the session's absolute limit; the server
	// enforces the idle timeout.
	s.setCookie(w, sessionCookieName, sess.ID, "/", s.sessions.maxAge)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}

// logout is POST /logout: the session is deleted on the server.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	sess := sessionFrom(r)
	s.sessions.destroy(sess.ID)
	s.clearCookie(w, sessionCookieName, "/")
	s.logger.Info("logout", "user", sess.User)
	http.Redirect(w, r, "/login?reason=logged_out", http.StatusSeeOther)
}
