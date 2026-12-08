package graph

import (
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

func TestPolicyFiltersOnlyModelEdges(t *testing.T) {
	p := NewPolicy(map[string]string{"BIP-70": "Payment Protocol"})
	call := extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/1"}
	prop := func(k string) extract.Node { return extract.Node{Type: "Proposal", Key: k, Name: k} }
	concept := func(n string) extract.Node { return extract.Node{Type: "Concept", Key: extract.ConceptKey(n), Name: n} }
	glam := extract.Node{Type: "Upgrade", Key: "ethereum:glamsterdam", Name: "Glamsterdam"}
	m := extract.MethodModel
	edges := []extract.Edge{
		{Type: extract.DependsOn, Source: prop("BIP-342"), Target: prop("BIP-341"), Method: extract.MethodStructured, Evidence: "341"},       // kept: structured
		{Type: extract.DependsOn, Source: prop("BIP-149"), Target: prop("BIP-141"), Method: m, Evidence: "deploys BIP141"},                   // model DEPENDS_ON
		{Type: extract.Discusses, Source: call, Target: concept("ePBS"), Method: m, Evidence: "ePBS was discussed at length today by teams"}, // nickname
		{Type: extract.Specifies, Source: prop("BIP-70"), Target: concept("payment protocol"), Method: m, Evidence: "x"},                     // own title
		{Type: extract.Discusses, Source: call, Target: concept("inclusion lists"), Method: m, Evidence: "inclusion lists were debated"},     // kept
		{Type: extract.Targets, Stage: "declined", Source: prop("EIP-8080"), Target: glam, Method: m, Evidence: "EIP-8080 moved to DFI for Glamsterdam"},
		{Type: extract.Targets, Stage: "declined", Source: prop("EIP-8080"), Target: glam, Method: m, Evidence: "moved to DFI for Glamsterdam"}, // no number
		{Type: extract.Discusses, Source: call, Target: prop("EIP-7805"), Method: extract.MethodMention, Evidence: "EIP-7805"},                  // kept: mention
	}
	kept, dropped := p.Filter(edges, "forkcast")
	if len(kept) != 4 || dropped[DropModelDependsOn] != 1 || dropped[DropNickname] != 1 || dropped[DropProposalTitle] != 1 ||
		dropped[DropTargetsEvidence] != 1 {
		t.Fatalf("kept %d %+v, dropped %v", len(kept), kept, dropped)
	}
	// TARGETS from a forum thread is dropped even with complete evidence.
	if kept, d := p.Filter(edges[5:6], "bitcointalk"); len(kept) != 0 || d[DropTargetsSite] != 1 {
		t.Errorf("forum TARGETS kept: %v", d)
	}
	if FormatDropped(dropped) == "" || p.Version != PolicyVersion {
		t.Error("summary or version")
	}
}
