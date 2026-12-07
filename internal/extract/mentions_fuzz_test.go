package extract

import "testing"

func FuzzMentions(f *testing.F) {
	for _, s := range []string{"EIP-1. x", "a.\tEIP 2 b", "é EIP-3 ü.", "EIP-4", "x EIP-5\n", "BIP 1? BIP 2! BIP 3."} {
		f.Add(s, 0, 0)
	}
	f.Fuzz(func(t *testing.T, text string, q0, q1 int) {
		c := Chunk{Site: "bitcointalk", Evidence: text, DocKey: "bitcointalk:1"}
		if q0 >= 0 && q1 > q0 && q1 <= len(text) {
			c.QuoteRanges = [][2]int{{q0, q1}}
		}
		for _, e := range Mentions(c) {
			if text[e.EvStart:e.EvEnd] != e.Evidence || len(e.Evidence) > maxMentionEvidence {
				t.Fatalf("bad evidence %q", e.Evidence)
			}
		}
	})
}
