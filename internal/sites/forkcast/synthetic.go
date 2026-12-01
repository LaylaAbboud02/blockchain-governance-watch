package forkcast

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SyntheticArchive serves a local stand-in for Forkcast's protocol calls,
// for tests and practice runs: invented calls (no real transcript, summary
// or participant name) behind the structure of the real site as rendered on
// 2026-12-01. Every page is an application shell (testdata/shell.html: the
// title, the navigation and an empty island); testdata/app.js loads the call
// index script and the call's artifact files from the same origin and
// renders the listing or the call: a header, a collapsed summary, a key
// decisions card, the transcript and the chat log, plus a stylesheet and a
// request to another origin that the crawler's browser blocks. robots.txt
// is plain text (RobotsHTML serves the shell instead, as GovTool did).
type SyntheticArchive struct {
	// Calls is the number of past ACD calls, newest first. The newer half
	// has a summary and key decisions; the older half only a transcript.
	Calls int
	// RobotsHTML serves the HTML shell for /robots.txt (an invalid robots.txt).
	RobotsHTML bool
	// SummaryDelay delays every tldr.json, so the summary appears after the
	// transcript (RenderSettle must wait for it).
	SummaryDelay time.Duration
}

//go:embed testdata/shell.html
var shellHTML string

//go:embed testdata/app.js
var appJS []byte

// syntheticSeries orders the series of the synthetic calls, newest first.
var syntheticSeries = []string{"acdt", "acde", "acdc"}

// syntheticCall is one call of the synthetic index.
type syntheticCall struct {
	Series  string `json:"series"`
	Number  string `json:"number"`
	Date    string `json:"date"`
	Title   string `json:"title"`
	Section string `json:"section"` // "today", "upcoming" or "previous"
	Path    string `json:"path"`    // under /artifacts/; empty for upcoming calls
	Summary bool   `json:"summary"`
}

// SyntheticCallPath returns the path of the i-th past synthetic ACD call
// (0-based, newest first).
func SyntheticCallPath(i int) string {
	c := syntheticPast(i, 1)
	return "/calls/" + c.Series + "/" + c.Number + "/"
}

func syntheticPast(i, total int) syntheticCall {
	series := syntheticSeries[i%len(syntheticSeries)]
	number := fmt.Sprintf("%03d", 300-i/len(syntheticSeries))
	date := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -i).Format(time.DateOnly)
	return syntheticCall{
		Series: series, Number: number, Date: date, Section: "previous",
		Title:   fmt.Sprintf("%s #%s", Series[series], number),
		Path:    series + "/" + date + "_" + number,
		Summary: i < (total+1)/2,
	}
}

// index is the listing's call index: today's and upcoming ACD calls (no
// page content yet), the past ACD calls, and breakout calls of another
// series, which are listed but out of scope.
func (a SyntheticArchive) index() []syntheticCall {
	calls := []syntheticCall{
		{Series: "acde", Number: "400", Date: "2026-12-01", Title: "AllCoreDevs - Execution #400", Section: "today"},
		{Series: "acdc", Number: "401", Date: "2026-12-03", Title: "AllCoreDevs - Consensus #401", Section: "upcoming"},
		{Series: "acdt", Number: "402", Date: "2026-12-07", Title: "AllCoreDevs - Testing #402", Section: "upcoming"},
	}
	for i := range a.Calls {
		calls = append(calls, syntheticPast(i, a.Calls))
		if i%10 == 0 {
			n := fmt.Sprintf("%03d", 50-i/10)
			calls = append(calls, syntheticCall{Series: "aa", Number: n, Date: syntheticPast(i, a.Calls).Date,
				Title: "Synthetic Breakout #" + n, Section: "previous", Path: "aa/x_" + n})
		}
	}
	return calls
}

// call returns the call at a page path (an ACD call page of the index).
func (a SyntheticArchive) call(path string) (syntheticCall, bool) {
	for _, c := range a.index() {
		if "/calls/"+c.Series+"/"+c.Number+"/" == path {
			return c, true
		}
	}
	return syntheticCall{}, false
}

var syntheticArtifact = regexp.MustCompile(`^/artifacts/([a-z]+)/([0-9-]+_[0-9]+)/([a-z_]+\.[a-z]+)$`)

// Handler serves the archive.
func (a SyntheticArchive) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		if a.RobotsHTML {
			a.shell(w, "Page not found")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nAllow: /\n\nUser-agent: Googlebot\nDisallow: /search-corpus.json\n"))
	})
	mux.HandleFunc("GET /_astro/app.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(appJS)
	})
	mux.HandleFunc("GET /_astro/calls.js", func(w http.ResponseWriter, _ *http.Request) {
		data, err := json.Marshal(a.index())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = fmt.Fprintf(w, "window.__CALLS = %s;\n", data)
	})
	mux.HandleFunc("GET /artifacts/", func(w http.ResponseWriter, r *http.Request) {
		a.artifact(w, r)
	})
	mux.HandleFunc("GET /calls/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ListPath {
			a.shell(w, "Protocol Calls")
			return
		}
		if c, ok := a.call(r.URL.Path); ok {
			a.shell(w, c.Title)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/", http.NotFound)
	return mux
}

func (a SyntheticArchive) shell(w http.ResponseWriter, title string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(strings.Replace(shellHTML, "{{TITLE}}", html.EscapeString(title), 1)))
}

// artifact serves a past call's files, as Forkcast does under /artifacts/.
func (a SyntheticArchive) artifact(w http.ResponseWriter, r *http.Request) {
	m := syntheticArtifact.FindStringSubmatch(r.URL.Path)
	var c syntheticCall
	found := false
	if m != nil {
		for _, x := range a.index() {
			if x.Path == m[1]+"/"+m[2] && x.Section == "previous" {
				c, found = x, true
				break
			}
		}
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	n, _ := strconv.Atoi(c.Number)
	switch file := m[3]; {
	case file == "config.json":
		writeJSON(w, map[string]any{"title": c.Title, "date": c.Date, "agenda": fmt.Sprintf("https://example.org/pm/issues/%d", 2000+n)})
	case file == "tldr.json" && c.Summary:
		time.Sleep(a.SummaryDelay)
		writeJSON(w, map[string]any{
			"highlights": []map[string]any{{
				"topic": "Upgrade scope",
				"items": []string{fmt.Sprintf("Synthetic summary of %s: client teams agreed on the next devnet.", c.Title)},
			}},
			"action_items": []string{"Synthetic action item: publish the devnet specification."},
		})
	case file == "key_decisions.json" && c.Summary:
		writeJSON(w, map[string]any{"decisions": []map[string]any{{
			"text": fmt.Sprintf("Synthetic decision of %s: schedule EIP-%d for the devnet.", c.Title, 7000+n), "eips": []int{7000 + n},
		}}})
	case file == "transcript_corrected.vtt":
		w.Header().Set("Content-Type", "text/vtt")
		_, _ = w.Write([]byte(syntheticVTT(c)))
	case file == "chat.txt":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "00:04:15\tSynthetic Chatter\tSynthetic chat message of %s that must not be extracted.\n", c.Title)
	default:
		http.NotFound(w, r)
	}
}

// syntheticVTT is a call's transcript: 30 cues by 4 invented speakers,
// two consecutive cues per speaker.
func syntheticVTT(c syntheticCall) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	for j := range 30 {
		start := time.Duration(240+12*j) * time.Second
		fmt.Fprintf(&b, "%s --> %s\nSynthetic Speaker %d: Synthetic transcript line %d of %s. Client teams discussed the upgrade scope, and this text exists only after JavaScript runs.\n\n",
			vttTime(start), vttTime(start+10*time.Second), j/2%4+1, j+1, c.Title)
	}
	return b.String()
}

func vttTime(d time.Duration) string {
	return fmt.Sprintf("%02d:%02d:%02d.000", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
