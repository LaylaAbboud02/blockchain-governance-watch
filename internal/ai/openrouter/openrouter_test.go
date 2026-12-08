package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

var azure = ai.Route{Providers: []string{"azure"}, MaxPromptPerMTok: 0.02}

// fake is a local stand-in for OpenRouter: it records the last request body
// and answers with status and body.
func fake(t *testing.T, status int, body string, header map[string]string) (*Client, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization header %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("request body: %v", err)
		}
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "test-key"), &got
}

func TestEmbedSendsStrictRoutingAndValidatesVectors(t *testing.T) {
	c, got := fake(t, 200, `{"model":"openai/text-embedding-3-small","provider":"Azure",
		"data":[{"index":1,"embedding":[0,1,0]},{"index":0,"embedding":[1,0,0]}],
		"usage":{"prompt_tokens":12,"cost":0.00000024}}`, nil)
	resp, err := c.Embed(context.Background(), ai.EmbedRequest{Model: "openai/text-embedding-3-small", Route: azure,
		Inputs: []string{"a", "b"}, Dimensions: 3})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Vectors[0][0] != 1 || resp.Vectors[1][1] != 1 {
		t.Errorf("vectors not in input order: %v", resp.Vectors)
	}
	if resp.Usage.InputTokens != 12 || !resp.Usage.CostReported || resp.Usage.CostUSD != 0.00000024 {
		t.Errorf("usage %+v", resp.Usage)
	}
	p := (*got)["provider"].(map[string]any)
	if p["allow_fallbacks"] != false || p["require_parameters"] != true || p["data_collection"] != "deny" || p["zdr"] != true {
		t.Errorf("routing %v", p)
	}
	if only := p["only"].([]any); len(only) != 1 || only[0] != "azure" {
		t.Errorf("only %v", only)
	}
	if mp := p["max_price"].(map[string]any); mp["prompt"] != 0.02 {
		t.Errorf("max_price %v", mp)
	}
	if _, ok := (*got)["dimensions"]; ok {
		t.Error("dimensions sent although not requested")
	}
	if _, ok := (*got)["models"]; ok {
		t.Error("a model fallback list must never be sent")
	}
}

func TestEmbedRejectsBadResponses(t *testing.T) {
	cases := map[string]struct {
		body string
		want ai.Class
	}{
		"wrong dimensions": {`{"provider":"Azure","data":[{"index":0,"embedding":[1,0]}]}`, ai.ClassBadResponse},
		"missing vector":   {`{"provider":"Azure","data":[]}`, ai.ClassBadResponse},
		"other provider":   {`{"provider":"OpenAI","data":[{"index":0,"embedding":[1,0,0]}]}`, ai.ClassPolicy},
		"other model":      {`{"provider":"Azure","model":"openai/text-embedding-3-large","data":[{"index":0,"embedding":[1,0,0]}]}`, ai.ClassPolicy},
		"undecodable":      {`{"data":`, ai.ClassBadResponse},
		"error inside 200": {`{"error":{"code":402,"message":"Insufficient credits"}}`, ai.ClassCredits},
		"repeated index":   {`{"provider":"Azure","data":[{"index":0,"embedding":[1,0,0]},{"index":0,"embedding":[1,0,0]}]}`, ai.ClassBadResponse},
	}
	for name, tc := range cases {
		c, _ := fake(t, 200, tc.body, nil)
		inputs := []string{"a"}
		if name == "repeated index" {
			inputs = []string{"a", "b"}
		}
		_, err := c.Embed(context.Background(), ai.EmbedRequest{Model: "openai/text-embedding-3-small", Route: azure, Inputs: inputs, Dimensions: 3})
		if ai.ClassOf(err) != tc.want {
			t.Errorf("%s: %v, want class %s", name, err, tc.want)
		}
	}
}

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		status    int
		header    map[string]string
		want      ai.Class
		wantAfter time.Duration
	}{
		{401, nil, ai.ClassAuth, 0},
		{402, nil, ai.ClassCredits, 0},
		{400, nil, ai.ClassInvalid, 0},
		{404, nil, ai.ClassInvalid, 0}, // no endpoint satisfies the strict routing
		{429, map[string]string{"Retry-After": "17"}, ai.ClassRateLimited, 17 * time.Second},
		{502, nil, ai.ClassRetryable, 0},
		{503, map[string]string{"Retry-After": "3"}, ai.ClassRetryable, 3 * time.Second},
	}
	for _, tc := range cases {
		c, _ := fake(t, tc.status, `{"error":{"code":0,"message":"x"}}`, tc.header)
		_, err := c.Chat(context.Background(), ai.ChatRequest{Model: "openai/gpt-6-luna", Route: azure})
		var e *ai.Error
		if !errors.As(err, &e) || e.Class != tc.want || e.Status != tc.status || e.RetryAfter != tc.wantAfter {
			t.Errorf("HTTP %d: %v, want %s after %v", tc.status, err, tc.want, tc.wantAfter)
		}
	}
}

// Only an HTTP 429 error response is certainly unbilled; a 429 reported
// inside a 200 response, a 429 without an error body and a 5xx stay
// uncertain (the ledger keeps their estimate).
func TestUnbilledOnlyForConfirmedRateLimitRejections(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   bool
	}{
		{429, `{"error":{"code":429,"message":"Rate limit exceeded: limit_rpm/openai/gpt-6-luna"}}`, true},
		{429, ``, false},
		{200, `{"error":{"code":429,"message":"rate limited mid-stream"}}`, false},
		{502, `{"error":{"code":502,"message":"upstream"}}`, false},
	}
	for _, tc := range cases {
		c, _ := fake(t, tc.status, tc.body, nil)
		_, err := c.Chat(context.Background(), ai.ChatRequest{Model: "openai/gpt-6-luna", Route: azure})
		reason, got := ai.Unbilled(err)
		if err == nil || got != tc.want || (got && reason != "rate_limited") {
			t.Errorf("HTTP %d %s: unbilled %v %q (%v)", tc.status, tc.body, got, reason, err)
		}
	}
}

func TestChatSendsSchemaAndReasoning(t *testing.T) {
	c, got := fake(t, 200, `{"model":"openai/gpt-6-luna","provider":"Azure","choices":[{"message":{"content":"{\"answer\":\"x\"}"},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":100,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":5},"cost":0.00002}}`, nil)
	temp := 0.0
	resp, err := c.Chat(context.Background(), ai.ChatRequest{Model: "openai/gpt-6-luna", Route: azure, Reasoning: "none",
		Messages: []ai.Message{{Role: "user", Content: "q"}}, Temperature: &temp,
		Schema: &ai.JSONSchema{Name: "answer", Schema: json.RawMessage(`{"type":"object"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"answer":"x"}` || resp.Usage.ReasoningTokens != 5 || resp.Usage.OutputTokens != 20 {
		t.Errorf("response %+v", resp)
	}
	rf := (*got)["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["strict"] != true || js["name"] != "answer" {
		t.Errorf("response_format %v", rf)
	}
	if r := (*got)["reasoning"].(map[string]any); r["effort"] != "none" {
		t.Errorf("reasoning %v", r)
	}
}

func TestRetryAfterDate(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if got := retryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now); got != 90*time.Second {
		t.Errorf("date Retry-After: %v", got)
	}
	if retryAfter("soon", now) != 0 {
		t.Error("garbage Retry-After")
	}
}

func TestProviderNeedsAuthorization(t *testing.T) {
	cfg, err := ai.LoadConfig(func(k string) string {
		return map[string]string{"AI_PROVIDER": "openrouter", "OPENROUTER_API_KEY": "k"}[k]
	})
	if err == nil {
		t.Fatal("openrouter accepted without AI_EXTERNAL_CALLS=authorized")
	}
	if _, err := NewProvider(cfg); !errors.Is(err, ErrNotAuthorized) {
		t.Errorf("NewProvider: %v", err)
	}
	cfg, err = ai.LoadConfig(func(string) string { return "" })
	if err != nil || cfg.Provider != "mock" || cfg.EmbeddingSpace() != "mock:openai/text-embedding-3-small@azure/d1536" {
		t.Errorf("default config %v, %v", cfg.EmbeddingSpace(), err)
	}
	if cfg.Answer.Route.MaxCompletionPerMTok != 0.5 || cfg.Extract.Reasoning != "none" || cfg.Answer.Reasoning != "low" {
		t.Errorf("model defaults %+v %+v", cfg.Answer, cfg.Extract)
	}
}

// rawFake records the exact request body bytes.
func rawFake(t *testing.T, body string) (*Client, *string) {
	t.Helper()
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		got = string(b)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "test-key"), &got
}

// TestSerializedRequestBodies pins the exact bytes sent for the approved
// models (default configuration) and for an alternative model that states
// its own parameters.
func TestSerializedRequestBodies(t *testing.T) {
	cfg, err := ai.LoadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	const routing = `"provider":{"only":["azure"],"allow_fallbacks":false,"require_parameters":true,"data_collection":"deny","zdr":true,"max_price":{"prompt":0.1,"completion":0.5}}`
	chatOK := `{"model":"openai/gpt-6-luna","provider":"Azure","choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
	temp := 0.0
	schema := &ai.JSONSchema{Name: "graph_edges", Schema: json.RawMessage(`{"type":"object"}`)}
	msgs := []ai.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}}
	cases := []struct {
		name string
		req  ai.ChatRequest
		want string
	}{
		{"extraction (GPT-6 Luna, reasoning none, strict schema)",
			ai.ChatRequest{Model: cfg.Extract.Model, Route: cfg.Extract.Route, Params: cfg.Extract.Params, Messages: msgs, Schema: schema,
				Reasoning: cfg.Extract.Reasoning, MaxTokens: 800, Temperature: &temp},
			`{"max_completion_tokens":800,"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"model":"openai/gpt-6-luna",` + routing +
				`,"reasoning":{"effort":"none"},"response_format":{"json_schema":{"name":"graph_edges","schema":{"type":"object"},"strict":true},"type":"json_schema"},"usage":{"include":true}}`},
		{"answer (GPT-6 Luna, reasoning low)",
			ai.ChatRequest{Model: cfg.Answer.Model, Route: cfg.Answer.Route, Params: cfg.Answer.Params, Messages: msgs, Schema: schema,
				Reasoning: cfg.Answer.Reasoning, MaxTokens: 1200, Temperature: &temp},
			`{"max_completion_tokens":1200,"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"model":"openai/gpt-6-luna",` + routing +
				`,"reasoning":{"effort":"low"},"response_format":{"json_schema":{"name":"graph_edges","schema":{"type":"object"},"strict":true},"type":"json_schema"},"usage":{"include":true}}`},
		{"alternative model with max_tokens and temperature",
			ai.ChatRequest{Model: "openai/gpt-6-luna", Route: cfg.Answer.Route, Params: ai.ChatParams{TokenLimitParam: ai.MaxTokens}, Messages: msgs,
				MaxTokens: 50, Temperature: &temp},
			`{"max_tokens":50,"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"model":"openai/gpt-6-luna",` + routing +
				`,"temperature":0,"usage":{"include":true}}`},
	}
	for _, tc := range cases {
		c, got := rawFake(t, chatOK)
		if _, err := c.Chat(context.Background(), tc.req); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if *got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, *got, tc.want)
		}
	}

	c, got := rawFake(t, `{"model":"openai/text-embedding-3-small","provider":"Azure","data":[{"index":0,"embedding":[1,0,0]}],"usage":{"prompt_tokens":1}}`)
	if _, err := c.Embed(context.Background(), ai.EmbedRequest{Model: cfg.Embed.Model, Route: cfg.Embed.Route, Inputs: []string{"synthetic"}, Dimensions: 3}); err != nil {
		t.Fatal(err)
	}
	if want := `{"encoding_format":"float","input":["synthetic"],"model":"openai/text-embedding-3-small",` +
		`"provider":{"only":["azure"],"allow_fallbacks":false,"require_parameters":true,"data_collection":"deny","zdr":true,"max_price":{"prompt":0.02}}}`; *got != want {
		t.Errorf("embedding:\n got %s\nwant %s", *got, want)
	}
}

func TestCheckEligibilityAgainstTheSavedZDRList(t *testing.T) {
	data, err := os.ReadFile("testdata/zdr-2026-12-06.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/endpoints/zdr" || r.Header.Get("Authorization") != "" {
			t.Errorf("request %s with Authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	load := func(env map[string]string) ai.Config {
		cfg, err := ai.LoadConfig(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	el, err := CheckEligibility(context.Background(), srv.Client(), srv.URL, load(nil))
	if err != nil || len(el.Problems) != 0 || len(el.Lines) != 3 {
		t.Fatalf("approved models: %v %+v", err, el)
	}
	for env, want := range map[string]string{
		"AI_ANSWER_TEMPERATURE=supported":              "does not accept temperature",
		"AI_EXTRACT_TOKEN_PARAM=max_tokens":            "does not accept max_tokens",
		"AI_EXTRACT_PRICE_OUT=0.4":                     "above the cap",
		"AI_ANSWER_PROVIDERS=openai":                   "Safety Retention",
		"AI_EMBED_MODEL=openai/text-embedding-3-large": "not on the ZDR list",
	} {
		k, v, _ := strings.Cut(env, "=")
		el, err := CheckEligibility(context.Background(), srv.Client(), srv.URL, load(map[string]string{k: v}))
		if err != nil || !strings.Contains(strings.Join(el.Problems, "\n"), want) {
			t.Errorf("%s: %v %+v", env, err, el.Problems)
		}
	}
}

// TestFirstProbeModelNames replays the first real probe's response model
// names: an unprefixed embedding model is the requested one; another model
// is rejected, but the rejection keeps the billed usage and evidence.
func TestFirstProbeModelNames(t *testing.T) {
	emb := func(model string) (ai.EmbedResponse, error) {
		c, _ := fake(t, 200, `{"id":"gen-emb-1","model":"`+model+`","data":[{"index":0,"embedding":[1,0,0]}],"usage":{"prompt_tokens":30,"cost":0.0000006}}`, nil)
		return c.Embed(context.Background(), ai.EmbedRequest{Model: "openai/text-embedding-3-small", Route: azure, Inputs: []string{"x"}, Dimensions: 3})
	}
	if resp, err := emb("text-embedding-3-small"); err != nil || resp.ID != "gen-emb-1" {
		t.Errorf("unprefixed model: %v %+v", err, resp)
	}
	_, err := emb("text-embedding-3-large")
	b, ok := ai.BilledOf(err)
	if ai.ClassOf(err) != ai.ClassPolicy || !ok || b.GenerationID != "gen-emb-1" || b.Model != "text-embedding-3-large" ||
		b.Usage.InputTokens != 30 || !b.Usage.CostReported || b.Usage.CostUSD != 0.0000006 || ai.UsageOf(err) != b.Usage {
		t.Errorf("rejected response: %v %+v", err, b)
	}
	chat := func(model string) error {
		c, _ := fake(t, 200, `{"id":"gen-chat-1","model":"`+model+`","choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":831,"completion_tokens":12,"cost":0.0000891}}`, nil)
		_, err := c.Chat(context.Background(), ai.ChatRequest{Model: "openai/gpt-6-luna", Route: azure})
		return err
	}
	if err := chat("openai/gpt-6-luna-20260922"); err != nil {
		t.Errorf("dated snapshot: %v", err)
	}
	err = chat("openai/gpt-6-luna-pro")
	if b, ok := ai.BilledOf(err); ai.ClassOf(err) != ai.ClassPolicy || !ok || b.Usage.InputTokens != 831 || b.Usage.CostUSD != 0.0000891 {
		t.Errorf("another model accepted or evidence lost: %v %+v", err, b)
	}
}

// aictl loads the real provider's settings without the key; only building a
// model client needs it.
func TestOnlyTheModelClientNeedsTheKey(t *testing.T) {
	env := map[string]string{"AI_PROVIDER": "openrouter", "AI_EXTERNAL_CALLS": "authorized"}
	cfg, err := ai.LoadConfig(func(k string) string { return env[k] })
	if err != nil || cfg.Provider != "openrouter" {
		t.Fatalf("settings without the key: %v", err)
	}
	if _, err := NewProvider(cfg); !errors.Is(err, ErrNoKey) {
		t.Errorf("model client without the key: %v", err)
	}
	cfg.OpenRouterKey = "k"
	if p, err := NewProvider(cfg); err != nil || p.Name() != "openrouter" {
		t.Errorf("model client with the key: %v", err)
	}
}

func TestKeyStatusReadsLimitUsageAndCredits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/key":
			_, _ = io.WriteString(w, `{"data":{"label":"secret-label","limit":5,"usage":0.3,"limit_remaining":4.7}}`)
		case "/credits":
			_, _ = io.WriteString(w, `{"data":{"total_credits":10,"total_usage":0.5}}`)
		}
	}))
	defer srv.Close()
	ks, err := New(srv.URL, "k").Key(context.Background())
	if err != nil || ks.LimitUSD == nil || *ks.LimitUSD != 5 || *ks.RemainingUSD != 4.7 || ks.UsageUSD != 0.3 || *ks.CreditsUSD != 10 || *ks.CreditsUsedUSD != 0.5 {
		t.Fatalf("%+v %v", ks, err)
	}
}
