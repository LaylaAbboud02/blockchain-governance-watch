package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
)

// fakeGraph is a two-node graph: BIP 342 depends on BIP 340.
type fakeGraph struct {
	depth int
	q     string
}

func (f *fakeGraph) FindNodes(_ context.Context, q string, limit int) ([]graph.NodeView, error) {
	f.q = q
	return []graph.NodeView{{ID: 1, Type: "Proposal", Key: "BIP-342", Name: "BIP 342", URL: "https://bips.dev/342/"}}, nil
}

func (f *fakeGraph) Neighbors(_ context.Context, id int64, depth int) (graph.Subgraph, error) {
	f.depth = depth
	if id != 1 {
		return graph.Subgraph{}, graph.ErrNodeNotFound
	}
	return graph.Subgraph{Seeds: []int64{1}, Depth: depth,
		Nodes: []graph.NodeView{{ID: 1, Type: "Proposal", Key: "BIP-342", Name: "BIP 342", Seed: true}, {ID: 2, Type: "Proposal", Key: "BIP-340", Name: "BIP 340", Depth: 1}},
		Edges: []graph.EdgeView{{ID: 9, Type: "DEPENDS_ON", Source: 1, Target: 2, EvidenceCount: 1, Evidence: []graph.EvidenceView{
			{URL: "https://bips.dev/342/", VersionID: 4, Version: 1, SourceKind: "structured_metadata", Method: "structured", Field: "requires[0]", Text: "340"}}}}}, nil
}

func TestGraphEndpoints(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	fg := &fakeGraph{}
	accounts, _ := NewAccounts(testCreds)
	a.handler = NewRouter(Deps{Store: a.store, Inspector: a.inspector, Enqueuer: noEnqueue{}, Accounts: accounts, Graph: fg})

	rec := a.asViewer(t, "GET", "/graph/nodes/1/neighbors?depth=2", "")
	var sg graph.Subgraph
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sg) != nil || fg.depth != 2 || len(sg.Edges) != 1 ||
		sg.Edges[0].Evidence[0].URL != "https://bips.dev/342/" || sg.Edges[0].Evidence[0].Field != "requires[0]" {
		t.Errorf("neighbors: %d %s (depth %d)", rec.Code, rec.Body, fg.depth)
	}
	if rec := a.asViewer(t, "GET", "/graph/nodes/1/neighbors", ""); rec.Code != http.StatusOK || fg.depth != 1 {
		t.Errorf("default depth: %d, depth %d", rec.Code, fg.depth)
	}
	for target, code := range map[string]int{
		"/graph/nodes/2/neighbors":         http.StatusNotFound,
		"/graph/nodes/0/neighbors":         http.StatusBadRequest,
		"/graph/nodes/x/neighbors":         http.StatusBadRequest,
		"/graph/nodes/1/neighbors?depth=4": http.StatusBadRequest,
		"/graph/nodes/1/neighbors?depth=0": http.StatusBadRequest,
		"/graph/nodes":                     http.StatusBadRequest,
		"/graph/nodes?q=x&limit=51":        http.StatusBadRequest,
		"/graph/nodes?q=tapscript&limit=5": http.StatusOK,
	} {
		if rec := a.asViewer(t, "GET", target, ""); rec.Code != code {
			t.Errorf("%s: %d, want %d (%s)", target, rec.Code, code, rec.Body)
		}
	}
	if fg.q != "tapscript" {
		t.Errorf("search query %q", fg.q)
	}
	// Authorization: no credentials or a wrong password answer 401.
	if rec := a.do(t, "GET", "/graph/nodes/1/neighbors", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d", rec.Code)
	}
	if rec := a.do(t, "GET", "/graph/nodes?q=x", testCreds.ViewerUser, "wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", rec.Code)
	}
	// Without a graph reader the endpoints answer 503.
	a.handler = NewRouter(Deps{Store: a.store, Inspector: a.inspector, Enqueuer: noEnqueue{}, Accounts: accounts})
	if rec := a.asViewer(t, "GET", "/graph/nodes/1/neighbors", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no graph: %d", rec.Code)
	}
}
