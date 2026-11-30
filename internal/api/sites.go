package api

import (
	"net/http"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// meResponse is the authenticated caller (D-69): the web UI calls GET /me
// at login to check the credentials and learn the role, so the API stays
// the only place that validates accounts.
type meResponse struct {
	User string `json:"user"`
	Role string `json:"role"`
}

// getMe is GET /me (viewer; admins too).
func (s *server) getMe(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	writeJSON(w, r, http.StatusOK, meResponse{User: p.User, Role: p.Role.String()})
}

type siteInfo struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	// Local marks a local fixture site (a test or demo server, never a real
	// website).
	Local        bool   `json:"local"`
	FetchEnabled bool   `json:"fetch_enabled"`
	Method       string `json:"method"`
	// APICrawls is true when POST /crawls accepts this site: local fixture
	// sites with fetching enabled (D-68).
	APICrawls       bool      `json:"api_crawls"`
	DefaultMaxPages int       `json:"default_max_pages"`
	DefaultMaxDepth int       `json:"default_max_depth"`
	SiteStop        *siteStop `json:"site_stop"`
}

type sitesResponse struct {
	Items []siteInfo `json:"items"`
	// Limits of a crawl submission (internal/submit).
	MaxPages int `json:"max_pages"`
	MaxDepth int `json:"max_depth"`
	MaxURLs  int `json:"max_urls"`
}

// listSites is GET /sites (viewer, D-70): the registered sites in registry
// order with their active site stop (D-51), for the dashboard, the search
// site filter and the crawl form. Read only: it changes no gate.
func (s *server) listSites(w http.ResponseWriter, r *http.Request) {
	resp := sitesResponse{Items: []siteInfo{}, MaxPages: submit.MaxMaxPages, MaxDepth: submit.MaxMaxDepth, MaxURLs: submit.MaxURLs}
	for _, site := range s.Registry.Sites() {
		info := siteInfo{Name: site.Name, BaseURL: site.Scheme + "://" + site.Host + "/", Local: site.Local,
			FetchEnabled: site.FetchEnabled, Method: string(site.Method), APICrawls: site.Local && site.FetchEnabled,
			DefaultMaxPages: site.Limits.MaxPages, DefaultMaxDepth: site.Limits.MaxDepth}
		if info.DefaultMaxPages == 0 {
			info.DefaultMaxPages = submit.DefaultMaxPages
		}
		stop, stopped, err := s.Store.ActiveSiteStop(r.Context(), site.Name)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if stopped {
			info.SiteStop = &siteStop{Kind: stop.Kind, Reason: stop.Reason, URL: stop.URL, StatusCode: stop.StatusCode, StoppedAt: stop.StoppedAt}
		}
		resp.Items = append(resp.Items, info)
	}
	writeJSON(w, r, http.StatusOK, resp)
}
