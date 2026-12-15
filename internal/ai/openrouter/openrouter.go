// Package openrouter implements ai.Provider with the OpenRouter HTTP API
// (D-90, D-92). Every request carries strict routing: only the configured
// providers, no fallbacks, ZDR endpoints only, no data collection, all
// parameters supported, and a price cap. A response served by any other
// provider is rejected as a policy violation.
//
// Tests use a local fake server (BaseURL); real calls need the user's
// explicit authorization (ai.LoadConfig).
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// maxResponseBytes bounds a response body (64 embeddings of 3072 floats fit easily).
const maxResponseBytes = 32 << 20

// Client calls OpenRouter.
type Client struct {
	BaseURL    string // e.g. https://openrouter.ai/api/v1
	APIKey     string
	HTTPClient *http.Client
	// RequestDimensions sends "dimensions" with embedding requests (needed
	// only for a reduced-dimension model such as text-embedding-3-large).
	RequestDimensions bool
}

// RequestTimeout bounds one HTTP request, including reading the response.
// Embedding claims must outlive it (index.claimTTL).
const RequestTimeout = 2 * time.Minute

// New returns a client with a bounded HTTP timeout.
func New(baseURL, apiKey string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, HTTPClient: &http.Client{Timeout: RequestTimeout}}
}

// Name implements ai.Provider.
func (c *Client) Name() string { return "openrouter" }

type providerPrefs struct {
	Only              []string  `json:"only"`
	AllowFallbacks    bool      `json:"allow_fallbacks"`
	RequireParameters bool      `json:"require_parameters"`
	DataCollection    string    `json:"data_collection"`
	ZDR               bool      `json:"zdr"`
	MaxPrice          *maxPrice `json:"max_price,omitempty"`
}

type maxPrice struct {
	Prompt     float64 `json:"prompt,omitempty"`
	Completion float64 `json:"completion,omitempty"`
}

// strictRouting builds the provider object of every request (D-92).
func strictRouting(r ai.Route) (providerPrefs, error) {
	if len(r.Providers) == 0 {
		return providerPrefs{}, &ai.Error{Class: ai.ClassInvalid, Message: "strict routing needs at least one allowed provider"}
	}
	p := providerPrefs{Only: r.Providers, AllowFallbacks: false, RequireParameters: true, DataCollection: "deny", ZDR: true}
	if r.MaxPromptPerMTok > 0 || r.MaxCompletionPerMTok > 0 {
		p.MaxPrice = &maxPrice{Prompt: r.MaxPromptPerMTok, Completion: r.MaxCompletionPerMTok}
	}
	return p, nil
}

type usageJSON struct {
	PromptTokens            int      `json:"prompt_tokens"`
	CompletionTokens        int      `json:"completion_tokens"`
	Cost                    *float64 `json:"cost"`
	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u usageJSON) usage() ai.Usage {
	out := ai.Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens, ReasoningTokens: u.CompletionTokensDetails.ReasoningTokens}
	if u.Cost != nil {
		out.CostUSD, out.CostReported = *u.Cost, true
	}
	return out
}

type errorJSON struct {
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Embed implements ai.Provider.
func (c *Client) Embed(ctx context.Context, req ai.EmbedRequest) (ai.EmbedResponse, error) {
	body, err := c.EmbedBody(req)
	if err != nil {
		return ai.EmbedResponse{}, err
	}
	var resp struct {
		ID   string `json:"id"`
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Model    string    `json:"model"`
		Provider string    `json:"provider"`
		Usage    usageJSON `json:"usage"`
	}
	if err := c.post(ctx, "/embeddings", body, &resp); err != nil {
		return ai.EmbedResponse{}, err
	}
	rejected := func(err error) error { return billed(err, resp.ID, resp.Provider, resp.Model, resp.Usage) }
	if err := checkServed(resp.Provider, resp.Model, req.Route, req.Model); err != nil {
		return ai.EmbedResponse{}, rejected(err)
	}
	if len(resp.Data) != len(req.Inputs) {
		return ai.EmbedResponse{}, rejected(&ai.Error{Class: ai.ClassBadResponse, Err: ai.ErrNoVectors,
			Message: fmt.Sprintf("%d vectors for %d inputs", len(resp.Data), len(req.Inputs))})
	}
	out := ai.EmbedResponse{Vectors: make([][]float32, len(req.Inputs)), Usage: resp.Usage.usage(), Provider: resp.Provider, Model: resp.Model, ID: resp.ID}
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= len(out.Vectors) || out.Vectors[d.Index] != nil {
			return ai.EmbedResponse{}, rejected(&ai.Error{Class: ai.ClassBadResponse, Message: fmt.Sprintf("bad or repeated vector index %d", d.Index)})
		}
		if _, err := ai.FormatVector(d.Embedding, req.Dimensions); err != nil {
			return ai.EmbedResponse{}, rejected(&ai.Error{Class: ai.ClassBadResponse, Err: err})
		}
		out.Vectors[d.Index] = d.Embedding
	}
	return out, nil
}

// EmbedBody is the exact request body of an embedding request.
func (c *Client) EmbedBody(req ai.EmbedRequest) (map[string]any, error) {
	prefs, err := strictRouting(req.Route)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"model": req.Model, "input": req.Inputs, "encoding_format": "float", "provider": prefs}
	if c.RequestDimensions {
		body["dimensions"] = req.Dimensions
	}
	return body, nil
}

// ChatBody is the exact request body of a chat request.
func ChatBody(req ai.ChatRequest) (map[string]any, error) {
	prefs, err := strictRouting(req.Route)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"model": req.Model, "messages": req.Messages, "provider": prefs, "usage": map[string]bool{"include": true}}
	if req.Schema != nil {
		body["response_format"] = map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": req.Schema.Name, "strict": true, "schema": req.Schema.Schema}}
	}
	if req.Reasoning != "" {
		body["reasoning"] = map[string]string{"effort": req.Reasoning}
	}
	if req.MaxTokens > 0 {
		field := req.Params.TokenLimitParam
		if field == "" {
			field = ai.MaxTokens
		}
		body[field] = req.MaxTokens
	}
	if req.Temperature != nil && !req.Params.OmitTemperature {
		body["temperature"] = *req.Temperature
	}
	if req.Seed != nil {
		body["seed"] = *req.Seed
	}
	return body, nil
}

// Chat implements ai.Provider.
func (c *Client) Chat(ctx context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	body, err := ChatBody(req)
	if err != nil {
		return ai.ChatResponse{}, err
	}
	var resp struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Model    string    `json:"model"`
		Provider string    `json:"provider"`
		Usage    usageJSON `json:"usage"`
	}
	if err := c.post(ctx, "/chat/completions", body, &resp); err != nil {
		return ai.ChatResponse{}, err
	}
	if err := checkServed(resp.Provider, resp.Model, req.Route, req.Model); err != nil {
		return ai.ChatResponse{}, billed(err, resp.ID, resp.Provider, resp.Model, resp.Usage)
	}
	if len(resp.Choices) == 0 {
		return ai.ChatResponse{}, billed(&ai.Error{Class: ai.ClassBadResponse, Message: "no choices in the response"}, resp.ID, resp.Provider, resp.Model, resp.Usage)
	}
	ch := resp.Choices[0]
	return ai.ChatResponse{Content: ch.Message.Content, FinishReason: ch.FinishReason, Usage: resp.Usage.usage(),
		Provider: resp.Provider, Model: resp.Model, ID: resp.ID}, nil
}

// Generation is OpenRouter's record of one generation (GET /generation),
// the authoritative account of who served a request and what it cost.
type Generation struct {
	ID           string  `json:"id"`
	Model        string  `json:"model"`
	ProviderName string  `json:"provider_name"`
	APIType      string  `json:"api_type"`
	TotalCost    float64 `json:"total_cost"`
	// TokensPrompt and TokensCompletion are OpenRouter's normalized counts;
	// billing uses the provider's native counts (NativeTokens*).
	TokensPrompt           int     `json:"tokens_prompt"`
	TokensCompletion       int     `json:"tokens_completion"`
	NativeTokensPrompt     int     `json:"native_tokens_prompt"`
	NativeTokensCompletion int     `json:"native_tokens_completion"`
	NativeTokensReasoning  int     `json:"native_tokens_reasoning"`
	FinishReason           string  `json:"finish_reason"`
	IsBYOK                 bool    `json:"is_byok"`
	ServiceTier            *string `json:"service_tier"`
	ProviderResponses      []struct {
		ProviderName string `json:"provider_name"`
		Status       int    `json:"status"`
	} `json:"provider_responses"`
}

// generationEvidenceFields are the generation-record fields kept as
// evidence: routing, model, tokens, cost and timing; nothing that
// identifies the account, key or application.
var generationEvidenceFields = []string{"id", "request_id", "upstream_id", "created_at", "model", "provider_name", "api_type",
	"router", "service_tier", "is_byok", "streamed", "cancelled", "finish_reason", "native_finish_reason",
	"tokens_prompt", "tokens_completion", "native_tokens_prompt", "native_tokens_completion", "native_tokens_reasoning",
	"native_tokens_cached", "total_cost", "usage", "cache_discount", "upstream_inference_cost", "latency", "generation_time",
	"moderation_latency", "provider_responses"}

// Generation looks up a generation by its ID (gen-...). It also returns the
// record restricted to generationEvidenceFields, for evidence files.
func (c *Client) Generation(ctx context.Context, id string) (Generation, map[string]json.RawMessage, error) {
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/generation?id="+url.QueryEscape(id), nil)
	if err != nil {
		return Generation{}, nil, &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	if err := c.do(ctx, req, &out); err != nil {
		return Generation{}, nil, err
	}
	var g Generation
	var all map[string]json.RawMessage
	if err := json.Unmarshal(out.Data, &g); err != nil {
		return Generation{}, nil, &ai.Error{Class: ai.ClassBadResponse, Err: err}
	}
	if err := json.Unmarshal(out.Data, &all); err != nil {
		return Generation{}, nil, &ai.Error{Class: ai.ClassBadResponse, Err: err}
	}
	kept := map[string]json.RawMessage{}
	for _, f := range generationEvidenceFields {
		if v, ok := all[f]; ok {
			kept[f] = v
		}
	}
	return g, kept, nil
}

// billed attaches a served response's usage, cost and routing evidence to the
// error that rejects it: the call was charged, so the ledger and the audit
// trail need them.
func billed(err error, id, provider, model string, u usageJSON) error {
	b := &ai.Billed{Usage: u.usage(), GenerationID: id, Provider: provider, Model: model}
	var e *ai.Error
	if errors.As(err, &e) {
		e.Billed = b
		return e
	}
	return &ai.Error{Class: ai.ClassBadResponse, Err: err, Billed: b}
}

// checkServed rejects a response from a provider or model the route does not
// allow. An empty provider field is accepted (the request itself was
// restricted); the generation record shows who served it (aiprobe).
func checkServed(provider, model string, r ai.Route, wantModel string) error {
	if provider != "" {
		ok := false
		for _, p := range r.Providers {
			slug, _, _ := strings.Cut(p, "/")
			if strings.EqualFold(provider, slug) || strings.EqualFold(provider, p) {
				ok = true
				break
			}
		}
		if !ok {
			return &ai.Error{Class: ai.ClassPolicy, Message: fmt.Sprintf("served by provider %q, allowed %v", provider, r.Providers)}
		}
	}
	if model != "" && !ai.SameModel(model, wantModel) {
		return &ai.Error{Class: ai.ClassPolicy, Message: fmt.Sprintf("served by model %q, requested %q", model, wantModel)}
	}
	return nil
}

func (c *Client) post(ctx context.Context, path string, body any, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(buf))
	if err != nil {
		return &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(ctx, req, out)
}

// do sends an authorized request and decodes a successful response into out.
func (c *Client) do(ctx context.Context, req *http.Request, out any) error {
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	res, err := c.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ai.Error{Class: ai.ClassRetryable, Err: err}
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ai.Error{Class: ai.ClassRetryable, Status: res.StatusCode, Err: err}
	}
	if len(data) > maxResponseBytes {
		return &ai.Error{Class: ai.ClassBadResponse, Status: res.StatusCode, Message: "response too large"}
	}
	var e errorJSON
	_ = json.Unmarshal(data, &e) // an error body is optional
	if res.StatusCode != http.StatusOK || e.Error != nil {
		status := res.StatusCode
		msg := ""
		if e.Error != nil {
			msg = e.Error.Message
			if code, ok := e.Error.Code.(float64); ok && status == http.StatusOK {
				status = int(code) // an error reported inside a 200 response
			}
		}
		ae := &ai.Error{Class: classify(status), Status: status, RetryAfter: retryAfter(res.Header.Get("Retry-After"), time.Now()), Message: msg}
		// An HTTP 429 response with an error body is a rejection before any
		// model ran, which OpenRouter does not bill (the pilot's 38 rejected
		// attempts were absent from the provider's spend). An error reported
		// inside a 200 response, or a 429 without an error body, stays
		// uncertain.
		if res.StatusCode == http.StatusTooManyRequests && e.Error != nil {
			ae.NotBilled = "rate_limited"
		}
		return ae
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &ai.Error{Class: ai.ClassBadResponse, Status: res.StatusCode, Err: fmt.Errorf("decoding the response: %w", err)}
	}
	return nil
}

// classify maps an HTTP status to an error class.
func classify(status int) ai.Class {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ai.ClassAuth
	case status == http.StatusPaymentRequired:
		return ai.ClassCredits
	case status == http.StatusTooManyRequests:
		return ai.ClassRateLimited
	case status == http.StatusRequestTimeout || status >= 500:
		return ai.ClassRetryable
	default: // 400, 404 (no endpoint satisfies the routing), 413, 422, ...
		return ai.ClassInvalid
	}
}

// retryAfter parses a Retry-After header: seconds or an HTTP date.
func retryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// ErrNoKey is returned when a real provider is built without OPENROUTER_API_KEY.
var ErrNoKey = errors.New("AI_PROVIDER=openrouter needs OPENROUTER_API_KEY (only the ai-worker receives it)")

// ErrNotAuthorized is returned when a real provider is built without authorization.
var ErrNotAuthorized = errors.New("real model calls are not authorized (AI_EXTERNAL_CALLS)")

// NewProvider builds the provider selected by cfg.
func NewProvider(cfg ai.Config) (ai.Provider, error) {
	switch cfg.Provider {
	case "mock":
		return &ai.Mock{}, nil
	case "openrouter":
		if cfg.ExternalCalls != ai.ExternalCallsAuthorized {
			return nil, ErrNotAuthorized
		}
		if cfg.OpenRouterKey == "" {
			return nil, ErrNoKey
		}
		return New(cfg.OpenRouterURL, cfg.OpenRouterKey), nil
	}
	return nil, fmt.Errorf("unknown AI provider %q", cfg.Provider)
}

// KeyStatus is the spending state of the API key and the account, without
// anything that identifies them.
type KeyStatus struct {
	// LimitUSD is the key's spending limit (nil: no limit); UsageUSD what
	// the key has spent; RemainingUSD the limit minus the usage.
	LimitUSD, RemainingUSD *float64
	UsageUSD               float64
	// CreditsUSD and CreditsUsedUSD are the account's purchased and used
	// credits (nil when the endpoint is not available to this key).
	CreditsUSD, CreditsUsedUSD *float64
}

// Key reads the key's limit and usage (GET /key) and the account's credits
// (GET /credits). No model is called and nothing is sent but the key.
func (c *Client) Key(ctx context.Context) (KeyStatus, error) {
	var ks KeyStatus
	var key struct {
		Data struct {
			Limit          *float64 `json:"limit"`
			Usage          float64  `json:"usage"`
			LimitRemaining *float64 `json:"limit_remaining"`
		} `json:"data"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/key", nil)
	if err != nil {
		return ks, &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	if err := c.do(ctx, req, &key); err != nil {
		return ks, err
	}
	ks.LimitUSD, ks.UsageUSD, ks.RemainingUSD = key.Data.Limit, key.Data.Usage, key.Data.LimitRemaining
	var credits struct {
		Data struct {
			Total float64 `json:"total_credits"`
			Used  float64 `json:"total_usage"`
		} `json:"data"`
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/credits", nil)
	if err != nil {
		return ks, &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	if err := c.do(ctx, req, &credits); err == nil {
		ks.CreditsUSD, ks.CreditsUsedUSD = &credits.Data.Total, &credits.Data.Used
	}
	return ks, nil
}
