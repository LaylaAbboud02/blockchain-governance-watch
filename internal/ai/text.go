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
