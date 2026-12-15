package chunk

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// TestCorpusMeasurements chunks a local export of the real corpus (one JSON
// document per line: site, url, title, blocks, fields) with both
// configurations, verifies every span and prints report statistics. It runs
// only when BGW_CHUNK_CORPUS names that file; the corpus never enters the
// repository or CI.
func TestCorpusMeasurements(t *testing.T) {
	path := os.Getenv("BGW_CHUNK_CORPUS")
	if path == "" {
		t.Skip("BGW_CHUNK_CORPUS not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var docs []Doc
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<20), 64<<20)
	for sc.Scan() {
		var d struct {
			Site, URL, Title string
			Blocks           []document.Block
			Fields           map[string]any
		}
		if err := json.Unmarshal(sc.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if d.Site == "bips-fixtures" {
			continue
		}
		docs = append(docs, Doc{Site: d.Site, URL: d.URL, Title: d.Title, Blocks: d.Blocks, Fields: d.Fields})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []Config{ConfigA, ConfigB} {
		type stat struct {
			chunks, tokens int
			meta, metaTok  int
			sizes          []int
			flags          map[string]int
		}
		bySite := map[string]*stat{}
		for _, d := range docs {
			s := bySite[d.Site]
			if s == nil {
				s = &stat{flags: map[string]int{}}
				bySite[d.Site] = s
			}
			samples := 0
			for _, c := range Split(d, cfg) {
				if os.Getenv("BGW_CHUNK_SAMPLES") != "" && cfg.Name == "A" && samples < 1 && slices.Contains(c.Flags, FlagForcedSplit) {
					samples++
					fmt.Printf("FORCED %s %s ord=%d tokens=%d path=%v: %.160q\n", d.Site, d.URL, c.Ord, c.Tokens, c.HeadingPath, c.Evidence)
				}
				if err := Verify(d, c); err != nil {
					t.Fatalf("%s %s chunk %d: %v", cfg.Name, d.URL, c.Ord, err)
				}
				if c.Evidence == "" || c.Embedding == "" {
					t.Fatalf("%s %s chunk %d is empty", cfg.Name, d.URL, c.Ord)
				}
				s.chunks++
				s.tokens += c.Tokens
				if c.Kind == "metadata" {
					s.meta++
					s.metaTok += c.Tokens
				}
				s.sizes = append(s.sizes, c.Tokens)
				for _, fl := range c.Flags {
					s.flags[fl]++
				}
			}
		}
		sites := make([]string, 0, len(bySite))
		for k := range bySite {
			sites = append(sites, k)
		}
		sort.Strings(sites)
		for _, site := range sites {
			s := bySite[site]
			slices.Sort(s.sizes)
			pct := func(p float64) int { return s.sizes[int(p*float64(len(s.sizes)-1))] }
			fmt.Printf("config %s %-11s chunks %6d tokens %8d  p50 %4d p90 %4d p99 %5d max %5d  metadata %d (%d tokens)  flags %v\n",
				cfg.Name, site, s.chunks, s.tokens, pct(0.5), pct(0.9), pct(0.99), s.sizes[len(s.sizes)-1], s.meta, s.metaTok, s.flags)
		}
	}
}
