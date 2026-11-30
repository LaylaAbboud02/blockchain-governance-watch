package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Authentication (O-5, D-65): HTTP Basic with two accounts configured in
// the environment, one admin and one viewer. Every route except GET /health
// needs one of them. Credentials are compared in constant time; passwords
// and Authorization headers are never logged. Basic credentials are sent on
// every request, so a deployment beyond the local machine needs HTTPS in
// front of the API.

// Role is what an account may do.
type Role int

// Roles. An admin can do everything a viewer can (T5-4).
const (
	RoleViewer Role = iota + 1
	RoleAdmin
)

func (r Role) String() string {
	switch r {
	case RoleViewer:
		return "viewer"
	case RoleAdmin:
		return "admin"
	}
	return "none"
}

// MinPasswordLength is the shortest accepted password.
const MinPasswordLength = 12

// maxCredentialLength bounds user names and passwords.
const maxCredentialLength = 256

// Credentials are the configured accounts (API_ADMIN_USER,
// API_ADMIN_PASSWORD, API_VIEWER_USER, API_VIEWER_PASSWORD).
type Credentials struct {
	AdminUser, AdminPassword   string
	ViewerUser, ViewerPassword string
}

// account holds digests only: comparing fixed-length SHA-256 digests in
// constant time reveals neither the length nor the content of a secret.
type account struct {
	user, password [sha256.Size]byte
	name           string // the user name, for logs
	role           Role
}

// Accounts authenticates requests. The zero value has no accounts and
// refuses every protected request with 503 (fail closed).
type Accounts struct {
	accounts []account
}

// ErrAuthNotConfigured means the accounts are missing or incomplete.
var ErrAuthNotConfigured = errors.New("API authentication is not configured")

// NewAccounts checks the credentials and returns the accounts. If they are
// incomplete or invalid it returns the zero Accounts (every protected route
// answers 503) and an error that names the problem but never a secret.
func NewAccounts(c Credentials) (Accounts, error) {
	var problems []string
	check := func(role, user, password string) {
		upper := strings.ToUpper(role)
		switch {
		case user == "":
			problems = append(problems, "API_"+upper+"_USER is not set")
		case len(user) > maxCredentialLength || !utf8.ValidString(user) || strings.ContainsAny(user, ":\x00") ||
			strings.TrimSpace(user) != user:
			problems = append(problems, fmt.Sprintf("API_%s_USER must be at most %d characters, without ':' or "+
				"surrounding spaces", upper, maxCredentialLength))
		}
		switch {
		case password == "":
			problems = append(problems, "API_"+upper+"_PASSWORD is not set")
		case len(password) < MinPasswordLength || len(password) > maxCredentialLength || !utf8.ValidString(password):
			problems = append(problems, fmt.Sprintf("API_%s_PASSWORD must be %d to %d characters",
				upper, MinPasswordLength, maxCredentialLength))
		}
	}
	check("admin", c.AdminUser, c.AdminPassword)
	check("viewer", c.ViewerUser, c.ViewerPassword)
	// Names that differ only in letter case would be one account to a
	// person (and to the web UI's login form): ambiguous, so refused.
	if c.AdminUser != "" && strings.EqualFold(c.AdminUser, c.ViewerUser) {
		problems = append(problems, "API_ADMIN_USER and API_VIEWER_USER must differ (ignoring letter case)")
	}
	if c.AdminPassword != "" && c.AdminPassword == c.ViewerPassword {
		problems = append(problems, "API_ADMIN_PASSWORD and API_VIEWER_PASSWORD must differ")
	}
	if len(problems) > 0 {
		return Accounts{}, fmt.Errorf("%w: %s", ErrAuthNotConfigured, strings.Join(problems, "; "))
	}
	return Accounts{accounts: []account{
		{user: sha256.Sum256([]byte(c.AdminUser)), password: sha256.Sum256([]byte(c.AdminPassword)), name: c.AdminUser, role: RoleAdmin},
		{user: sha256.Sum256([]byte(c.ViewerUser)), password: sha256.Sum256([]byte(c.ViewerPassword)), name: c.ViewerUser, role: RoleViewer},
	}}, nil
}

// Configured reports whether there are accounts.
func (a Accounts) Configured() bool { return len(a.accounts) > 0 }

// authenticate returns the account of a user name and password, comparing
// against every account in constant time.
func (a Accounts) authenticate(user, password string) (account, bool) {
	u, p := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
	var found account
	ok := 0
	for _, acc := range a.accounts {
		match := subtle.ConstantTimeCompare(u[:], acc.user[:]) & subtle.ConstantTimeCompare(p[:], acc.password[:])
		if match == 1 {
			found = acc
		}
		ok |= match
	}
	return found, ok == 1
}

// Principal is the authenticated caller of a request.
type Principal struct {
	User string
	Role Role
}

type principalKey struct{}

// PrincipalFrom returns the authenticated caller, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// realm is sent in the WWW-Authenticate challenge.
const realm = `Basic realm="blockchain-governance-watch", charset="UTF-8"`

// require returns middleware that lets a request through only with valid
// credentials of an account whose role is at least min:
//
//	accounts not configured            503 (fail closed)
//	no or invalid credentials          401 with a Basic challenge
//	valid credentials, role too low    403
func (a Accounts) require(min Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !a.Configured() {
				writeError(w, r, http.StatusServiceUnavailable, "auth_not_configured",
					"API authentication is not configured: set API_ADMIN_USER, API_ADMIN_PASSWORD, "+
						"API_VIEWER_USER and API_VIEWER_PASSWORD (see .env.example)")
				return
			}
			user, password, ok := r.BasicAuth()
			var acc account
			if ok {
				acc, ok = a.authenticate(user, password)
			}
			if !ok {
				w.Header().Set("WWW-Authenticate", realm)
				writeError(w, r, http.StatusUnauthorized, "unauthorized", "valid credentials are required (HTTP Basic)")
				return
			}
			if acc.role < min {
				writeError(w, r, http.StatusForbidden, "forbidden", fmt.Sprintf("this operation needs the %s role", min))
				return
			}
			ctx := context.WithValue(r.Context(), principalKey{}, Principal{User: acc.name, Role: acc.role})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
