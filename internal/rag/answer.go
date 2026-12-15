package rag

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// PromptVersion identifies the answer prompt and schema (in usage records
// and results).
const PromptVersion = "answer_v2"

//go:embed prompts/answer_v2.md
var answerInstructions string

// AnswerMaxTokens bounds one answer attempt's output.
const AnswerMaxTokens = 1200

// AnswerRequest is the chat request of one answer attempt. The synthetic
// endpoint probe (aictl probe) sends exactly this shape.
func AnswerRequest(cfg ai.Config, msgs []ai.Message) ai.ChatRequest {
	temp := 0.0 // dropped for models that do not accept it (cfg.Answer.Params)
	return ai.ChatRequest{Model: cfg.Answer.Model, Route: cfg.Answer.Route, Params: cfg.Answer.Params, Messages: msgs,
		Schema: &ai.JSONSchema{Name: "grounded_answer", Schema: answerSchema}, Reasoning: cfg.Answer.Reasoning,
		MaxTokens: AnswerMaxTokens, Temperature: &temp}
}

// answerSchema is the strict JSON schema of an answer.
var answerSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["answerable", "claims", "missing", "reason"],
  "properties": {
    "answerable": {"type": "boolean"},
    "claims": {"type": "array", "items": {
      "type": "object", "additionalProperties": false, "required": ["text", "citations"],
      "properties": {
        "text": {"type": "string"},
        "citations": {"type": "array", "items": {
          "type": "object", "additionalProperties": false, "required": ["id", "excerpt"],
          "properties": {"id": {"type": "string"}, "excerpt": {"type": "string"}}}}
      }}},
    "missing": {"type": "array", "items": {"type": "string"}},
    "reason": {"type": "string"}
  }
}`)

// evidenceID is the stable identifier of the i-th context chunk.
func evidenceID(i int) string { return "E" + strconv.Itoa(i+1) }

// BuildMessages builds the answer request: application-controlled
// instructions, then the question and the evidence as delimited data, with
// forum quotations marked (renderEvidence). Every model input is redacted
// (no e-mail addresses).
func BuildMessages(question string, ctx []Hit) []ai.Message {
	return buildMessages(answerInstructions, question, ctx)
}

func buildMessages(instructions, question string, ctx []Hit) []ai.Message {
	var b strings.Builder
	fmt.Fprintf(&b, "Question: %s\n\nEvidence (%d items):\n", ai.Redact(question), len(ctx))
	for i, h := range ctx {
		fmt.Fprintf(&b, "\n<evidence id=%q source_kind=%q site=%q url=%q>\n", evidenceID(i), h.Provenance, h.Site, h.URL)
		fmt.Fprintf(&b, "Document: %s\n", ai.Redact(h.Title))
		if len(h.HeadingPath) > 0 {
			fmt.Fprintf(&b, "Section: %s\n", ai.Redact(strings.Join(h.HeadingPath, " > ")))
		}
		b.WriteString(renderEvidence(h))
		b.WriteString("\n</evidence>\n")
	}
	return []ai.Message{{Role: "system", Content: instructions}, {Role: "user", Content: b.String()}}
}

// modelAnswer is what the model returns.
type modelAnswer struct {
	Answerable bool `json:"answerable"`
	Claims     []struct {
		Text      string `json:"text"`
		Citations []struct {
			ID      string `json:"id"`
			Excerpt string `json:"excerpt"`
		} `json:"citations"`
	} `json:"claims"`
	Missing []string `json:"missing"`
	Reason  string   `json:"reason"`
}

// Citation is one numbered source of an answer.
type Citation struct {
	N           int      `json:"n"`
	EvidenceID  string   `json:"evidence_id"`
	ChunkID     int64    `json:"chunk_id"`
	VersionID   int64    `json:"document_version_id"`
	DocumentID  int64    `json:"document_id"`
	Version     int      `json:"version"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Site        string   `json:"site"`
	HeadingPath []string `json:"heading_path"`
	Provenance  string   `json:"provenance"`
	// Snippet is the stored excerpt supporting the first claim that cites
	// this source; each claim's own excerpts are in Claim.Support.
	Snippet string `json:"snippet"`
	// Fact and EdgeID identify a cited graph fact (mode graph).
	Fact   string `json:"fact,omitempty"`
	EdgeID int64  `json:"edge_id,omitempty"`
}

// Claim is one cited statement of an answer.
type Claim struct {
	Text      string    `json:"text"`
	Citations []int     `json:"citations"` // citation numbers
	Support   []Support `json:"support"`   // one per citation, in Citations order
}

// Support is the stored text of one cited chunk that supports one claim.
type Support struct {
	N int `json:"n"` // citation number
	// Excerpt is always stored text of the chunk, never generated text: the
	// model's excerpt as it occurs in the evidence when Verified, otherwise
	// the chunk's sentence sharing the most words with the claim.
	Excerpt  string `json:"excerpt"`
	Verified bool   `json:"verified"`
	// Speaker is who wrote the excerpt in forum evidence: the post's
	// author, or the quoted user for text inside a quotation.
	Speaker string `json:"speaker,omitempty"`
	Quoted  bool   `json:"quoted,omitempty"` // inside a forum quotation
}

// Answer is a validated answer.
type Answer struct {
	Mode              string     `json:"mode"`
	Answerable        bool       `json:"answerable"`
	Text              string     `json:"answer"`
	Claims            []Claim    `json:"claims"`
	Citations         []Citation `json:"citations"`
	Reason            string     `json:"reason,omitempty"`
	Partial           bool       `json:"partial"`           // answerable, with parts of the question missing
	Missing           []string   `json:"missing,omitempty"` // parts of the question the sources do not answer
	RemovedCitations  int        `json:"removed_citations"`
	UnsupportedClaims int        `json:"unsupported_claims"`
	// UnverifiedExcerpts counts citations whose excerpt was not found in the
	// cited chunk; their support shows the chunk's best-matching sentence.
	UnverifiedExcerpts int    `json:"unverified_excerpts"`
	Attempts           int    `json:"generation_attempts"`
	PromptVersion      string `json:"prompt_version"`
	// ValidationVersion identifies the citation rules (absent in results
	// before v2, such as the frozen 2026-12-07 evaluation).
	ValidationVersion int `json:"validation_version,omitempty"`
}

// InsufficientEvidence is the refusal shown when the sources do not
// contain the answer.
const InsufficientEvidence = "The indexed sources do not contain enough evidence to answer this question."

// validation is the outcome of checking one model response.
type validation struct {
	answer      Answer
	unsupported []string // claims left without any valid citation
}

// ValidationVersion 2: a claim needs at least one excerpt found in the
// evidence it cites (v1, used by the frozen 2026-12-07 evaluation, kept a
// claim with only unverified excerpts, as in that run's A/Q26).
const ValidationVersion = 2

// Validate parses a model response and keeps only citations to evidence
// that was actually provided (E1..En of ctx); a claim without any valid
// citation, or whose excerpts are all absent from the evidence it cites, is
// unsupported. It never trusts IDs, URLs or excerpts from the
// model: the citation's URL comes from the stored chunk, and each claim's
// excerpt is located in the cited chunk's stored text (verifyExcerpt).
func Validate(raw string, question string, ctx []Hit) (validation, error) {
	var m modelAnswer
	dec := json.NewDecoder(bytes.NewReader([]byte(strings.TrimSpace(raw))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return validation{}, &ai.Error{Class: ai.ClassBadResponse, Err: fmt.Errorf("answer is not valid JSON for the schema: %w", err)}
	}
	v := validation{answer: Answer{Mode: "rag", Reason: strings.TrimSpace(m.Reason), PromptVersion: PromptVersion, ValidationVersion: ValidationVersion}}
	num := map[string]int{} // evidence ID -> citation number
	for _, c := range m.Claims {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		// Each valid citation's excerpt is located first; the claim keeps
		// its citations only if at least one excerpt was found in the cited
		// chunk (validation v2: a claim such as "the corpus gives no date",
		// which no excerpt can show, is unsupported, not cited).
		type cited struct {
			id  string
			h   Hit
			sup Support
		}
		var cits []cited
		verified := false
		for _, cit := range c.Citations {
			id := strings.ToUpper(strings.TrimSpace(cit.ID))
			i, ok := evidenceIndex(id, len(ctx))
			if !ok {
				v.answer.RemovedCitations++
				continue
			}
			if slices.ContainsFunc(cits, func(x cited) bool { return x.id == id }) {
				continue // the same source twice for one claim
			}
			sup := verifyExcerpt(ctx[i], cit.Excerpt, text)
			verified = verified || sup.Verified
			cits = append(cits, cited{id: id, h: ctx[i], sup: sup})
		}
		if !verified {
			v.unsupported = append(v.unsupported, text)
			continue
		}
		claim := Claim{Text: text}
		for _, x := range cits {
			n, seen := num[x.id]
			if !seen {
				n = len(v.answer.Citations) + 1
				num[x.id] = n
				h := x.h
				v.answer.Citations = append(v.answer.Citations, Citation{N: n, EvidenceID: x.id, ChunkID: h.ChunkID, VersionID: h.VersionID,
					DocumentID: h.PageID, Version: h.Version, URL: h.URL, Title: h.Title, Site: h.Site, HeadingPath: h.HeadingPath,
					Provenance: h.Provenance, Snippet: x.sup.Excerpt, Fact: h.Fact, EdgeID: h.EdgeID})
			}
			x.sup.N = n
			claim.Citations = append(claim.Citations, n)
			claim.Support = append(claim.Support, x.sup)
			if !x.sup.Verified {
				v.answer.UnverifiedExcerpts++
			}
		}
		sort.Sort(byCitation(claim))
		v.answer.Claims = append(v.answer.Claims, claim)
	}
	v.answer.UnsupportedClaims = len(v.unsupported)
	v.answer.Answerable = m.Answerable && len(v.answer.Claims) > 0
	for _, s := range m.Missing {
		if s = strings.TrimRight(strings.TrimSpace(s), ".;"); s != "" { // the text adds its own period
			v.answer.Missing = append(v.answer.Missing, s)
		}
	}
	v.answer.finish()
	return v, nil
}

func evidenceIndex(id string, n int) (int, bool) {
	if !strings.HasPrefix(id, "E") {
		return 0, false
	}
	i, err := strconv.Atoi(id[1:])
	if err != nil || i < 1 || i > n {
		return 0, false
	}
	return i - 1, true
}

// byCitation sorts a claim's citations and their support together.
type byCitation Claim

func (c byCitation) Len() int           { return len(c.Citations) }
func (c byCitation) Less(i, j int) bool { return c.Citations[i] < c.Citations[j] }
func (c byCitation) Swap(i, j int) {
	c.Citations[i], c.Citations[j] = c.Citations[j], c.Citations[i]
	c.Support[i], c.Support[j] = c.Support[j], c.Support[i]
}

// MissingPrefix introduces the parts of a partial answer the sources do not
// answer.
const MissingPrefix = "Not found in the indexed sources:"

// finish sets the display text and, for a refusal, drops citations. A
// supported partial answer names what is missing.
func (a *Answer) finish() {
	if !a.Answerable {
		a.Claims, a.Citations, a.Missing, a.Partial = nil, nil, nil, false
		a.Text = InsufficientEvidence
		return
	}
	a.Partial = len(a.Missing) > 0
	var parts []string
	for _, c := range a.Claims {
		refs := make([]string, len(c.Citations))
		for i, n := range c.Citations {
			refs[i] = strconv.Itoa(n)
		}
		parts = append(parts, c.Text+" ["+strings.Join(refs, ", ")+"]")
	}
	if a.Partial {
		parts = append(parts, MissingPrefix+" "+strings.Join(a.Missing, "; ")+".")
	}
	a.Text = strings.Join(parts, " ")
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// supportingSnippet is the sentence of the evidence that shares the most
// words with the claim (stored text, never generated), shortened.
func supportingSnippet(evidence, claim string) string {
	words := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(claim), -1) {
		if len(w) > 2 {
			words[w] = true
		}
	}
	best, bestScore := "", -1
	for _, line := range strings.Split(evidence, "\n") {
		for _, s := range splitSentencesPlain(line) {
			score := 0
			for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
				if words[w] {
					score++
				}
			}
			if score > bestScore {
				best, bestScore = s, score
			}
		}
	}
	return snippet(best, 280)
}

func splitSentencesPlain(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if (s[i] == '.' || s[i] == '!' || s[i] == '?') && (i+1 == len(s) || s[i+1] == ' ') {
			if t := strings.TrimSpace(s[start : i+1]); t != "" {
				out = append(out, t)
			}
			start = i + 1
		}
	}
	if t := strings.TrimSpace(s[start:]); t != "" {
		out = append(out, t)
	}
	return out
}

// ExtractiveMock answers like a careful model without one: it cites the
// first sentence of the first two evidence items. The ai-worker uses it
// with the mock provider, so the whole pipeline (API, SSE, UI, evaluation
// runner) runs end to end without any real model call.
func ExtractiveMock(req ai.ChatRequest) (string, error) {
	if len(req.Messages) < 2 {
		return `{"answerable":false,"claims":[],"missing":[],"reason":"no evidence"}`, nil
	}
	user := req.Messages[len(req.Messages)-1].Content
	type citation struct {
		ID      string `json:"id"`
		Excerpt string `json:"excerpt"`
	}
	type claim struct {
		Text      string     `json:"text"`
		Citations []citation `json:"citations"`
	}
	var claims []claim
	for _, block := range strings.Split(user, "<evidence id=")[1:] {
		sp, open, end := strings.IndexByte(block, ' '), strings.Index(block, ">\n"), strings.Index(block, "\n</evidence>")
		if sp < 0 || open < 0 || end < open+2 {
			continue
		}
		id, err := strconv.Unquote(block[:sp])
		if err != nil {
			continue
		}
		lines := strings.Split(block[open+2:end], "\n")
		text := lines[len(lines)-1]
		for _, l := range lines { // the first real sentence, not a heading or quote marker
			if !strings.HasPrefix(l, "Document: ") && !strings.HasPrefix(l, "Section: ") && !strings.HasPrefix(l, graphFactPrefix) &&
				!strings.HasPrefix(l, "<") && len(l) > 20 && strings.ContainsAny(l, ".!?") {
				text = l
				break
			}
		}
		if s := splitSentencesPlain(text); len(s) > 0 {
			claims = append(claims, claim{Text: s[0], Citations: []citation{{ID: id, Excerpt: s[0]}}})
		}
		if len(claims) == 2 {
			break
		}
	}
	out, err := json.Marshal(map[string]any{"answerable": len(claims) > 0, "claims": claims, "missing": []string{},
		"reason": map[bool]string{true: "", false: "no evidence"}[len(claims) > 0]})
	return string(out), err
}
