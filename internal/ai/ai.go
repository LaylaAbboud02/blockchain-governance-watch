// Package ai is the provider-independent interface to embedding and language
// models (D-90). Every model call in the system goes through a Provider, so
// the model or provider can be swapped by configuration. Calls run only in
// the ai-worker service, never in an HTTP handler (D-91).
package ai

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

// Provider runs embedding and chat (LLM) requests.
type Provider interface {
	// Name identifies the provider in usage records ("mock", "openrouter").
	Name() string
	// Embed returns one vector per input, in input order.
	Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
	// Chat runs one chat completion, optionally constrained to a JSON schema.
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
}

// Route restricts where a request may run (strict ZDR, D-92).
type Route struct {
	// Providers lists the only upstream providers allowed (for example
	// "azure"); fallbacks to any other provider are disabled.
	Providers []string
	// MaxPromptPerMTok and MaxCompletionPerMTok cap the price in USD per
	// million tokens; zero means no cap is sent.
	MaxPromptPerMTok     float64
	MaxCompletionPerMTok float64
}

// EmbedRequest asks for embeddings of Inputs.
type EmbedRequest struct {
	Model      string
	Route      Route
	Inputs     []string
	Dimensions int // expected and requested dimensions
}

// EmbedResponse holds the vectors and the usage of one request.
type EmbedResponse struct {
	Vectors  [][]float32
	Usage    Usage
	Provider string // upstream provider that served the request
	Model    string
	ID       string // the provider's generation ID, when it reports one
}

// Message is one chat message.
type Message struct {
	Role    string `json:"role"` // "system", "user" or "assistant"
	Content string `json:"content"`
}

// JSONSchema constrains a chat response to strict JSON.
type JSONSchema struct {
	Name   string
	Schema json.RawMessage
}

// ChatRequest is one chat completion.
type ChatRequest struct {
	Model    string
	Route    Route
	Messages []Message
	Schema   *JSONSchema
	// Reasoning is the reasoning effort ("none", "low", ...); empty leaves
	// the model default.
	Reasoning   string
	MaxTokens   int
	Temperature *float64
	Seed        *int
	// Params says how the model's endpoint accepts these fields.
	Params ChatParams
}

// ChatParams describes the request fields a chat model's endpoint accepts,
// so one request shape serves different models.
type ChatParams struct {
	// TokenLimitParam names the output limit field: "max_tokens" (the
	// default when empty) or "max_completion_tokens" (the only one Azure
	// OpenAI endpoints list).
	TokenLimitParam string
	// OmitTemperature drops a requested temperature: reasoning models such
	// as GPT-6 Luna do not accept it, and with require_parameters a request
	// that carries it would find no endpoint.
	OmitTemperature bool
}

// Token limit field names.
const (
	MaxTokens           = "max_tokens"
	MaxCompletionTokens = "max_completion_tokens"
)

// ChatResponse is the model's reply.
type ChatResponse struct {
	Content      string
	FinishReason string
	Usage        Usage
	Provider     string
	Model        string
	ID           string // the provider's generation ID, when it reports one
}

// Usage is what one request consumed, as the provider reported it.
type Usage struct {
	InputTokens     int
	OutputTokens    int
	ReasoningTokens int
	// CostUSD is the cost the provider reported; CostReported is false when
	// it reported none (the caller then estimates it from prices).
	CostUSD      float64
	CostReported bool
}

// datedSnapshot matches the date suffix of a pinned model snapshot, as in
// "openai/gpt-6-luna-20260922".
var datedSnapshot = regexp.MustCompile(`^-[0-9]{8}$`)

// SameModel reports whether got names the requested model want: the same
// identifier, the identifier without its vendor prefix (embedding responses
// name "text-embedding-3-small" for "openai/text-embedding-3-small"), or a
// dated snapshot of either. Any other model, including a longer name that
// merely starts with the requested one ("openai/gpt-6-luna-pro"), does not
// match.
func SameModel(got, want string) bool {
	names := []string{want}
	if _, base, ok := strings.Cut(want, "/"); ok {
		names = append(names, base)
	}
	for _, n := range names {
		if got == n {
			return true
		}
		if rest, ok := strings.CutPrefix(got, n); ok && datedSnapshot.MatchString(rest) {
			return true
		}
	}
	return false
}

// WithListPrice fills in the cost of usage the provider did not price, from
// its token counts at the configured list prices, so the ledger never
// settles an unpriced call below what its tokens cost.
func (u Usage) WithListPrice(s ModelSettings) Usage {
	if !u.CostReported {
		u.CostUSD = s.CostUSD(u.InputTokens, u.OutputTokens)
	}
	return u
}

// Billed is the ledger record of a served embedding request: its usage at
// s's list prices when unpriced, and its audit evidence.
func (r EmbedResponse) Billed(s ModelSettings) Billed {
	return Billed{Usage: r.Usage.WithListPrice(s), GenerationID: r.ID, Provider: r.Provider, Model: r.Model}
}

// Billed is the ledger record of a served chat request (see
// EmbedResponse.Billed).
func (r ChatResponse) Billed(s ModelSettings) Billed {
	return Billed{Usage: r.Usage.WithListPrice(s), GenerationID: r.ID, Provider: r.Provider, Model: r.Model}
}
