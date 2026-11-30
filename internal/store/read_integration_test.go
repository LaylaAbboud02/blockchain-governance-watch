//go:build integration

package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// Read queries of the API (Milestone 6) and the full-text index of
// migration 00006, against the disposable test database.

// storeDoc completes a one-URL crawl of url with doc and returns the page ID.
func storeDoc(t *testing.T, s *Store, site, url string, doc *document.Document) int64 {
	t.Helper()
	_, ids, err := s.CreateCrawlWithURLs(context.Background(), site, []string{url}, SeedOnly(1))
	if err != nil {
		t.Fatal(err)
	}
	c := mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: testFetch("<p>" + doc.Title + "</p>"), Document: doc})
	return c.PageID
}

func bip(title string, blocks ...document.Block) *document.Document {
	return &document.Document{Title: title, Blocks: blocks, Fields: map[string]any{"status": "Final"}}
}

func para(text string) document.Block {
	return document.Block{Type: document.BlockParagraph, Text: text}
}

func search(t *testing.T, s *Store, q SearchQuery) ([]SearchHit, int) {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 20
	}
	hits, total, err := s.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("Search(%+v): %v", q, err)
	}
	return hits, total
}

func TestSearchFindsTitlesAndAllBlockKinds(t *testing.T) {
	s, _ := newTestStore(t)
	segwit := storeDoc(t, s, "bips", "https://bips.dev/141/", bip("BIP 141: Segregated Witness",
		para("Defines a new structure called a witness that is committed to blocks separately."),
		document.Block{Type: document.BlockList, Items: []string{"transaction malleability fix", "script versioning"}},
		document.Block{Type: document.BlockTable, Header: []string{"Field", "Size"}, Rows: [][]string{{"marker", "1 byte"}, {"flag", "nonzero"}}},
		document.Block{Type: document.BlockCode, Text: "OP_CHECKSIG"},
		document.Block{Type: document.BlockQuote, Text: "quoted governance discussion"},
		document.Block{Type: document.BlockHeading, Level: 2, Text: "Deployment rationale"}))
	other := storeDoc(t, s, "bitcointalk", "https://bitcointalk.org/index.php?topic=1.0", bip("Witness discussion thread",
		para("Forum users discuss the soft fork.")))

	for q, want := range map[string]int64{
		"malleability": segwit, // list item
		"nonzero":      segwit, // table cell
		"marker":       segwit, // table cell
		"Size":         segwit, // table header
		"op_checksig":  segwit, // code
		"governance":   segwit, // quote
		"rationale":    segwit, // heading
		"soft fork":    other,
		`"soft fork"`:  other, // phrase
		"forum":        other,
	} {
		hits, total := search(t, s, SearchQuery{Text: q})
		if total != 1 || len(hits) != 1 || hits[0].PageID != want {
			t.Errorf("%q: %d hits %+v, want page %d", q, total, hits, want)
		}
	}
	// Stemming: "committing" and "witnesses" match "committed" and "witness".
	if _, total := search(t, s, SearchQuery{Text: "committing witnesses"}); total != 1 {
		t.Errorf("stemmed query: %d hits, want 1", total)
	}
	// Block type names and JSON keys are not indexed.
	for _, q := range []string{"paragraph", "table", "items", "header"} {
		if _, total := search(t, s, SearchQuery{Text: q}); total != 0 {
			t.Errorf("%q matched %d documents; block types and keys must not be indexed", q, total)
		}
	}
	// A title match (weight A) ranks above a content-only match (weight B):
	// "rationale" is only in BIP 141's content, and in this document's title.
	titled := storeDoc(t, s, "bips", "https://bips.dev/2/", bip("BIP 2: Rationale guide", para("process text")))
	hits, total := search(t, s, SearchQuery{Text: "rationale"})
	if total != 2 || hits[0].PageID != titled || hits[1].PageID != segwit || hits[0].Rank <= hits[1].Rank {
		t.Errorf("ranking %+v", hits)
	}
	if _, total := search(t, s, SearchQuery{Text: "witness"}); total != 2 {
		t.Errorf("witness: %d", total)
	}
	// Site filter.
	if hits, total := search(t, s, SearchQuery{Text: "witness", Site: "bitcointalk"}); total != 1 || hits[0].PageID != other {
		t.Errorf("site filter: %d %+v", total, hits)
	}
	// Exclusion and OR.
	if _, total := search(t, s, SearchQuery{Text: "witness -forum"}); total != 1 {
		t.Errorf("exclusion: %d", total)
	}
	if _, total := search(t, s, SearchQuery{Text: "malleability OR forum"}); total != 2 {
		t.Errorf("OR: %d", total)
	}
}

func TestSearchHeadlinesHighlightMatchesAsPlainText(t *testing.T) {
	s, _ := newTestStore(t)
	// Scraped text that looks like HTML or holds the marker characters.
	storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9: Version bits",
		para("Text with <script>alert(1)</script> markup and fake markers; version bits signal soft forks.")))
	hits, _ := search(t, s, SearchQuery{Text: "soft forks"})
	if len(hits) != 1 {
		t.Fatalf("hits %+v", hits)
	}
	h := hits[0].Headline
	if !strings.Contains(h, HighlightStart+"soft"+HighlightStop) || !strings.Contains(h, HighlightStart+"forks"+HighlightStop) {
		t.Errorf("headline %q does not mark the matches", h)
	}
	if strings.Contains(h, HighlightStart+"fake") {
		t.Errorf("headline %q keeps markers from the page", h)
	}
	if strings.Contains(h, "<b>") {
		t.Errorf("headline %q uses PostgreSQL's default HTML markers", h)
	}
	hits, _ = search(t, s, SearchQuery{Text: "version"})
	if len(hits) != 1 || !strings.Contains(hits[0].TitleHeadline, HighlightStart+"Version"+HighlightStop) {
		t.Errorf("title headline %+v", hits)
	}
}

func TestSearchHandlesSpecialInput(t *testing.T) {
	s, _ := newTestStore(t)
	storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9: Version bits", para("soft forks")))
	for _, q := range []string{`"unterminated`, "!!!", "a & | ! ( ) : * <->", `'; DROP TABLE pages; --`,
		"the and of", "\\", "%_", "ü€😀", strings.Repeat("x", 500)} {
		if _, _, err := s.Search(context.Background(), SearchQuery{Text: q, Limit: 10}); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	// Stop words only: a valid query that matches nothing.
	if _, total := search(t, s, SearchQuery{Text: "the and of"}); total != 0 {
		t.Errorf("stop words matched %d", total)
	}
	if n := count(t, s.pool, `SELECT count(*) FROM pages`); n != 1 {
		t.Errorf("pages: %d", n)
	}
	if _, _, err := s.Search(context.Background(), SearchQuery{Text: "  "}); err == nil {
		t.Error("empty query accepted")
	}
}

// distinctWords returns n distinct words joined by spaces. With cjk, each
// word is two CJK ideographs (6 bytes); otherwise each is a hyphenated
// compound, which the parser indexes as the compound plus each part.
func distinctWords(n int, cjk bool) string {
	var b strings.Builder
	for i := range n {
		if cjk {
			b.WriteString(string([]rune{rune(0x4E00 + i%20000), rune(0x4E00 + i/20000)}))
		} else {
			fmt.Fprintf(&b, "x%x-y%x-z%x", i, i, i)
		}
		b.WriteByte(' ')
	}
	return b.String()
}

// distinctAlpha returns n distinct lowercase words joined by spaces.
func distinctAlpha(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("q")
		for v := i; ; v /= 26 {
			b.WriteByte(byte('a' + v%26))
			if v < 26 {
				break
			}
		}
		b.WriteByte(' ')
	}
	return b.String()
}

// TestSearchIndexingNeverRejectsLargeDocuments: a tsvector holds at most
// 1 MB of lexemes and positions. Dense multibyte text and hyphenated
// compounds (several lexemes per word) exceed that within the indexed
// prefix; the version must still be stored in full, and stay
// searchable by its leading text, instead of failing the insert.
func TestSearchIndexingNeverRejectsLargeDocuments(t *testing.T) {
	s, _ := newTestStore(t)
	cases := []struct {
		name  string
		title string
		text  string
	}{
		{"multibyte content", "BIP 900: openingmarker", "openingmarker " + distinctWords(170_000, true)},
		{"hyphenated content", "BIP 901: openingmarker", "openingmarker " + distinctWords(40_000, false)},
		// Document validation caps titles at 500 bytes; a maximal title of
		// distinct multibyte words on top of dense content.
		{"maximal title and dense content", "openingmarker " + distinctWords(69, true), "openingmarker " + distinctWords(170_000, true)},
		// Many distinct ASCII lexemes past the 500,000-character prefix.
		{"many distinct ascii lexemes", "BIP 903: openingmarker", "openingmarker " + strings.Repeat("abc ", 10) + distinctAlpha(150_000)},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := fmt.Sprintf("https://bips.dev/%d/", 900+i)
			page := storeDoc(t, s, "bips", url, bip(tc.title, para(tc.text)))
			v, err := s.GetDocument(context.Background(), page, 0)
			if err != nil {
				t.Fatal(err)
			}
			if v.Title != tc.title || !strings.Contains(string(v.Blocks), tc.text[:200]) || len(v.Blocks) < len(tc.text) {
				t.Errorf("stored version was truncated: title %d of %d bytes, blocks %d bytes", len(v.Title), len(tc.title), len(v.Blocks))
			}
			hits, _ := search(t, s, SearchQuery{Text: "openingmarker", Limit: 100})
			found := false
			for _, h := range hits {
				found = found || h.PageID == page
			}
			if !found {
				t.Errorf("page %d not found by its leading text", page)
			}
		})
	}
}

// TestSearchLatestVersionsAndNewDocuments: a new version is searchable at
// once (the generated column), only the latest version is searched by
// default, and all_versions finds the old one.
func TestSearchLatestVersionsAndNewDocuments(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	page := storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9: Version bits", para("original deployment wording")))
	if _, total := search(t, s, SearchQuery{Text: "original"}); total != 1 {
		t.Fatalf("new document not searchable: %d", total)
	}
	_, ids, err := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/9/"}, SeedOnly(1))
	if err != nil {
		t.Fatal(err)
	}
	c := mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: testFetch("v2"),
		Document: bip("BIP 9: Version bits", para("revised activation wording"))})
	if c.Version != 2 {
		t.Fatalf("version %d", c.Version)
	}
	if _, total := search(t, s, SearchQuery{Text: "original"}); total != 0 {
		t.Errorf("an old version matched by default: %d", total)
	}
	if hits, total := search(t, s, SearchQuery{Text: "revised"}); total != 1 || hits[0].Version != 2 || hits[0].LatestVersion != 2 {
		t.Errorf("new version: %+v", hits)
	}
	hits, total := search(t, s, SearchQuery{Text: "wording", AllVersions: true})
	if total != 2 || hits[0].PageID != page || hits[0].Version != 2 || hits[1].Version != 1 || hits[1].LatestVersion != 2 {
		t.Errorf("all versions: %d %+v", total, hits)
	}
}

func TestSearchPagination(t *testing.T) {
	s, _ := newTestStore(t)
	for i := range 5 {
		storeDoc(t, s, "bips", "https://bips.dev/"+string(rune('1'+i))+"/", bip("BIP proposal", para("identical activation text")))
	}
	var seen []int64
	for _, offset := range []int{0, 2, 4} {
		hits, total := search(t, s, SearchQuery{Text: "activation", Limit: 2, Offset: offset})
		if total != 5 {
			t.Errorf("total %d", total)
		}
		for _, h := range hits {
			seen = append(seen, h.PageID)
		}
	}
	// Equal ranks: ordered by document ID, so pages never overlap.
	for i := 1; i < len(seen); i++ {
		if seen[i] <= seen[i-1] {
			t.Errorf("order %v", seen)
		}
	}
	if len(seen) != 5 {
		t.Errorf("seen %v", seen)
	}
	if hits, total := search(t, s, SearchQuery{Text: "activation", Limit: 2, Offset: 10}); total != 5 || len(hits) != 0 {
		t.Errorf("past the end: %d %v", total, hits)
	}
}

func TestDocumentReads(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	a := storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9 v1", para("one")))
	b := storeDoc(t, s, "bitcointalk", "https://bitcointalk.org/index.php?topic=1.0", bip("Topic", para("two")))
	_, ids, _ := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/9/"}, SeedOnly(1))
	mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: testFetch("v2"), Document: bip("BIP 9 v2", para("one, revised"))})
	// A listing page is a page without versions: not a document.
	_, ids, _ = s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/"}, SeedOnly(1))
	mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: testFetch("home"), Listing: true})

	list, total, err := s.ListDocuments(ctx, DocumentFilter{}, 10, 0)
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("list %d %+v %v", total, list, err)
	}
	// One entry per document, its latest version, ordered by ID.
	if list[0].PageID != a || list[0].Version != 2 || list[0].LatestVersion != 2 || list[0].Title != "BIP 9 v2" ||
		list[1].PageID != b || list[0].Blocks != nil {
		t.Errorf("list %+v", list)
	}
	if list, total, _ := s.ListDocuments(ctx, DocumentFilter{Site: "bitcointalk"}, 10, 0); total != 1 || list[0].PageID != b {
		t.Errorf("site filter %d %+v", total, list)
	}
	if list, total, _ := s.ListDocuments(ctx, DocumentFilter{}, 1, 1); total != 2 || len(list) != 1 || list[0].PageID != b {
		t.Errorf("second page %+v", list)
	}

	d, err := s.GetDocument(ctx, a, 0)
	if err != nil || d.Version != 2 || !strings.Contains(string(d.Blocks), "revised") || string(d.Fields) != `{"status": "Final"}` {
		t.Errorf("latest %+v %v", d, err)
	}
	d, err = s.GetDocument(ctx, a, 1)
	if err != nil || d.Version != 1 || d.LatestVersion != 2 || !strings.Contains(string(d.Blocks), `"one"`) {
		t.Errorf("version 1 %+v %v", d, err)
	}
	for _, c := range []struct {
		id      int64
		version int
	}{{a, 3}, {999, 0}} {
		if _, err := s.GetDocument(ctx, c.id, c.version); err == nil || !strings.Contains(err.Error(), ErrNotFound.Error()) {
			t.Errorf("GetDocument(%d, %d): %v", c.id, c.version, err)
		}
	}
	vs, total, err := s.ListVersions(ctx, a, 10, 0)
	if err != nil || total != 2 || vs[0].Version != 1 || vs[1].Version != 2 || vs[0].FetchID == vs[1].FetchID {
		t.Errorf("versions %+v %v", vs, err)
	}
	if _, _, err := s.ListVersions(ctx, 999, 10, 0); err == nil {
		t.Error("versions of a missing document")
	}
}

func TestGetFetchAndCrawlReads(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	page := storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9", para("one")))
	first, err := s.GetFetch(ctx, page, 0)
	if err != nil || first.StatusCode != 200 || string(first.Body) != "<p>BIP 9</p>" || first.InitialBody != nil ||
		first.Fetches != 1 || first.BodyFetchID != first.ID {
		t.Fatalf("fetch %+v %v", first, err)
	}

	// An incremental re-crawl answered 304: a fetch without a body.
	crawlID, ids, _ := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/9/"}, CrawlOptions{Mode: ModeIncremental, MaxPages: 1})
	mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: Fetch{StatusCode: 304, FetchedAt: time.Now(), ETag: `W/"abc"`, Body: []byte{}},
		NotModified: &NotModified{RepresentationFetchID: first.ID}})
	latest, err := s.GetFetch(ctx, page, 0)
	if err != nil || latest.StatusCode != 304 || len(latest.Body) != 0 || latest.Fetches != 2 || latest.BodyFetchID != first.ID ||
		latest.CrawlID != crawlID {
		t.Errorf("304 fetch %+v %v", latest, err)
	}
	if f, err := s.GetFetch(ctx, page, first.ID); err != nil || f.ID != first.ID {
		t.Errorf("by ID: %+v %v", f, err)
	}
	// A later full fetch with a body must not change what the earlier 304
	// refers to: it confirmed the representation fetched before it.
	storeDoc(t, s, "bips", "https://bips.dev/9/", bip("BIP 9 revised", para("two")))
	newest, err := s.GetFetch(ctx, page, 0)
	if err != nil || newest.StatusCode != 200 || newest.BodyFetchID != newest.ID || newest.ID <= latest.ID {
		t.Errorf("newest fetch %+v %v", newest, err)
	}
	if f, err := s.GetFetch(ctx, page, latest.ID); err != nil || f.StatusCode != 304 || f.BodyFetchID != first.ID {
		t.Errorf("historical 304 refers to fetch %d, want %d (%v)", f.BodyFetchID, first.ID, err)
	}
	other := storeDoc(t, s, "bips", "https://bips.dev/10/", bip("BIP 10", para("x")))
	otherFetch, _ := s.GetFetch(ctx, other, 0)
	if _, err := s.GetFetch(ctx, page, otherFetch.ID); err == nil {
		t.Error("a fetch of another page was returned")
	}

	// Crawl progress, errors and the list.
	crawlID, ids, _ = s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/", "https://bips.dev/3/"}, SeedOnly(3))
	if err := s.RecordAttemptError(ctx, ids[0], "HTTP 503, will retry"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fail(ctx, ids[1], "HTTP 404"); err != nil {
		t.Fatal(err)
	}
	sum, err := s.GetCrawlSummary(ctx, crawlID)
	if err != nil || sum.States[StatePending] != 2 || sum.States[StateFailed] != 1 || sum.LastActivityAt.IsZero() {
		t.Errorf("summary %+v %v", sum, err)
	}
	errs, total, err := s.CrawlErrors(ctx, crawlID, 10, 0)
	if err != nil || total != 2 || errs[0].ID != ids[1] || errs[0].State != StateFailed || errs[1].Error != "HTTP 503, will retry" {
		t.Errorf("errors %d %+v %v", total, errs, err)
	}
	if errs, total, _ := s.CrawlErrors(ctx, crawlID, 1, 1); total != 2 || len(errs) != 1 || errs[0].ID != ids[0] {
		t.Errorf("errors page 2 %+v", errs)
	}
	list, total, err := s.ListCrawls(ctx, 2, 0)
	if err != nil || total != 5 || len(list) != 2 || list[0].ID != crawlID || list[0].States[StateFailed] != 1 {
		t.Errorf("crawls %d %+v %v", total, list, err)
	}
	b, err := s.GetBacklog(ctx)
	if err != nil || b.Pending != 2 || b.Queued != 0 {
		t.Errorf("backlog %+v %v", b, err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Error(err)
	}
}
