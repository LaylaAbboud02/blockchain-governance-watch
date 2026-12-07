package extract

import "testing"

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
