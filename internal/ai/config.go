package ai

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ExternalCallsAuthorized is the only value of AI_EXTERNAL_CALLS that lets a
// real provider start. Real calls need the user's explicit authorization
// (D-92); the default provider is the mock.
const ExternalCallsAuthorized = "authorized"

// ModelSettings configures one operation's model (embedding, extraction or
// answers), separately from the others.
type ModelSettings struct {
	Model     string
	Route     Route
	Reasoning string
	// Prices in USD per million tokens, for estimates and reservations.
	PriceInPerMTok, PriceOutPerMTok float64
}

// Config holds the ai-worker and indexing settings (AI_* variables).
type Config struct {
	Provider       string // "mock" (default) or "openrouter"
	ExternalCalls  string // must be "authorized" for openrouter
	OpenRouterKey  string
	OpenRouterURL  string
	Embed          ModelSettings
	EmbedDims      int
	EmbedBatch     int // inputs per embedding request
	EmbedMaxTokens int // the embedding model's input limit, in tokens
	Extract        ModelSettings
	Answer         ModelSettings
	BudgetUSD      float64

	IndexConcurrency  int
	QueryConcurrency  int
	MaxAttempts       int
	RetryBaseDelay    time.Duration
	ReconcileInterval time.Duration
	StaleAfter        time.Duration
}

// LoadConfig reads the AI settings. The defaults are the approved
// provisional models and strict-ZDR routing (Azure only).
func LoadConfig(getenv func(string) string) (Config, error) {
	var errs []error
	str := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	num := func(key string, def float64) float64 {
		v := getenv(key)
		if v == "" {
			return def
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			errs = append(errs, fmt.Errorf("%s: not a non-negative number: %q", key, v))
		}
		return f
	}
	integer := func(key string, def int) int {
		v := getenv(key)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s: not a positive integer: %q", key, v))
		}
		return n
	}
	dur := func(key string, def time.Duration) time.Duration {
		v := getenv(key)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: not a positive duration: %q", key, v))
		}
		return d
	}
	providers := func(key, def string) []string {
		var out []string
		for _, p := range strings.Split(str(key, def), ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	model := func(prefix, defModel, defReasoning string, in, out float64) ModelSettings {
		s := ModelSettings{
			Model:           str(prefix+"_MODEL", defModel),
			Route:           Route{Providers: providers(prefix+"_PROVIDERS", "azure")},
			Reasoning:       str(prefix+"_REASONING", defReasoning),
			PriceInPerMTok:  num(prefix+"_PRICE_IN", in),
			PriceOutPerMTok: num(prefix+"_PRICE_OUT", out),
		}
		s.Route.MaxPromptPerMTok, s.Route.MaxCompletionPerMTok = s.PriceInPerMTok, s.PriceOutPerMTok
		return s
	}
	c := Config{
		Provider:       str("AI_PROVIDER", "mock"),
		ExternalCalls:  getenv("AI_EXTERNAL_CALLS"),
		OpenRouterKey:  getenv("OPENROUTER_API_KEY"),
		OpenRouterURL:  str("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
		Embed:          model("AI_EMBED", "openai/text-embedding-3-small", "", 0.02, 0),
		EmbedDims:      integer("AI_EMBED_DIMS", 1536),
		EmbedBatch:     integer("AI_EMBED_BATCH", 64),
		EmbedMaxTokens: integer("AI_EMBED_MAX_TOKENS", 8191),
		Extract:        model("AI_EXTRACT", "openai/gpt-6-luna", "none", 0.10, 0.50),
		Answer:         model("AI_ANSWER", "openai/gpt-6-luna", "low", 0.10, 0.50),
		BudgetUSD:      num("AI_BUDGET_USD", 10),

		IndexConcurrency:  integer("AI_INDEX_CONCURRENCY", 2),
		QueryConcurrency:  integer("AI_QUERY_CONCURRENCY", 2),
		MaxAttempts:       integer("AI_MAX_ATTEMPTS", 4),
		RetryBaseDelay:    dur("AI_RETRY_BASE_DELAY", 5*time.Second),
		ReconcileInterval: dur("AI_RECONCILE_INTERVAL", 5*time.Second),
		StaleAfter:        dur("AI_STALE_AFTER", 10*time.Minute),
	}
	switch c.Provider {
	case "mock":
	case "openrouter":
		if c.ExternalCalls != ExternalCallsAuthorized {
			errs = append(errs, errors.New("AI_PROVIDER=openrouter needs AI_EXTERNAL_CALLS=authorized: real model calls require explicit authorization"))
		}
		if c.OpenRouterKey == "" {
			errs = append(errs, errors.New("AI_PROVIDER=openrouter needs OPENROUTER_API_KEY"))
		}
		for _, m := range []ModelSettings{c.Embed, c.Extract, c.Answer} {
			if len(m.Route.Providers) == 0 {
				errs = append(errs, fmt.Errorf("%s: strict routing needs at least one allowed provider", m.Model))
			}
		}
	default:
		errs = append(errs, fmt.Errorf("AI_PROVIDER: unknown provider %q (mock or openrouter)", c.Provider))
	}
	return c, errors.Join(errs...)
}

// EmbeddingSpace names everything that changes a vector: the provider
// implementation, model, routing and dimensions. Vectors are compared only
// within one space, and the cache is keyed by it (D-95).
func (c Config) EmbeddingSpace() string {
	return fmt.Sprintf("%s:%s@%s/d%d", c.Provider, c.Embed.Model, strings.Join(c.Embed.Route.Providers, "+"), c.EmbedDims)
}

// CostUSD estimates the cost of tokens at s's prices.
func (s ModelSettings) CostUSD(in, out int) float64 {
	return (float64(in)*s.PriceInPerMTok + float64(out)*s.PriceOutPerMTok) / 1e6
}
