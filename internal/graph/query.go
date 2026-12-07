package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// Graph retrieval (P2-GR-6, D-101): question entities are matched against
// canonical node keys and stored aliases, the neighbourhood is walked with a
// bounded WITH RECURSIVE query over edges that still have current evidence
// (the latest version of a page that is not removed), and every returned
// edge carries the stored evidence that supports it.

// Traversal bounds.
const (
	DefaultDepth = 2
	MaxDepth     = 3
	// MaxSeeds bounds the question entities a traversal starts from.
	MaxSeeds = 8
	// DefaultMaxEdges bounds a returned subgraph.
	DefaultMaxEdges = 200
	// evidencePerEdge is how many evidence rows an edge returns.
	evidencePerEdge = 3
)

// ErrNodeNotFound is returned for an unknown node ID.
var ErrNodeNotFound = errors.New("graph node not found")

// NodeView is a node as retrieval returns it.
type NodeView struct {
	ID    int64          `json:"id"`
	Type  string         `json:"type"`
	Key   string         `json:"key"`
	Name  string         `json:"name"`
	Props map[string]any `json:"props,omitempty"`
	// URL is the page of a document's own node (a BIP, a call, a thread).
	URL   string `json:"url,omitempty"`
	Depth int    `json:"depth"`
	Seed  bool   `json:"seed,omitempty"`
}

// EvidenceView is one current piece of evidence of an edge.
type EvidenceView struct {
	ID         int64  `json:"id"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Site       string `json:"site"`
	DocumentID int64  `json:"document_id"`
	VersionID  int64  `json:"document_version_id"`
	Version    int    `json:"version"`
	ChunkID    int64  `json:"chunk_id,omitempty"`
	SourceKind string `json:"source_kind"`
	Method     string `json:"method"`
	Text       string `json:"supporting_text"`
	SpanStart  *int   `json:"span_start,omitempty"`
	SpanEnd    *int   `json:"span_end,omitempty"`
	Field      string `json:"field_path,omitempty"`
	Quoted     bool   `json:"quoted"`
	Mentions   int    `json:"mentions"`
	Stage      string `json:"stage,omitempty"`
	State      string `json:"state,omitempty"`
	Role       string `json:"role,omitempty"`
	Date       string `json:"date,omitempty"`
	Model      string `json:"model,omitempty"`
	Prompt     string `json:"prompt_version,omitempty"`
}

// EdgeView is an edge with its current properties, derived from current
// evidence only, and up to evidencePerEdge pieces of that evidence.
type EdgeView struct {
	ID            int64          `json:"id"`
	Type          string         `json:"type"`
	Source        int64          `json:"source"`
	Target        int64          `json:"target"`
	Stage         string         `json:"stage,omitempty"`
	State         string         `json:"state,omitempty"`
	Role          string         `json:"role,omitempty"`
	MentionCount  int            `json:"mention_count"`
	QuotedOnly    bool           `json:"quoted_only"`
	EvidenceCount int            `json:"evidence_count"`
	Evidence      []EvidenceView `json:"evidence"`
	// Depth is the hop of the edge's nearer end from the closest seed.
	Depth int `json:"depth"`
}

// Subgraph is a bounded neighbourhood.
type Subgraph struct {
	Seeds     []int64    `json:"seeds"`
	Depth     int        `json:"depth"`
	Nodes     []NodeView `json:"nodes"`
	Edges     []EdgeView `json:"edges"`
	Truncated bool       `json:"truncated"` // more edges were reachable than returned
}

// Reader answers graph queries.
type Reader struct{ Pool *pgxpool.Pool }

// liveEvidence restricts graph_evidence x to the latest version of pages
// that are not removed: an obsolete or removed document never supports a
// returned fact (graph writes already replace old-version evidence; this is
// the query-time guarantee, as for chunks).
const liveEvidence = `JOIN pages lp ON lp.id = x.page_id AND lp.removed_at IS NULL
	JOIN document_versions lv ON lv.id = x.document_version_id
		AND lv.version = (SELECT max(v2.version) FROM document_versions v2 WHERE v2.page_id = x.page_id)`

// ClampDepth applies the default (0) and the maximum depth.
func ClampDepth(depth int) (int, error) {
	switch {
	case depth == 0:
		return DefaultDepth, nil
	case depth < 1 || depth > MaxDepth:
		return 0, fmt.Errorf("depth must be from 1 to %d", MaxDepth)
	}
	return depth, nil
}

// Traverse walks up to depth hops from the seeds over edges with current
// evidence, in both directions, and returns at most maxEdges edges: first
// those whose ends are reached from more seeds (paths that connect question
// entities), then the nearer ones, then the better supported ones. Cycles
// end at the depth bound: the recursive UNION keeps one row per seed, node
// and depth.
func (r Reader) Traverse(ctx context.Context, seeds []int64, depth, maxEdges int) (Subgraph, error) {
	sg := Subgraph{Seeds: seeds, Depth: depth, Nodes: []NodeView{}, Edges: []EdgeView{}}
	if len(seeds) == 0 {
		return sg, nil
	}
	if depth < 1 || depth > MaxDepth {
		return sg, fmt.Errorf("depth %d outside 1..%d", depth, MaxDepth)
	}
	if maxEdges <= 0 {
		maxEdges = DefaultMaxEdges
	}
	rows, err := r.Pool.Query(ctx, `
		WITH RECURSIVE live AS MATERIALIZED (
			SELECT DISTINCT x.edge_id FROM graph_evidence x `+liveEvidence+`
		), adj AS MATERIALIZED (
			SELECT e.id, e.source_id AS a, e.target_id AS b FROM graph_edges e JOIN live ON live.edge_id = e.id
			UNION ALL
			SELECT e.id, e.target_id, e.source_id FROM graph_edges e JOIN live ON live.edge_id = e.id
		), walk(seed, node, depth) AS (
			SELECT s, s, 0 FROM unnest($1::bigint[]) s
			UNION
			SELECT w.seed, adj.b, w.depth + 1 FROM walk w JOIN adj ON adj.a = w.node WHERE w.depth < $2
		), reached AS (
			SELECT node, min(depth) AS d, count(DISTINCT seed) AS s FROM walk GROUP BY node
		), ranked AS (
			SELECT e.id, e.type, e.source_id, e.target_id, least(ra.d, rb.d) AS near, ra.s + rb.s AS seeds,
				(SELECT count(*) FROM graph_evidence x `+liveEvidence+` WHERE x.edge_id = e.id) AS support
			FROM graph_edges e JOIN live ON live.edge_id = e.id
			JOIN reached ra ON ra.node = e.source_id JOIN reached rb ON rb.node = e.target_id
			WHERE least(ra.d, rb.d) < $2
		)
		SELECT id, type, source_id, target_id, near, count(*) OVER () FROM ranked
		ORDER BY seeds DESC, near, support DESC, id LIMIT $3`, seeds, depth, maxEdges)
	if err != nil {
		return sg, fmt.Errorf("traversing the graph: %w", err)
	}
	byID := map[int64]int{}
	total := 0
	for rows.Next() {
		var e EdgeView
		if err := rows.Scan(&e.ID, &e.Type, &e.Source, &e.Target, &e.Depth, &total); err != nil {
			rows.Close()
			return sg, err
		}
		e.Evidence = []EvidenceView{}
		byID[e.ID] = len(sg.Edges)
		sg.Edges = append(sg.Edges, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return sg, err
	}
	sg.Truncated = total > len(sg.Edges)
	if err := r.attachEvidence(ctx, sg.Edges, byID); err != nil {
		return sg, err
	}
	ids := slices.Clone(seeds)
	for _, e := range sg.Edges {
		ids = append(ids, e.Source, e.Target)
	}
	nodes, err := r.nodes(ctx, ids)
	if err != nil {
		return sg, err
	}
	depthOf := nodeDepths(seeds, sg.Edges)
	for _, n := range nodes {
		n.Depth = depthOf[n.ID]
		n.Seed = slices.Contains(seeds, n.ID)
		sg.Nodes = append(sg.Nodes, n)
	}
	sort.SliceStable(sg.Nodes, func(i, j int) bool {
		if sg.Nodes[i].Depth != sg.Nodes[j].Depth {
			return sg.Nodes[i].Depth < sg.Nodes[j].Depth
		}
		return sg.Nodes[i].ID < sg.Nodes[j].ID
	})
	return sg, nil
}

// nodeDepths is each node's hop distance from the nearest seed within the
// returned edges (breadth-first).
func nodeDepths(seeds []int64, edges []EdgeView) map[int64]int {
	adj := map[int64][]int64{}
	for _, e := range edges {
		adj[e.Source] = append(adj[e.Source], e.Target)
		adj[e.Target] = append(adj[e.Target], e.Source)
	}
	d := map[int64]int{}
	queue := []int64{}
	for _, s := range seeds {
		d[s] = 0
		queue = append(queue, s)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, m := range adj[n] {
			if _, ok := d[m]; !ok {
				d[m] = d[n] + 1
				queue = append(queue, m)
			}
		}
	}
	return d
}

// attachEvidence loads the current evidence of the edges and derives their
// properties from it, as graph_edge_view does from all evidence: the TARGETS
// stage of the latest dated evidence (ties: the furthest stage), headliner
// when any evidence says so, SUPERSEDES confirmed when any evidence
// confirms it, PARTICIPATED_IN thread_starter over poster over speaker,
// mentions summed once per source, quoted only when every piece is quoted.
func (r Reader) attachEvidence(ctx context.Context, edges []EdgeView, byID map[int64]int) error {
	if len(edges) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(edges))
	for _, e := range edges {
		ids = append(ids, e.ID)
	}
	rows, err := r.Pool.Query(ctx, `SELECT x.id, x.edge_id, x.url, lv.title, lp.site, x.page_id, x.document_version_id, lv.version,
			coalesce(x.chunk_id, 0), x.source_kind, x.method, x.supporting_text, x.span_start, x.span_end, coalesce(x.field_path, ''),
			x.quoted, x.mentions, coalesce(x.stage, ''), coalesce(x.state, ''), coalesce(x.role, ''), x.evidence_date,
			coalesce(x.model, ''), coalesce(x.prompt_version, '')
		FROM graph_evidence x `+liveEvidence+`
		WHERE x.edge_id = ANY($1)
		ORDER BY x.edge_id, x.quoted, (x.method = 'model'), x.evidence_date DESC NULLS LAST, x.id`, ids)
	if err != nil {
		return fmt.Errorf("loading graph evidence: %w", err)
	}
	defer rows.Close()
	type agg struct {
		stageDate  *time.Time
		stageRank  int
		perSource  map[string]int
		quotedOnly bool
	}
	aggs := map[int64]*agg{}
	for rows.Next() {
		var ev EvidenceView
		var edgeID int64
		var start, end *int32
		var date *time.Time
		if err := rows.Scan(&ev.ID, &edgeID, &ev.URL, &ev.Title, &ev.Site, &ev.DocumentID, &ev.VersionID, &ev.Version, &ev.ChunkID,
			&ev.SourceKind, &ev.Method, &ev.Text, &start, &end, &ev.Field, &ev.Quoted, &ev.Mentions, &ev.Stage, &ev.State, &ev.Role,
			&date, &ev.Model, &ev.Prompt); err != nil {
			return err
		}
		if start != nil && end != nil {
			s, e := int(*start), int(*end)
			ev.SpanStart, ev.SpanEnd = &s, &e
		}
		if date != nil {
			ev.Date = date.Format("2006-01-02")
		}
		e := &edges[byID[edgeID]]
		a := aggs[edgeID]
		if a == nil {
			a = &agg{perSource: map[string]int{}, quotedOnly: true, stageRank: -1}
			aggs[edgeID] = a
		}
		e.EvidenceCount++
		a.quotedOnly = a.quotedOnly && ev.Quoted
		src := fmt.Sprintf("%d|%d|%s", ev.VersionID, ev.ChunkID, ev.Field)
		a.perSource[src] = max(a.perSource[src], ev.Mentions)
		if ev.Stage != "" {
			rank := slices.Index([]string{"proposed", "considered", "scheduled", "declined", "activated"}, ev.Stage)
			later := date != nil && (a.stageDate == nil || date.After(*a.stageDate))
			same := (date == nil && a.stageDate == nil) || (date != nil && a.stageDate != nil && date.Equal(*a.stageDate))
			if e.Stage == "" || later || (same && rank > a.stageRank) {
				e.Stage, a.stageDate, a.stageRank = ev.Stage, date, rank
			}
		}
		switch {
		case e.Type == "SUPERSEDES" && (ev.State == "confirmed" || e.State == ""):
			e.State = ev.State
		case e.Type == "TARGETS" && ev.Role == "headliner":
			e.Role = "headliner"
		case e.Type == "PARTICIPATED_IN":
			order := []string{"", "speaker", "poster", "thread_starter"}
			if slices.Index(order, ev.Role) > slices.Index(order, e.Role) {
				e.Role = ev.Role
			}
		}
		if len(e.Evidence) < evidencePerEdge {
			e.Evidence = append(e.Evidence, ev)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, a := range aggs {
		e := &edges[byID[id]]
		e.QuotedOnly = a.quotedOnly
		for _, m := range a.perSource {
			e.MentionCount += m
		}
	}
	return nil
}

// nodes loads nodes by ID (each once, in ID order).
func (r Reader) nodes(ctx context.Context, ids []int64) ([]NodeView, error) {
	rows, err := r.Pool.Query(ctx, `SELECT n.id, n.type, n.key, n.name, n.props, coalesce(p.url, '')
		FROM graph_nodes n LEFT JOIN pages p ON p.id = n.page_id WHERE n.id = ANY($1) ORDER BY n.id`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanNode)
}

func scanNode(row pgx.CollectableRow) (NodeView, error) {
	var n NodeView
	var props []byte
	if err := row.Scan(&n.ID, &n.Type, &n.Key, &n.Name, &props, &n.URL); err != nil {
		return n, err
	}
	if err := json.Unmarshal(props, &n.Props); err != nil {
		return n, err
	}
	return n, nil
}

// Neighbors returns a node's neighbourhood up to depth hops (1..MaxDepth).
func (r Reader) Neighbors(ctx context.Context, id int64, depth int) (Subgraph, error) {
	ns, err := r.nodes(ctx, []int64{id})
	if err != nil {
		return Subgraph{}, err
	}
	if len(ns) == 0 {
		return Subgraph{}, ErrNodeNotFound
	}
	sg, err := r.Traverse(ctx, []int64{id}, depth, DefaultMaxEdges)
	if err != nil {
		return sg, err
	}
	if len(sg.Nodes) == 0 { // a node without current edges
		ns[0].Seed = true
		sg.Nodes = ns
	}
	return sg, nil
}

// FindNodes searches nodes by name, key, alias or title (case and
// diacritics folded); exact matches first, then prefix, then substring matches, each
// ordered by the number of current edges.
func (r Reader) FindNodes(ctx context.Context, q string, limit int) ([]NodeView, error) {
	norm := strings.Join(strings.Fields(strings.ToLower(extract.Fold(q))), " ")
	if norm == "" {
		return []NodeView{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	keys := []string{norm}
	if k, ok := extract.ProposalKey(q); ok {
		keys = append(keys, strings.ToLower(k))
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(norm) + "%"
	rows, err := r.Pool.Query(ctx, `
		WITH hits AS (
			SELECT n.id, min(CASE WHEN lower(n.key) = ANY($1) OR a.norm = ANY($1) OR lower(n.name) = $2 THEN 0
				WHEN a.norm LIKE $2 || '%' OR lower(n.name) LIKE $2 || '%' THEN 1 ELSE 2 END) AS rank
			FROM graph_nodes n LEFT JOIN graph_aliases a ON a.node_id = n.id
			WHERE lower(n.key) = ANY($1) OR a.norm LIKE $3 OR lower(n.name) LIKE $3 OR lower(n.key) LIKE $3
				OR lower(n.props->>'title') LIKE $3
			GROUP BY n.id
		)
		SELECT n.id, n.type, n.key, n.name, n.props, coalesce(p.url, '')
		FROM hits h JOIN graph_nodes n ON n.id = h.id LEFT JOIN pages p ON p.id = n.page_id
		ORDER BY h.rank, (SELECT count(*) FROM graph_edges e WHERE e.source_id = n.id OR e.target_id = n.id) DESC, n.id
		LIMIT $4`, keys, norm, like, limit)
	if err != nil {
		return nil, fmt.Errorf("searching graph nodes: %w", err)
	}
	return pgx.CollectRows(rows, scanNode)
}

// Match is a question entity found in the graph.
type Match struct {
	Node NodeView `json:"node"`
	Text string   `json:"text"` // the question words that matched
	Via  string   `json:"via"`  // key or alias
}

var (
	tokenRe = regexp.MustCompile(`[\p{L}\p{N}_]+(?:[-'’.][\p{L}\p{N}_]+)*`)
	callRe  = regexp.MustCompile(`(?i)\b(acd[cet])\s*(?:call\s*)?#?\s*0*(\d{1,4})\b`)
)

// stopwords never match a node on their own.
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the of for and or to in on at by with from as is are was were be been being which what who whom whose
		how when where why did does do done has have had that this these those it its their there than then into about over under
		not no yes any all each both other same also only more most such can could should would will may might must call calls
		proposal proposals upgrade upgrades bip bips eip eips erc thread threads discussed discuss discusses mention mentioned
		say said list name names according between after before during since until which`) {
		stopwords[w] = true
	}
}

// Match finds the graph nodes a question names: numbered proposals, call
// identifiers ("ACDC 166"), and word sequences equal to a node's canonical
// key or a stored alias. A match inside a longer match is dropped ("lists"
// inside "inclusion lists"); nodes without current edges are skipped; at
// most MaxSeeds, longer and better connected matches first.
func (r Reader) Match(ctx context.Context, question string) ([]Match, error) {
	type span struct{ start, end int }
	cand := map[string][]span{} // normalized text or key -> spans
	add := func(k string, s span) { cand[k] = append(cand[k], s) }
	toks := tokenRe.FindAllStringIndex(question, -1)
	var keys, norms []string
	for i := range toks {
		for j := i; j < len(toks) && j < i+5; j++ {
			text := question[toks[i][0]:toks[j][1]]
			words := strings.Fields(strings.ToLower(extract.Fold(text)))
			if i == j && (stopwords[words[0]] || len([]rune(words[0])) < 3 && !unicode.IsDigit([]rune(words[0])[0])) {
				continue
			}
			s := span{i, j}
			norm := strings.Join(words, " ")
			norms = append(norms, norm)
			add("alias|"+norm, s)
			for _, typ := range []string{"Concept", "Upgrade"} {
				for _, site := range []string{"forkcast", "bips"} {
					if n, ok := extract.NormalizeNode(typ, text, site); ok {
						keys = append(keys, n.Key)
						add("key|"+n.Key, s)
					}
				}
			}
			for _, ns := range []string{"bip-author", "bitcointalk", "forkcast-speaker"} {
				k := extract.ContributorKey(ns, text)
				keys = append(keys, k)
				add("key|"+k, s)
			}
		}
	}
	// Numbered proposals and calls, with their token spans.
	tokAt := func(off int) int {
		for i, t := range toks {
			if off < t[1] {
				return i
			}
		}
		return len(toks) - 1
	}
	for _, m := range mentionIndexes(question) {
		if k, ok := extract.ProposalKey(question[m[0]:m[1]]); ok {
			keys = append(keys, k)
			add("key|"+k, span{tokAt(m[0]), tokAt(m[1] - 1)})
		}
	}
	for _, m := range callRe.FindAllStringSubmatchIndex(question, -1) {
		k := fmt.Sprintf("forkcast:%s/%s", strings.ToLower(question[m[2]:m[3]]), strings.TrimLeft(question[m[4]:m[5]], "0"))
		keys = append(keys, k)
		add("key|"+k, span{tokAt(m[0]), tokAt(m[1] - 1)})
	}
	if len(keys) == 0 && len(norms) == 0 {
		return []Match{}, nil
	}
	rows, err := r.Pool.Query(ctx, `
		WITH live AS (SELECT DISTINCT x.edge_id FROM graph_evidence x `+liveEvidence+`),
		found AS (
			SELECT n.id, 'key|' || n.key AS via FROM graph_nodes n WHERE n.key = ANY($1)
			UNION
			SELECT a.node_id, 'alias|' || a.norm FROM graph_aliases a WHERE a.norm = ANY($2)
		)
		SELECT f.via, n.id, n.type, n.key, n.name, n.props, coalesce(p.url, ''),
			(SELECT count(*) FROM graph_edges e JOIN live ON live.edge_id = e.id WHERE e.source_id = n.id OR e.target_id = n.id) AS degree
		FROM found f JOIN graph_nodes n ON n.id = f.id LEFT JOIN pages p ON p.id = n.page_id`, keys, norms)
	if err != nil {
		return nil, fmt.Errorf("matching question entities: %w", err)
	}
	type hit struct {
		m      Match
		s      span
		degree int64
	}
	var hits []hit
	for rows.Next() {
		var via string
		var n NodeView
		var props []byte
		var degree int64
		if err := rows.Scan(&via, &n.ID, &n.Type, &n.Key, &n.Name, &props, &n.URL, &degree); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(props, &n.Props); err != nil {
			rows.Close()
			return nil, err
		}
		if degree == 0 {
			continue
		}
		n.Seed = true
		kind, _, _ := strings.Cut(via, "|")
		for _, s := range cand[via] {
			hits = append(hits, hit{m: Match{Node: n, Text: question[toks[s.start][0]:toks[s.end][1]], Via: kind}, s: s, degree: degree})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(hits, func(i, j int) bool {
		li, lj := hits[i].s.end-hits[i].s.start, hits[j].s.end-hits[j].s.start
		if li != lj {
			return li > lj
		}
		if hits[i].degree != hits[j].degree {
			return hits[i].degree > hits[j].degree
		}
		return hits[i].m.Node.ID < hits[j].m.Node.ID
	})
	var out []Match
	var taken []span
	seen := map[int64]bool{}
	for _, h := range hits {
		if seen[h.m.Node.ID] {
			continue
		}
		inside := slices.ContainsFunc(taken, func(t span) bool {
			return t.start <= h.s.start && h.s.end <= t.end && (t.end-t.start) > (h.s.end-h.s.start)
		})
		if inside {
			continue
		}
		seen[h.m.Node.ID] = true
		taken = append(taken, h.s)
		out = append(out, h.m)
		if len(out) == MaxSeeds {
			break
		}
	}
	return out, nil
}

// mentionIndexes are the byte ranges of numbered proposals in text.
func mentionIndexes(text string) [][2]int {
	var out [][2]int
	forms := extract.MentionForms(text)
	from := 0
	for _, f := range forms {
		i := strings.Index(text[from:], f)
		if i < 0 {
			continue
		}
		out = append(out, [2]int{from + i, from + i + len(f)})
		from += i + len(f)
	}
	return out
}

// Fact is one edge stated as text, with the evidence that supports it.
type Fact struct {
	EdgeID    int64        `json:"edge_id"`
	Statement string       `json:"statement"`
	Evidence  EvidenceView `json:"evidence"`
}

var relation = map[string]string{
	"AUTHORED": "authored", "DEPENDS_ON": "depends on", "SUPERSEDES": "supersedes", "REFERENCES": "references",
	"DISCUSSES": "discusses", "SPECIFIES": "specifies", "TARGETS": "targets", "PARTICIPATED_IN": "participated in",
}

// Facts states each edge of the subgraph, in edge order, with its first
// (best) piece of current evidence.
func (s Subgraph) Facts() []Fact {
	names := map[int64]NodeView{}
	for _, n := range s.Nodes {
		names[n.ID] = n
	}
	var out []Fact
	for _, e := range s.Edges {
		if len(e.Evidence) == 0 {
			continue
		}
		src, dst := names[e.Source], names[e.Target]
		st := fmt.Sprintf("%s (%s) %s %s (%s)", src.Name, src.Type, relation[e.Type], dst.Name, dst.Type)
		var q []string
		if e.Stage != "" {
			q = append(q, "stage: "+e.Stage)
		}
		if e.State != "" {
			q = append(q, "state: "+e.State)
		}
		if e.Role != "" {
			q = append(q, "role: "+e.Role)
		}
		if e.QuotedOnly {
			q = append(q, "only inside forum quotations")
		}
		if len(q) > 0 {
			st += " [" + strings.Join(q, "; ") + "]"
		}
		out = append(out, Fact{EdgeID: e.ID, Statement: st, Evidence: e.Evidence[0]})
	}
	return out
}

// Restrict returns the subgraph of the given edges and their end nodes
// (the supporting subgraph of an answer).
func (s Subgraph) Restrict(edgeIDs []int64) Subgraph {
	out := Subgraph{Seeds: s.Seeds, Depth: s.Depth, Nodes: []NodeView{}, Edges: []EdgeView{}, Truncated: s.Truncated}
	keep := map[int64]bool{}
	for _, id := range s.Seeds {
		keep[id] = true
	}
	for _, e := range s.Edges {
		if slices.Contains(edgeIDs, e.ID) {
			out.Edges = append(out.Edges, e)
			keep[e.Source], keep[e.Target] = true, true
		}
	}
	for _, n := range s.Nodes {
		if keep[n.ID] {
			out.Nodes = append(out.Nodes, n)
		}
	}
	return out
}
