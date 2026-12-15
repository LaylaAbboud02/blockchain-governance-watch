package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// zdrEndpoint is one entry of OpenRouter's public ZDR endpoint list.
type zdrEndpoint struct {
	ModelID         string   `json:"model_id"`
	ProviderName    string   `json:"provider_name"`
	Tag             string   `json:"tag"`
	Status          int      `json:"status"`
	SafetyRetention bool     `json:"safety_retention"`
	SupportedParams []string `json:"supported_parameters"`
	Pricing         struct {
		Prompt     string `json:"prompt"`
		Completion string `json:"completion"`
	} `json:"pricing"`
}

// Eligibility is the result of checking the configured models against the
// current public ZDR list.
type Eligibility struct {
	Lines    []string // one line per model, for the operator
	Problems []string // empty when every model is eligible
}

// CheckEligibility fetches OpenRouter's public ZDR endpoint list (no key is
// sent) and verifies, for the embedding, extraction and answer models, that
// an allowed provider serves the model as a strict ZDR endpoint (no Safety
// Retention), that it is up, that its list price does not exceed the
// configured price cap, and, for chat models, that it accepts every
// parameter the application sends with require_parameters. Run it before
// every paid run: the list changes without notice.
func CheckEligibility(ctx context.Context, httpClient *http.Client, baseURL string, cfg ai.Config) (Eligibility, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/endpoints/zdr", nil)
	if err != nil {
		return Eligibility{}, err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return Eligibility{}, fmt.Errorf("fetching the ZDR endpoint list: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return Eligibility{}, fmt.Errorf("fetching the ZDR endpoint list: HTTP %d", res.StatusCode)
	}
	var list struct {
		Data []zdrEndpoint `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxResponseBytes)).Decode(&list); err != nil {
		return Eligibility{}, fmt.Errorf("decoding the ZDR endpoint list: %w", err)
	}
	if len(list.Data) == 0 {
		return Eligibility{}, fmt.Errorf("the ZDR endpoint list is empty")
	}
	var el Eligibility
	check := func(op string, s ai.ModelSettings, chat bool) {
		var found []zdrEndpoint
		for _, e := range list.Data {
			if e.ModelID == s.Model && endpointAllowed(e, s.Route) {
				found = append(found, e)
			}
		}
		if len(found) == 0 {
			el.Problems = append(el.Problems, fmt.Sprintf("%s: %s is not on the ZDR list for %v", op, s.Model, s.Route.Providers))
			return
		}
		for _, e := range found {
			var bad []string
			if e.SafetyRetention {
				bad = append(bad, "Safety Retention (not strict ZDR)")
			}
			if e.Status != 0 {
				bad = append(bad, fmt.Sprintf("status %d", e.Status))
			}
			in, out := perMTok(e.Pricing.Prompt), perMTok(e.Pricing.Completion)
			if in > s.PriceInPerMTok+1e-9 || (chat && out > s.PriceOutPerMTok+1e-9) {
				bad = append(bad, fmt.Sprintf("price $%.4f/$%.4f above the cap $%.4f/$%.4f", in, out, s.PriceInPerMTok, s.PriceOutPerMTok))
			}
			if chat {
				need := []string{"response_format", "structured_outputs", s.Params.TokenLimitParam}
				if s.Params.TokenLimitParam == "" {
					need[2] = ai.MaxTokens
				}
				if s.Reasoning != "" {
					need = append(need, "reasoning")
				}
				if !s.Params.OmitTemperature {
					need = append(need, "temperature")
				}
				for _, p := range need {
					if !slices.Contains(e.SupportedParams, p) {
						bad = append(bad, "does not accept "+p)
					}
				}
			}
			line := fmt.Sprintf("%s: %s via %s (%s): $%.4f in, $%.4f out per million tokens", op, s.Model, e.ProviderName, e.Tag, in, out)
			if len(bad) > 0 {
				el.Problems = append(el.Problems, line+": "+strings.Join(bad, "; "))
				line += " — NOT ELIGIBLE: " + strings.Join(bad, "; ")
			} else {
				line += " — strict ZDR, up, parameters accepted"
			}
			el.Lines = append(el.Lines, line)
		}
	}
	check("embed", cfg.Embed, false)
	check("extract", cfg.Extract, true)
	check("answer", cfg.Answer, true)
	return el, nil
}

func endpointAllowed(e zdrEndpoint, r ai.Route) bool {
	for _, p := range r.Providers {
		slug, _, _ := strings.Cut(p, "/")
		tagSlug, _, _ := strings.Cut(e.Tag, "/")
		if strings.EqualFold(e.Tag, p) || strings.EqualFold(tagSlug, slug) && !strings.Contains(p, "/") || strings.EqualFold(e.ProviderName, p) {
			return true
		}
	}
	return false
}

func perMTok(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 1e9 // unknown price: never under a cap
	}
	return f * 1e6
}
