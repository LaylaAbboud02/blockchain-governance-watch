// Package extract turns chunks into ontology-constrained relationships for
// the GraphRAG knowledge graph (graph/ontology.md, D-96). Relationships the
// stored metadata already states (authorship, requires, replaces,
// participation) are extracted deterministically; the language model is asked
// only for relationships stated in a chunk's text, as strict JSON, and every
// edge is validated: allowed types and endpoints, required properties,
// normalized keys and an evidence quote found in the stored chunk. Invalid
// output is rejected with a reason. In Milestone 1 this runs only as the
// isolated extraction pilot: results stay in the job records.
package extract

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// PromptVersion identifies the extraction prompt, schema and validation
// rules. extract_v1 (the pilot's prompt) and extract_v2 (D-100) are kept in
// prompts/ as the record of their frozen runs; extract_v3 (D-101) answers
// extract_v2's regression failures on the frozen 43-chunk sample: concept
// over-generation, devnets as upgrades, cross-document relations without a
// number, unsupported stages and runaway output.
const PromptVersion = "extract_v3"

//go:embed prompts/extract_v3.md
var instructions string

// Edge types. The model may propose only LLMEdgeTypes; the others come from
// stored metadata (deterministic).
const (
	Authored       = "AUTHORED"
	DependsOn      = "DEPENDS_ON"
	Supersedes     = "SUPERSEDES"
	References     = "REFERENCES"
	Discusses      = "DISCUSSES"
	Specifies      = "SPECIFIES"
	Targets        = "TARGETS"
	ParticipatedIn = "PARTICIPATED_IN"
)

// LLMEdgeTypes are the relationship types the model may return.
var LLMEdgeTypes = []string{DependsOn, Supersedes, References, Specifies, Targets, Discusses}

// edgeRule lists the allowed source and target node types of an edge type.
var edgeRule = map[string][2][]string{
	Authored:       {{"Contributor"}, {"Proposal"}},
	DependsOn:      {{"Proposal"}, {"Proposal"}},
	Supersedes:     {{"Proposal"}, {"Proposal"}},
	References:     {{"Proposal"}, {"Proposal"}},
	Specifies:      {{"Proposal"}, {"Concept"}},
	Targets:        {{"Proposal"}, {"Upgrade"}},
	Discusses:      {{"DeveloperCall", "ForumThread"}, {"Proposal", "Concept", "Upgrade"}},
	ParticipatedIn: {{"Contributor"}, {"DeveloperCall", "ForumThread"}},
}

var (
	// maxConceptWords bounds a concept name: longer names are descriptions
	// (extract_v2 regression: "third-party nonce and partial signature
	// aggregation"); no gold concept of the frozen sample has more than 3.
	maxConceptWords = 4
	// minConceptEvidenceWords is the shortest evidence of a DISCUSSES edge
	// to a concept: a statement about it, not a list item or a name.
	minConceptEvidenceWords = 6
	// devnetRe and testnetNames recognize devnets and testnets, which are
	// never Upgrade nodes (ontology; annotation rule 3.3).
	devnetRe     = regexp.MustCompile(`(?i)(dev|test)[ _-]?net`)
	testnetNames = []string{"sepolia", "holesky", "hoodi", "goerli", "ropsten", "rinkeby", "kovan", "kiln", "mekong"}
	// stageMarkers are the words or acronyms that must state a TARGETS stage
	// in its evidence.
	stageMarkers = map[string]*regexp.Regexp{
		"proposed":   regexp.MustCompile(`\bpfi|propos`),
		"considered": regexp.MustCompile(`\bcfi|consider`),
		"scheduled":  regexp.MustCompile(`\bsfi|schedul|\bincluded\b|\binclusion\b`),
		"declined":   regexp.MustCompile(`\bdfi|declin|reject`),
		"activated":  regexp.MustCompile(`activat|\blive\b|mainnet`),
	}
	stages     = []string{"proposed", "considered", "scheduled", "declined", "activated"}
	supStates  = []string{"proposed", "confirmed"}
	nodeTypes  = []string{"Proposal", "Concept", "Upgrade", "DeveloperCall", "ForumThread", "Contributor"}
	maxNameLen = 200
)

// schema is the strict JSON schema of a model response.
var schema = json.RawMessage(`{
  "type": "object", "additionalProperties": false, "required": ["edges"],
  "properties": {"edges": {"type": "array", "items": {
    "type": "object", "additionalProperties": false,
    "required": ["type", "source", "target", "stage", "state", "role", "evidence"],
    "properties": {
      "type": {"type": "string", "enum": ["DEPENDS_ON", "SUPERSEDES", "REFERENCES", "SPECIFIES", "TARGETS", "DISCUSSES"]},
      "source": {"$ref": "#/$defs/node"}, "target": {"$ref": "#/$defs/node"},
      "stage": {"type": "string", "enum": ["", "proposed", "considered", "scheduled", "declined", "activated"]},
      "state": {"type": "string", "enum": ["", "proposed", "confirmed"]},
      "role": {"type": "string", "enum": ["", "headliner"]},
      "evidence": {"type": "string"}}}}},
  "$defs": {"node": {"type": "object", "additionalProperties": false, "required": ["type", "name"],
    "properties": {"type": {"type": "string", "enum": ["Proposal", "Concept", "Upgrade", "DeveloperCall", "ForumThread"]},
      "name": {"type": "string"}}}}
}`)

// Chunk is what extraction sees of one chunk.
type Chunk struct {
	Site, URL, Title string
	HeadingPath      []string
	Provenance       string
	Evidence         string
	// QuoteRanges are the evidence byte ranges inside forum quotations.
	QuoteRanges [][2]int
	// DocKey is the node key of the chunk's own document (BIP-341,
	// forkcast:acdc/166, bitcointalk:123).
	DocKey string
}

// Node is a typed, keyed entity.
type Node struct {
	Type string `json:"type"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Edge is one validated relationship.
type Edge struct {
	Type       string `json:"type"`
	Source     Node   `json:"source"`
	Target     Node   `json:"target"`
	Stage      string `json:"stage,omitempty"`
	State      string `json:"state,omitempty"`
	Role       string `json:"role,omitempty"`
	QuotedOnly bool   `json:"quoted_only,omitempty"`
	Evidence   string `json:"evidence"`
	// EvStart and EvEnd locate the evidence in the chunk (bytes), or are -1
	// for structured fields; Field names the field path then.
	EvStart, EvEnd int    `json:"-"`
	Field          string `json:"field,omitempty"`
	SourceKind     string `json:"source_kind"`
	// Method is how the edge was found (structured, mention or model);
	// Mentions counts a mention edge's occurrences in the chunk.
	Method   string `json:"method,omitempty"`
	Mentions int    `json:"mentions,omitempty"`
}

// CanonicalKey identifies an edge for comparison and deduplication.
func (e Edge) CanonicalKey() string {
	return strings.Join([]string{e.Type, e.Source.Key, e.Target.Key, e.Stage, e.State, e.Role}, "|")
}

// Rejection is one model edge that failed validation.
type Rejection struct {
	Reason string          `json:"reason"`
	Raw    json.RawMessage `json:"raw"`
}

// Result is a validated model response.
type Result struct {
	Edges    []Edge      `json:"edges"`
	Rejected []Rejection `json:"rejected"`
	// Aliased are valid edges merged into an edge of Edges only by a
	// reviewed upgrade alias (their written upgrade names had different
	// keys before upgrade_aliases_v1). They are not counted as edges; the
	// graph keeps their evidence on the merged edge, as before the alias.
	Aliased []Edge `json:"aliased,omitempty"`
}

// BuildMessages builds the extraction request for one chunk; the model input
// is redacted, the chunk is delimited as data and each forum quotation is
// wrapped in <quoted_text> (the markers are never part of evidence).
func BuildMessages(c Chunk) []ai.Message {
	var b strings.Builder
	self := docType(c.Site)
	if self == "Proposal" && c.DocKey != "" {
		self = strings.Replace(c.DocKey, "-", " ", 1) + " (a Proposal: SPECIFIES, DEPENDS_ON, REFERENCES and SUPERSEDES edges from this text start here)"
	}
	fmt.Fprintf(&b, "Document: %s\nThis document: %s\nSite: %s\nSection: %s\nSource kind: %s\n\n<chunk>\n%s\n</chunk>\n",
		ai.Redact(c.Title), self, c.Site, ai.Redact(strings.Join(c.HeadingPath, " > ")), c.Provenance, markQuotes(c))
	return []ai.Message{{Role: "system", Content: instructions}, {Role: "user", Content: b.String()}}
}

const quoteOpen, quoteClose = "<quoted_text>", "</quoted_text>"

// markQuotes is the redacted chunk text with each forum quotation wrapped
// in quotation markers.
func markQuotes(c Chunk) string {
	var b strings.Builder
	pos := 0
	for _, q := range c.QuoteRanges {
		if q[0] < pos || q[1] > len(c.Evidence) || q[0] >= q[1] {
			continue
		}
		b.WriteString(ai.Redact(c.Evidence[pos:q[0]]))
		b.WriteString(quoteOpen)
		b.WriteString(ai.Redact(c.Evidence[q[0]:q[1]]))
		b.WriteString(quoteClose)
		pos = q[1]
	}
	b.WriteString(ai.Redact(c.Evidence[pos:]))
	return b.String()
}

// Schema returns the strict JSON schema of a response.
func Schema() *ai.JSONSchema { return &ai.JSONSchema{Name: "graph_edges", Schema: schema} }

// docType is the node type of a chunk's own document as a DISCUSSES source.
func docType(site string) string {
	switch site {
	case "forkcast":
		return "DeveloperCall"
	case "bitcointalk":
		return "ForumThread"
	}
	return "Proposal"
}

func ecosystem(site string) string {
	if site == "forkcast" {
		return "ethereum"
	}
	return "bitcoin"
}

type rawEdge struct {
	Type   string `json:"type"`
	Source struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"source"`
	Target struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"target"`
	Stage    string `json:"stage"`
	State    string `json:"state"`
	Role     string `json:"role"`
	Evidence string `json:"evidence"`
}

// Validate parses a model response for chunk c. A response that is not
// valid JSON for the schema is an error (counted as schema-invalid); each
// edge that breaks the ontology or whose evidence is not in the chunk is
// rejected with a reason. Duplicate edges are merged.
func Validate(raw string, c Chunk, docKey string) (Result, error) {
	var resp struct {
		Edges []json.RawMessage `json:"edges"`
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(strings.TrimSpace(raw))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil || resp.Edges == nil {
		return Result{}, &ai.Error{Class: ai.ClassBadResponse, Message: "extraction response is not valid JSON for the schema", Err: err}
	}
	res := Result{Edges: []Edge{}, Rejected: []Rejection{}}
	seen, written := map[string]bool{}, map[string]bool{}
	for _, rawEdge := range resp.Edges {
		e, reason := validateEdge(rawEdge, c, docKey)
		if reason != "" {
			res.Rejected = append(res.Rejected, Rejection{Reason: reason, Raw: rawEdge})
			continue
		}
		w := e.writtenKey()
		if seen[e.CanonicalKey()] {
			if !written[w] {
				res.Aliased = append(res.Aliased, e)
				written[w] = true
			}
			continue
		}
		seen[e.CanonicalKey()], written[w] = true, true
		res.Edges = append(res.Edges, e)
	}
	return res, nil
}

// writtenKey is CanonicalKey with each upgrade keyed by its written name
// without the reviewed aliases: two edges with the same CanonicalKey but
// different written keys were distinct edges before upgrade_aliases_v1.
func (e Edge) writtenKey() string {
	key := func(n Node) string {
		if n.Type != "Upgrade" {
			return n.Key
		}
		eco, _, _ := strings.Cut(n.Key, ":")
		return eco + ":" + slug(Fold(n.Name))
	}
	return strings.Join([]string{e.Type, key(e.Source), key(e.Target), e.Stage, e.State, e.Role}, "|")
}

func validateEdge(data json.RawMessage, c Chunk, docKey string) (Edge, string) {
	var r rawEdge
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Edge{}, "malformed edge"
	}
	if !slices.Contains(LLMEdgeTypes, r.Type) {
		return Edge{}, "edge type not allowed for extraction: " + r.Type
	}
	rule := edgeRule[r.Type]
	if !slices.Contains(rule[0], r.Source.Type) || !slices.Contains(rule[1], r.Target.Type) {
		return Edge{}, fmt.Sprintf("%s cannot go from %s to %s", r.Type, r.Source.Type, r.Target.Type)
	}
	switch {
	case r.Type == Targets && !slices.Contains(stages, r.Stage):
		return Edge{}, "TARGETS needs a stage"
	case r.Type != Targets && (r.Stage != "" || r.Role != ""):
		return Edge{}, "stage and role apply only to TARGETS"
	case r.Type == Supersedes && !slices.Contains(supStates, r.State):
		return Edge{}, "SUPERSEDES needs a state"
	case r.Type != Supersedes && r.State != "":
		return Edge{}, "state applies only to SUPERSEDES"
	case r.Role != "" && r.Role != "headliner":
		return Edge{}, "unknown role " + r.Role
	}
	e := Edge{Type: r.Type, Stage: r.Stage, State: r.State, Role: r.Role, SourceKind: c.Provenance, Method: MethodModel}
	var reason string
	if r.Type == Discusses {
		if r.Source.Type != docType(c.Site) {
			return Edge{}, fmt.Sprintf("DISCUSSES must come from this document (%s)", docType(c.Site))
		}
		e.Source = Node{Type: r.Source.Type, Key: docKey, Name: c.Title}
	} else if e.Source, reason = normalize(r.Source.Type, r.Source.Name, c.Site); reason != "" {
		return Edge{}, reason
	}
	if e.Target, reason = normalize(r.Target.Type, r.Target.Name, c.Site); reason != "" {
		return Edge{}, reason
	}
	if e.Source.Key == e.Target.Key {
		return Edge{}, "an edge cannot connect a node to itself"
	}
	// Quotation markers are input markup, not chunk text.
	quote := strings.NewReplacer(quoteOpen, " ", quoteClose, " ").Replace(r.Evidence)
	start, end, ok := findEvidence(c.Evidence, quote)
	if !ok {
		return Edge{}, "evidence is not a quote from the chunk"
	}
	e.Evidence, e.EvStart, e.EvEnd = c.Evidence[start:end], start, end
	if reason := checkSupport(e, c, docKey); reason != "" {
		return Edge{}, reason
	}
	switch quoteCoverage(c.Evidence, start, end, c.QuoteRanges) {
	case quoteAll:
		if r.Type != Discusses {
			return Edge{}, "only DISCUSSES may come from a forum quotation"
		}
		e.QuotedOnly, e.SourceKind = true, "forum_quote"
	case quoteSome:
		// Evidence spanning a quotation and the post's own text would let
		// quoted words support a relationship the poster did not state.
		if r.Type != Discusses {
			return Edge{}, "evidence mixes a forum quotation with the post's own text"
		}
	}
	return e, ""
}

// checkSupport applies extract_v3's deterministic evidence rules to an edge
// whose evidence was found in the chunk: every proposal other than the
// document itself has its number in the evidence (not joined to a
// timestamp); a TARGETS quote names the upgrade and states the stage; a
// concept is not a numbered proposal's parenthetical description and a
// discussed concept has a statement as evidence; an upgrade is not a devnet
// or testnet in the evidence.
func checkSupport(e Edge, c Chunk, docKey string) string {
	for _, n := range []Node{e.Source, e.Target} {
		if n.Type == "Proposal" && n.Key != docKey && !numberInText(e.Evidence, n.Key) {
			return fmt.Sprintf("proposal %s has no number in the evidence", n.Name)
		}
	}
	switch e.Target.Type {
	case "Upgrade":
		if followedByTestnet(e.Evidence, e.Target.Name) {
			return fmt.Sprintf("upgrade %q is a devnet or testnet", e.Target.Name)
		}
		if e.Type == Targets {
			if !strings.Contains(compactFold(e.Evidence), compactFold(e.Target.Name)) {
				return "TARGETS evidence does not name the upgrade"
			}
			if !stageMarkers[e.Stage].MatchString(strings.ToLower(e.Evidence)) {
				return "TARGETS evidence does not state the stage " + e.Stage
			}
		}
	case "Concept":
		if parentheticalOnly(c.Evidence, e.Target.Name) {
			return fmt.Sprintf("concept %q is a proposal's parenthetical description", e.Target.Name)
		}
		if e.Type == Discusses && len(strings.Fields(e.Evidence)) < minConceptEvidenceWords {
			return fmt.Sprintf("concept evidence has fewer than %d words", minConceptEvidenceWords)
		}
	}
	return ""
}

// numberInText tells whether a proposal key's number occurs in text as a
// numbered mention of the same proposal or as a bare number, never as part
// of a longer word or number and never joined to a timestamp
// ("EIP-80451:12:44").
func numberInText(text, key string) bool {
	for _, m := range mentionMatches(text) {
		if k, ok := ProposalKey(text[m[2]:m[3]] + " " + text[m[4]:m[5]]); ok && k == key {
			return true
		}
	}
	_, num, _ := strings.Cut(key, "-")
	for i := 0; ; {
		j := strings.Index(text[i:], num)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(num)
		for start > 0 && text[start-1] == '0' {
			start--
		}
		if (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end])) && !timestampJoined(text, end) {
			return true
		}
		i = i + j + 1
	}
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// compactFold is text without diacritics, case and anything but letters and
// digits ("Eip Proposals Hegotá" -> "eipproposalshegota").
func compactFold(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, Fold(s))
}

// followedByTestnet tells whether every occurrence of an upgrade name in
// the evidence is directly followed by "testnet" ("Platåberget testnet").
// Devnets are named after the upgrade they test ("glamsterdam-devnet-6",
// "Glamsterdam DevNet 0"), so a following "devnet" does not make the name
// itself a devnet; testnets have names of their own.
func followedByTestnet(evidence, name string) bool {
	low, n := strings.ToLower(evidence), strings.ToLower(strings.TrimSpace(name))
	found := false
	for i := 0; n != ""; {
		j := strings.Index(low[i:], n)
		if j < 0 {
			break
		}
		found = true
		rest := strings.TrimLeft(low[i+j+len(n):], " -_")
		if !strings.HasPrefix(rest, "testnet") && !strings.HasPrefix(rest, "test net") {
			return false
		}
		i += j + len(n)
	}
	return found
}

var proposalBefore = regexp.MustCompile(`(?i)\b(BIP|EIP|ERC)[ \t]?[-_#:]?[ \t]?\d{1,5}\s*\(\s*$`)

// parentheticalOnly tells whether a concept name occurs in the chunk, and
// only as the parenthetical description of a numbered proposal
// ("EIP-7688 (progressive containers)").
func parentheticalOnly(text, name string) bool {
	low, n := strings.ToLower(text), strings.ToLower(strings.TrimSpace(name))
	found := false
	for i := 0; n != ""; {
		j := strings.Index(low[i:], n)
		if j < 0 {
			break
		}
		found = true
		start, end := i+j, i+j+len(n)
		if !proposalBefore.MatchString(low[:start]) || !strings.HasPrefix(strings.TrimLeft(low[end:], " "), ")") {
			return false
		}
		i = end
	}
	return found
}

const (
	quoteNone = iota
	quoteSome
	quoteAll
)

// quoteCoverage tells whether text[start:end] lies outside every forum
// quotation, partly inside, or entirely inside (whitespace between adjacent
// quotations, such as a quote header and its body, counts as inside).
func quoteCoverage(text string, start, end int, quotes [][2]int) int {
	in, out := false, false
	for i, r := range text[start:end] {
		if unicode.IsSpace(r) {
			continue
		}
		pos := start + i
		if slices.ContainsFunc(quotes, func(q [2]int) bool { return pos >= q[0] && pos < q[1] }) {
			in = true
		} else {
			out = true
		}
	}
	switch {
	case in && out:
		return quoteSome
	case in:
		return quoteAll
	}
	return quoteNone
}

// proposalRe accepts proposal numbers of at most 4 digits (leading zeros
// aside): the corpus's highest is EIP-8483, and every 5-digit token in it is
// malformed, a mistranscription ("EIP18105") or a number glued to a
// timestamp ("EIP-80451:12:44"); such a token names no proposal and no
// number is guessed (D-102).
var proposalRe = regexp.MustCompile(`(?i)^\s*(BIP|EIP|ERC)[\s\-_#]*0*(\d{1,4})\s*$`)

// ProposalKey normalizes "BIP 341", "bip-0341" or "EIP-7805" to "BIP-341".
func ProposalKey(name string) (string, bool) {
	m := proposalRe.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return strings.ToUpper(m[1]) + "-" + m[2], true
}

// slug normalizes a name: lower case, words joined with hyphens.
func slug(s string) string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	return strings.Join(f, "-")
}

// conceptSlug folds a simple plural of the last word ("inclusion lists" ->
// "inclusion-list"), only for lower-case words of five or more letters, so
// acronyms such as "ePBS" or "BLS" are never changed.
func conceptSlug(name string) string {
	words := strings.Fields(name)
	if n := len(words); n > 0 {
		last := words[n-1]
		if len(last) >= 5 && last == strings.ToLower(last) && strings.HasSuffix(last, "s") && !strings.HasSuffix(last, "ss") {
			words[n-1] = strings.TrimSuffix(last, "s")
		}
	}
	return slug(Fold(strings.Join(words, " ")))
}

// normalize keys a node by the ontology's identity rules.
func normalize(typ, name, site string) (Node, string) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxNameLen {
		return Node{}, "empty or too long " + typ + " name"
	}
	switch typ {
	case "Proposal":
		key, ok := ProposalKey(name)
		if !ok {
			return Node{}, fmt.Sprintf("proposal %q has no BIP/EIP/ERC number", name)
		}
		return Node{Type: typ, Key: key, Name: strings.Replace(key, "-", " ", 1)}, ""
	case "Concept":
		s := conceptSlug(name)
		if _, isProposal := ProposalKey(name); isProposal || s == "" {
			return Node{}, fmt.Sprintf("concept %q is a proposal", name)
		}
		if len(strings.Fields(name)) > maxConceptWords {
			return Node{}, fmt.Sprintf("concept %q is a description, not a name (more than %d words)", name, maxConceptWords)
		}
		return Node{Type: typ, Key: "concept:" + s, Name: name}, ""
	case "Upgrade":
		s := slug(Fold(name))
		if s == "" {
			return Node{}, fmt.Sprintf("upgrade %q has no name", name)
		}
		if devnetRe.MatchString(name) || slices.Contains(testnetNames, s) {
			return Node{}, fmt.Sprintf("upgrade %q is a devnet or testnet", name)
		}
		return Node{Type: typ, Key: CanonicalUpgradeKey(ecosystem(site) + ":" + s), Name: name}, ""
	}
	if !slices.Contains(nodeTypes, typ) {
		return Node{}, "unknown node type " + typ
	}
	return Node{}, typ + " nodes are not extracted from text"
}

// findEvidence finds quote in text, tolerating whitespace differences
// (deterministic normalization), and returns its byte range in text.
func findEvidence(text, quote string) (int, int, bool) {
	words := strings.Fields(quote)
	if len(words) == 0 {
		return 0, 0, false
	}
	if i := strings.Index(text, quote); i >= 0 && strings.TrimSpace(quote) == quote {
		return i, i + len(quote), true
	}
	// Match the words in order, separated by any whitespace.
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = regexp.QuoteMeta(w)
	}
	re, err := regexp.Compile(strings.Join(parts, `\s+`))
	if err != nil {
		return 0, 0, false
	}
	loc := re.FindStringIndex(text)
	if loc == nil {
		return 0, 0, false
	}
	return loc[0], loc[1], true
}

// DocumentKey is the node key of a chunk's own document.
func DocumentKey(site, url string, fields map[string]any) string {
	switch site {
	case "forkcast":
		return fmt.Sprintf("forkcast:%v/%v", fields["series"], num(fields["call_number"]))
	case "bitcointalk":
		return fmt.Sprintf("bitcointalk:%v", num(fields["topic_id"]))
	}
	if k, ok := ProposalKey(fmt.Sprintf("BIP %v", num(fields["bip"]))); ok {
		return k
	}
	return url
}

func num(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatInt(int64(f), 10)
	}
	return fmt.Sprint(v)
}

// NormalizeNode keys a name of the given node type by the ontology's
// identity rules, as the validator does (graph retrieval matches question
// text with it). It reports false when the name cannot be such a node.
func NormalizeNode(typ, name, site string) (Node, bool) {
	n, reason := normalize(typ, name, site)
	return n, reason == ""
}

// TargetsStated re-checks a TARGETS edge's explicit evidence: the
// proposal's number, the upgrade's name and a word or acronym of its stage
// in the evidence quote (the production policy applies it to every model
// TARGETS edge, whatever validator produced it). It returns "" when stated.
func TargetsStated(e Edge) string {
	switch {
	case e.Type != Targets:
		return "not a TARGETS edge"
	case !numberInText(e.Evidence, e.Source.Key):
		return "TARGETS evidence lacks the proposal number"
	case !strings.Contains(compactFold(e.Evidence), compactFold(e.Target.Name)):
		return "TARGETS evidence lacks the upgrade name"
	case stageMarkers[e.Stage] == nil || !stageMarkers[e.Stage].MatchString(strings.ToLower(e.Evidence)):
		return "TARGETS evidence lacks the stage"
	}
	return ""
}

// ConceptKey is the node key of a concept name ("" when it is not one).
func ConceptKey(name string) string {
	n, ok := NormalizeNode("Concept", name, "")
	if !ok {
		return ""
	}
	return n.Key
}
