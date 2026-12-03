package export

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// Exclusion reasons.
const (
	ExcludedRemoved     = "removed"          // the page is marked removed (D-73)
	ExcludedMovedNotice = "moved_notice"     // a forum notice that a topic moved, not content
	ExcludedEncoding    = "encoding_anomaly" // replacement characters or double-encoded text
	ExcludedInvalid     = "invalid_document" // fails the document schema
	ExcludedOutsideSite = "url_outside_site" // the URL is not a page of the site
)

// Rules are the selection rules, in the order applied; recorded in the manifest.
var Rules = []string{
	"Only real sites: local test sites (fixtures, the benchmark site, the synthetic Forkcast site) are never exported.",
	"Every stored version must be numbered 1..n, differ from the previous one, and match its stored content hash (recomputed with document.Hash); any failure stops the export.",
	"Excluded: pages marked removed; documents with any version (latest or historical) failing the document schema (document.Validate); URLs that are not pages of the site.",
	"Excluded: forum notices that a topic moved (title starting with \"MOVED:\"); they hold no discussion content.",
	"Excluded: encoding anomalies in the title, blocks or fields of the latest version: the replacement character U+FFFD, C1 control characters U+0080-U+009F, or double-encoded UTF-8 (\"Ã\" followed by U+0080-U+00BF, or \"â€\").",
	"Selection per site: every eligible document with more than one version first, then eligible single-version documents in ascending document ID, up to the per-site count.",
	"Version changes are classified offline by re-extracting both stored raw pages with the site's current adapter: different content means a source change; the previous raw page no longer giving the previous version's content means an extractor correction; both can apply.",
	"At least one exported document must have a version created by a source change.",
}

// exclusion reports why a document is not eligible, or "" if it is.
func exclusion(site sites.Site, c candidate) string {
	if c.Removed {
		return ExcludedRemoved
	}
	// The site's origin, normalization and page scope; whether fetching is
	// enabled does not matter for stored data.
	if norm, err := site.CheckURL(c.URL); err != nil || norm != c.URL || !site.PageInScope(norm) {
		return ExcludedOutsideSite
	}
	// Every version is exported (older ones in full), so every version,
	// not only the latest, must pass the document schema.
	for _, v := range c.Versions {
		if err := validate(v.Content); err != nil {
			return ExcludedInvalid
		}
	}
	latest := c.latest()
	if IsMovedNotice(latest.Title) {
		return ExcludedMovedNotice
	}
	if HasEncodingAnomaly(latest.Content) {
		return ExcludedEncoding
	}
	return ""
}

// IsMovedNotice reports a forum's "topic moved" notice (bitcointalk: the
// title of a moved topic's stub starts with "MOVED:").
func IsMovedNotice(title string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(title)), "MOVED:")
}

// HasEncodingAnomaly reports replacement characters, C1 control characters
// or double-encoded UTF-8 anywhere in a version's title, blocks or fields.
func HasEncodingAnomaly(c Content) bool {
	for _, s := range texts(c) {
		if anomalous(s) {
			return true
		}
	}
	return false
}

func anomalous(s string) bool {
	if !utf8.ValidString(s) || strings.ContainsRune(s, utf8.RuneError) || strings.Contains(s, "â€") {
		return true
	}
	prev := rune(0)
	for _, r := range s {
		if r >= 0x80 && r <= 0x9f {
			return true // C1 control: UTF-8 bytes decoded as ISO-8859-1
		}
		if prev == 'Ã' && r >= 0x80 && r <= 0xbf {
			return true // a UTF-8 lead byte decoded as Latin-1, then its continuation byte
		}
		prev = r
	}
	return false
}

// texts returns every string of a version's content.
func texts(c Content) []string {
	out := []string{c.Title}
	for _, b := range c.Blocks {
		out = append(out, b.Text)
		out = append(out, b.Items...)
		out = append(out, b.Header...)
		for _, row := range b.Rows {
			out = append(out, row...)
		}
	}
	for k, v := range c.Fields {
		out = append(out, k)
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []string:
			out = append(out, x...)
		}
	}
	return out
}

// choose returns the selected candidates and the exclusions, by the rules.
func choose(site sites.Site, all []candidate, perSite int) (selected []candidate, excluded []Exclusion, eligible int) {
	var multi, single []candidate
	for _, c := range all {
		if reason := exclusion(site, c); reason != "" {
			excluded = append(excluded, Exclusion{ID: c.ID, URL: c.URL, Reason: reason})
			continue
		}
		if len(c.Versions) > 1 {
			multi = append(multi, c)
		} else {
			single = append(single, c)
		}
	}
	byID := func(a, b candidate) int { return cmp.Compare(a.ID, b.ID) }
	slices.SortFunc(multi, byID)
	slices.SortFunc(single, byID)
	ordered := append(multi, single...)
	eligible = len(ordered)
	if len(ordered) > perSite {
		ordered = ordered[:perSite]
	}
	return ordered, excluded, eligible
}

// buildSite selects and loads one site's documents.
func buildSite(ctx context.Context, tx pgx.Tx, site sites.Site, perSite int) (SiteFile, SiteSummary, error) {
	all, err := loadCandidates(ctx, tx, site.Name)
	if err != nil {
		return SiteFile{}, SiteSummary{}, err
	}
	selected, excluded, eligible := choose(site, all, perSite)
	if len(selected) < perSite {
		return SiteFile{}, SiteSummary{}, fmt.Errorf("export: site %s has %d eligible documents, fewer than %d", site.Name, eligible, perSite)
	}
	file := SiteFile{Format: Format, Site: site.Name, Origin: site.Scheme + "://" + site.Host}
	for _, c := range selected {
		d, err := assemble(ctx, tx, site, c)
		if err != nil {
			return SiteFile{}, SiteSummary{}, err
		}
		file.Documents = append(file.Documents, d)
	}
	return file, summarize(site, file, len(all), eligible, excluded), nil
}

// assemble loads a selected document's fetch, links and raw pages, and
// classifies its version changes.
func assemble(ctx context.Context, tx pgx.Tx, site sites.Site, c candidate) (Document, error) {
	latest := c.latest()
	d := Document{ID: c.ID, Site: site.Name, URL: c.URL, FirstSeenAt: c.FirstSeenAt, Content: latest.Content}
	var body []byte
	if err := tx.QueryRow(ctx, `
		SELECT f.id, cu.crawl_id, f.status_code, f.fetched_at, COALESCE(f.content_type, ''), f.body
		FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE f.id = $1`, latest.FetchID,
	).Scan(&d.Fetch.ID, &d.Fetch.CrawlID, &d.Fetch.StatusCode, &d.Fetch.FetchedAt, &d.Fetch.ContentType, &body); err != nil {
		return Document{}, fmt.Errorf("export: document %d: reading its fetch: %w", c.ID, err)
	}
	d.Fetch.FetchedAt = d.Fetch.FetchedAt.UTC()
	if h, err := reextract(site, c.URL, body); err == nil {
		d.ReproducibleFromRaw = h == latest.ContentHash
	}

	for i, v := range c.Versions {
		entry := Version{Version: v.Version, ContentHash: v.ContentHash, CrawledAt: v.CrawledAt, FetchID: v.FetchID, CrawlID: v.CrawlID}
		if i > 0 {
			change, err := classify(ctx, tx, site, c.URL, c.Versions[i-1], v)
			if err != nil {
				return Document{}, fmt.Errorf("export: document %d version %d: %w", c.ID, v.Version, err)
			}
			entry.Change = &change
		}
		d.Versions = append(d.Versions, entry)
		if i < len(c.Versions)-1 {
			d.OlderVersions = append(d.OlderVersions, v.Content)
		}
	}

	rows, err := tx.Query(ctx, `SELECT target_url, link_text, internal FROM page_links WHERE source_page_id = $1 ORDER BY id`, c.ID)
	if err != nil {
		return Document{}, fmt.Errorf("export: document %d: reading links: %w", c.ID, err)
	}
	d.Links, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Link, error) {
		var l Link
		return l, row.Scan(&l.TargetURL, &l.Text, &l.Internal)
	})
	if err != nil {
		return Document{}, fmt.Errorf("export: document %d: reading links: %w", c.ID, err)
	}
	if d.Links == nil {
		d.Links = []Link{}
	}
	return d, nil
}

// classify explains the change from prev to next by re-extracting both
// stored raw pages with the site's current adapter (no network access).
func classify(ctx context.Context, tx pgx.Tx, site sites.Site, url string, prev, next storedVersion) (Change, error) {
	bodies := map[int64][]byte{}
	for _, id := range []int64{prev.FetchID, next.FetchID} {
		var b []byte
		if err := tx.QueryRow(ctx, `SELECT body FROM fetches WHERE id = $1`, id).Scan(&b); err != nil {
			return Change{}, fmt.Errorf("reading fetch %d: %w", id, err)
		}
		bodies[id] = b
	}
	return classifyBodies(site, url, prev.ContentHash, bodies[prev.FetchID], bodies[next.FetchID]), nil
}

// classifyBodies classifies a change from the two raw pages.
func classifyBodies(site sites.Site, url, prevHash string, prevBody, nextBody []byte) Change {
	prevNow, err1 := reextract(site, url, prevBody)
	nextNow, err2 := reextract(site, url, nextBody)
	if err := firstErr(err1, err2); err != nil {
		return Change{Kind: Undetermined, Note: "a stored raw page could not be re-extracted: " + err.Error()}
	}
	c := Change{SourceChanged: prevNow != nextNow, ExtractorChanged: prevNow != prevHash}
	switch {
	case c.SourceChanged && c.ExtractorChanged:
		c.Kind = SourceAndExtractor
	case c.SourceChanged:
		c.Kind = SourceChange
	case c.ExtractorChanged:
		c.Kind = ExtractorCorrection
	default:
		// Same source and the same extraction, yet two versions: the
		// adapter changed after the newer version too.
		c.Kind = Undetermined
		c.Note = "both raw pages give the same content and the previous version's content; the adapter changed since"
	}
	return c
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// reextract runs the site's current extractor on a stored raw page and
// returns the content hash.
func reextract(site sites.Site, url string, body []byte) (string, error) {
	if site.Extract == nil {
		return "", fmt.Errorf("site %s has no extractor", site.Name)
	}
	doc, err := site.Extract(url, body)
	if err != nil {
		return "", err
	}
	return document.Document{Title: doc.Title, Blocks: doc.Blocks, Fields: doc.Fields}.Hash()
}
