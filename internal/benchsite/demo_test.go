package benchsite

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

// siteHash hashes every served path with its validators and body.
func siteHash(s *Site) string {
	var keys []string
	for k := range s.pages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		p := s.pages[k]
		_, _ = fmt.Fprintf(h, "%s\n%s\n%s\n%s\n", k, p.etag, p.modified.UTC().Format("2006-01-02T15:04:05Z"), p.body)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// TestBenchmarkOutputIsUnchangedByDemoMode: without BENCH_DEMO the site is
// byte-identical to the one the benchmark and the Phase 1 demonstrations
// used (hashes recorded before demo mode was added, D-105).
func TestBenchmarkOutputIsUnchangedByDemoMode(t *testing.T) {
	if h := siteHash(fastSite(t, Defaults())); h != "45fdfa0ed645e0950d3b9c4c7563b70c149b3200fce8cec027fdbd2471fa90ac" {
		t.Errorf("default benchmark site changed: %s", h)
	}
	cfg := Defaults()
	cfg.Pages, cfg.Edited, cfg.Removed = 20, map[int]bool{3: true}, map[int]bool{5: true}
	if h := siteHash(fastSite(t, cfg)); h != "2153c5079300ba6d6f141852f8ef871925c0f30f5cee3d02d5ce592f93b97d14" {
		t.Errorf("versioning demo site changed: %s", h)
	}
}

func demoDoc(t *testing.T, s *Site, n int) document.Document {
	t.Helper()
	p := fmt.Sprintf("/%d/", n)
	doc, err := bips.Extract(origin+p, s.pages[p].body)
	if err != nil {
		t.Fatalf("page %d: %v", n, err)
	}
	return doc
}

func TestDemoPagesAreLabelledSiteADocuments(t *testing.T) {
	c, err := ConfigFromEnv(func(k string) string { return map[string]string{"BENCH_DEMO": "1"}[k] })
	if err != nil || !c.Demo || c.Pages != DemoPages {
		t.Fatalf("demo config %+v %v", c, err)
	}
	s := fastSite(t, c)
	if s.Documents() != 5 {
		t.Fatalf("%d documents", s.Documents())
	}
	for n := DemoFirst; n < DemoFirst+DemoPages; n++ {
		d := demoDoc(t, s, n)
		if !strings.Contains(d.Title, "SYNTHETIC DEMONSTRATION CONTENT") && !strings.Contains(string(s.pages[fmt.Sprintf("/%d/", n)].body), "SYNTHETIC DEMONSTRATION CONTENT - not a real proposal") {
			t.Errorf("page %d is not labelled", n)
		}
		if fmt.Sprint(d.Fields["bip"]) != fmt.Sprint(n) {
			t.Errorf("page %d parsed as BIP %v", n, d.Fields["bip"])
		}
	}
	if _, ok := s.pages["/1/"]; ok {
		t.Error("demo mode serves benchmark pages")
	}
	links, _ := bips.Links(origin+"/", origin+"/", s.pages["/"].body)
	if len(links) < 5 || !strings.Contains(string(s.pages["/"].body), "SYNTHETIC DEMONSTRATION CONTENT") {
		t.Errorf("home page: %d links", len(links))
	}
	for _, bad := range []map[string]string{{"BENCH_DEMO": "yes"}, {"BENCH_DEMO": "1", "BENCH_PAGES": "6"},
		{"BENCH_DEMO": "1", "BENCH_EDITED": "3"}, {"BENCH_EDITED": "9003"}} {
		if _, err := ConfigFromEnv(func(k string) string { return bad[k] }); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// TestDemoRevisionChangesOnlyPage9003: revision 2 changes the status, drops
// Requires and lowers the threshold of page 9003; every other page and the
// home page stay byte-identical.
func TestDemoRevisionChangesOnlyPage9003(t *testing.T) {
	c := Defaults()
	c.Demo, c.Pages = true, DemoPages
	v1 := fastSite(t, c)
	c.Edited = map[int]bool{9003: true}
	v2 := fastSite(t, c)
	for p, page := range v1.pages {
		if p != "/9003/" && string(page.body) != string(v2.pages[p].body) {
			t.Errorf("%s changed", p)
		}
	}
	d1, d2 := demoDoc(t, v1, 9003), demoDoc(t, v2, 9003)
	if d1.Fields["status"] != "Draft" || d2.Fields["status"] != "Final" {
		t.Errorf("status %v -> %v", d1.Fields["status"], d2.Fields["status"])
	}
	if !reflect.DeepEqual(d1.Fields["requires"], []any{9001}) && fmt.Sprint(d1.Fields["requires"]) != "[9001]" {
		t.Errorf("revision 1 requires %v", d1.Fields["requires"])
	}
	if _, ok := d2.Fields["requires"]; ok {
		t.Errorf("revision 2 still requires %v", d2.Fields["requires"])
	}
	text := func(d document.Document) string {
		var b strings.Builder
		for _, bl := range d.Blocks {
			b.WriteString(bl.Text + "\n")
		}
		return b.String()
	}
	if !strings.Contains(text(d1), "requires 90 % of blocks") || !strings.Contains(text(d2), "requires 75 % of blocks") || strings.Contains(text(d2), "90 %") {
		t.Errorf("thresholds:\n%s\n%s", text(d1), text(d2))
	}
	if v1.pages["/9003/"].etag == v2.pages["/9003/"].etag {
		t.Error("edited page kept its ETag")
	}
}
