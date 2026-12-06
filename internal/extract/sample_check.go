package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxEvidenceChars bounds an expected edge's evidence, as the prompt asks of
// the model ("at most about 300 characters").
const MaxEvidenceChars = 300

// Exclusions are documents the sample must not use (the frozen evaluation
// dataset's sources), by URL and document version ID.
type Exclusions struct {
	URLs     map[string]bool
	Versions map[int64]bool
}

// LoadExclusions collects every URL string and every "*version_id" number
// in a JSON file (for example eval/questions.json).
func LoadExclusions(path string) (Exclusions, error) {
	ex := Exclusions{URLs: map[string]bool{}, Versions: map[int64]bool{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return ex, err
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return ex, fmt.Errorf("%s: %w", path, err)
	}
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				walk(k, y)
			}
		case []any:
			for _, y := range x {
				walk(key, y)
			}
		case string:
			if strings.HasPrefix(x, "http://") || strings.HasPrefix(x, "https://") {
				ex.URLs[x] = true
			}
		case float64:
			if strings.HasSuffix(key, "version_id") {
				ex.Versions[int64(x)] = true
			}
		}
	}
	walk("", v)
	return ex, nil
}

// CheckReport summarizes a checked sample.
type CheckReport struct {
	Problems []string
	Chunks   int
	Strata   map[string]int // "config site provenance" -> chunks
	Required map[string]int // edge type -> required expected edges
	Optional map[string]int // edge type -> optional expected edges
	// Quoted counts expected edges whose evidence lies in a forum quotation.
	Quoted int
	// Negative counts chunks without required edges.
	Negative int
	// Flagged counts chunks and edges marked for review.
	Flagged int
}

// CheckSample verifies a hand-annotated sample against the stored corpus,
// read-only: every chunk reference still resolves to the same text, no chunk
// is repeated or comes from an excluded document, and every expected edge
// passes the validator that model output faces (allowed types, stage and
// state, normalizable names, evidence quoted exactly from the chunk, nothing
// but DISCUSSES from a forum quotation). It fills in EvidenceSource.
func CheckSample(ctx context.Context, pool *pgxpool.Pool, s *Sample, ex Exclusions) (CheckReport, error) {
	rep := CheckReport{Strata: map[string]int{}, Required: map[string]int{}, Optional: map[string]int{}}
	bad := func(id, format string, args ...any) {
		rep.Problems = append(rep.Problems, id+": "+fmt.Sprintf(format, args...))
	}
	ids, texts := map[string]bool{}, map[string]string{}
	for i := range s.Items {
		item := &s.Items[i]
		rep.Chunks++
		rep.Strata[fmt.Sprintf("%s %s %s", item.Ref.Config, item.Site, item.Provenance)]++
		if ids[item.ID] {
			bad(item.ID, "duplicate ID")
		}
		ids[item.ID] = true
		if other, ok := texts[item.Evidence]; ok {
			bad(item.ID, "same text as %s", other)
		}
		texts[item.Evidence] = item.ID
		if ex.URLs[item.URL] || ex.Versions[item.Ref.VersionID] {
			bad(item.ID, "uses an excluded document (%s, version %d)", item.URL, item.Ref.VersionID)
		}
		if item.Review != "" {
			rep.Flagged++
		}
		c, docKey, err := Resolve(ctx, pool, item.Ref)
		if err != nil {
			if ctx.Err() != nil {
				return rep, err
			}
			bad(item.ID, "%v", err)
			continue
		}
		if c.Evidence != item.Evidence || c.Site != item.Site || c.URL != item.URL || c.Provenance != item.Provenance {
			bad(item.ID, "sample text, site, URL or provenance differs from the stored chunk")
			continue
		}
		required, keys := 0, map[string]bool{}
		for j := range item.Expected {
			e := &item.Expected[j]
			label := fmt.Sprintf("%s edge %d (%s → %s)", item.ID, j+1, e.Type, e.Target.Name)
			if e.Optional {
				rep.Optional[e.Type]++
			} else {
				rep.Required[e.Type]++
				required++
			}
			if e.Review != "" {
				rep.Flagged++
			}
			if n := utf8.RuneCountInString(e.Evidence); n == 0 || n > MaxEvidenceChars {
				bad(label, "evidence has %d characters (1 to %d)", n, MaxEvidenceChars)
			}
			raw, err := json.Marshal(rawEdge{Type: e.Type, Source: e.Source, Target: e.Target, Stage: e.Stage, State: e.State,
				Role: e.Role, Evidence: e.Evidence})
			if err != nil {
				return rep, err
			}
			edge, reason := validateEdge(raw, c, docKey)
			if reason != "" {
				bad(label, "%s", reason)
				continue
			}
			e.EvidenceSource = edge.SourceKind
			if edge.QuotedOnly {
				rep.Quoted++
			}
			ks, err := expectedKeys(*e, *item, docKey)
			if err != nil {
				bad(label, "%v", err)
				continue
			}
			for _, k := range ks {
				if keys[k] {
					bad(label, "the same edge (or alias) is expected twice: %s", k)
				}
				keys[k] = true
			}
		}
		if required == 0 {
			rep.Negative++
		}
	}
	return rep, nil
}

// Format renders the report.
func (r CheckReport) Format() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d chunks (%d without required edges); %d chunk or edge review flags; %d expected edges quoted only\n",
		r.Chunks, r.Negative, r.Flagged, r.Quoted)
	for _, k := range sortedKeys(r.Strata) {
		fmt.Fprintf(&b, "  %-40s %d\n", k, r.Strata[k])
	}
	b.WriteString("Expected edges (required + optional):\n")
	total := [2]int{}
	for _, t := range LLMEdgeTypes {
		fmt.Fprintf(&b, "  %-12s %3d + %d\n", t, r.Required[t], r.Optional[t])
		total[0] += r.Required[t]
		total[1] += r.Optional[t]
	}
	fmt.Fprintf(&b, "  %-12s %3d + %d\n", "total", total[0], total[1])
	if len(r.Problems) == 0 {
		b.WriteString("No problems.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%d problems:\n", len(r.Problems))
	for _, p := range r.Problems {
		b.WriteString("  " + p + "\n")
	}
	return b.String()
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
