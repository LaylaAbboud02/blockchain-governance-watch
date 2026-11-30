package bitcointalk

// Regression tests on sanitized copies of real forum pages, saved manually in
// a browser on 2026-11-29 (testdata/README.md). They pin what the synthetic
// fixtures can only assume: the real markup, page index and encoding.

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
)

// listedTopics returns the canonical URLs of the topics in a listing page's
// topic table (the subject links, span[id^=msg_] a).
func listedTopics(t *testing.T, body []byte) map[string]bool {
	t.Helper()
	doc, err := parseHTML(body)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	doc.Find(`span[id^="msg_"] a`).Each(func(_ int, a *goquery.Selection) {
		out[a.AttrOr("href", "")] = true
	})
	return out
}

func boardOffsets(offsets ...int) []string {
	var out []string
	for _, o := range offsets {
		out = append(out, fmt.Sprintf("%s/index.php?board=6.%d", forum, o))
	}
	return out
}

func span(from, to int) []int {
	var out []int
	for o := from; o <= to; o += 40 {
		out = append(out, o)
	}
	return out
}

func TestSnapshotListingPages(t *testing.T) {
	common := []string{
		forum + "/index.php?action=help", forum + "/index.php?action=search",
		forum + "/index.php?action=login", forum + "/index.php?action=register",
		forum + "/index.php?action=profile;u=1",
	}
	cases := []struct {
		file, url  string
		pagination []string
		recorded   []string // out-of-scope links that must be recorded only
	}{
		// Page 1 links pages 2-51 and the last page (355); child boards are
		// listed on the first page only.
		{"snapshot-board-6.0.html", SeedURL, boardOffsets(append(span(40, 2000), 14160)...),
			append([]string{forum + "/index.php?board=37.0", forum + "/index.php?board=6.0;sort=last_post"}, common...)},
		// Page 2 links pages 1 and 3-52 (plus « and » to 1 and 3) and page 355.
		{"snapshot-board-6.40.html", forum + "/index.php?board=6.40", boardOffsets(append(append([]int{0}, span(80, 2040)...), 14160)...),
			append([]string{forum + "/index.php?board=6.40;sort=last_post"}, common...)},
	}
	union := map[string]bool{}
	for _, c := range cases {
		body := fixture(t, c.file)
		ls, err := Links(c.url, c.url, body)
		if err != nil {
			t.Fatal(err)
		}
		var pages []string
		topics := map[string]bool{}
		for _, l := range ls {
			switch l.Follow {
			case sites.FollowSameDepth:
				if !slices.Contains(pages, l.URL) {
					pages = append(pages, l.URL)
				}
			case sites.Follow:
				topics[l.URL] = true
			}
		}
		slices.Sort(pages)
		want := slices.Clone(c.pagination)
		slices.Sort(want)
		if !slices.Equal(pages, want) {
			t.Errorf("%s: pagination followed %d pages, want %d:\n%v", c.file, len(pages), len(want), pages)
		}

		// Exactly the 40 topics of the topic table: no child-board topics,
		// "new"/"unread" or last-post links, later topic pages or sticky
		// duplicates.
		listed := listedTopics(t, body)
		if len(listed) != 40 || len(topics) != 40 {
			t.Fatalf("%s: %d listed topics, %d followed, want 40 each", c.file, len(listed), len(topics))
		}
		for u := range topics {
			if !listed[u] {
				t.Errorf("%s: followed %s, which is not in the topic table", c.file, u)
			}
			union[u] = true
		}

		// Out-of-scope links on the real page are recorded, never followed.
		recorded := map[string]bool{}
		for _, l := range ls {
			if l.Follow == sites.RecordOnly {
				recorded[l.URL] = true
			}
		}
		for _, u := range c.recorded {
			if !recorded[u] {
				t.Errorf("%s: %s not recorded as out of scope", c.file, u)
			}
		}
		for _, l := range ls {
			if l.Follow != sites.RecordOnly && (strings.Contains(l.URL, "action=") || strings.Contains(l.URL, "sort=") ||
				strings.Contains(l.URL, ".msg") || strings.Contains(l.URL, ".new")) {
				t.Errorf("%s: out-of-scope link followed: %s", c.file, l.URL)
			}
		}
	}
	t.Logf("distinct topics on the two listing pages: %d", len(union))
	if len(union) < 79 {
		t.Errorf("only %d distinct topics on two listing pages", len(union))
	}
}

func TestSnapshotTopicPage(t *testing.T) {
	body := fixture(t, "snapshot-topic-5595857.html")
	// The page is stored as the forum sends it: windows-1252 bytes (0x92 is
	// a right single quote), so this test exercises the charset decoding.
	if !bytes.Contains(body, []byte{0x92}) || !bytes.Contains(body, []byte{0xE9}) {
		t.Fatal("fixture lost its windows-1252 bytes")
	}
	page := forum + "/index.php?topic=5595857.0"
	d, err := Extract(page, body)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Sanitized topic 5595857" {
		t.Errorf("title = %q", d.Title)
	}
	want := map[string]any{
		"topic_id": 5595857, "board": 6, "board_name": "Development & Technical Discussion",
		"author": "member1", "posted": "October 04, 2026, 02:01:01 PM", "page_offset": 0, "posts": 8,
		"topic_pages": 1, "thread_complete": true,
	}
	for k, v := range want {
		if d.Fields[k] != v {
			t.Errorf("field %s = %#v, want %#v", k, d.Fields[k], v)
		}
	}
	authors := []string{"member1", "member3", "member1", "member5", "member6", "member1", "member1", "member7"}
	if got, _ := d.Fields["post_authors"].([]string); !slices.Equal(got, authors) {
		t.Errorf("post_authors = %v", got)
	}
	dates, _ := d.Fields["post_dates"].([]string)
	if len(dates) != 8 || dates[7] != "October 23, 2026, 06:05:15 PM" {
		t.Errorf("post_dates = %v", dates)
	}

	var headings, quotes int
	text := ""
	for _, b := range d.Blocks {
		switch b.Type {
		case "heading":
			headings++
		case "quote":
			quotes++
		}
		text += b.Text + "\n"
	}
	if headings != 8 || quotes != 2 {
		t.Errorf("%d headings and %d quotes, want 8 and 2", headings, quotes)
	}
	if !strings.Contains(text, "it\u2019s the first one (caf\u00e9)") {
		t.Errorf("windows-1252 text not decoded:\n%s", text)
	}
	// Poster details, signatures, buttons and navigation stay out.
	for _, junk := range []string{"Sanitized signature", "Sanitized personal text", "Activity", "Merit", "Legendary",
		"View Profile", "(OP)", "#2", "Bitcoin Forum", "Pages:", "External link", "\uFFFD"} {
		if strings.Contains(text, junk) {
			t.Errorf("document contains %q", junk)
		}
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}

	ls, err := Links(page, page, body)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range ls {
		if l.Follow != sites.RecordOnly {
			t.Errorf("topic page follows %s", l.URL)
		}
	}
	if len(ls) == 0 {
		t.Error("no links recorded from the posts")
	}
}

// TestSnapshotsAreNotBotChallenges: the site-wide stop rules (D-51) treat the
// real pages as ordinary successful responses, so a normal page cannot stop
// the site by mistake.
func TestSnapshotsAreNotBotChallenges(t *testing.T) {
	header := http.Header{"Content-Type": {"text/html; charset=ISO-8859-1"}}
	for _, f := range []string{"snapshot-board-6.0.html", "snapshot-board-6.40.html", "snapshot-topic-5595857.html"} {
		v := sitestop.Classify(fetch.Response{StatusCode: http.StatusOK, Header: header, Body: fixture(t, f)})
		if v.Signal != sitestop.Success {
			t.Errorf("%s: classified %v (%s: %s), want success", f, v.Signal, v.Kind, v.Reason)
		}
	}
}

// TestEditedPostKeepsItsOriginalDate: an edited first post carries the edit
// note in its date line, as the live forum serves it (observed in the
// 2026-11-30 pilot's stored pages): <span class="edited" title="Last edit:
// …">DATE</span><span class="editplain"><br />Last edit: … by …</span>.
// posted and post_dates keep only the original date.
func TestEditedPostKeepsItsOriginalDate(t *testing.T) {
	body, err := os.ReadFile("testdata/snapshot-topic-5595857.html")
	if err != nil {
		t.Fatal(err)
	}
	const plain = `<div class="smalltext">October 04, 2026, 02:01:01 PM</div>`
	const edited = `<div class="smalltext"><span title="Last edit: October 05, 2026, 09:30:00 AM by member1" class="edited">October 04, 2026, 02:01:01 PM</span><span class="editplain"><br />Last edit: October 05, 2026, 09:30:00 AM by member1</span></div>`
	if bytes.Count(body, []byte(plain)) != 1 {
		t.Fatal("fixture date line not found")
	}
	body = bytes.Replace(body, []byte(plain), []byte(edited), 1)
	d, err := Extract(forum+"/index.php?topic=5595857.0", body)
	if err != nil {
		t.Fatal(err)
	}
	if d.Fields["posted"] != "October 04, 2026, 02:01:01 PM" {
		t.Errorf("posted = %q, want the original date only", d.Fields["posted"])
	}
	dates, _ := d.Fields["post_dates"].([]string)
	if len(dates) == 0 || dates[0] != "October 04, 2026, 02:01:01 PM" {
		t.Errorf("post_dates[0] = %v", dates)
	}
	for _, s := range dates {
		if strings.Contains(s, "Last edit") {
			t.Errorf("post date %q contains the edit note", s)
		}
	}
}
