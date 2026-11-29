package bitcointalk

// All tests use the synthetic fixtures in testdata/ and local httptest
// servers on 127.0.0.1; nothing contacts bitcointalk.org.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

const forum = "https://bitcointalk.org"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSiteDefinition(t *testing.T) {
	s := Site()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.FetchEnabled || s.Local {
		t.Fatal("bitcointalk.org must stay disabled and not local until a live crawl is authorized")
	}
	if s.Scheme != "https" || s.Host != "bitcointalk.org" || s.Method != sites.FetchHTTP {
		t.Fatalf("site = %s://%s via %s", s.Scheme, s.Host, s.Method)
	}
	if s.RateInterval < 2*time.Second {
		t.Fatalf("rate interval %v, want the conservative provisional 2s", s.RateInterval)
	}
	if s.Limits != (sites.Limits{MaxPages: 600, MaxDepth: 1}) {
		t.Fatalf("limits = %+v", s.Limits)
	}
	if _, err := s.CheckFetch(SeedURL); err == nil {
		t.Fatal("CheckFetch accepted a bitcointalk.org URL with fetching disabled")
	}
	if !IsListing(SeedURL) {
		t.Fatal("the seed is not a listing page")
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]struct {
		kind      Kind
		canonical string
	}{
		"/index.php?board=6.0":                  {BoardPage, forum + "/index.php?board=6.0"},
		"/index.php?board=6.40":                 {BoardPage, forum + "/index.php?board=6.40"},
		"/index.php?board=06.040":               {BoardPage, forum + "/index.php?board=6.40"},
		"/index.php?PHPSESSID=abc;board=6.80":   {BoardPage, forum + "/index.php?board=6.80"},
		"/index.php?topic=200001.0":             {TopicPage, forum + "/index.php?topic=200001.0"},
		"/index.php?topic=200001":               {TopicPage, forum + "/index.php?topic=200001.0"},
		"/index.php?topic=0200001.00":           {TopicPage, forum + "/index.php?topic=200001.0"},
		"/index.php?topic=200001.0&PHPSESSID=x": {TopicPage, forum + "/index.php?topic=200001.0"},
		// Out of scope.
		"/index.php?board=1.0":                       {Other, ""}, // another board
		"/index.php?board=12.0":                      {Other, ""}, // a child board
		"/index.php?board=6.0;sort=subject":          {Other, ""},
		"/index.php?board=6.0;all":                   {Other, ""},
		"/index.php?board=6":                         {Other, ""},
		"/index.php?topic=200001.20":                 {Other, ""}, // later topic pages
		"/index.php?topic=200001.msg2000011":         {Other, ""}, // single messages
		"/index.php?topic=200001.new":                {Other, ""},
		"/index.php?topic=0.0":                       {Other, ""},
		"/index.php?topic=200001.0;prev_next=prev":   {Other, ""},
		"/index.php?action=profile;u=3":              {Other, ""},
		"/index.php?action=login":                    {Other, ""},
		"/index.php?action=register":                 {Other, ""},
		"/index.php?action=search":                   {Other, ""},
		"/index.php?action=printpage;topic=200001.0": {Other, ""},
		"/index.php":                                 {Other, ""},
		"/index.php?board=6.x":                       {Other, ""},
		"/other.php?board=6.0":                       {Other, ""},
	}
	for path, want := range cases {
		u, err := url.Parse(forum + path)
		if err != nil {
			t.Fatal(err)
		}
		kind, canonical := Classify(forum, u)
		if kind != want.kind || canonical != want.canonical {
			t.Errorf("Classify(%s) = %v %q, want %v %q", path, kind, canonical, want.kind, want.canonical)
		}
	}
	// Another host or scheme is never in scope.
	for _, raw := range []string{"https://othersite.example.test/index.php?board=6.0", "http://bitcointalk.org/index.php?board=6.0"} {
		u, _ := url.Parse(raw)
		if kind, _ := Classify(forum, u); kind != Other {
			t.Errorf("Classify(%s) = %v, want Other", raw, kind)
		}
	}
}

func followed(ls []sites.Link) map[string]sites.FollowKind {
	out := map[string]sites.FollowKind{}
	for _, l := range ls {
		if l.Follow != sites.RecordOnly {
			out[l.URL] = l.Follow
		}
	}
	return out
}

func TestBoardPageLinks(t *testing.T) {
	ls, err := Links(SeedURL, SeedURL, fixture(t, "board-6.html"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]sites.FollowKind{
		// Pagination, same depth.
		forum + "/index.php?board=6.40":    sites.FollowSameDepth,
		forum + "/index.php?board=6.80":    sites.FollowSameDepth,
		forum + "/index.php?board=6.13960": sites.FollowSameDepth,
		// Topics (first page), one level deeper; the session ID and leading
		// zeros are canonicalized. The moved topic is followed; its page
		// names another board, so extraction rejects it (TestExtractRejects).
		forum + "/index.php?topic=100001.0": sites.Follow,
		forum + "/index.php?topic=200001.0": sites.Follow,
		forum + "/index.php?topic=200002.0": sites.Follow,
		forum + "/index.php?topic=300001.0": sites.Follow,
		forum + "/index.php?topic=200003.0": sites.Follow,
	}
	got := followed(ls)
	if len(got) != len(want) {
		t.Errorf("followed %d links, want %d: %v", len(got), len(want), got)
	}
	for u, k := range want {
		if got[u] != k {
			t.Errorf("%s: follow = %v, want %v", u, got[u], k)
		}
	}

	// Everything else is recorded, never followed.
	recorded := map[string]bool{}
	for _, l := range ls {
		recorded[l.URL] = true
		if l.URL == SeedURL {
			t.Error("the page links to itself")
		}
	}
	for _, u := range []string{
		forum + "/index.php?action=profile;u=103", forum + "/index.php?action=login",
		forum + "/index.php?action=search", forum + "/index.php?board=12.0", forum + "/index.php?board=1.0",
		forum + "/index.php?board=6.0;sort=subject", forum + "/index.php?topic=200001.20",
		"https://ads.example.test/click?id=1", "https://othersite.example.test/",
	} {
		if !recorded[u] {
			t.Errorf("%s not recorded", u)
		}
		if _, ok := got[u]; ok {
			t.Errorf("%s is followed", u)
		}
	}
}

func TestTopicPageLinksAreRecordedOnly(t *testing.T) {
	page := forum + "/index.php?topic=200001.0"
	ls, err := Links(page, page, fixture(t, "topic.html"))
	if err != nil {
		t.Fatal(err)
	}
	if got := followed(ls); len(got) != 0 {
		t.Fatalf("topic page follows %v", got)
	}
	var urls []string
	for _, l := range ls {
		urls = append(urls, l.URL)
	}
	// Only links inside posts: a canonical topic link and an external paper,
	// plus the quote header's message link; no navigation, profiles,
	// signatures, buttons or advertisements.
	want := []string{
		forum + "/index.php?topic=200009.0",
		"https://example.test/paper.pdf",
		forum + "/index.php?topic=200001.msg2000011",
	}
	sort.Strings(urls)
	sort.Strings(want)
	if !slices.Equal(urls, want) {
		t.Fatalf("links = %v\nwant %v", urls, want)
	}
}

func blockTexts(d document.Document) string {
	var b strings.Builder
	for _, bl := range d.Blocks {
		b.WriteString(string(bl.Type) + ": " + bl.Text + strings.Join(bl.Items, "|") + "\n")
	}
	return b.String()
}

func TestExtractTopic(t *testing.T) {
	d, err := Extract(forum+"/index.php?topic=200001.0", fixture(t, "topic.html"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Synthetic: compact block relay latency" {
		t.Errorf("title = %q", d.Title)
	}
	wantFields := map[string]any{
		"topic_id": 200001, "board": 6, "board_name": "Development & Technical Discussion",
		"author": "dev_c", "posted": "March 03, 2015, 04:12:55 PM", "page_offset": 0, "posts": 4,
		"post_authors": []string{"dev_c", "dev_d", "Guest", "dev_c"},
		"post_dates": []string{"March 03, 2015, 04:12:55 PM", "March 03, 2015, 05:30:10 PM",
			"March 04, 2015, 09:01:00 AM", "March 04, 2015, 10:20:00 AM"},
		// The synthetic topic has three pages; only the first is read.
		"topic_pages": 3, "thread_complete": false,
	}
	for k, want := range wantFields {
		got := d.Fields[k]
		if ws, ok := want.([]string); ok {
			if gs, _ := got.([]string); !slices.Equal(gs, ws) {
				t.Errorf("field %s = %v, want %v", k, got, want)
			}
			continue
		}
		if got != want {
			t.Errorf("field %s = %v (%T), want %v", k, got, got, want)
		}
	}
	if len(d.Fields) != len(wantFields) {
		t.Errorf("fields = %v", d.Fields)
	}

	want := []document.Block{
		{Type: document.BlockHeading, Level: 2, Text: "Post 1 by dev_c, March 03, 2015, 04:12:55 PM"},
		{Type: document.BlockParagraph, Text: "Measurements from three synthetic nodes show relay latency of about 200 ms for full blocks. " +
			"With compact blocks the median drops below 50 ms . Details: an earlier synthetic thread and a synthetic paper."},
		{Type: document.BlockHeading, Level: 2, Text: "Post 2 by dev_d, March 03, 2015, 05:30:10 PM"},
		{Type: document.BlockParagraph, Text: "Quote from: dev_c on March 03, 2015, 04:12:55 PM"},
		{Type: document.BlockQuote, Text: "Quote from: dev_x on March 01, 2015 Nested synthetic quote. With compact blocks the median drops below 50 ms."},
		{Type: document.BlockParagraph, Text: "Which peers did you connect to for the measurement?"},
		{Type: document.BlockHeading, Level: 2, Text: "Post 3 by Guest, March 04, 2015, 09:01:00 AM"},
		{Type: document.BlockParagraph, Text: "A synthetic guest reply without a profile."},
		{Type: document.BlockHeading, Level: 2, Text: "Post 4 by dev_c, March 04, 2015, 10:20:00 AM"},
		{Type: document.BlockParagraph, Text: "The test harness:"},
		{Type: document.BlockCode, Text: "bitcoind -regtest -blocksonly=0\n\u00a0\u00a0getpeerinfo"},
	}
	if !slices.EqualFunc(d.Blocks, want, func(a, b document.Block) bool {
		return a.Type == b.Type && a.Level == b.Level && a.Text == b.Text
	}) {
		t.Fatalf("blocks:\n%s\nwant:\n%s", blockTexts(d), blockTexts(document.Document{Blocks: want}))
	}

	// Clutter never reaches the document.
	all := blockTexts(d) + d.Title
	for _, junk := range []string{"SIGNATURE", "Signature", "Activity", "Merit", "Legendary", "View Profile",
		"Last edit", "Quote\n", "Sponsored", "Bitcoin Forum", "Search", "Login", "Code:", "Pages:", "Terms"} {
		if strings.Contains(all, junk) {
			t.Errorf("document contains %q:\n%s", junk, all)
		}
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractRejects(t *testing.T) {
	topic := fixture(t, "topic.html")
	cases := map[string]struct {
		url  string
		body []byte
		want string
	}{
		"another board": {forum + "/index.php?topic=300001.0", fixture(t, "topic-other-board.html"), "belongs to board 1"},
		"board page":    {SeedURL, fixture(t, "board-6.html"), "not the first page of a topic"},
		"later page":    {forum + "/index.php?topic=200001.20", topic, "not the first page of a topic"},
		"no posts": {forum + "/index.php?topic=200001.0",
			[]byte(`<div class="nav"><a class="nav" href="https://bitcointalk.org/index.php?board=6.0">D</a></div>`), "no posts"},
		"no board": {forum + "/index.php?topic=200001.0",
			[]byte(strings.ReplaceAll(string(topic), "board=6.0", "action=help")), "names no board"},
	}
	for name, c := range cases {
		_, err := Extract(c.url, c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error = %v, want %q", name, err, c.want)
		}
	}
}

// TestSyntheticForumPaginationReaches500Topics walks the synthetic forum the
// way the crawler does (breadth first, the site's link rules, depth and page
// limits, a seen set) over a local server, without the queue or database
// (internal/e2e runs the full pipeline). The forum is the size of the real
// board (355 listing pages) with the real page index (a 50-page window and
// the last page), so the 600-URL limit is shared between listing pages and
// topics as it would be live.
func TestSyntheticForumPaginationReaches500Topics(t *testing.T) {
	f := SyntheticForum{Topics: 355 * 40, PerPage: 40}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()
	site := Site()
	seed := srv.URL + "/index.php?board=6.0"

	type item struct {
		url   string
		depth int
	}
	queue := []item{{seed, 0}}
	seen := map[string]bool{seed: true}
	var boards, topics int
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		resp, err := http.Get(it.url)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d %v", it.url, resp.StatusCode, err)
		}
		if IsListing(it.url) {
			boards++
		} else {
			topics++
			d, err := Extract(it.url, body)
			if err != nil {
				t.Fatalf("%s: %v", it.url, err)
			}
			if d.Fields["posts"] != 3 || d.Fields["board"] != BoardID {
				t.Fatalf("%s: fields %v", it.url, d.Fields)
			}
		}
		ls, err := Links(it.url, it.url, body)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ls {
			depth := it.depth + 1
			if l.Follow == sites.FollowSameDepth {
				depth = it.depth
			}
			if l.Follow == sites.RecordOnly || !l.Internal || seen[l.URL] || depth > site.Limits.MaxDepth ||
				len(seen) >= site.Limits.MaxPages {
				continue
			}
			seen[l.URL] = true
			queue = append(queue, item{l.URL, depth})
		}
	}
	t.Logf("crawled %d listing pages and %d topics", boards, topics)
	if boards+topics != site.Limits.MaxPages {
		t.Fatalf("crawled %d pages, want the %d-page limit", boards+topics, site.Limits.MaxPages)
	}
	if topics < 500 {
		t.Fatalf("only %d distinct topics within the page limit", topics)
	}
}
