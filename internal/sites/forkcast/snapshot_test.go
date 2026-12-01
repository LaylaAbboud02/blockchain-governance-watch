package forkcast

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
)

// The snapshots are pages of forkcast.org rendered on 2026-12-01 by the
// feasibility probe (local Chrome, the crawler's same-origin policy),
// sanitized (testdata/README.md). The call snapshot is a breakout call
// (aa/003), the only call page the probe rendered: the same call page
// component as the ACD calls, with its summary collapsed. The two ACD call
// snapshots are the pages the crawler itself rendered and stored in the
// accepted pilot (crawl 39), summary expanded, sanitized the same way.

// acdSnapshots are the pilot's ACD call pages and what they hold.
var acdSnapshots = []struct {
	file, url, series, title, date, agenda, overview string
	number, highlights, topics                       int
}{
	{"snapshot-acdt-105.html", "https://forkcast.org/calls/acdt/105/", "acdt", "AllCoreDevs - Testing #105", "2026-11-30",
		"https://github.com/ethereum/pm/issues/2320", "15 highlights • 4 decisions • 3 action items", 105, 15, 6},
	{"snapshot-acdc-192.html", "https://forkcast.org/calls/acdc/192/", "acdc", "AllCoreDevs - Consensus #192", "2026-11-26",
		"https://github.com/ethereum/pm/issues/2305", "11 highlights • 4 decisions • 3 action items", 192, 11, 3},
}

func blocksText(blocks []document.Block) string {
	var b strings.Builder
	for _, x := range blocks {
		b.WriteString(x.Text)
		b.WriteString(strings.Join(x.Items, "\n"))
		b.WriteString("\n")
	}
	return b.String()
}

func TestSnapshotRenderSelectors(t *testing.T) {
	for _, f := range []string{"snapshot-call.html", "snapshot-calls.html", "snapshot-acdt-105.html", "snapshot-acdc-192.html"} {
		doc, err := parseHTML(fixture(t, f))
		if err != nil {
			t.Fatal(err)
		}
		if doc.Find(RenderWait).Length() == 0 {
			t.Errorf("%s: RenderWait matches nothing", f)
		}
	}
	initial, err := parseHTML(fixture(t, "initial-call.html"))
	if err != nil {
		t.Fatal(err)
	}
	if initial.Find(RenderWait).Length() != 0 {
		t.Error("RenderWait matches the initial HTML: the browser would not wait for the content")
	}
	call, _ := parseHTML(fixture(t, "snapshot-call.html"))
	if n := call.Find(renderClick).Length(); n != 1 {
		t.Errorf("RenderClick matches %d buttons on the call page, want the collapsed summary", n)
	}
	list, _ := parseHTML(fixture(t, "snapshot-calls.html"))
	if n := list.Find(renderClick).Length(); n != 0 {
		t.Errorf("RenderClick matches %d buttons on the listing, want none", n)
	}
	for _, c := range acdSnapshots { // expanded by the crawler: nothing left to click
		page, _ := parseHTML(fixture(t, c.file))
		if n := page.Find(renderClick).Length(); n != 0 {
			t.Errorf("%s: RenderClick matches %d buttons, want none (summary expanded)", c.file, n)
		}
	}
}

func TestSnapshotInitialHTMLHasNoContent(t *testing.T) {
	body := string(fixture(t, "initial-call.html"))
	for _, s := range []string{"data-timestamp", "Sanitized transcript", "highlights", "call-transcript-content"} {
		if strings.Contains(body, s) {
			t.Errorf("initial HTML contains %q", s)
		}
	}
	if !strings.Contains(body, "renders page content with client-side React") {
		t.Error("initial HTML lacks the site's client-side rendering notice")
	}
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(body))
	if _, err := extractCall("aa", 3, doc); err == nil {
		t.Error("a document was extracted from the initial HTML")
	}
}

func TestSnapshotCall(t *testing.T) {
	page, err := parseHTML(fixture(t, "snapshot-call.html"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := extractCall("aa", 3, page)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Frame Transaction Breakout #003" {
		t.Errorf("title = %q", doc.Title)
	}
	want := map[string]any{
		"series": "aa", "call_number": 3, "call_date": "2026-09-01",
		"agenda_url": "https://github.com/ethereum/pm/issues/2206",
		// Collapsed in the snapshot: offered, not extracted.
		"summary": false, "summary_overview": "9 highlights • 2 action items", "key_decisions": false,
		"transcript_lines": 24, "transcript_turns": 2, "transcript_speakers": 2,
		"transcript_provenance": TranscriptProvenance,
	}
	for k, v := range want {
		if doc.Fields[k] != v {
			t.Errorf("field %s = %v, want %v", k, doc.Fields[k], v)
		}
	}
	if doc.Fields["editorial_provenance"] != nil || doc.Fields["series_name"] != nil {
		t.Errorf("fields = %v", doc.Fields)
	}
	text := blocksText(doc.Blocks)
	if !strings.HasPrefix(text, "Transcript\n[00:03:58] Speaker 1: Sanitized transcript sentence 1 ") {
		t.Errorf("blocks start with %q", text[:min(len(text), 120)])
	}
	for _, s := range []string{"chat message", "Copy link", "Previous", "Skip gaps", "Glamsterdam"} {
		if strings.Contains(text, s) {
			t.Errorf("document contains %q (chat or page chrome)", s)
		}
	}
	// The real page's URL is out of scope: a breakout call is not an ACD call.
	if _, err := Extract("https://forkcast.org/calls/aa/003/", fixture(t, "snapshot-call.html")); err == nil {
		t.Error("Extract accepted a breakout call")
	}
}

// TestSnapshotACDCalls: the pilot's ACD call pages extract completely and
// without duplication. Their decisions are a subsection of the expanded
// summary (there is no separate decisions card), so the summary is taken
// once, with its Decisions, Action Items and Targets each appearing once,
// every distinct decision kept, and key_decisions set (regression: the
// pilot's stored versions repeated the blocks after the Decisions heading
// as a second "Decisions" section).
func TestSnapshotACDCalls(t *testing.T) {
	for _, c := range acdSnapshots {
		t.Run(c.series, func(t *testing.T) {
			doc, err := Extract(c.url, fixture(t, c.file))
			if err != nil {
				t.Fatal(err)
			}
			if doc.Title != c.title {
				t.Errorf("title = %q", doc.Title)
			}
			want := map[string]any{
				"series": c.series, "call_number": c.number, "call_date": c.date, "agenda_url": c.agenda,
				"series_name": Series[c.series], "summary": true, "key_decisions": true, "summary_overview": c.overview,
				"transcript_lines": 24, "transcript_provenance": TranscriptProvenance, "editorial_provenance": EditorialProvenance,
			}
			for k, v := range want {
				if doc.Fields[k] != v {
					t.Errorf("field %s = %v, want %v", k, doc.Fields[k], v)
				}
			}
			if got, ok := doc.Fields["editorial_sections"].([]string); !ok || len(got) != 1 || got[0] != "Summary" {
				t.Errorf("editorial sections = %v, want [Summary] only", doc.Fields["editorial_sections"])
			}

			headings := map[string]int{}
			var h2 []string
			for _, b := range doc.Blocks {
				if b.Type == document.BlockHeading {
					headings[b.Text]++
					if b.Level == 2 {
						h2 = append(h2, b.Text)
					}
				}
			}
			if len(h2) != 2 || h2[0] != "Summary"+aiLabel || h2[1] != "Transcript" {
				t.Errorf("sections = %q, want the labeled summary and the transcript", h2)
			}
			for _, h := range []string{"Decisions", "Action Items", "Targets"} {
				if headings[h] != 1 {
					t.Errorf("heading %q appears %d times, want once", h, headings[h])
				}
			}

			text := blocksText(doc.Blocks)
			for kind, n := range map[string]int{"highlight": c.highlights, "decision": 4, "action item": 3, "target": 3} {
				for i := 1; i <= n; i++ {
					item := fmt.Sprintf("Sanitized %s %d.", kind, i)
					if k := strings.Count(text, item); k != 1 {
						t.Errorf("%q appears %d times, want once", item, k)
					}
				}
			}
			for i := 1; i <= c.topics; i++ {
				if k := strings.Count(text, fmt.Sprintf("Sanitized topic %d\n", i)); k != 1 {
					t.Errorf("topic %d appears %d times, want once", i, k)
				}
			}
			for i := 1; i <= 24; i++ {
				if k := strings.Count(text, fmt.Sprintf("Sanitized transcript sentence %d about", i)); k != 1 {
					t.Errorf("transcript line %d appears %d times, want once", i, k)
				}
			}
			for _, s := range []string{"chat message", "Copy link", "Skip gaps", "Previous", "TL;DR"} {
				if strings.Contains(text, s) {
					t.Errorf("document contains %q (chat or page chrome)", s)
				}
			}
		})
	}
}

func TestSnapshotListingLinks(t *testing.T) {
	links, err := Links(SeedURL, SeedURL, fixture(t, "snapshot-calls.html"))
	if err != nil {
		t.Fatal(err)
	}
	var followed []string
	for _, l := range links {
		if l.Follow == 0 {
			continue
		}
		followed = append(followed, l.URL)
		if !InScope(l.URL) {
			t.Errorf("followed link out of scope: %s", l.URL)
		}
	}
	// 147 past ACD calls; the upcoming acde/250 and acdc/193 are recorded only.
	if len(followed) != 147 {
		t.Fatalf("followed %d calls, want 147", len(followed))
	}
	if followed[0] != "https://forkcast.org/calls/acdt/105/" || followed[146] != "https://forkcast.org/calls/acde/208/" {
		t.Errorf("first and last followed = %s, %s", followed[0], followed[146])
	}
	recorded := map[string]bool{}
	for _, l := range links {
		recorded[l.URL] = true
		if strings.Contains(l.URL, "/calls/aa/") && l.Follow != 0 {
			t.Errorf("breakout call followed: %s", l.URL)
		}
	}
	for _, u := range []string{"https://forkcast.org/calls/acde/250/", "https://forkcast.org/calls/acdc/193/"} {
		if !recorded[u] {
			t.Errorf("upcoming call %s not recorded", u)
		}
	}
}

func TestSnapshotCallLinksAreRecordedOnly(t *testing.T) {
	const page = "https://forkcast.org/calls/acde/249/"
	links, err := Links(page, page, fixture(t, "snapshot-call.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(links) == 0 {
		t.Fatal("no links recorded")
	}
	for _, l := range links {
		if l.Follow != 0 {
			t.Errorf("link followed from a call page: %+v", l)
		}
	}
}

func TestSnapshotsAreNotBotChallenges(t *testing.T) {
	header := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
	for _, f := range []string{"snapshot-call.html", "snapshot-calls.html", "initial-call.html", "snapshot-acdt-105.html", "snapshot-acdc-192.html"} {
		v := sitestop.Classify(pagefetch.Response{StatusCode: http.StatusOK, Header: header, Body: fixture(t, f)})
		if v.Signal != sitestop.Success {
			t.Errorf("%s: classified %v (%s: %s), want success", f, v.Signal, v.Kind, v.Reason)
		}
	}
}

// TestSnapshotsHoldNoRealTranscript: the committed call page holds only the
// sanitizer's placeholders and speaker labels, never a real transcript or
// chat line or a participant's name (transcripts stay out of Git).
func TestSnapshotsHoldNoRealTranscript(t *testing.T) {
	for _, f := range []string{"snapshot-call.html", "snapshot-acdt-105.html", "snapshot-acdc-192.html"} {
		t.Run(f, func(t *testing.T) { holdsNoRealTranscript(t, f) })
	}
}

func holdsNoRealTranscript(t *testing.T, file string) {
	page, err := parseHTML(fixture(t, file))
	if err != nil {
		t.Fatal(err)
	}
	// Summary items and topic headings are placeholders too.
	page.Find("#call-summary-content li").Each(func(_ int, li *goquery.Selection) {
		if v := collapse(li.ChildrenFiltered("span").First().Text()); !strings.HasPrefix(v, "Sanitized ") {
			t.Errorf("summary item %q is not a placeholder", v)
		}
	})
	page.Find("#call-summary-content h3").Each(func(_ int, h *goquery.Selection) {
		if v := collapse(h.Text()); !strings.HasPrefix(v, "Sanitized topic ") && v != "Decisions" && v != "Action Items" && v != "Targets" {
			t.Errorf("summary heading %q is not a placeholder", v)
		}
	})
	rows := page.Find("#call-transcript-content [data-timestamp], #call-chat-content [data-chat-timestamp]")
	if rows.Length() == 0 {
		t.Fatal("no transcript or chat rows found")
	}
	rows.Each(func(_ int, row *goquery.Selection) {
		spans := row.Find("span")
		text := collapse(spans.Last().Text())
		speaker := ""
		spans.EachWithBreak(func(_ int, s *goquery.Selection) bool {
			if v := collapse(s.Text()); strings.HasSuffix(v, ":") {
				speaker = v
				return false
			}
			return true
		})
		if !strings.HasPrefix(speaker, "Speaker ") {
			t.Errorf("speaker label %q is not a placeholder", speaker)
		}
		if !strings.HasPrefix(text, "Sanitized transcript sentence ") && !strings.HasPrefix(text, "Sanitized chat message ") {
			t.Errorf("row text %q is not a placeholder", text)
		}
	})
}
