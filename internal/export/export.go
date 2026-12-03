// Package export builds the sample data export (DEL-3, D-86): a fixed
// number of validated real documents per site, with their version history,
// links and provenance, as one JSON file per site plus a manifest.
//
// It only reads. Everything is read in one PostgreSQL transaction that is
// REPEATABLE READ (one consistent snapshot) and READ ONLY (PostgreSQL
// refuses any write in it). Every exported version is checked with the
// crawler's own schema (document.Validate) and its stored content hash is
// recomputed (document.Hash); a mismatch stops the export. Version changes
// are classified by re-extracting both stored raw pages with the site's
// current adapter, offline: no request is sent.
//
// The export holds scraped content. It is written outside the repository,
// private (directory 0700, files 0600), and is not for redistribution
// (docs/compliance.md).
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// Format identifies the layout of the export files.
const Format = "bgw-sample-export/1"

// DefaultPerSite is the number of documents exported per site (DEL-3: at
// least 100 cleaned documents per site).
const DefaultPerSite = 100

// Options configure Build.
type Options struct {
	// Registry gives each site's origin, Local flag and current extractor.
	Registry *sites.Registry
	// PerSite is the number of documents per site (DefaultPerSite if 0).
	PerSite int
	// Sites are the site names to export, in order; empty means every
	// registered real (non-local) site. Local test sites are refused.
	Sites []string
	// SourceCommit is the repository commit the exporter was built from,
	// recorded in the manifest (optional).
	SourceCommit string
	// Now returns the export time (time.Now if nil).
	Now func() time.Time
}

// Export is a built export: one file per site and the manifest.
type Export struct {
	Manifest Manifest
	Files    []SiteFile
}

// SiteFile is the content of one site's file.
type SiteFile struct {
	Format    string     `json:"format"`
	Site      string     `json:"site"`
	Origin    string     `json:"origin"`
	Documents []Document `json:"documents"`
}

// Document is one exported document: its latest version in full, the
// history of all its versions, the full content of older versions, and the
// links of its page.
type Document struct {
	ID          int64     `json:"id"` // the page ID, as in the API
	Site        string    `json:"site"`
	URL         string    `json:"url"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	Content               // the latest version
	Fetch       FetchInfo `json:"fetch"` // the raw fetch the latest version was extracted from
	// ReproducibleFromRaw: re-extracting the latest version's stored raw
	// page with the current adapter gives the same content hash.
	ReproducibleFromRaw bool      `json:"reproducible_from_raw"`
	Versions            []Version `json:"versions"`
	OlderVersions       []Content `json:"older_versions,omitempty"`
	Links               []Link    `json:"links"`
}

// Content is one version's cleaned content: the fields document.Hash covers
// (title, blocks, fields) and its metadata.
type Content struct {
	Version     int              `json:"version"`
	Title       string           `json:"title"`
	ContentHash string           `json:"content_hash"`
	CrawledAt   time.Time        `json:"crawled_at"`
	Fields      map[string]any   `json:"fields"`
	Blocks      []document.Block `json:"blocks"`
}

// FetchInfo describes a stored raw fetch (T4-1); the body is not exported.
type FetchInfo struct {
	ID          int64     `json:"id"`
	CrawlID     int64     `json:"crawl_id"`
	StatusCode  int       `json:"status_code"`
	FetchedAt   time.Time `json:"fetched_at"`
	ContentType string    `json:"content_type"`
}

// Version is one entry of a document's version history.
type Version struct {
	Version     int       `json:"version"`
	ContentHash string    `json:"content_hash"`
	CrawledAt   time.Time `json:"crawled_at"`
	FetchID     int64     `json:"fetch_id"`
	CrawlID     int64     `json:"crawl_id"`
	// Change explains how this version differs from the previous one; nil
	// for version 1.
	Change *Change `json:"change,omitempty"`
}

// Change kinds.
const (
	// SourceChange: the page's content changed at the source.
	SourceChange = "source_change"
	// ExtractorCorrection: the source is unchanged; only the extractor changed.
	ExtractorCorrection = "extractor_correction"
	// SourceAndExtractor: both changed.
	SourceAndExtractor = "source_change_and_extractor_correction"
	// Undetermined: a stored raw page could not be re-extracted.
	Undetermined = "undetermined"
)

// Change is the classification of a version change.
type Change struct {
	Kind string `json:"kind"`
	// SourceChanged: the two stored raw pages, extracted with the current
	// adapter, give different content.
	SourceChanged bool `json:"source_changed"`
	// ExtractorChanged: the previous raw page, extracted with the current
	// adapter, no longer gives the previous version's content.
	ExtractorChanged bool   `json:"extractor_changed"`
	Note             string `json:"note,omitempty"`
}

// Link is a link found on the document's page (T4-11).
type Link struct {
	TargetURL string `json:"target_url"`
	Text      string `json:"text"`
	Internal  bool   `json:"internal"`
}

// Build reads the export from the database in one read-only snapshot.
func Build(ctx context.Context, pool *pgxpool.Pool, opts Options) (*Export, error) {
	if opts.Registry == nil {
		return nil, errors.New("export: a site registry is required")
	}
	if opts.PerSite == 0 {
		opts.PerSite = DefaultPerSite
	}
	if opts.PerSite < 1 {
		return nil, fmt.Errorf("export: per-site count %d must be at least 1", opts.PerSite)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	targets, err := targetSites(opts)
	if err != nil {
		return nil, err
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("export: starting a read-only transaction: %w", err)
	}
	// Nothing is ever written; the transaction is always rolled back.
	defer func() { _ = tx.Rollback(context.Background()) }()

	var schema int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&schema); err != nil {
		return nil, fmt.Errorf("export: reading the schema version: %w", err)
	}

	exp := &Export{Manifest: newManifest(opts, schema)}
	for _, site := range targets {
		file, summary, err := buildSite(ctx, tx, site, opts.PerSite)
		if err != nil {
			return nil, err
		}
		exp.Files = append(exp.Files, file)
		exp.Manifest.Sites = append(exp.Manifest.Sites, summary)
	}
	if err := exp.Manifest.total(exp.Files); err != nil {
		return nil, err
	}
	return exp, nil
}

// targetSites resolves the sites to export: real sites only.
func targetSites(opts Options) ([]sites.Site, error) {
	var out []sites.Site
	if len(opts.Sites) == 0 {
		for _, s := range opts.Registry.Sites() {
			if !s.Local {
				out = append(out, s)
			}
		}
	} else {
		for _, name := range opts.Sites {
			s, ok := opts.Registry.Lookup(name)
			if !ok {
				return nil, fmt.Errorf("export: unknown site %q", name)
			}
			if s.Local {
				return nil, fmt.Errorf("export: %q is a local test site; only real sites are exported", name)
			}
			if slices.ContainsFunc(out, func(x sites.Site) bool { return x.Name == s.Name }) {
				return nil, fmt.Errorf("export: site %q listed twice", name)
			}
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("export: no real site to export")
	}
	return out, nil
}

// storedVersion is one version as read from the database.
type storedVersion struct {
	Content
	FetchID int64
	CrawlID int64
}

// candidate is a document of a site with all its versions, oldest first.
type candidate struct {
	ID          int64
	URL         string
	FirstSeenAt time.Time
	Removed     bool
	Versions    []storedVersion
}

func (c candidate) latest() storedVersion { return c.Versions[len(c.Versions)-1] }

// loadCandidates reads every document of a site with all its versions, and
// checks each version against the schema and its stored hash.
func loadCandidates(ctx context.Context, tx pgx.Tx, site string) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT p.id, p.url, p.first_seen_at, p.removed_at IS NOT NULL,
		       dv.version, dv.title, dv.blocks, dv.fields, dv.content_hash, dv.crawled_at, dv.fetch_id, cu.crawl_id
		FROM pages p
		JOIN document_versions dv ON dv.page_id = p.id
		JOIN fetches f ON f.id = dv.fetch_id
		JOIN crawl_urls cu ON cu.id = f.crawl_url_id
		WHERE p.site = $1
		ORDER BY p.id, dv.version`, site)
	if err != nil {
		return nil, fmt.Errorf("export: reading the documents of %s: %w", site, err)
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var (
			c              candidate
			v              storedVersion
			blocks, fields []byte
		)
		if err := rows.Scan(&c.ID, &c.URL, &c.FirstSeenAt, &c.Removed, &v.Version, &v.Title, &blocks, &fields,
			&v.ContentHash, &v.CrawledAt, &v.FetchID, &v.CrawlID); err != nil {
			return nil, fmt.Errorf("export: reading the documents of %s: %w", site, err)
		}
		if err := json.Unmarshal(blocks, &v.Blocks); err != nil {
			return nil, fmt.Errorf("export: document %d version %d: decoding blocks: %w", c.ID, v.Version, err)
		}
		if v.Fields, err = decodeFields(fields); err != nil {
			return nil, fmt.Errorf("export: document %d version %d: %w", c.ID, v.Version, err)
		}
		v.CrawledAt = v.CrawledAt.UTC()
		if n := len(out); n > 0 && out[n-1].ID == c.ID {
			out[n-1].Versions = append(out[n-1].Versions, v)
			continue
		}
		c.FirstSeenAt = c.FirstSeenAt.UTC()
		c.Versions = []storedVersion{v}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("export: reading the documents of %s: %w", site, err)
	}
	for _, c := range out {
		if err := checkHistory(c.ID, c.Versions); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checkHistory verifies a document's stored versions: numbered 1..n,
// consecutive versions with different content, and every stored hash equal
// to the recomputed one. Any failure is an integrity error, not an exclusion.
func checkHistory(id int64, versions []storedVersion) error {
	for i, v := range versions {
		if v.Version != i+1 {
			return fmt.Errorf("export: document %d: versions are not numbered 1..%d", id, len(versions))
		}
		if err := checkHash(v.Content); err != nil {
			return fmt.Errorf("export: document %d version %d: %w", id, v.Version, err)
		}
		if i > 0 && versions[i-1].ContentHash == v.ContentHash {
			return fmt.Errorf("export: document %d: versions %d and %d have the same content", id, i, i+1)
		}
	}
	return nil
}

// ErrHashMismatch means a stored or exported content hash does not match
// the content.
var ErrHashMismatch = errors.New("content hash does not match the content")

// checkHash recomputes a version's content hash with document.Hash.
func checkHash(c Content) error {
	got, err := (document.Document{Title: c.Title, Blocks: c.Blocks, Fields: c.Fields}).Hash()
	if err != nil {
		return fmt.Errorf("hashing: %w", err)
	}
	if got != c.ContentHash {
		return fmt.Errorf("%w: stored %s, computed %s", ErrHashMismatch, c.ContentHash, got)
	}
	return nil
}

// validate checks a version against the crawler's document schema.
func validate(c Content) error {
	return (document.Document{Title: c.Title, Blocks: c.Blocks, Fields: c.Fields}).Validate()
}

// decodeFields decodes a version's site-specific fields from JSON with the
// Go types the crawler stored (document.Validate: strings, string slices,
// integers, booleans), so the recomputed hash covers exactly what was hashed.
func decodeFields(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decoding fields: %w", err)
	}
	return normalizeFields(m)
}

// normalizeFields converts decoded JSON values back to the field types of
// document.Validate: integral numbers to int64, arrays of strings to []string.
// Anything else is an error, never silently converted.
func normalizeFields(m map[string]any) (map[string]any, error) {
	if m == nil {
		return map[string]any{}, nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string, bool:
			out[k] = x
		case nil:
			// Of the field types, only a nil []string is stored as null.
			out[k] = []string(nil)
		case json.Number:
			n, err := x.Int64()
			if err != nil {
				return nil, fmt.Errorf("field %q: %q is not an integer", k, x)
			}
			out[k] = n
		case []any:
			list := make([]string, len(x))
			for i, item := range x {
				str, ok := item.(string)
				if !ok {
					return nil, fmt.Errorf("field %q: item %d is %T, not a string", k, i, item)
				}
				list[i] = str
			}
			out[k] = list
		default:
			return nil, fmt.Errorf("field %q has unsupported type %T", k, v)
		}
	}
	return out, nil
}
