package extract

import (
	"testing"
	"unicode/utf8"
)

func FuzzMentions(f *testing.F) {
	for _, s := range []string{"EIP-1. x", "a.\tEIP 2 b", "é EIP-3 ü.", "EIP-4", "x EIP-5\n", "BIP 1? BIP 2! BIP 3.", "BIP 30\u00a0", "\u00a0EIP 7\u2003."} {
		f.Add(s, 0, 0)
	}
	f.Fuzz(func(t *testing.T, text string, q0, q1 int) {
		c := Chunk{Site: "bitcointalk", Evidence: text, DocKey: "bitcointalk:1"}
		if q0 >= 0 && q1 > q0 && q1 <= len(text) {
			c.QuoteRanges = [][2]int{{q0, q1}}
		}
		for _, e := range Mentions(c) {
			if text[e.EvStart:e.EvEnd] != e.Evidence || len(e.Evidence) > maxMentionEvidence || (utf8.ValidString(text) && !utf8.ValidString(e.Evidence)) {
				t.Fatalf("bad evidence %q", e.Evidence)
			}
		}
	})
}
