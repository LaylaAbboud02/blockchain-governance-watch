// Package benchsite is the local benchmark site (D-72): a synthetic,
// deterministic copy of Site A's structure with hundreds of BIP-shaped
// pages, served by the fixture server in bench mode (Compose service
// "bench-server", profile "bench") for the 1/2/4-worker scaling benchmark
// (BEN-1) and the local versioning and removal demonstrations (DED-4,
// T4-10). Every page is generated from its number, so every run crawls an
// identical page set. No content is copied from any real site.
//
// The home page "/" lists every page, like bips.dev's home page (D-44), so
// the Site A adapter (internal/sites/bips) crawls it unchanged: the home
// page is a listing, each "/<n>/" a document with a preamble, headings,
// paragraphs, a list and a table. Each response is delayed by a fixed,
// per-path amount between DelayMin and DelayMax to stand in for a real
// server's response time.
//
// Two controlled edits support the demonstrations: Edited pages are served
// in revision 2 (changed text, new ETag and Last-Modified), and Removed
// pages answer 404 and disappear from the home page.
//
// Demo mode (BENCH_DEMO=1, D-105) serves instead the five pages of the
// Phase 2 changed-page demonstration, numbered 9001 to 9005 (outside the
// range of real BIP numbers) and labelled "SYNTHETIC DEMONSTRATION CONTENT"
// in their title and body. Page 9003 in revision 1 is a Draft that requires
// proposal 9001 and an activation threshold of 90 % of blocks; revision 2
// (BENCH_EDITED=9003) is Final, requires nothing and needs 75 %. Without
// BENCH_DEMO the site is byte-identical to the benchmark site.
package benchsite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

// Defaults of the benchmark site.
const (
	DefaultPages    = 600
	DefaultDelayMin = 150 * time.Millisecond
	DefaultDelayMax = 350 * time.Millisecond
	// MaxPages bounds Config.Pages.
	MaxPages = 5000
	// maxDelay bounds DelayMax: well below every fetch timeout.
	maxDelay = 5 * time.Second
	// DemoFirst and DemoPages: the demo mode's page numbers (D-105).
	DemoFirst = 9001
	DemoPages = 5
)

// Config is the benchmark site's content and timing.
type Config struct {
	Demo               bool // the changed-page demonstration's pages /9001/ .. /9005/
	Pages              int  // documents /1/ .. /Pages/ (Demo: DemoPages)
	DelayMin, DelayMax time.Duration
	Edited             map[int]bool // served in revision 2
	Removed            map[int]bool // 404, not on the home page
}

// Defaults returns the benchmark configuration: 600 pages, 150-350 ms.
func Defaults() Config {
	return Config{Pages: DefaultPages, DelayMin: DefaultDelayMin, DelayMax: DefaultDelayMax,
		Edited: map[int]bool{}, Removed: map[int]bool{}}
}

// ConfigFromEnv reads BENCH_DEMO ("1" for demo mode), BENCH_PAGES,
// BENCH_DELAY_MIN, BENCH_DELAY_MAX, BENCH_EDITED and BENCH_REMOVED
// (comma-separated page numbers); unset values keep their defaults.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	c := Defaults()
	var err error
	switch getenv("BENCH_DEMO") {
	case "":
	case "1":
		c.Demo, c.Pages = true, DemoPages
	default:
		return Config{}, fmt.Errorf("BENCH_DEMO must be empty or 1, not %q", getenv("BENCH_DEMO"))
	}
	if v := getenv("BENCH_PAGES"); v != "" {
		if c.Pages, err = strconv.Atoi(v); err != nil {
			return Config{}, fmt.Errorf("BENCH_PAGES: %w", err)
		}
	}
	for _, d := range []struct {
		name string
		dst  *time.Duration
	}{{"BENCH_DELAY_MIN", &c.DelayMin}, {"BENCH_DELAY_MAX", &c.DelayMax}} {
		if v := getenv(d.name); v != "" {
			if *d.dst, err = time.ParseDuration(v); err != nil {
				return Config{}, fmt.Errorf("%s: %w", d.name, err)
			}
		}
	}
	if c.Edited, err = pageSet(getenv("BENCH_EDITED")); err != nil {
		return Config{}, fmt.Errorf("BENCH_EDITED: %w", err)
	}
	if c.Removed, err = pageSet(getenv("BENCH_REMOVED")); err != nil {
		return Config{}, fmt.Errorf("BENCH_REMOVED: %w", err)
	}
	return c, c.Validate()
}

func pageSet(v string) (map[int]bool, error) {
	set := map[int]bool{}
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, err
		}
		set[n] = true
	}
	return set, nil
}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Pages < 1 || c.Pages > MaxPages {
		return fmt.Errorf("pages %d must be from 1 to %d", c.Pages, MaxPages)
	}
	if c.Demo && c.Pages != DemoPages {
		return fmt.Errorf("demo mode serves exactly %d pages, not %d", DemoPages, c.Pages)
	}
	if c.DelayMin < 0 || c.DelayMax < c.DelayMin || c.DelayMax > maxDelay {
		return fmt.Errorf("delays %s-%s must satisfy 0 <= min <= max <= %s", c.DelayMin, c.DelayMax, maxDelay)
	}
	first := c.first()
	for _, set := range []map[int]bool{c.Edited, c.Removed} {
		for n := range set {
			if n < first || n >= first+c.Pages {
				return fmt.Errorf("page %d is not one of the %d pages %d-%d", n, c.Pages, first, first+c.Pages-1)
			}
		}
	}
	return nil
}

// first is the number of the first page.
func (c Config) first() int {
	if c.Demo {
		return DemoFirst
	}
	return 1
}

// Delay is the fixed response delay of path: DelayMin plus a share of the
// range chosen by a hash of the path, so every run sees the same delays.
func (c Config) Delay(path string) time.Duration {
	span := c.DelayMax - c.DelayMin
	if span <= 0 {
		return c.DelayMin
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(path))
	steps := int64(span/time.Millisecond) + 1
	return c.DelayMin + time.Duration(int64(h.Sum32())%steps)*time.Millisecond
}

// baseModified is every page's Last-Modified in revision 1; revision 2 is a
// day later.
var baseModified = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

type page struct {
	body     []byte
	etag     string
	modified time.Time
}

// Site is the generated content of a Config.
type Site struct {
	cfg   Config
	pages map[string]page // by path, including "/"
}

// New generates every page of the site.
func New(cfg Config) (*Site, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	s := &Site{cfg: cfg, pages: map[string]page{}}
	listed := make([]int, 0, cfg.Pages)
	for n := cfg.first(); n < cfg.first()+cfg.Pages; n++ {
		if cfg.Removed[n] {
			continue
		}
		listed = append(listed, n)
		rev := 1
		if cfg.Edited[n] {
			rev = 2
		}
		var body []byte
		var err error
		if cfg.Demo {
			body, err = DemoPage(n, rev)
		} else {
			body, err = Page(n, cfg.Pages, rev)
		}
		if err != nil {
			return nil, err
		}
		s.pages["/"+strconv.Itoa(n)+"/"] = newPage(body, baseModified.AddDate(0, 0, rev-1))
	}
	home := homeTemplate
	if cfg.Demo {
		home = demoHomeTemplate
	}
	var b bytes.Buffer
	if err := home.Execute(&b, listed); err != nil {
		return nil, err
	}
	s.pages["/"] = newPage(b.Bytes(), baseModified)
	return s, nil
}

func newPage(body []byte, modified time.Time) page {
	sum := sha256.Sum256(body)
	return page{body: body, etag: `W/"` + hex.EncodeToString(sum[:8]) + `"`, modified: modified}
}

// Documents is the number of documents served (Pages minus Removed).
func (s *Site) Documents() int { return len(s.pages) - 1 }

// Handler serves robots.txt (bips.dev's recorded file: everything
// allowed), the home page and the documents, with validators and 304
// responses (http.ServeContent), each after its fixed delay. Anything else,
// and every removed page, is 404 without a delay.
func (s *Site) Handler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			_, _ = w.Write([]byte("ok"))
			return
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			http.NotFound(w, r)
			return
		case r.URL.Path == "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(bips.RecordedRobotsTxt))
			return
		}
		p, ok := s.pages[r.URL.Path]
		if !ok || r.URL.RawQuery != "" {
			logger.Debug("bench page not found", "path", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		select {
		case <-time.After(s.cfg.Delay(r.URL.Path)):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", p.etag)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		http.ServeContent(rec, r, "", p.modified, bytes.NewReader(p.body))
		// One line per served page: the benchmark counts requests per path
		// from these to show that no page was fetched twice.
		logger.Info("bench page served", "path", r.URL.Path, "status", rec.status)
	})
}

// ErrNoPage is returned by Page for a number outside the site.
var ErrNoPage = errors.New("benchsite: no such page")

var statuses = []string{"Draft", "Complete", "Deployed", "Closed", "Withdrawn"}
var types = []string{"Specification", "Informational", "Process"}

type pageData struct {
	N, Rev             int
	Status, Type       string
	Created            string
	Related1, Related2 int
	Rows               [][3]string
}

// Page returns synthetic document n of a site with total pages in the given
// revision (1 or 2). It parses with the Site A adapter as BIP n.
func Page(n, total, rev int) ([]byte, error) {
	if n < 1 || n > total || rev < 1 || rev > 2 {
		return nil, ErrNoPage
	}
	d := pageData{
		N: n, Rev: rev,
		Status:   statuses[n%len(statuses)],
		Type:     types[n%len(types)],
		Created:  baseModified.AddDate(0, 0, -n).Format("2006-01-02"),
		Related1: n%total + 1,
		Related2: (n+6)%total + 1,
	}
	for i := 1; i <= 3; i++ {
		d.Rows = append(d.Rows, [3]string{fmt.Sprintf("field-%d", i), strconv.Itoa(n * i), fmt.Sprintf("value %d.%d", n, i)})
	}
	var b bytes.Buffer
	if err := pageTemplate.Execute(&b, d); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// demoTopics give each demo page one fact of its own; page 9003's is the
// one the demonstration changes.
var demoTopics = map[int]struct{ status, topic string }{
	9001: {"Final", "Proposal 9001 defines version bit 7 as the signalling bit of synthetic demonstration upgrades."},
	9002: {"Draft", "Proposal 9002 describes a synthetic fee estimation interface with three confidence levels."},
	9003: {"", "Proposal 9003 defines the activation rule of the synthetic demonstration upgrade."},
	9004: {"Withdrawn", "Proposal 9004 described a synthetic block size change and was withdrawn by its author."},
	9005: {"Draft", "Proposal 9005 describes synthetic test vectors for the demonstration upgrade."},
}

type demoData struct {
	N, Rev, Related                int
	Status, Requires, Topic, Share string
	Rules                          []int
}

// demoRules is the number of specification rules per demo page: enough text
// for several chunks, so an edit of one section leaves the others' chunks
// (and their cached embeddings and extractions) unchanged.
const demoRules = 36

// DemoPage returns demo page n (9001-9005) in revision 1 or 2 (D-105). Only
// page 9003 differs between revisions: its status, its Requires line and
// its activation threshold.
func DemoPage(n, rev int) ([]byte, error) {
	t, ok := demoTopics[n]
	if !ok || rev < 1 || rev > 2 {
		return nil, ErrNoPage
	}
	d := demoData{N: n, Rev: rev, Status: t.status, Topic: t.topic, Related: DemoFirst + (n-DemoFirst+1)%DemoPages}
	for i := 1; i <= demoRules; i++ {
		d.Rules = append(d.Rules, i)
	}
	if n == 9003 {
		d.Status, d.Requires, d.Share = "Draft", "9001", "90"
		if rev == 2 {
			d.Status, d.Requires, d.Share = "Final", "", "75"
		}
	}
	var b bytes.Buffer
	if err := demoPageTemplate.Execute(&b, d); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var demoHomeTemplate = template.Must(template.New("demo-home").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>SYNTHETIC DEMONSTRATION CONTENT - demonstration proposals</title></head>
<body><header><nav><a href="/">Proposals</a></nav></header>
<main><h1>Synthetic demonstration proposals</h1>
<p>SYNTHETIC DEMONSTRATION CONTENT - not a real site and not real proposals. Generated locally for the Blockchain Governance Watch changed-page demonstration.</p>
<ul>{{range .}}<li><a href="/{{.}}/">Proposal {{.}}</a></li>{{end}}</ul>
</main></body></html>
`))

var demoPageTemplate = template.Must(template.New("demo-page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>BIP {{.N}}: Synthetic demonstration proposal {{.N}} (SYNTHETIC DEMONSTRATION CONTENT)</title></head>
<body>
<header><nav><a href="/">Proposals</a></nav></header>
<main><article>
<pre><code>  BIP: {{.N}}
  Layer: Consensus (soft fork)
  Title: Synthetic demonstration proposal {{.N}}
  Authors: Demonstration Author {{.N}} &lt;author{{.N}}@example.org&gt;
  Status: {{.Status}}
  Type: Specification
  Created: 2026-12-01
{{- if .Requires}}
  Requires: {{.Requires}}
{{- end}}
</code></pre>
<p>SYNTHETIC DEMONSTRATION CONTENT - not a real proposal. Generated locally for the Blockchain Governance Watch changed-page demonstration.</p>
<h2>Abstract</h2>
<p>{{.Topic}}</p>
<h2>Specification</h2>
<ul>
<li>The proposal number {{.N}} is outside the range of real BIP numbers.</li>
<li>The content is invented and served only on the local Docker network.</li>
</ul>
{{- range .Rules}}
<p>Rule {{.}} of proposal {{$.N}}: a demonstration node that receives message type {{.}} checks its length, its version field and its checksum before relaying it; a message that fails any check is dropped, counted in the node's statistics and never relayed to other peers.</p>
{{- end}}
{{- if .Share}}
<h2>Activation</h2>
<p>Activation of proposal {{.N}} requires {{.Share}} % of blocks in a 2016-block retarget period to signal readiness.</p>
{{- end}}
<h2>References</h2>
<p>Related: <a href="/{{.Related}}/">proposal {{.Related}}</a>.</p>
</article></main>
<footer><p>Synthetic demonstration content.</p></footer>
</body></html>
`))

var homeTemplate = template.Must(template.New("home").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Synthetic benchmark proposals</title></head>
<body><header><nav><a href="/">Proposals</a></nav></header>
<main><h1>Synthetic benchmark proposals</h1>
<p>Generated locally for the Blockchain Governance Watch scaling benchmark. Not a real site.</p>
<ul>{{range .}}<li><a href="/{{.}}/">Proposal {{.}}</a></li>{{end}}</ul>
</main></body></html>
`))

var pageTemplate = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>BIP {{.N}}: Synthetic benchmark proposal {{.N}}</title></head>
<body>
<header><nav><a href="/">Proposals</a></nav></header>
<main><article>
<pre><code>  BIP: {{.N}}
  Layer: Applications
  Title: Synthetic benchmark proposal {{.N}}
  Authors: Benchmark Author {{.N}} &lt;author{{.N}}@example.org&gt;
  Status: {{.Status}}
  Type: {{.Type}}
  Created: {{.Created}}
</code></pre>
<h2>Abstract</h2>
<p>Proposal {{.N}} is a synthetic document generated for the local scaling benchmark. It has the structure of an improvement proposal: a preamble, headings, paragraphs, a list and a table, so the crawler stores the same kinds of blocks as for real pages.{{if eq .Rev 2}} Revision 2: this paragraph was edited between crawls to demonstrate versioning.{{end}}</p>
<h2>Motivation</h2>
<p>Governance processes depend on proposals that are easy to find, compare and track over time. This proposal describes deterministic test content number {{.N}} so that every benchmark run fetches, cleans, validates and stores identical pages.</p>
<p>The content is long enough to exercise the cleaner and the full-text index, and short enough that the crawl is dominated by fetching rather than by parsing.</p>
<h2>Specification</h2>
<ul>
<li>Every page has a stable number and URL.</li>
<li>Every page links to two related proposals.</li>
<li>Every page carries ETag and Last-Modified validators.</li>
</ul>
<table>
<thead><tr><th>Name</th><th>Number</th><th>Value</th></tr></thead>
<tbody>{{range .Rows}}<tr><td>{{index . 0}}</td><td>{{index . 1}}</td><td>{{index . 2}}</td></tr>{{end}}</tbody>
</table>
<h2>References</h2>
<p>Related: <a href="/{{.Related1}}/">proposal {{.Related1}}</a> and <a href="/{{.Related2}}/">proposal {{.Related2}}</a>.</p>
</article></main>
<footer><p>Synthetic test content.</p></footer>
</body></html>
`))

// statusRecorder remembers the status code for the log line.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
