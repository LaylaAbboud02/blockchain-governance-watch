//go:build integration

package graph

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// bipDoc is a minimal BIP with authors and requires (structured edges) and
// a specification paragraph (no model edge: the scripted model returns
// none for it).
func bipDoc(n int, title string, authors, requires []any, text string) document.Document {
	_, short, _ := strings.Cut(title, ": ")
	return document.Document{Title: title, Fields: map[string]any{"bip": n, "title": short, "authors": authors, "requires": requires},
		Blocks: []document.Block{{Type: document.BlockHeading, Level: 2, Text: "Specification"}, {Type: document.BlockParagraph, Text: text}}}
}

// graphFixture builds a small deterministic graph through the real
// extraction pipeline: three BIPs with a dependency cycle, a call with a
// scripted TARGETS and concept, and a forum thread.
type graphFixture struct {
	fixture
	r                      Reader
	call, thread, bip342   int64 // page IDs
	threadVersion, v340Bip int64
}

func newGraphFixture(t *testing.T) graphFixture {
	t.Helper()
	f := graphFixture{fixture: newFixture(t)}
	f.r = Reader{Pool: f.pool}
	add := func(site, url string, d document.Document) (int64, int64) {
		p := f.page(t, site, url)
		v := f.addVersion(t, p, d)
		if _, err := f.extract(t, v); err != nil {
			t.Fatal(err)
		}
		return p, v
	}
	// BIP 340 requires BIP 341 and BIP 341 requires BIP 340: a cycle.
	_, f.v340Bip = add("bips", "https://bips.dev/340/", bipDoc(340, "BIP 340: Schnorr Signatures", []any{"Pieter Wuille", "Jonas Nick"}, []any{341.0},
		"Schnorr signatures are defined here for secp256k1."))
	add("bips", "https://bips.dev/341/", bipDoc(341, "BIP 341: Taproot", []any{"Pieter Wuille", "Anthony Towns"}, []any{340.0},
		"Taproot outputs commit to a script tree."))
	f.bip342, _ = add("bips", "https://bips.dev/342/", bipDoc(342, "BIP 342: Tapscript", []any{"Pieter Wuille", "Anthony Towns"}, []any{340.0, 341.0},
		"Tapscript changes the script rules for Taproot spends."))
	f.call, _ = add("forkcast", "https://forkcast.org/calls/acdc/166/", callDoc("Hegotá planning starts."))
	f.thread, f.threadVersion = add("bitcointalk", "https://bitcointalk.org/index.php?topic=7", document.Document{Title: "Taproot questions",
		Fields: map[string]any{"topic_id": 7, "post_dates": []any{"2024-05-01"}},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Post 1 by satoshi_fan, May 1, 2024, 10:00:00 AM"},
			{Type: document.BlockParagraph, Text: "How do BIP 341 and BIP 342 relate? Also BIP-0340."},
		}})
	return f
}

func (f graphFixture) node(t *testing.T, key string) int64 {
	t.Helper()
	var id int64
	if err := f.pool.QueryRow(context.Background(), `SELECT id FROM graph_nodes WHERE key = $1`, key).Scan(&id); err != nil {
		t.Fatalf("node %s: %v", key, err)
	}
	return id
}

func keysOf(sg Subgraph) map[int64]string {
	m := map[int64]string{}
	for _, n := range sg.Nodes {
		m[n.ID] = n.Key
	}
	return m
}

func edgeKeys(sg Subgraph) []string {
	k := keysOf(sg)
	var out []string
	for _, e := range sg.Edges {
		out = append(out, e.Type+" "+k[e.Source]+" -> "+k[e.Target])
	}
	slices.Sort(out)
	return out
}

func TestTraversalIsMultiHopBoundedAndHandlesCycles(t *testing.T) {
	f := newGraphFixture(t)
	ctx := context.Background()
	b342 := f.node(t, "BIP-342")

	one, err := f.r.Traverse(ctx, []int64{b342}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	two, err := f.r.Traverse(ctx, []int64{b342}, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	has := func(sg Subgraph, e string) bool { return slices.Contains(edgeKeys(sg), e) }
	// Multi-hop: who authored what BIP 342 depends on is two hops away.
	if has(one, "AUTHORED bip-author:jonas nick -> BIP-340") || !has(one, "DEPENDS_ON BIP-342 -> BIP-340") {
		t.Errorf("depth 1: %v", edgeKeys(one))
	}
	if !has(two, "AUTHORED bip-author:jonas nick -> BIP-340") || !has(two, "DEPENDS_ON BIP-340 -> BIP-341") {
		t.Errorf("depth 2: %v", edgeKeys(two))
	}
	for _, n := range two.Nodes {
		if n.Key == "bip-author:jonas nick" && n.Depth != 2 || n.Key == "BIP-342" && (!n.Seed || n.Depth != 0) {
			t.Errorf("node %+v", n)
		}
	}
	// Cycles (BIP 340 <-> BIP 341) end at the depth bound; no edge twice.
	three, err := f.r.Traverse(ctx, []int64{b342}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, e := range three.Edges {
		if seen[e.ID] {
			t.Errorf("edge %d returned twice", e.ID)
		}
		seen[e.ID] = true
	}
	if len(three.Edges) < len(two.Edges) {
		t.Errorf("depth 3 returned %d edges, depth 2 %d", len(three.Edges), len(two.Edges))
	}
	if _, err := f.r.Traverse(ctx, []int64{b342}, 4, 0); err == nil {
		t.Error("depth 4 accepted")
	}
	// The edge cap truncates and says so.
	capped, err := f.r.Traverse(ctx, []int64{b342}, 3, 2)
	if err != nil || len(capped.Edges) != 2 || !capped.Truncated {
		t.Errorf("capped %d edges, truncated %v, %v", len(capped.Edges), capped.Truncated, err)
	}
	// Two seeds: edges on paths between them come first.
	both, err := f.r.Traverse(ctx, []int64{b342, f.node(t, "bitcointalk:7")}, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if k := keysOf(both); k[both.Edges[0].Source] != "bitcointalk:7" && k[both.Edges[0].Target] != "BIP-342" {
		t.Errorf("first edge of two seeds: %v", edgeKeys(both))
	}
}

func TestNeighborsListAndCarryProvenance(t *testing.T) {
	f := newGraphFixture(t)
	ctx := context.Background()
	call := f.node(t, "forkcast:acdc/166")
	sg, err := f.r.Neighbors(ctx, call, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Listing: every proposal, concept and upgrade the call discusses, and its speakers.
	want := []string{"DISCUSSES forkcast:acdc/166 -> EIP-7732", "DISCUSSES forkcast:acdc/166 -> EIP-7805",
		"DISCUSSES forkcast:acdc/166 -> concept:inclusion-list", "PARTICIPATED_IN forkcast-speaker:lukasz rozmej -> forkcast:acdc/166",
		"PARTICIPATED_IN forkcast-speaker:stokes -> forkcast:acdc/166"}
	got := edgeKeys(sg)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing %s in %v", w, got)
		}
	}
	// Provenance: each evidence row names its page, version and either a
	// chunk span holding exactly the supporting text or a field path.
	for _, e := range sg.Edges {
		if len(e.Evidence) == 0 || e.EvidenceCount < len(e.Evidence) {
			t.Fatalf("edge %d evidence %+v", e.ID, e.Evidence)
		}
		for _, ev := range e.Evidence {
			if ev.URL != "https://forkcast.org/calls/acdc/166/" || ev.VersionID == 0 || ev.Version != 1 || ev.Title == "" {
				t.Errorf("evidence %+v", ev)
			}
			switch {
			case ev.ChunkID > 0:
				var chunk string
				if err := f.pool.QueryRow(ctx, `SELECT evidence_text FROM chunks WHERE id = $1`, ev.ChunkID).Scan(&chunk); err != nil {
					t.Fatal(err)
				}
				if chunk[*ev.SpanStart:*ev.SpanEnd] != ev.Text {
					t.Errorf("span text %q != %q", chunk[*ev.SpanStart:*ev.SpanEnd], ev.Text)
				}
			case ev.Field == "":
				t.Errorf("evidence without chunk span or field: %+v", ev)
			}
		}
	}
	if _, err := f.r.Neighbors(ctx, 999999, 1); err != ErrNodeNotFound {
		t.Errorf("unknown node: %v", err)
	}
	// The TARGETS stage comes from current evidence.
	sg, err = f.r.Neighbors(ctx, f.node(t, "EIP-7805"), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sg.Edges {
		if e.Type == "TARGETS" && (e.Stage != "scheduled" || e.Evidence[0].Method != "model" || e.Evidence[0].Model == "") {
			t.Errorf("TARGETS %+v", e)
		}
	}
}

func TestRetrievalIgnoresObsoleteAndRemovedEvidence(t *testing.T) {
	f := newGraphFixture(t)
	ctx := context.Background()
	thread := f.node(t, "bitcointalk:7")
	before, err := f.r.Neighbors(ctx, thread, 1)
	if err != nil || !slices.Contains(edgeKeys(before), "DISCUSSES bitcointalk:7 -> BIP-342") {
		t.Fatalf("before: %v %v", edgeKeys(before), err)
	}
	// A new version that no longer mentions BIP 342: until it is extracted,
	// the old version's evidence is not current and is not returned.
	v2 := f.addVersion(t, f.thread, document.Document{Title: "Taproot questions", Fields: map[string]any{"topic_id": 7, "post_dates": []any{"2024-05-01"}},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Post 1 by satoshi_fan, May 1, 2024, 10:00:00 AM"},
			{Type: document.BlockParagraph, Text: "How does BIP 341 work?"},
		}})
	pending, err := f.r.Neighbors(ctx, thread, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending.Edges) != 0 {
		t.Errorf("obsolete evidence returned before re-extraction: %v", edgeKeys(pending))
	}
	if _, err := f.extract(t, v2); err != nil {
		t.Fatal(err)
	}
	after, err := f.r.Neighbors(ctx, thread, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := edgeKeys(after)
	if slices.Contains(got, "DISCUSSES bitcointalk:7 -> BIP-342") || !slices.Contains(got, "DISCUSSES bitcointalk:7 -> BIP-341") {
		t.Errorf("after update: %v", got)
	}
	// A removed page supports nothing.
	if _, err := f.pool.Exec(ctx, `UPDATE pages SET removed_at = now(), removed_fetch_id = (SELECT fetch_id FROM document_versions WHERE id = $2)
		WHERE id = $1`, f.bip342, f.v340Bip); err != nil {
		t.Fatal(err)
	}
	sg, err := f.r.Neighbors(ctx, f.node(t, "BIP-342"), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sg.Edges {
		for _, ev := range e.Evidence {
			if ev.URL == "https://bips.dev/342/" {
				t.Errorf("evidence of a removed page: %+v", ev)
			}
		}
	}
}

func TestMatchFindsQuestionEntitiesByKeyAndAlias(t *testing.T) {
	f := newGraphFixture(t)
	ctx := context.Background()
	cases := map[string][]string{
		"Who authored the BIPs that bip-0342 depends on?":                  {"BIP-342"},
		"What did ACDC #166 decide about inclusion list design?":           {"forkcast:acdc/166", "concept:inclusion-list"},
		"Did Łukasz Rozmej speak about EIP7805 and the hegota upgrade?":    {"forkcast-speaker:lukasz rozmej", "EIP-7805"},
		"What does pieter wuille work on?":                                 {"bip-author:pieter wuille"},
		"Which proposals are related to the weather on Mars and the moon?": {},
	}
	for q, want := range cases {
		ms, err := f.r.Match(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range ms {
			got = append(got, m.Node.Key)
		}
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("%q: %v lacks %s", q, got, w)
			}
		}
		if len(want) == 0 && len(got) != 0 {
			t.Errorf("%q matched %v", q, got)
		}
		for _, m := range ms {
			if m.Text == "" || !strings.Contains(strings.ToLower(q), strings.ToLower(strings.Fields(m.Text)[0])) {
				t.Errorf("%q: match text %q", q, m.Text)
			}
		}
	}
	// Search by name, alias or key.
	ns, err := f.r.FindNodes(ctx, "tapscript", 5)
	if err != nil || len(ns) == 0 || ns[0].Key != "BIP-342" {
		t.Errorf("find tapscript: %+v %v", ns, err)
	}
	ns, err = f.r.FindNodes(ctx, "BIP 0341", 5)
	if err != nil || len(ns) == 0 || ns[0].Key != "BIP-341" || ns[0].URL != "https://bips.dev/341/" {
		t.Errorf("find BIP 0341: %+v %v", ns, err)
	}
}
