package robots

import (
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
)

// TestValidRobotsTxt (D-79): for a site that requires one, only a 2xx
// text/plain body that is not HTML is a robots.txt. 401/403 (they stop the
// site) and 429/5xx (temporary) are left to the usual rules.
func TestValidRobotsTxt(t *testing.T) {
	for name, tt := range map[string]struct {
		status      int
		contentType string
		body        string
		want        bool
	}{
		"plain text":                   {200, "text/plain; charset=utf-8", "User-agent: *\nAllow: /\n", true},
		"plain text, no charset":       {200, "text/plain", "User-agent: *\nDisallow: /api/\n", true},
		"empty plain text":             {200, "text/plain", "", true},
		"HTML page served as 200":      {200, "text/html", "<!DOCTYPE html><html><title>Page not found</title>", false},
		"HTML body labeled text/plain": {200, "text/plain", "  <!doctype html><html></html>", false},
		"no content type":              {200, "", "User-agent: *\n", false},
		"JSON":                         {200, "application/json", "{}", false},
		"404":                          {404, "text/html", "<html>Not found</html>", false},
		"410":                          {410, "text/plain", "gone", false},
		"301 not followed":             {301, "text/html", "", false},
		"401 stops the site":           {401, "text/html", "", true},
		"403 stops the site":           {403, "text/html", "", true},
		"429 is temporary":             {429, "text/html", "", true},
		"503 is temporary":             {503, "text/html", "", true},
	} {
		got := validRobotsTxt(&fetch.RobotsResult{StatusCode: tt.status, ContentType: tt.contentType, Body: []byte(tt.body)})
		if got != tt.want {
			t.Errorf("%s: validRobotsTxt = %v, want %v", name, got, tt.want)
		}
	}
}
