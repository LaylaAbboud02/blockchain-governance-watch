package webui

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestGraphSearchAndNeighbourhoodWithEvidence(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	r := u.get("/graph?q=tapscript")
	if r.Status != 200 || !strings.Contains(r.Body, `href="/graph/nodes/1"`) || !strings.Contains(r.Body, `href="/graph" aria-current="page"`) {
		t.Fatalf("search %d", r.Status)
	}
	r = u.get("/graph/nodes/1?depth=2")
	for _, want := range []string{
		"<svg", `href="#edge-9"`, `id="edge-9"`, `href="/graph/nodes/3"`, `href="https://bips.dev/342/"`, `href="/documents/7/versions/2"`,
		"field requires[0]", "340 &lt;script&gt;x&lt;/script&gt;", "Jonas &lt;b&gt;Nick&lt;/b&gt;", "4 pieces of evidence in total",
	} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("node page lacks %q", want)
		}
	}
	if strings.Contains(r.Body, "javascript:alert") || strings.Contains(r.Body, "<script>x") {
		t.Error("unsafe URL or unescaped text")
	}
	if u.api.graphDepth != "2" {
		t.Errorf("depth sent %q", u.api.graphDepth)
	}
	for target, code := range map[string]int{"/graph/nodes/404": 404, "/graph/nodes/x": 400, "/graph/nodes/1?depth=4": 400} {
		if r := u.get(target); r.Status != code {
			t.Errorf("%s: %d, want %d", target, r.Status, code)
		}
	}
	anon := u.newClient()
	if r := u.do(anon, "GET", "/graph/nodes/1", nil); r.Status == 200 {
		t.Error("graph page without a session")
	}
}

func TestAskGraphModeSubmitsDepthAndShowsTheSubgraph(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	token := csrfFrom(t, u.get("/ask").Body)
	r := u.do(u.client, "POST", "/ask", url.Values{"question": {"Who wrote what BIP 342 requires?"}, "mode": {"graph"}, "depth": {"3"}, "csrf": {token}})
	if r.Status != http.StatusSeeOther || !strings.Contains(string(u.api.lastBody), `"mode":"graph"`) || !strings.Contains(string(u.api.lastBody), `"depth":3`) {
		t.Fatalf("submit %d body %s", r.Status, u.api.lastBody)
	}
	r = u.do(u.client, "POST", "/ask", url.Values{"question": {"x"}, "csrf": {token}})
	if strings.Contains(string(u.api.lastBody), "depth") || !strings.Contains(string(u.api.lastBody), `"mode":"rag"`) {
		t.Errorf("rag body %s", u.api.lastBody)
	}
	if r := u.do(u.client, "POST", "/ask", url.Values{"question": {"x"}, "mode": {"graph"}, "depth": {"7"}, "csrf": {token}}); r.Status != 400 {
		t.Errorf("depth 7: %d", r.Status)
	}
	u.api.askJob = map[string]any{"job_id": 5, "kind": "ask", "status": "succeeded", "result": map[string]any{
		"question": "Who wrote what BIP 342 requires?", "config": "B",
		"answer": map[string]any{"answerable": true, "answer": "x", "claims": []map[string]any{{"text": "BIP 342 requires BIP 340.", "citations": []int{1}}},
			"citations": []map[string]any{{"n": 1, "url": "https://bips.dev/342/", "title": "BIP 342", "site": "bips", "provenance": "structured_metadata",
				"snippet": "340", "document_id": 7, "version": 2, "fact": "BIP 342 (Proposal) depends on BIP 340 (Proposal)", "edge_id": 9}}},
		"retrieval": map[string]any{"hits": []map[string]any{}},
		"graph": map[string]any{"depth": 3, "reachable_edges": 2, "facts_in_context": 2, "cited_edges": []int{9},
			"entities": []map[string]any{{"node": map[string]any{"id": 1, "type": "Proposal", "key": "BIP-342", "name": "BIP 342"}, "text": "BIP 342"}},
			"subgraph": fakeSubgraph()}}}
	r = u.get("/ask/5")
	for _, want := range []string{"graph fact", "BIP 342 (Proposal) depends on BIP 340 (Proposal)", "Knowledge graph (GraphRAG, depth 3)",
		"graph-edge-cited", "graph-edge-row-cited", `id="edge-9"`, `<option value="graph" selected>`, `<option value="3" selected>`} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("graph answer page lacks %q", want)
		}
	}
}
