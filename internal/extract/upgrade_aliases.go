package extract

// UpgradeAliasVersion identifies the reviewed alias list below; it is
// recorded with every graph rebuild that applies it.
const UpgradeAliasVersion = "upgrade_aliases_v1"

// upgradeAliases maps the keys of reviewed transcription variants of an
// Ethereum upgrade name to the canonical upgrade's key (M2 correction batch,
// 2026-12-08; docs/phase2/production-results.md §7). Machine transcripts of
// the developer calls spell spoken fork names in many ways ("Glamstadom",
// "Hagota"). An entry exists only when all of these hold:
//
//   - the variant occurs only in machine transcripts (or, for BP01, an
//     editorial summary) and is used there as the name of a fork;
//   - every call in which it occurs also writes the canonical name
//     correctly somewhere in its stored text;
//   - it keeps the canonical name's whole sound pattern: for Glamsterdam a
//     Gl/Gr/Kl/Cl onset, a nasal, an s/st/sh/c middle and a final
//     d-vowel-m/n syllable; for Fusaka an F or V onset and -saka/-shaka/
//     -sakra/-sakai; for Hegota an H onset and g/k/c-vowel-t/d-a; or it
//     differs only in separators, case, c/k or 0/O (HSTAR, ISTAR, Pektra,
//     BP01);
//   - it is not the name of another upgrade or component (Amsterdam,
//     Gloas, Osaka, Fulu, Bogota, Heze, the star name Heka), a devnet or
//     testnet, or a truncation (Glam, Glamster, Saka).
//
// No similarity score decides anything: every entry was reviewed with its
// evidence and is listed for the owner. Ambiguous forms (Lamsterdam,
// Ramsadam, Husaka, Hecata, HECA, Elektra, …) stay separate nodes. The
// written form is kept as the node's alias, so the original spelling,
// evidence and provenance are unchanged.
var upgradeAliases = map[string]string{
	// Glamsterdam (21)
	"ethereum:glabsterdam":   "ethereum:glamsterdam",
	"ethereum:glampsterdam":  "ethereum:glamsterdam",
	"ethereum:glamstadam":    "ethereum:glamsterdam",
	"ethereum:glamstadan":    "ethereum:glamsterdam",
	"ethereum:glamstadom":    "ethereum:glamsterdam",
	"ethereum:glamstadon":    "ethereum:glamsterdam",
	"ethereum:glamstadum":    "ethereum:glamsterdam",
	"ethereum:glamster-dam":  "ethereum:glamsterdam",
	"ethereum:glamster-down": "ethereum:glamsterdam",
	"ethereum:glamsterdams":  "ethereum:glamsterdam",
	"ethereum:glemsterdam":   "ethereum:glamsterdam",
	"ethereum:glencer-dam":   "ethereum:glamsterdam",
	"ethereum:glenshire-dam": "ethereum:glamsterdam",
	"ethereum:glenster-damn": "ethereum:glamsterdam",
	"ethereum:glensterdam":   "ethereum:glamsterdam",
	"ethereum:glumpster-dam": "ethereum:glamsterdam",
	"ethereum:gramsterdam":   "ethereum:glamsterdam",
	"ethereum:grand-sterdam": "ethereum:glamsterdam",
	"ethereum:klamsterdam":   "ethereum:glamsterdam",
	"ethereum:clemsterdam":   "ethereum:glamsterdam",
	"ethereum:gramsadan":     "ethereum:glamsterdam",
	// Fusaka (5)
	"ethereum:forsaka": "ethereum:fusaka",
	"ethereum:fusakai": "ethereum:fusaka",
	"ethereum:fusakra": "ethereum:fusaka",
	"ethereum:fushaka": "ethereum:fusaka",
	"ethereum:vusaka":  "ethereum:fusaka",
	// Hegota (12)
	"ethereum:hagata":  "ethereum:hegota",
	"ethereum:hagoda":  "ethereum:hegota",
	"ethereum:hagota":  "ethereum:hegota",
	"ethereum:hagotah": "ethereum:hegota",
	"ethereum:hecota":  "ethereum:hegota",
	"ethereum:hegata":  "ethereum:hegota",
	"ethereum:heguta":  "ethereum:hegota",
	"ethereum:higata":  "ethereum:hegota",
	"ethereum:higota":  "ethereum:hegota",
	"ethereum:hogoda":  "ethereum:hegota",
	"ethereum:hogota":  "ethereum:hegota",
	"ethereum:hergota": "ethereum:hegota",
	// Separator, c/k or 0/O variants of one name (4)
	"ethereum:hstar":  "ethereum:h-star",
	"ethereum:istar":  "ethereum:i-star",
	"ethereum:pektra": "ethereum:pectra",
	"ethereum:bp01":   "ethereum:bpo1",
}

// CanonicalUpgradeKey returns the canonical key of a reviewed transcription
// variant, or key itself.
func CanonicalUpgradeKey(key string) string {
	if c, ok := upgradeAliases[key]; ok {
		return c
	}
	return key
}
