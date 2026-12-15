package ai

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EstimateTokens is a conservative token estimate for budgeting and chunk
// sizing, without a tokenizer dependency: the larger of one token per four
// characters and 1.3 tokens per word. Technical text and code usually
// tokenize denser than prose, so it is calibrated against reported usage in
// the pilot (safeguard 6) rather than trusted as exact.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	byChars := (utf8.RuneCountInString(s) + 3) / 4
	byWords := int(math.Ceil(float64(len(strings.FieldsFunc(s, unicode.IsSpace))) * 1.3))
	return max(byChars, byWords, 1)
}

// emailPattern matches e-mail addresses in model inputs. It is used only to
// redact text, never to parse HTML.
var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)

// EmailRedaction replaces an e-mail address in a model input.
const EmailRedaction = "[email]"

// Redact removes personal contact details that no model needs: e-mail
// addresses become [email]. The stored evidence keeps the original text, so
// source mapping is unaffected; only what leaves the system is redacted.
func Redact(s string) string { return emailPattern.ReplaceAllString(s, EmailRedaction) }

// FormatVector serializes a vector for PostgreSQL's vector type ($1::vector)
// after validating it: the expected number of dimensions and only finite
// values. Similarity is always computed in PostgreSQL.
func FormatVector(v []float32, dims int) (string, error) {
	if len(v) != dims {
		return "", fmt.Errorf("vector has %d dimensions, want %d", len(v), dims)
	}
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", fmt.Errorf("vector value %d is not finite", i)
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(f, 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String(), nil
}

// ErrNoVectors is returned for a response without the requested vectors.
var ErrNoVectors = errors.New("response has a different number of vectors than inputs")

// BoundEmbeddingInput caps an embedding input at 2 bytes per token of
// budget. EstimateTokens (about 4 characters per token) undercounts text
// that tokenizes far denser than prose: the full-corpus run found code and
// number-table chunks of about 2.7 characters per token whose estimate was
// within the budget but whose native count exceeded the model's 8,192-token
// input limit, so the whole indexing job was rejected (HTTP 400). Dense
// ASCII text such as code, hex or tables rarely falls below 2 bytes per
// token, and multi-byte scripts use at least as many bytes per token. A
// longer input is cut at the last whitespace (or rune boundary) within the
// bound: the vector then represents the input's bounded prefix. The stored
// evidence is never cut, and the cache key stays the hash of the full
// embedding text (the cut is deterministic). It reports whether it cut.
func BoundEmbeddingInput(s string, budget int) (string, bool) {
	limit := 2 * budget
	if budget <= 0 || len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if i := strings.LastIndexFunc(s[:cut], unicode.IsSpace); i > limit/2 {
		cut = i
	}
	return strings.TrimRightFunc(s[:cut], unicode.IsSpace), true
}
