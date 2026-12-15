package ai

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFormatVectorValidates(t *testing.T) {
	got, err := FormatVector([]float32{1, -0.5, 0.25}, 3)
	if err != nil || got != "[1,-0.5,0.25]" {
		t.Errorf("FormatVector = %q, %v", got, err)
	}
	if _, err := FormatVector([]float32{1, 2}, 3); err == nil {
		t.Error("wrong dimensions accepted")
	}
	for _, bad := range []float32{float32(math.NaN()), float32(math.Inf(1))} {
		if _, err := FormatVector([]float32{0, bad, 0}, 3); err == nil {
			t.Errorf("non-finite value %v accepted", bad)
		}
	}
}

func TestRedactRemovesEmailAddresses(t *testing.T) {
	in := "Contact Jane <jane.doe+bips@example.org> or bob@mail.co.uk; not @handle or a@b."
	want := "Contact Jane <[email]> or [email]; not @handle or a@b."
	if got := Redact(in); got != want {
		t.Errorf("Redact = %q, want %q", got, want)
	}
}

func TestEstimateTokens(t *testing.T) {
	if EstimateTokens("") != 0 {
		t.Error("empty text has tokens")
	}
	short, long := EstimateTokens("Segregated witness"), EstimateTokens("Segregated witness moves signatures out of the transaction.")
	if short <= 0 || long <= short {
		t.Errorf("estimates %d, %d", short, long)
	}
	// Dense code: the character rule dominates.
	if got := EstimateTokens("0x00000000000000000000000000000000"); got != 9 {
		t.Errorf("code estimate %d, want 9", got)
	}
}

func cosine(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot // unit vectors
}

func TestMockEmbeddingsAreDeterministicAndLexical(t *testing.T) {
	m := &Mock{}
	resp, err := m.Embed(context.Background(), EmbedRequest{Model: "m", Dimensions: 64,
		Inputs: []string{"inclusion list FOCIL", "FOCIL inclusion lists proposal", "Schnorr signature aggregation"}})
	if err != nil || len(resp.Vectors) != 3 {
		t.Fatalf("Embed: %v, %d vectors", err, len(resp.Vectors))
	}
	again := MockVector("inclusion list FOCIL", 64)
	if cosine(resp.Vectors[0], again) < 0.9999 {
		t.Error("mock embedding is not deterministic")
	}
	if near, far := cosine(resp.Vectors[0], resp.Vectors[1]), cosine(resp.Vectors[0], resp.Vectors[2]); near <= far {
		t.Errorf("shared words %.3f not more similar than unrelated %.3f", near, far)
	}
	if resp.Usage.InputTokens == 0 || !resp.Usage.CostReported || resp.Usage.CostUSD != 0 {
		t.Errorf("usage %+v", resp.Usage)
	}
}

func TestErrorClasses(t *testing.T) {
	limited := fmt.Errorf("wrapped: %w", &Error{Class: ClassRateLimited, Status: 429, RetryAfter: 7 * time.Second})
	if ClassOf(limited) != ClassRateLimited || !ClassOf(limited).Retryable() || RetryAfterOf(limited) != 7*time.Second {
		t.Errorf("rate limited: %v %v", ClassOf(limited), RetryAfterOf(limited))
	}
	for _, c := range []Class{ClassAuth, ClassCredits, ClassBudget, ClassInvalid, ClassPolicy} {
		if c.Retryable() {
			t.Errorf("%s must not be retried", c)
		}
	}
	if ClassOf(errors.New("connection reset")) != ClassRetryable {
		t.Error("an unclassified error must be retryable (bounded by max attempts)")
	}
}

// TestEmbeddingSpacesIsolateProvidersAndSettings: mock and real vectors, and
// vectors of different models, routing or dimensions, never share a space,
// so retrieval and the cache can never compare or reuse them across.
func TestEmbeddingSpacesIsolateProvidersAndSettings(t *testing.T) {
	load := func(env map[string]string) Config {
		c, _ := LoadConfig(func(k string) string { return env[k] })
		return c
	}
	mock := load(nil)
	live := load(map[string]string{"AI_PROVIDER": "openrouter", "AI_EXTERNAL_CALLS": "authorized", "OPENROUTER_API_KEY": "k"})
	spaces := map[string]string{
		"mock":        mock.EmbeddingSpace(),
		"openrouter":  live.EmbeddingSpace(),
		"other dims":  load(map[string]string{"AI_EMBED_DIMS": "512"}).EmbeddingSpace(),
		"other model": load(map[string]string{"AI_EMBED_MODEL": "openai/text-embedding-3-large"}).EmbeddingSpace(),
		"other route": load(map[string]string{"AI_EMBED_PROVIDERS": "openai"}).EmbeddingSpace(),
	}
	seen := map[string]string{}
	for name, s := range spaces {
		if prev, ok := seen[s]; ok {
			t.Errorf("%s and %s share the space %q", name, prev, s)
		}
		seen[s] = name
	}
	if spaces["openrouter"] != "openrouter:openai/text-embedding-3-small@azure/d1536" {
		t.Errorf("real space %q", spaces["openrouter"])
	}
}

func TestChatParamsDefaultsAndOverrides(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := LoadConfig(env(nil))
	want := ChatParams{TokenLimitParam: MaxCompletionTokens, OmitTemperature: true}
	if err != nil || cfg.Extract.Params != want || cfg.Answer.Params != want {
		t.Fatalf("defaults %+v %+v %v", cfg.Extract.Params, cfg.Answer.Params, err)
	}
	// Another model must state its own parameters.
	if _, err := LoadConfig(env(map[string]string{"AI_ANSWER_MODEL": "openai/gpt-4o-mini"})); err == nil ||
		!strings.Contains(err.Error(), "AI_ANSWER_TOKEN_PARAM") {
		t.Errorf("unstated parameters accepted: %v", err)
	}
	cfg, err = LoadConfig(env(map[string]string{"AI_ANSWER_MODEL": "openai/gpt-4o-mini", "AI_ANSWER_TOKEN_PARAM": "max_completion_tokens",
		"AI_ANSWER_TEMPERATURE": "supported"}))
	if err != nil || cfg.Answer.Params != (ChatParams{TokenLimitParam: MaxCompletionTokens}) || cfg.Extract.Params != want {
		t.Errorf("override %+v %v", cfg.Answer.Params, err)
	}
	if _, err := LoadConfig(env(map[string]string{"AI_EXTRACT_TOKEN_PARAM": "max_output", "AI_EXTRACT_TEMPERATURE": "maybe"})); err == nil ||
		!strings.Contains(err.Error(), "AI_EXTRACT_TOKEN_PARAM") || !strings.Contains(err.Error(), "AI_EXTRACT_TEMPERATURE") {
		t.Errorf("bad values accepted: %v", err)
	}
}

func TestSameModelIsStrict(t *testing.T) {
	for _, tc := range []struct {
		got, want string
		same      bool
	}{
		{"openai/text-embedding-3-small", "openai/text-embedding-3-small", true},
		{"text-embedding-3-small", "openai/text-embedding-3-small", true}, // the first probe's embeddings response
		{"openai/gpt-6-luna-20260922", "openai/gpt-6-luna", true},         // dated snapshot
		{"gpt-6-luna-20260922", "openai/gpt-6-luna", true},
		{"openai/gpt-6-luna", "openai/gpt-6-luna", true},
		{"text-embedding-3-large", "openai/text-embedding-3-small", false},
		{"openai/gpt-6-luna-pro", "openai/gpt-6-luna", false}, // a longer name is another model
		{"openai/gpt-6-luna-pro-20260922", "openai/gpt-6-luna", false},
		{"openai/gpt-6-luna-2026", "openai/gpt-6-luna", false},
		{"other/text-embedding-3-small", "openai/text-embedding-3-small", false},
		{"small", "openai/text-embedding-3-small", false},
	} {
		if got := SameModel(tc.got, tc.want); got != tc.same {
			t.Errorf("SameModel(%q, %q) = %v", tc.got, tc.want, got)
		}
	}
}

func TestWithListPriceOnlyPricesUnpricedUsage(t *testing.T) {
	s := ModelSettings{PriceInPerMTok: 0.10, PriceOutPerMTok: 0.50}
	if u := (Usage{InputTokens: 831, OutputTokens: 12}).WithListPrice(s); u.CostReported || u.CostUSD < 0.0000890 || u.CostUSD > 0.0000892 {
		t.Errorf("unpriced %+v", u)
	}
	if u := (Usage{InputTokens: 831, OutputTokens: 12, CostUSD: 0.00005, CostReported: true}).WithListPrice(s); u.CostUSD != 0.00005 {
		t.Errorf("reported cost replaced: %+v", u)
	}
}

func TestBoundEmbeddingInput(t *testing.T) {
	if s, cut := BoundEmbeddingInput("short text", 100); cut || s != "short text" {
		t.Errorf("short input changed: %q", s)
	}
	in := strings.Repeat("0x6a09e667f3bcc908 ", 20) // 380 bytes
	s, cut := BoundEmbeddingInput(in, 50)           // at most 100 bytes
	if !cut || len(s) > 100 || !strings.HasPrefix(in, s) || strings.HasSuffix(s, " ") || len(s) < 50 {
		t.Errorf("bounded %q (%d bytes)", s, len(s))
	}
	s, _ = BoundEmbeddingInput(strings.Repeat("é", 100), 25) // no whitespace: cut at a rune boundary
	if len(s) > 50 || !utf8.ValidString(s) {
		t.Errorf("multi-byte input cut inside a rune: %q", s)
	}
}
