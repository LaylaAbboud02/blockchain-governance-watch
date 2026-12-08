package graph

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// Entity resolution is conservative (graph/ontology.md, D-100): two names
// are the same entity only when the ontology's normalized keys are equal
// (case, whitespace, diacritics, parenthetical affiliations, zero-padded
// numbers, simple plurals). There is no fuzzy or model-based merging:
// similar but different keys stay separate nodes, and contributors are never
// merged across namespaces. The review lists both kinds of decision.

// Observations collects the nodes and spellings an extraction produced.
type Observations struct {
	nodes map[string]*observed
}

type observed struct {
	node      extract.Node
	spellings map[string]int
	urls      []string
}

// NewObservations returns an empty collection.
func NewObservations() *Observations { return &Observations{nodes: map[string]*observed{}} }

// Add records the endpoints of edges found at url.
func (o *Observations) Add(url string, edges []extract.Edge) {
	for _, e := range edges {
		for _, n := range []extract.Node{e.Source, e.Target} {
			if n.Key == "" {
				continue
			}
			k := n.Type + "|" + n.Key
			x := o.nodes[k]
			if x == nil {
				x = &observed{node: n, spellings: map[string]int{}}
				o.nodes[k] = x
			}
			name := spelling(n, e)
			if name != "" {
				x.spellings[name]++
			}
			if len(x.urls) < 3 && !slices.Contains(x.urls, url) {
				x.urls = append(x.urls, url)
			}
		}
	}
}

// spelling is the name as the source wrote it: a structured field's value
// or the model's name. A mention edge's proposal name is the canonical
// form; its written forms come from AddMentionForms.
func spelling(n extract.Node, e extract.Edge) string {
	if n.Type == "Proposal" && e.Method == extract.MethodMention {
		return ""
	}
	if e.Method == extract.MethodStructured && e.Type == extract.Authored && e.Source.Key == n.Key {
		return e.Evidence // the authors field as stored
	}
	return strings.TrimSpace(n.Name)
}

// AddMentionForms records every written form of the numbered proposals in
// text ("EIP-7805", "eip 07805") as spellings of their nodes.
func (o *Observations) AddMentionForms(text string) {
	for _, m := range extract.MentionForms(text) {
		k, ok := extract.ProposalKey(m)
		if !ok {
			continue
		}
		if x := o.nodes["Proposal|"+k]; x != nil {
			x.spellings[m]++
		}
	}
}

// Case is one entity-resolution decision for review.
type Case struct {
	ID       string   `json:"id"`
	Decision string   `json:"decision"` // merged or separate
	Category string   `json:"category"`
	Type     string   `json:"type"`
	Keys     []string `json:"keys"`
	Names    []string `json:"names"` // spellings (merged) or the two nodes' names (separate)
	Rule     string   `json:"rule"`
	URLs     []string `json:"example_urls"`
}

// Cases lists every merge of differing spellings and every near miss
// (similar keys kept separate), sorted by category and key.
func (o *Observations) Cases() []Case {
	var out []Case
	keys := make([]string, 0, len(o.nodes))
	for k := range o.nodes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		x := o.nodes[k]
		if len(x.spellings) < 2 {
			continue
		}
		names := make([]string, 0, len(x.spellings))
		for s := range x.spellings {
			names = append(names, s)
		}
		sort.Strings(names)
		cat, rule := mergeRule(x.node.Type, names)
		out = append(out, Case{Decision: "merged", Category: cat, Type: x.node.Type, Keys: []string{x.node.Key}, Names: names, Rule: rule, URLs: x.urls})
	}
	for _, pr := range candidatePairs(o.nodes, keys) {
		a, b := pr[0], pr[1]
		if cat, rule := nearMiss(a.node.Type, a.node, b.node); cat != "" {
			out = append(out, Case{Decision: "separate", Category: cat, Type: a.node.Type, Keys: []string{a.node.Key, b.node.Key},
				Names: []string{a.node.Name, b.node.Name}, Rule: rule, URLs: append(slices.Clone(a.urls[:min(1, len(a.urls))]), b.urls[:min(1, len(b.urls))]...)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Decision != out[j].Decision {
			return out[i].Decision < out[j].Decision
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return strings.Join(out[i].Keys, ",") < strings.Join(out[j].Keys, ",")
	})
	return out
}

// mergeRule names the normalization that unified the spellings.
func mergeRule(typ string, names []string) (string, string) {
	switch typ {
	case "Proposal":
		return "proposal-number-format", "same scheme and number (prefix spacing, hyphen, case, leading zeros)"
	case "Contributor":
		for _, n := range names {
			if strings.ContainsRune(n, '(') {
				return "contributor-affiliation", "same namespace; parenthetical suffix removed (two or more name words remain)"
			}
		}
		for _, n := range names {
			if extract.Fold(n) != n {
				return "contributor-diacritics", "same namespace; diacritics transliterated"
			}
		}
		return "contributor-case-space", "same namespace; case and whitespace folded"
	case "Upgrade":
		for _, n := range names[1:] {
			if compact(extract.Fold(n)) != compact(extract.Fold(names[0])) {
				return "upgrade-transcription-alias", "same ecosystem; reviewed alias of a transcription variant (" + extract.UpgradeAliasVersion + ")"
			}
		}
		for _, n := range names {
			if extract.Fold(n) != n {
				return "upgrade-diacritics", "same ecosystem; diacritics transliterated"
			}
		}
		return "upgrade-spelling", "same ecosystem; case, spaces and hyphens folded"
	case "Concept":
		return "concept-spelling", "case, hyphens and spaces unified, simple plural removed"
	}
	return "other", "same normalized key"
}

// nearMiss tells whether two distinct nodes of one type look alike enough
// to be wrongly merged by a looser rule, and why they stay separate.
func nearMiss(typ string, a, b extract.Node) (string, string) {
	switch typ {
	case "Contributor":
		nsA, nameA, _ := strings.Cut(a.Key, ":")
		nsB, nameB, _ := strings.Cut(b.Key, ":")
		switch {
		case nsA != nsB && nameA == nameB:
			return "contributor-cross-namespace", "same name in different namespaces: never merged across namespaces"
		case nsA != nsB && compact(nameA) == compact(nameB) && len(compact(nameA)) >= 4:
			return "contributor-cross-namespace", "same letters in different namespaces: never merged across namespaces"
		case nsA == nsB && affiliationKept(nameA, nameB):
			return "contributor-affiliation-kept", "a one-word name keeps its parenthetical affiliation: never reduced to a first name"
		case nsA == nsB && firstNameOf(nameA, nameB):
			return "contributor-first-name", "one name is a first name or a prefix of the other: never merged by first name"
		case nsA == nsB && compact(nameA) == compact(nameB):
			return "contributor-punctuation", "differ only in punctuation or digits' separators: different keys, kept separate"
		case nsA == nsB && len(nameA) >= 6 && abs(len(nameA)-len(nameB)) <= 1 && editDistance(nameA, nameB) == 1:
			return "contributor-one-letter", "one letter apart: no fuzzy merging"
		}
	case "Proposal":
		sa, na, _ := strings.Cut(a.Key, "-")
		sb, nb, _ := strings.Cut(b.Key, "-")
		if na == nb && sa != sb {
			return "proposal-scheme", "same number, different scheme (BIP/EIP/ERC): different proposals"
		}
	case "Upgrade", "Concept":
		_, ka, _ := strings.Cut(a.Key, ":")
		_, kb, _ := strings.Cut(b.Key, ":")
		ca, cb := compact(ka), compact(kb)
		switch {
		case ca == cb:
			return strings.ToLower(typ) + "-punctuation", "differ only in separators: different keys, kept separate"
		case len(ca) >= 4 && len(cb) >= 4 && (strings.Contains(ca, cb) || strings.Contains(cb, ca)):
			return strings.ToLower(typ) + "-containment", "one name contains the other (a component or a broader idea): not assumed identical"
		case len(ca) >= 5 && abs(len(ca)-len(cb)) <= 2 && editDistance(ca, cb) <= 2:
			return strings.ToLower(typ) + "-similar", "similar spelling: no fuzzy merging"
		}
	}
	return "", ""
}

func compact(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// firstNameOf tells whether one multi-word name starts with the other,
// single-word name ("alex" and "alex stokes").
func firstNameOf(a, b string) bool {
	if len(strings.Fields(a)) > len(strings.Fields(b)) {
		a, b = b, a
	}
	return len(strings.Fields(a)) == 1 && len(strings.Fields(b)) > 1 && strings.HasPrefix(b, a+" ") && len(a) >= 3
}

// affiliationKept tells whether one name is a single word and the other is
// that word with a parenthetical affiliation ("alex", "alex (ultra sound)"),
// which ContributorName keeps apart.
func affiliationKept(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(strings.Fields(a)) == 1 && strings.HasPrefix(b, a+" (")
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// SelectReview picks n cases for the hand check: at least minSeparate
// negative (kept separate) cases, spread over categories round-robin, in a
// deterministic order. IDs ER01... are assigned to the selection.
func SelectReview(cases []Case, n, minSeparate int) []Case {
	pick := func(decision string, k int) []Case {
		byCat := map[string][]Case{}
		var cats []string
		for _, c := range cases {
			if c.Decision != decision {
				continue
			}
			if _, ok := byCat[c.Category]; !ok {
				cats = append(cats, c.Category)
			}
			byCat[c.Category] = append(byCat[c.Category], c)
		}
		sort.Strings(cats)
		var out []Case
		for round := 0; len(out) < k; round++ {
			added := false
			for _, cat := range cats {
				if round < len(byCat[cat]) && len(out) < k {
					out = append(out, byCat[cat][round])
					added = true
				}
			}
			if !added {
				break
			}
		}
		return out
	}
	sep := pick("separate", minSeparate)
	merged := pick("merged", n-len(sep))
	if len(sep)+len(merged) < n { // too few merges: more negatives
		sep = pick("separate", n-len(merged))
	}
	out := append(merged, sep...)
	for i := range out {
		out[i].ID = fmt.Sprintf("ER%02d", i+1)
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// candidatePairs returns the pairs of nodes of one type that could be near
// misses, found through shared buckets instead of comparing all pairs (the
// corpus has thousands of forum posters): the same letters and digits, a
// first name and a longer name starting with it, and one deleted character
// (every pair one edit apart shares such a variant). Upgrades and concepts,
// which are few, are compared pairwise for containment.
func candidatePairs(nodes map[string]*observed, keys []string) [][2]*observed {
	seen := map[[2]string]bool{}
	var out [][2]*observed
	add := func(a, b *observed) {
		ka, kb := a.node.Type+"|"+a.node.Key, b.node.Type+"|"+b.node.Key
		if ka == kb || a.node.Type != b.node.Type {
			return
		}
		if kb < ka {
			a, b, ka, kb = b, a, kb, ka
		}
		if !seen[[2]string{ka, kb}] {
			seen[[2]string{ka, kb}] = true
			out = append(out, [2]*observed{a, b})
		}
	}
	buckets := map[string][]*observed{}
	var few []*observed
	for _, k := range keys {
		x := nodes[k]
		name := x.node.Key
		if _, rest, ok := strings.Cut(name, ":"); ok {
			name = rest
		}
		if x.node.Type == "Proposal" {
			_, num, _ := strings.Cut(x.node.Key, "-")
			buckets["num|"+num] = append(buckets["num|"+num], x)
			continue
		}
		if x.node.Type == "Upgrade" || x.node.Type == "Concept" {
			few = append(few, x)
		}
		c := compact(name)
		buckets["c|"+x.node.Type+"|"+c] = append(buckets["c|"+x.node.Type+"|"+c], x)
		if f := strings.Fields(name); len(f) > 1 {
			buckets["first|"+x.node.Type+"|"+f[0]] = append(buckets["first|"+x.node.Type+"|"+f[0]], x)
		} else if len(f) == 1 {
			buckets["first|"+x.node.Type+"|"+f[0]] = append(buckets["first|"+x.node.Type+"|"+f[0]], x)
		}
		r := []rune(name)
		if len(r) >= 5 {
			buckets["del|"+x.node.Type+"|"+name] = append(buckets["del|"+x.node.Type+"|"+name], x)
			for i := range r {
				v := string(r[:i]) + string(r[i+1:])
				buckets["del|"+x.node.Type+"|"+v] = append(buckets["del|"+x.node.Type+"|"+v], x)
			}
		}
	}
	bk := make([]string, 0, len(buckets))
	for k := range buckets {
		bk = append(bk, k)
	}
	sort.Strings(bk)
	for _, k := range bk {
		xs := buckets[k]
		if len(xs) > 50 {
			xs = xs[:50] // a degenerate bucket (very common first name) adds nothing reviewable
		}
		for i := range xs {
			for j := i + 1; j < len(xs); j++ {
				add(xs[i], xs[j])
			}
		}
	}
	for i := range few {
		for j := i + 1; j < len(few); j++ {
			add(few[i], few[j])
		}
	}
	return out
}
