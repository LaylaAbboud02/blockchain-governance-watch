package benchsite

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

const origin = "http://bench-server:8080"

func fastSite(t *testing.T, cfg Config) *Site {
	t.Helper()
	cfg.DelayMin, cfg.DelayMax = 0, 0
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestEveryPageIsAValidSiteADocument: the Site A adapter extracts all 600
// pages as distinct, valid documents with structured blocks, and the home
// page is a listing that follows exactly those 600 pages.
func TestEveryPageIsAValidSiteADocument(t *testing.T) {
	s := fastSite(t, Defaults())
	if s.Documents() != DefaultPages {
		t.Fatalf("documents = %d, want %d", s.Documents(), DefaultPages)
	}
	hashes := map[string]bool{}
	for n := 1; n <= DefaultPages; n++ {
		u := origin + "/" + strconv.Itoa(n) + "/"
		doc, err := bips.Extract(u, s.pages["/"+strconv.Itoa(n)+"/"].body)
		if err != nil {
			t.Fatalf("page %d: %v", n, err)
		}
		h, err := doc.Hash()
		if err != nil {
			t.Fatal(err)
		}
		hashes[h] = true
		if n == 1 {
			kinds := map[document.BlockType]bool{}
			for _, b := range doc.Blocks {
				kinds[b.Type] = true
			}
			for _, k := range []document.BlockType{document.BlockHeading, document.BlockParagraph, document.BlockList, document.BlockTable} {
				if !kinds[k] {
					t.Errorf("page 1 has no %s block: %+v", k, doc.Blocks)
				}
			}
		}
	}
	if len(hashes) != DefaultPages {
		t.Errorf("distinct content hashes = %d, want %d", len(hashes), DefaultPages)
	}

	if !bips.IsListing(origin + "/") {
		t.Fatal("home page is not a listing")
	}
	links, err := bips.Links(origin+"/", origin+"/", s.pages["/"].body)
	if err != nil {
		t.Fatal(err)
	}
	followed := map[string]bool{}
	for _, l := range links {
		if l.Follow == sites.Follow {
			followed[l.URL] = true
		}
	}
	if len(followed) != DefaultPages || !followed[origin+"/1/"] || !followed[origin+"/600/"] {
		t.Errorf("home page follows %d pages, want all %d", len(followed), DefaultPages)
	}
}

func TestDelaysAreDeterministicAndInRange(t *testing.T) {
	c := Defaults()
	var sum time.Duration
	for n := 1; n <= DefaultPages; n++ {
		p := "/" + strconv.Itoa(n) + "/"
		d := c.Delay(p)
		if d < DefaultDelayMin || d > DefaultDelayMax || d != c.Delay(p) {
			t.Fatalf("delay(%s) = %s", p, d)
		}
		sum += d
	}
	mean := sum / DefaultPages
	if mean < 200*time.Millisecond || mean > 300*time.Millisecond {
		t.Errorf("mean delay = %s, want about 250ms", mean)
	}
}

func TestHandlerServesValidatorsDelaysAnd304(t *testing.T) {
	cfg := Defaults()
	cfg.Pages, cfg.DelayMin, cfg.DelayMax = 5, 30*time.Millisecond, 30*time.Millisecond
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler(slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()

	start := time.Now()
	resp, err := http.Get(srv.URL + "/3/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("ETag") == "" || resp.Header.Get("Last-Modified") == "" || time.Since(start) < 30*time.Millisecond {
		t.Fatalf("page: %d, etag %q, after %s", resp.StatusCode, resp.Header.Get("ETag"), time.Since(start))
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/3/", nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	cond, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = cond.Body.Close()
	if cond.StatusCode != http.StatusNotModified {
		t.Errorf("conditional request: %d, want 304", cond.StatusCode)
	}
	for _, p := range []string{"/6/", "/3/?x=1", "/nope"} {
		r, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, r.StatusCode)
		}
	}
	r, err := http.Get(srv.URL + "/robots.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if string(body) != bips.RecordedRobotsTxt {
		t.Errorf("robots.txt = %q", body)
	}
}

// TestEditsAndRemovals: an edited page changes content and validators; a
// removed page answers 404 and leaves the home page; everything else is
// byte-for-byte unchanged.
func TestEditsAndRemovals(t *testing.T) {
	cfg := Defaults()
	cfg.Pages = 10
	base := fastSite(t, cfg)
	cfg.Edited, cfg.Removed = map[int]bool{2: true}, map[int]bool{3: true}
	edited := fastSite(t, cfg)

	if base.pages["/2/"].etag == edited.pages["/2/"].etag || !edited.pages["/2/"].modified.After(base.pages["/2/"].modified) {
		t.Error("edited page kept its validators")
	}
	d1, _ := bips.Extract(origin+"/2/", base.pages["/2/"].body)
	d2, _ := bips.Extract(origin+"/2/", edited.pages["/2/"].body)
	h1, _ := d1.Hash()
	h2, _ := d2.Hash()
	if h1 == h2 {
		t.Error("edited page has the same content hash")
	}
	if _, ok := edited.pages["/3/"]; ok || edited.Documents() != 9 {
		t.Errorf("removed page still served (%d documents)", edited.Documents())
	}
	links, _ := bips.Links(origin+"/", origin+"/", edited.pages["/"].body)
	for _, l := range links {
		if l.URL == origin+"/3/" {
			t.Error("home page still links the removed page")
		}
	}
	if string(base.pages["/1/"].body) != string(edited.pages["/1/"].body) {
		t.Error("an untouched page changed")
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{"BENCH_PAGES": "20", "BENCH_DELAY_MIN": "10ms", "BENCH_DELAY_MAX": "20ms",
		"BENCH_EDITED": "1, 2", "BENCH_REMOVED": "3"}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || c.Pages != 20 || c.DelayMin != 10*time.Millisecond || !c.Edited[1] || !c.Edited[2] || !c.Removed[3] {
		t.Fatalf("config = %+v, %v", c, err)
	}
	if c, err := ConfigFromEnv(func(string) string { return "" }); err != nil || c.Pages != DefaultPages {
		t.Errorf("defaults = %+v, %v", c, err)
	}
	for _, bad := range []map[string]string{
		{"BENCH_PAGES": "0"}, {"BENCH_PAGES": "x"}, {"BENCH_DELAY_MIN": "2s", "BENCH_DELAY_MAX": "1s"},
		{"BENCH_DELAY_MAX": "10s"}, {"BENCH_EDITED": "601"}, {"BENCH_REMOVED": "a"},
	} {
		if _, err := ConfigFromEnv(func(k string) string { return bad[k] }); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
