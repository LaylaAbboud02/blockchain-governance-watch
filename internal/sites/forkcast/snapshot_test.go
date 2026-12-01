package forkcast

import (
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
// component as the ACD calls, with its summary collapsed.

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
	for _, f := range []string{"snapshot-call.html", "snapshot-calls.html"} {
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
	for _, f := range []string{"snapshot-call.html", "snapshot-calls.html", "initial-call.html"} {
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
	page, err := parseHTML(fixture(t, "snapshot-call.html"))
	if err != nil {
		t.Fatal(err)
	}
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
