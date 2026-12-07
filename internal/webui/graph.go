package webui

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// The graph view (P2-UI-2): search a node, see its neighbourhood drawn as
// an SVG laid out server-side (no script library), and follow each edge to
// its evidence: the source URLs, the stored versions and the supporting
// text. The Ask page draws the supporting subgraph of a GraphRAG answer
// the same way.

type graphNode struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Depth int    `json:"depth"`
	Seed  bool   `json:"seed"`
}

type graphEvidence struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	Site       string `json:"site"`
	DocumentID int64  `json:"document_id"`
	Version    int    `json:"version"`
	SourceKind string `json:"source_kind"`
	Method     string `json:"method"`
	Text       string `json:"supporting_text"`
	Field      string `json:"field_path"`
	Quoted     bool   `json:"quoted"`
	Stage      string `json:"stage"`
	Date       string `json:"date"`
}

type graphEdge struct {
	ID            int64           `json:"id"`
	Type          string          `json:"type"`
	Source        int64           `json:"source"`
	Target        int64           `json:"target"`
	Stage         string          `json:"stage"`
	State         string          `json:"state"`
	Role          string          `json:"role"`
	EvidenceCount int             `json:"evidence_count"`
	QuotedOnly    bool            `json:"quoted_only"`
	Evidence      []graphEvidence `json:"evidence"`
}

type subgraph struct {
	Seeds     []int64     `json:"seeds"`
	Depth     int         `json:"depth"`
	Nodes     []graphNode `json:"nodes"`
	Edges     []graphEdge `json:"edges"`
	Truncated bool        `json:"truncated"`
}

// svgNode and svgEdge are the drawn graph.
type svgNode struct {
	ID          int64
	X, Y        float64
	Label, Type string
	Title       string
	Seed        bool
}

type svgEdge struct {
	ID                 int64
	X1, Y1, X2, Y2     float64
	LX, LY             float64 // label position
	Type, Title, Label string
	Cited              bool
}

// edgeRow is one edge as listed under the drawing, with its evidence.
type edgeRow struct {
	ID                  int64
	Source, Target      graphNode
	Type, Qualifiers    string
	EvidenceCount       int
	Evidence            []graphEvidence
	Cited, MoreEvidence bool
}

type graphView struct {
	W, H      int
	Nodes     []svgNode
	Edges     []svgEdge
	Rows      []edgeRow
	Hidden    int // nodes not drawn (beyond maxDrawnNodes)
	Truncated bool
}

const (
	maxDrawnNodes = 60
	viewSize      = 760
)

// layout draws the subgraph radially: seeds in the middle, each depth on
// its own ring, nodes of one ring ordered by type and name.
func layout(sg subgraph, cited []int64) graphView {
	v := graphView{W: viewSize, H: viewSize, Truncated: sg.Truncated}
	nodes := append([]graphNode(nil), sg.Nodes...)
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if a.Depth != b.Depth {
			return a.Depth < b.Depth
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.Name < b.Name
	})
	if len(nodes) > maxDrawnNodes {
		v.Hidden = len(nodes) - maxDrawnNodes
		nodes = nodes[:maxDrawnNodes]
	}
	rings := map[int][]graphNode{}
	maxDepth := 0
	for _, n := range nodes {
		d := n.Depth
		if n.Seed {
			d = 0
		}
		rings[d] = append(rings[d], n)
		maxDepth = max(maxDepth, d)
	}
	c := float64(viewSize) / 2
	step := (c - 70) / float64(max(maxDepth, 1))
	pos := map[int64][2]float64{}
	byID := map[int64]graphNode{}
	for d := 0; d <= maxDepth; d++ {
		ring := rings[d]
		r := float64(d) * step
		if d == 0 && len(ring) > 1 {
			r = math.Min(60, step/2)
		}
		for i, n := range ring {
			a := 2*math.Pi*float64(i)/float64(max(len(ring), 1)) - math.Pi/2 + float64(d)*0.35
			x, y := c+r*math.Cos(a), c+r*math.Sin(a)
			pos[n.ID] = [2]float64{x, y}
			byID[n.ID] = n
			v.Nodes = append(v.Nodes, svgNode{ID: n.ID, X: round1(x), Y: round1(y), Label: shorten(n.Name, 22), Type: n.Type,
				Title: n.Type + ": " + n.Name, Seed: n.Seed})
		}
	}
	all := map[int64]graphNode{}
	for _, n := range sg.Nodes {
		all[n.ID] = n
	}
	isCited := func(id int64) bool {
		for _, x := range cited {
			if x == id {
				return true
			}
		}
		return false
	}
	for _, e := range sg.Edges {
		q := qualifiers(e)
		row := edgeRow{ID: e.ID, Source: all[e.Source], Target: all[e.Target], Type: e.Type, Qualifiers: q, EvidenceCount: e.EvidenceCount,
			Evidence: e.Evidence, Cited: isCited(e.ID), MoreEvidence: e.EvidenceCount > len(e.Evidence)}
		v.Rows = append(v.Rows, row)
		p1, ok1 := pos[e.Source]
		p2, ok2 := pos[e.Target]
		if !ok1 || !ok2 {
			continue
		}
		title := fmt.Sprintf("%s %s %s", all[e.Source].Name, e.Type, all[e.Target].Name)
		if q != "" {
			title += " (" + q + ")"
		}
		v.Edges = append(v.Edges, svgEdge{ID: e.ID, X1: round1(p1[0]), Y1: round1(p1[1]), X2: round1(p2[0]), Y2: round1(p2[1]),
			LX: round1((p1[0] + p2[0]) / 2), LY: round1((p1[1]+p2[1])/2 - 3), Type: e.Type, Title: title, Label: strings.ToLower(e.Type),
			Cited: row.Cited})
	}
	return v
}

func qualifiers(e graphEdge) string {
	var q []string
	if e.Stage != "" {
		q = append(q, "stage "+e.Stage)
	}
	if e.State != "" {
		q = append(q, e.State)
	}
	if e.Role != "" {
		q = append(q, e.Role)
	}
	if e.QuotedOnly {
		q = append(q, "only in forum quotations")
	}
	return strings.Join(q, ", ")
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

type graphPageData struct {
	Query  string
	Nodes  []graphNode
	Node   *graphNode
	Depth  int
	View   *graphView
	Error  string
	Search bool
}

// graphPage searches nodes (?q=).
func (s *Server) graphPage(w http.ResponseWriter, r *http.Request) {
	d := graphPageData{Query: strings.TrimSpace(r.URL.Query().Get("q")), Depth: 1}
	if d.Query != "" {
		d.Search = true
		var res struct {
			Nodes []graphNode `json:"nodes"`
		}
		err := s.api.get(r.Context(), cred(r), "/graph/nodes", url.Values{"q": {d.Query}, "limit": {"30"}}, &res)
		switch {
		case err == nil:
			d.Nodes = res.Nodes
		case isAPIError(err, http.StatusBadRequest, "invalid_request"):
			d.Error = "Enter a name, key or number to search (at most 200 characters)."
		case isAPIError(err, http.StatusServiceUnavailable, "graph_unavailable"):
			d.Error = "The knowledge graph is not available on this API."
		default:
			s.apiFailed(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, "graph", "Graph", "graph", d)
}

// graphNodePage draws a node's neighbourhood (?depth=1..3).
func (s *Server) graphNodePage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid node", "The node ID is not valid.")
		return
	}
	depth := 1
	if v := r.URL.Query().Get("depth"); v != "" {
		if depth, err = strconv.Atoi(v); err != nil || depth < 1 || depth > 3 {
			s.renderError(w, r, http.StatusBadRequest, "Invalid depth", "The depth must be 1, 2 or 3.")
			return
		}
	}
	var sg subgraph
	if err := s.api.get(r.Context(), cred(r), "/graph/nodes/"+strconv.FormatInt(id, 10)+"/neighbors",
		url.Values{"depth": {strconv.Itoa(depth)}}, &sg); err != nil {
		if isAPIError(err, http.StatusNotFound, "not_found") {
			s.renderError(w, r, http.StatusNotFound, "Node not found", "There is no graph node with this ID.")
			return
		}
		s.apiFailed(w, r, err)
		return
	}
	d := graphPageData{Depth: depth}
	for i, n := range sg.Nodes {
		if n.ID == id {
			d.Node = &sg.Nodes[i]
		}
	}
	v := layout(sg, nil)
	d.View = &v
	title := "Graph node"
	if d.Node != nil {
		title = d.Node.Name
	}
	s.render(w, r, http.StatusOK, "graph", title, "graph", d)
}
