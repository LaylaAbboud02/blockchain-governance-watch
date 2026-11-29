package sitestop

import (
	"bytes"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Signal is what one response means for a site's stop (D-51).
type Signal int

const (
	// Neutral: no effect (for example 404 or a redirect).
	Neutral Signal = iota
	// Success: 2xx or 304; resets the consecutive-throttling count.
	Success
	// Throttle: 429 or a temporary 5xx; counts towards ThrottleThreshold.
	Throttle
	// Stop: stops the site at once.
	Stop
)

// Verdict is the classification of one response.
type Verdict struct {
	Signal Signal
	Kind   string // a store.Stop* kind, for Stop
	Reason string
}

// challengeSelectors find bot challenges and CAPTCHAs in an HTML page.
// They are CSS selectors applied with goquery, never regular expressions.
// They are kept narrow on purpose: Cloudflare also injects scripts under
// /cdn-cgi/challenge-platform/ into ordinary pages, so that path alone is not
// a challenge.
var challengeSelectors = []string{
	"form#challenge-form",                      // Cloudflare interstitial
	"#challenge-error-text",                    // Cloudflare interstitial
	".cf-turnstile",                            // Cloudflare Turnstile CAPTCHA
	`iframe[src*="challenges.cloudflare.com"]`, // Cloudflare Turnstile, as a rendered page holds it
	".g-recaptcha",                             // Google reCAPTCHA
	`iframe[src*="recaptcha"]`,                 // Google reCAPTCHA
	".h-captcha",                               // hCaptcha
	`iframe[src*="hcaptcha.com"]`,              // hCaptcha
}

// challengeTitles are page titles of bot-challenge interstitials, lower case.
var challengeTitles = []string{"just a moment", "attention required", "access denied"}

// Classify applies the stop rules to a response (D-51). Challenges and
// authentication or legal blocks stop the site at once, whatever the status;
// 429 and temporary 5xx responses count as throttling.
func Classify(r fetch.Response) Verdict {
	if v := r.Header.Get("Cf-Mitigated"); v != "" {
		return Verdict{Signal: Stop, Kind: store.StopChallenge,
			Reason: fmt.Sprintf("bot challenge: HTTP %d with cf-mitigated: %s", r.StatusCode, v)}
	}
	if marker := challengeMarker(r); marker != "" {
		return Verdict{Signal: Stop, Kind: store.StopChallenge,
			Reason: fmt.Sprintf("bot challenge: HTTP %d, %s", r.StatusCode, marker)}
	}
	switch r.StatusCode {
	case http.StatusForbidden:
		return Verdict{Signal: Stop, Kind: store.StopForbidden, Reason: "HTTP 403 (forbidden)"}
	case http.StatusUnauthorized, http.StatusProxyAuthRequired, http.StatusNetworkAuthenticationRequired:
		return Verdict{Signal: Stop, Kind: store.StopAuth,
			Reason: fmt.Sprintf("HTTP %d (authentication required; never crawled behind)", r.StatusCode)}
	case http.StatusUnavailableForLegalReasons:
		return Verdict{Signal: Stop, Kind: store.StopLegal, Reason: "HTTP 451 (unavailable for legal reasons)"}
	case http.StatusNotModified:
		return Verdict{Signal: Success}
	}
	if r.RetryAfter > queue.MaxRetryAfter {
		return Verdict{Signal: Stop, Kind: store.StopRetryAfter,
			Reason: fmt.Sprintf("HTTP %d with Retry-After longer than the %s the crawler waits", r.StatusCode, queue.MaxRetryAfter)}
	}
	switch {
	case r.StatusCode == http.StatusTooManyRequests,
		r.StatusCode >= 500 && r.StatusCode <= 599 &&
			r.StatusCode != http.StatusNotImplemented && r.StatusCode != http.StatusHTTPVersionNotSupported:
		return Verdict{Signal: Throttle, Reason: fmt.Sprintf("HTTP %d", r.StatusCode)}
	case r.StatusCode >= 200 && r.StatusCode <= 299:
		return Verdict{Signal: Success}
	}
	return Verdict{Signal: Neutral}
}

// challengeMarker returns a description of the first challenge marker found
// in an HTML body, or "".
func challengeMarker(r fetch.Response) string {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") || len(r.Body) == 0 {
		return ""
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(r.Body))
	if err != nil {
		return ""
	}
	title := strings.ToLower(strings.TrimSpace(doc.Find("title").First().Text()))
	for _, t := range challengeTitles {
		if strings.HasPrefix(title, t) {
			return fmt.Sprintf("page title %q", doc.Find("title").First().Text())
		}
	}
	for _, sel := range challengeSelectors {
		if doc.Find(sel).Length() > 0 {
			return fmt.Sprintf("page contains %s", sel)
		}
	}
	return ""
}

// evidenceHeaders are the response headers kept with a stop.
var evidenceHeaders = []string{"Server", "Cf-Ray", "Cf-Mitigated", "Retry-After", "Content-Type"}

func evidence(r fetch.Response) map[string]string {
	e := map[string]string{}
	for _, h := range evidenceHeaders {
		if v := r.Header.Get(h); v != "" {
			e[strings.ToLower(h)] = v
		}
	}
	return e
}
