package sitestop

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

func fixture(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func response(status int, contentType string, body []byte, kv ...string) fetch.Response {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return fetch.Response{URL: "https://example.test/9/", StatusCode: status, Header: h, Body: body}
}

func TestClassifyStatuses(t *testing.T) {
	tests := []struct {
		status int
		signal Signal
		kind   string
	}{
		{200, Success, ""}, {204, Success, ""}, {304, Success, ""},
		{403, Stop, store.StopForbidden},
		{401, Stop, store.StopAuth}, {407, Stop, store.StopAuth}, {511, Stop, store.StopAuth},
		{451, Stop, store.StopLegal},
		{429, Throttle, ""}, {500, Throttle, ""}, {502, Throttle, ""}, {503, Throttle, ""}, {504, Throttle, ""},
		{520, Throttle, ""}, {522, Throttle, ""},
		{404, Neutral, ""}, {410, Neutral, ""}, {400, Neutral, ""}, {408, Neutral, ""},
		{301, Neutral, ""}, {501, Neutral, ""}, {505, Neutral, ""},
	}
	for _, tt := range tests {
		v := Classify(response(tt.status, "text/html", []byte("<p>x</p>")))
		if v.Signal != tt.signal || v.Kind != tt.kind {
			t.Errorf("HTTP %d: %+v, want signal %d kind %q", tt.status, v, tt.signal, tt.kind)
		}
	}
}

func TestRetryAfterLongerThanTheCrawlerWaitsStops(t *testing.T) {
	r := response(429, "text/html", nil)
	r.RetryAfter = 7 * time.Hour
	if v := Classify(r); v.Signal != Stop || v.Kind != store.StopRetryAfter {
		t.Errorf("Retry-After 7h: %+v, want a retry_after stop", v)
	}
	r.RetryAfter = time.Hour
	if v := Classify(r); v.Signal != Throttle {
		t.Errorf("Retry-After 1h: %+v, want throttle", v)
	}
}

func TestChallengesStopWhateverTheStatus(t *testing.T) {
	dir := "testdata"
	for _, name := range []string{"cf-interstitial.html", "cf-block.html", "turnstile.html", "recaptcha.html", "hcaptcha.html"} {
		body := fixture(t, filepath.Join(dir, name))
		for _, status := range []int{200, 403, 503} {
			v := Classify(response(status, "text/html; charset=UTF-8", body))
			if v.Signal != Stop || v.Kind != store.StopChallenge {
				t.Errorf("%s with HTTP %d: %+v, want a challenge stop", name, status, v)
			}
		}
	}
	v := Classify(response(200, "text/html", []byte("<p>ok</p>"), "Cf-Mitigated", "challenge"))
	if v.Signal != Stop || v.Kind != store.StopChallenge {
		t.Errorf("cf-mitigated header: %+v, want a challenge stop", v)
	}
	// robots.txt answered with a challenge page.
	v = Classify(response(200, "text/html", fixture(t, filepath.Join(dir, "cf-interstitial.html"))))
	if v.Signal != Stop {
		t.Errorf("challenge instead of robots.txt: %+v", v)
	}
}

func TestOrdinaryPagesAreNotChallenges(t *testing.T) {
	pages := map[string][]byte{
		"ordinary page with Cloudflare's injected script": fixture(t, "testdata/ordinary-with-cf-script.html"),
		"BIP 3":     fixture(t, "../sites/bips/testdata/bip-0003.html"),
		"BIP 9":     fixture(t, "../sites/bips/testdata/bip-0009.html"),
		"BIP 173":   fixture(t, "../sites/bips/testdata/bip-0173.html"),
		"home page": fixture(t, "../sites/bips/testdata/synthetic-home.html"),
		"empty":     nil,
		"not html":  []byte("User-agent: *\nDisallow:\n"),
	}
	for name, body := range pages {
		if v := Classify(response(200, "text/html", body)); v.Signal != Success {
			t.Errorf("%s: %+v, want success", name, v)
		}
	}
	// A challenge-looking body that is not HTML is not parsed.
	if v := Classify(response(200, "text/plain", fixture(t, "testdata/cf-interstitial.html"))); v.Signal != Success {
		t.Errorf("text/plain body: %+v, want success", v)
	}
}

func TestEvidenceKeepsOnlySelectedHeaders(t *testing.T) {
	r := response(403, "text/html", nil, "Server", "cloudflare", "Cf-Ray", "abc", "Set-Cookie", "secret=1")
	e := evidence(r)
	if e["server"] != "cloudflare" || e["cf-ray"] != "abc" || e["content-type"] != "text/html" {
		t.Errorf("evidence = %v", e)
	}
	if _, ok := e["set-cookie"]; ok {
		t.Error("cookies must not be kept as evidence")
	}
}
