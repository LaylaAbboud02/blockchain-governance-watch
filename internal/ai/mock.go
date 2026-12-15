package ai

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"strings"
	"unicode"
)

// Mock is a deterministic provider for development and CI: no network, no
// credentials, no cost. Its embeddings hash the lower-cased words of the
// input into the vector (feature hashing), so texts sharing words are
// similar and retrieval can be tested meaningfully. Chat answers come from
// Respond.
type Mock struct {
	// Respond produces chat replies; nil returns "{}".
	Respond func(ChatRequest) (string, error)
	// Fail, when set, is returned by every call (error-path tests).
	Fail error
}

// Name implements Provider.
func (m *Mock) Name() string { return "mock" }

// Embed implements Provider.
func (m *Mock) Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error) {
	if err := ctx.Err(); err != nil {
		return EmbedResponse{}, err
	}
	if m.Fail != nil {
		return EmbedResponse{}, m.Fail
	}
	if req.Dimensions <= 0 {
		return EmbedResponse{}, &Error{Class: ClassInvalid, Message: "dimensions must be positive"}
	}
	out := EmbedResponse{Provider: "mock", Model: req.Model}
	for _, in := range req.Inputs {
		out.Vectors = append(out.Vectors, MockVector(in, req.Dimensions))
		out.Usage.InputTokens += EstimateTokens(in)
	}
	out.Usage.CostReported = true // zero
	return out, nil
}

// Chat implements Provider.
func (m *Mock) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, err
	}
	if m.Fail != nil {
		return ChatResponse{}, m.Fail
	}
	content := "{}"
	if m.Respond != nil {
		var err error
		if content, err = m.Respond(req); err != nil {
			return ChatResponse{}, err
		}
	}
	in := 0
	for _, msg := range req.Messages {
		in += EstimateTokens(msg.Content)
	}
	return ChatResponse{
		Content: content, FinishReason: "stop", Provider: "mock", Model: req.Model,
		Usage: Usage{InputTokens: in, OutputTokens: EstimateTokens(content), CostReported: true},
	}, nil
}

// MockVector is the mock embedding of text: a unit vector of hashed words.
func MockVector(text string, dims int) []float32 {
	v := make([]float64, dims)
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		h := sha256.Sum256([]byte(w))
		i := binary.BigEndian.Uint64(h[:8]) % uint64(dims)
		if h[8]&1 == 0 {
			v[i]++
		} else {
			v[i]--
		}
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	out := make([]float32, dims)
	if norm == 0 {
		out[0] = 1 // empty text: a fixed unit vector
		return out
	}
	norm = math.Sqrt(norm)
	for i, x := range v {
		out[i] = float32(x / norm)
	}
	return out
}
