package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// MaxQueryLength bounds the search query, in characters.
const MaxQueryLength = 500

// searchResponse is the body of GET /search (API-6).
type searchResponse struct {
	pageMeta
	Query       string      `json:"query"`
	Site        string      `json:"site,omitempty"`
	AllVersions bool        `json:"all_versions"`
	Items       []searchHit `json:"items"`
}

// searchHit is one matching document version. Snippets are plain text:
// the segments mark which parts matched the query, and a client renders
// them escaped (for example with <mark>); scraped text is never HTML here.
type searchHit struct {
	DocumentID    int64     `json:"document_id"`
	URL           string    `json:"url"`
	Site          string    `json:"site"`
	Version       int       `json:"version"`
	LatestVersion int       `json:"latest_version"`
	Title         string    `json:"title"`
	CrawledAt     time.Time `json:"crawled_at"`
	Rank          float64   `json:"rank"`
	TitleSegments []segment `json:"title_segments"`
	// Snippet is the excerpt as plain text; SnippetSegments is the same
	// text split into matching and non-matching parts.
	Snippet         string    `json:"snippet"`
	SnippetSegments []segment `json:"snippet_segments"`
}

// segment is part of a highlighted text.
type segment struct {
	Text  string `json:"text"`
	Match bool   `json:"match"`
}

// highlightSegments splits a PostgreSQL headline into segments at the
// store's highlight markers and returns them with the plain text.
func highlightSegments(headline string) ([]segment, string) {
	segs := []segment{}
	var plain strings.Builder
	match := false
	for headline != "" {
		marker := store.HighlightStart
		if match {
			marker = store.HighlightStop
		}
		i := strings.Index(headline, marker)
		part := headline
		if i >= 0 {
			part = headline[:i]
		}
		if part != "" {
			segs = append(segs, segment{Text: part, Match: match})
			plain.WriteString(part)
		}
		if i < 0 {
			break
		}
		headline = headline[i+len(marker):]
		match = !match
	}
	return segs, plain.String()
}

// search is GET /search?q= (API-6, viewer): full-text search over the
// cleaned title and content of documents, with the GIN-indexed tsvector of
// migration 00006 (O-6, D-66), never LIKE. q uses web search syntax:
// words (all must match, stemmed), "quoted phrases", OR, and -word to
// exclude; any other punctuation is ignored, so no input is a syntax error.
// By default only the latest version of each document is searched;
// all_versions=true searches every version.
func (s *server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	text := strings.TrimSpace(q.Get("q"))
	switch {
	case text == "":
		badRequest(w, r, "q is required: the words to search for")
		return
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		badRequest(w, r, "q must be valid UTF-8 text")
		return
	case utf8.RuneCountInString(text) > MaxQueryLength:
		badRequest(w, r, "q must be at most "+strconv.Itoa(MaxQueryLength)+" characters")
		return
	}
	p, err := parsePagination(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	site, err := s.siteFilter(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	all := false
	if v := q.Get("all_versions"); v != "" {
		if all, err = strconv.ParseBool(v); err != nil {
			badRequest(w, r, "all_versions must be true or false")
			return
		}
	}
	hits, total, err := s.Store.Search(r.Context(), store.SearchQuery{Text: text, Site: site, AllVersions: all,
		Limit: p.limit(), Offset: p.offset()})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := searchResponse{pageMeta: p.meta(total), Query: text, Site: site, AllVersions: all, Items: make([]searchHit, len(hits))}
	for i, h := range hits {
		titleSegs, _ := highlightSegments(h.TitleHeadline)
		snipSegs, snippet := highlightSegments(h.Headline)
		resp.Items[i] = searchHit{DocumentID: h.PageID, URL: h.URL, Site: h.Site, Version: h.Version,
			LatestVersion: h.LatestVersion, Title: h.Title, CrawledAt: h.CrawledAt, Rank: h.Rank,
			TitleSegments: titleSegs, Snippet: snippet, SnippetSegments: snipSegs}
	}
	writeJSON(w, r, http.StatusOK, resp)
}
