package webui

import (
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sessions (D-69). The browser holds only an opaque random session ID in
// an HttpOnly cookie; the API credentials stay in this process's memory.
// The store is bounded (least recently used sessions are evicted first),
// sessions expire after an idle period and an absolute lifetime, and a
// restart of the web service logs everyone out.
const (
	DefaultSessionIdle    = 30 * time.Minute
	DefaultSessionMaxAge  = 8 * time.Hour
	DefaultMaxSessions    = 1000
	sessionIDBytes        = 32
	loginNonceBytes       = 32
	loginTokenMaxAge      = time.Hour
	sessionCookieName     = "bgw_session"
	loginCookieName       = "bgw_login"
	maxFlashMessageLength = 500
)

// Role is the API role of a logged-in user.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleViewer Role = "viewer"
)

// session is one logged-in user. user and password are the API
// credentials, forwarded as HTTP Basic on every API call; they are never
// written to a cookie, a page, a URL or a log.
type session struct {
	id       string
	user     string
	password string
	role     Role
	csrf     string
	created  time.Time
	lastSeen time.Time
	flash    *flash
	lruEntry *list.Element
}

// flash is a one-time message shown on the next page.
type flash struct {
	Kind    string // "success" or "error"
	Message string
}

// sessionView is a copy of a session for one request.
type sessionView struct {
	ID       string
	User     string
	Password string
	Role     Role
	CSRF     string
}

func (v sessionView) IsAdmin() bool { return v.Role == RoleAdmin }

// sessionStore is the in-memory session store.
type sessionStore struct {
	mu     sync.Mutex
	byID   map[string]*session
	lru    *list.List // front = most recently used
	idle   time.Duration
	maxAge time.Duration
	max    int
	now    func() time.Time
}

func newSessionStore(idle, maxAge time.Duration, max int, now func() time.Time) *sessionStore {
	return &sessionStore{byID: map[string]*session{}, lru: list.New(), idle: idle, maxAge: maxAge, max: max, now: now}
}

// randomToken returns n random bytes, URL-safe base64.
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// create starts a session for user with a new random ID and CSRF token
// (a new ID at every login prevents session fixation).
func (s *sessionStore) create(user, password string, role Role) (sessionView, error) {
	id, err := randomToken(sessionIDBytes)
	if err != nil {
		return sessionView{}, err
	}
	csrf, err := randomToken(sessionIDBytes)
	if err != nil {
		return sessionView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for len(s.byID) >= s.max {
		s.removeLocked(s.lru.Back().Value.(*session))
	}
	sess := &session{id: id, user: user, password: password, role: role, csrf: csrf, created: now, lastSeen: now}
	sess.lruEntry = s.lru.PushFront(sess)
	s.byID[id] = sess
	return sess.view(), nil
}

// get returns the live session with this ID and marks it used. Expired
// sessions are removed and reported as missing.
func (s *sessionStore) get(id string) (sessionView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	if !ok {
		return sessionView{}, false
	}
	now := s.now()
	if now.Sub(sess.lastSeen) > s.idle || now.Sub(sess.created) > s.maxAge {
		s.removeLocked(sess)
		return sessionView{}, false
	}
	sess.lastSeen = now
	s.lru.MoveToFront(sess.lruEntry)
	return sess.view(), true
}

// destroy ends a session (logout, or the API no longer accepts its
// credentials).
func (s *sessionStore) destroy(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.byID[id]; ok {
		s.removeLocked(sess)
	}
}

func (s *sessionStore) removeLocked(sess *session) {
	delete(s.byID, sess.id)
	s.lru.Remove(sess.lruEntry)
	sess.password = ""
}

// setFlash stores a one-time message for the session's next page.
func (s *sessionStore) setFlash(id, kind, message string) {
	if len(message) > maxFlashMessageLength {
		message = message[:maxFlashMessageLength] + "…"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.byID[id]; ok {
		sess.flash = &flash{Kind: kind, Message: message}
	}
}

// popFlash returns and clears the session's message.
func (s *sessionStore) popFlash(id string) *flash {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	if !ok {
		return nil
	}
	f := sess.flash
	sess.flash = nil
	return f
}

func (s *sessionStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byID)
}

func (sess *session) view() sessionView {
	return sessionView{ID: sess.id, User: sess.user, Password: sess.password, Role: sess.role, CSRF: sess.csrf}
}

// validCSRF compares a submitted form token with the session's in
// constant time.
func validCSRF(sess sessionView, token string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(sess.CSRF), []byte(token)) == 1
}

// loginTokens protect the login form against CSRF without storing
// anything for anonymous visitors (so they cannot fill the session store):
// the login page sets a nonce in an HttpOnly cookie of that browser and
// puts HMAC(key, nonce) in the form; a login is accepted only when the
// form token matches the nonce sent by the same browser, and only within
// loginTokenMaxAge of its issue time, which is part of the signed nonce
// (enforced here, not only by the cookie's Max-Age). The key is random per
// process, so a restart invalidates every outstanding form.
type loginTokens struct {
	key []byte
}

func newLoginTokens() (*loginTokens, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &loginTokens{key: key}, nil
}

// issue returns a new nonce (for the cookie) issued at now, and its form
// token.
func (l *loginTokens) issue(now time.Time) (nonce, token string, err error) {
	random, err := randomToken(loginNonceBytes)
	if err != nil {
		return "", "", err
	}
	nonce = random + "." + strconv.FormatInt(now.Unix(), 10)
	return nonce, l.sign(nonce), nil
}

func (l *loginTokens) sign(nonce string) string {
	mac := hmac.New(sha256.New, l.key)
	mac.Write([]byte("login:" + nonce))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// valid reports whether token is the form token of nonce and the nonce
// was issued at most loginTokenMaxAge before now.
func (l *loginTokens) valid(nonce, token string, now time.Time) bool {
	if nonce == "" || token == "" || !hmac.Equal([]byte(l.sign(nonce)), []byte(token)) {
		return false
	}
	_, ts, ok := strings.Cut(nonce, ".")
	if !ok {
		return false
	}
	issued, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(issued, 0))
	return age >= -time.Minute && age <= loginTokenMaxAge
}
