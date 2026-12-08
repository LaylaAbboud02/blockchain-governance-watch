package extract

import (
	"strings"
	"testing"
)

func TestUpgradeAliasesMapOnlyReviewedTranscriptionVariants(t *testing.T) {
	for name, want := range map[string]string{
		// Reviewed transcription variants: the canonical upgrade, the
		// written form kept as the node's name.
		"Glamstadom":    "ethereum:glamsterdam",
		"Glamster Dam":  "ethereum:glamsterdam",
		"Grand Sterdam": "ethereum:glamsterdam",
		"Klamsterdam":   "ethereum:glamsterdam",
		"Fushaka":       "ethereum:fusaka",
		"Hagota":        "ethereum:hegota",
		"HSTAR":         "ethereum:h-star",
		"ISTAR":         "ethereum:i-star",
		"BP01":          "ethereum:bpo1",
		// Canonical names are unchanged.
		"Glamsterdam": "ethereum:glamsterdam",
		"Hegotá":      "ethereum:hegota",
		// Distinct upgrades, components and ambiguous forms stay separate.
		"Amsterdam":  "ethereum:amsterdam",
		"Gloas":      "ethereum:gloas",
		"Osaka":      "ethereum:osaka",
		"Bogota":     "ethereum:bogota",
		"Heze":       "ethereum:heze",
		"Heka":       "ethereum:heka",
		"HECA":       "ethereum:heca",
		"Hecata":     "ethereum:hecata",
		"Lamsterdam": "ethereum:lamsterdam",
		"Glam":       "ethereum:glam",
		"Glamster":   "ethereum:glamster",
		"Husaka":     "ethereum:husaka",
		"Fusil":      "ethereum:fusil",
		"Elektra":    "ethereum:elektra",
	} {
		n, reason := normalize("Upgrade", name, "forkcast")
		if reason != "" || n.Key != want || n.Name != name {
			t.Errorf("Upgrade %q = %+v (%s), want key %s with the written name", name, n, reason, want)
		}
	}
	// The aliases are Ethereum call names: a Bitcoin upgrade is never mapped.
	if n, _ := normalize("Upgrade", "Hagota", "bitcointalk"); n.Key != "bitcoin:hagota" {
		t.Errorf("bitcoin upgrade %+v", n)
	}
	for variant, canonical := range upgradeAliases {
		if _, ok := upgradeAliases[canonical]; ok {
			t.Errorf("alias %s points at %s, which is itself an alias", variant, canonical)
		}
		if variant == canonical {
			t.Errorf("alias %s points at itself", variant)
		}
	}
}

// Two edges that differ only because the model wrote a reviewed variant
// ("Hagota") and the canonical name ("Hegota") were distinct before the
// alias; Validate still merges them into one edge (scoring is unchanged)
// and returns the variant's edge in Aliased, so its evidence is kept.
// Same written key duplicates are merged as before, with nothing kept.
func TestValidateKeepsEdgesMergedOnlyByAnUpgradeAlias(t *testing.T) {
	ev := "[00:01:02] alice: Next up is Hegota scoping. [00:01:09] bob: Hagota headliners are next. [00:01:20] carol: More Hegota later."
	c := Chunk{Site: "forkcast", URL: "https://forkcast.org/calls/acdc/174/", Title: "ACDC #174", Provenance: "transcript_machine", Evidence: ev}
	raw := `{"edges":[` + strings.Join([]string{
		edge("DISCUSSES", "DeveloperCall", "this", "Upgrade", "Hegota", "", "", "", "Next up is Hegota scoping."),
		edge("DISCUSSES", "DeveloperCall", "this", "Upgrade", "Hagota", "", "", "", "Hagota headliners are next."),
		edge("DISCUSSES", "DeveloperCall", "this", "Upgrade", "Hegota", "", "", "", "More Hegota later."),
	}, ",") + `]}`
	res, err := Validate(raw, c, "forkcast:acdc/174")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Edges) != 1 || res.Edges[0].Target.Key != "ethereum:hegota" || res.Edges[0].Evidence != "Next up is Hegota scoping." {
		t.Fatalf("edges %+v", res.Edges)
	}
	if len(res.Aliased) != 1 || res.Aliased[0].Target.Name != "Hagota" || res.Aliased[0].CanonicalKey() != res.Edges[0].CanonicalKey() {
		t.Fatalf("aliased %+v", res.Aliased)
	}
}
