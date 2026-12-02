//go:build integration

package export

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

// seed stores one fetch of url with the document doc (or, if doc is nil,
// what the current adapter extracts from body), as the worker would.
func seed(t *testing.T, s *store.Store, site, url string, body []byte, doc *document.Document) {
	t.Helper()
	ctx := context.Background()
	if doc == nil {
		d := extract(t, url, body)
		doc = &d
	}
	_, ids, err := s.CreateCrawlWithURLs(ctx, site, []string{url}, store.SeedOnly(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCrawlURL(ctx, store.Outcome{CrawlURLID: ids[0], Document: doc,
		Fetch: store.Fetch{StatusCode: 200, FetchedAt: time.Now().UTC(), ContentType: "text/html", Body: body},
		Links: []store.Link{{TargetURL: "https://bips.dev/2/", Text: "BIP 2", Internal: true}}}); err != nil {
		t.Fatal(err)
	}
}

// fingerprint summarizes everything an export could change.
func fingerprint(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var fp string
	if err := pool.QueryRow(context.Background(), `SELECT concat_ws('|',
		(SELECT count(*) FROM pages), (SELECT count(*) FROM fetches), (SELECT count(*) FROM document_versions),
		(SELECT count(*) FROM page_links), (SELECT count(*) FROM crawls), (SELECT count(*) FROM crawl_urls),
		(SELECT md5(string_agg(content_hash || version, ',' ORDER BY id)) FROM document_versions),
		(SELECT md5(string_agg(state, ',' ORDER BY id)) FROM crawl_urls))`).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	return fp
}

// TestExportEndToEnd builds an export from the disposable test database:
// real-site documents from saved BIP pages, a source change and an
// extractor correction classified from the stored raw pages, the exclusion
// rules, a local site left out, and nothing written to the database.
func TestExportEndToEnd(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	s := store.New(pool)
	b3, b9, b173 := fixture(t, "bip-0003.html"), fixture(t, "bip-0009.html"), fixture(t, "bip-0173.html")

	// Version 2 of BIP 9 after a change at the source.
	seed(t, s, "bips", "https://bips.dev/9/", b9, nil)
	seed(t, s, "bips", "https://bips.dev/9/", []byte(strings.Replace(string(b9), "<h2>Motivation", "<h2>Motivation and history", 1)), nil)
	// Version 2 of BIP 173 after an extractor correction: same raw page.
	old := extract(t, "https://bips.dev/173/", b173)
	old.Title += " (older extractor)"
	seed(t, s, "bips", "https://bips.dev/173/", b173, &old)
	seed(t, s, "bips", "https://bips.dev/173/", b173, nil)
	seed(t, s, "bips", "https://bips.dev/3/", b3, nil)
	// Excluded by the rules.
	moved := extract(t, "https://bips.dev/3/", b3)
	moved.Title = "MOVED: elsewhere"
	seed(t, s, "bips", "https://bips.dev/4/", b3, &moved)
	broken := extract(t, "https://bips.dev/3/", b3)
	broken.Title = "BIP 5: Ã© double-encoded"
	seed(t, s, "bips", "https://bips.dev/5/", b3, &broken)
	// A local test site's document is never exported.
	seed(t, s, "bips-local", "http://fixture-server:8080/9/", b9, nil)

	local := bips.Site()
	local.Name, local.Scheme, local.Host, local.Local = "bips-local", "http", "fixture-server:8080", true
	registry, err := sites.NewRegistry(bips.Site(), local)
	if err != nil {
		t.Fatal(err)
	}

	before := fingerprint(t, pool)
	ctx := context.Background()
	if _, err := Build(ctx, pool, Options{Registry: registry, PerSite: 4}); err == nil || !strings.Contains(err.Error(), "fewer than 4") {
		t.Errorf("Build(4 per site) = %v, want too few eligible documents", err)
	}
	e, err := Build(ctx, pool, Options{Registry: registry, PerSite: 3, SourceCommit: "abc123",
		Now: func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatalf("Build() = %v", err)
	}
	if after := fingerprint(t, pool); after != before {
		t.Errorf("the database changed during the export:\n%s\n%s", before, after)
	}

	m := e.Manifest
	if len(e.Files) != 1 || len(m.Sites) != 1 || m.Sites[0].Site != "bips" || m.SchemaVersion < 7 || m.SourceCommit != "abc123" {
		t.Fatalf("manifest %+v", m)
	}
	sum := m.Sites[0]
	if sum.DocumentsInDatabase != 5 || sum.Eligible != 3 || sum.Selected != 3 || sum.MultiVersion != 2 || len(sum.Excluded) != 2 {
		t.Errorf("summary %+v", sum)
	}
	if sum.Changes[SourceChange] != 1 || sum.Changes[ExtractorCorrection] != 1 {
		t.Errorf("changes %v, want one source change and one extractor correction", sum.Changes)
	}
	docs := e.Files[0].Documents
	if docs[0].URL != "https://bips.dev/9/" || docs[1].URL != "https://bips.dev/173/" || docs[2].URL != "https://bips.dev/3/" {
		t.Errorf("order %s, %s, %s; want multi-version first, by ID", docs[0].URL, docs[1].URL, docs[2].URL)
	}
	for _, d := range docs {
		if !d.ReproducibleFromRaw || len(d.Links) != 1 || d.Fetch.StatusCode != 200 || d.Fetch.CrawlID == 0 {
			t.Errorf("document %s: reproducible %v, %d links, fetch %+v", d.URL, d.ReproducibleFromRaw, len(d.Links), d.Fetch)
		}
	}
	if len(docs[0].OlderVersions) != 1 || docs[0].OlderVersions[0].Version != 1 || docs[0].Versions[1].Change.Kind != SourceChange {
		t.Errorf("BIP 9 history %+v", docs[0].Versions)
	}
	if docs[1].Versions[1].Change.Kind != ExtractorCorrection || !strings.HasSuffix(docs[1].OlderVersions[0].Title, "(older extractor)") {
		t.Errorf("BIP 173 history %+v", docs[1].Versions)
	}

	dir := filepath.Join(t.TempDir(), "export")
	if err := Write(dir, e); err != nil {
		t.Fatal(err)
	}
	rep, err := Verify(dir)
	if err != nil || rep.Documents != 3 || rep.Versions != 5 {
		t.Errorf("Verify() = %+v, %v", rep, err)
	}
	if after := fingerprint(t, pool); after != before {
		t.Error("the database changed after writing the export")
	}
}
