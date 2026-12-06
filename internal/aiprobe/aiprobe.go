// Package aiprobe is the synthetic endpoint verification (pilot step 1):
// a few invented requests, never corpus text, sent through the application's
// own client and request builders, then checked against OpenRouter's
// generation records (who served each request, any other provider attempted,
// model, API type, tokens and actual cost). It runs in the ai-worker, the
// only service that holds the OpenRouter key (D-91):
//
//	aiworker probe                          # dry run: the exact request bodies, no call
//	aiworker probe -execute -max-usd 0.01   # needs AI_PROVIDER=openrouter, AI_EXTERNAL_CALLS=authorized
package aiprobe

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai/openrouter"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/rag"
)

// The probe's inputs are invented: no corpus text is ever sent.
var (
	probeEmbedInputs = []string{
		"Synthetic endpoint check one: the quick brown fox jumps over the lazy dog.",
		"Synthetic endpoint check two: a different invented sentence about nothing in the corpus.",
	}
	probeChunk = extract.Chunk{Site: "forkcast", URL: "https://example.invalid/synthetic-call/0", Title: "Synthetic probe call #0",
		HeadingPath: []string{"Decisions"}, Provenance: "editorial_ai",
		Evidence: "Decisions\nEIP-9999 moved to SFI for Testfork\nThe invented EIP-9998 was mentioned briefly."}
	probeQuestion = "What is the synthetic probe value?"
	probeHits     = []rag.Hit{{ChunkID: 1, VersionID: 1, URL: "https://example.invalid/synthetic-probe", Site: "bips",
		Title: "Synthetic probe document", Kind: "content", Provenance: "spec_text", Evidence: "The synthetic probe value is 42.",
		Snippet: "The synthetic probe value is 42.", Tokens: 10}}
)

// generationLookupDelay spaces generation lookups (OpenRouter records a
// generation shortly after the response); tests shorten it.
var generationLookupDelay = 2 * time.Second

const generationLookupAttempts = 10

// spender is the part of the budget ledger the probe uses.
type spender interface {
	Reserve(ctx context.Context, jobID int64, operation, provider, model string, estimateUSD float64) (aijobs.Reservation, error)
	Settle(ctx context.Context, r aijobs.Reservation, u ai.Usage, requests int) error
}

// probeStep is one synthetic request of the probe.
type probeStep struct {
	name, operation, apiType string
	settings                 ai.ModelSettings
	estimateUSD              float64
	embed                    *ai.EmbedRequest
	chat                     *ai.ChatRequest
}

func probeSteps(cfg ai.Config, names []string) ([]probeStep, error) {
	var steps []probeStep
	for _, n := range names {
		switch n {
		case "embed":
			in := 0
			for _, s := range probeEmbedInputs {
				in += ai.EstimateTokens(s)
			}
			req := ai.EmbedRequest{Model: cfg.Embed.Model, Route: cfg.Embed.Route, Inputs: probeEmbedInputs, Dimensions: cfg.EmbedDims}
			steps = append(steps, probeStep{name: n, operation: "embed", apiType: "embeddings", settings: cfg.Embed,
				estimateUSD: cfg.Embed.CostUSD(in*2, 0), embed: &req})
		case "extract":
			req := extract.Request(cfg, extract.BuildMessages(probeChunk))
			steps = append(steps, probeStep{name: n, operation: "extract", apiType: "completions", settings: cfg.Extract,
				estimateUSD: cfg.Extract.CostUSD(chatTokens(req)*5/4, req.MaxTokens), chat: &req})
		case "answer":
			req := rag.AnswerRequest(cfg, rag.BuildMessages(probeQuestion, probeHits))
			steps = append(steps, probeStep{name: n, operation: "answer", apiType: "completions", settings: cfg.Answer,
				estimateUSD: cfg.Answer.CostUSD(chatTokens(req)*5/4, req.MaxTokens), chat: &req})
		default:
			return nil, fmt.Errorf("unknown probe step %q (embed, extract, answer)", n)
		}
	}
	return steps, nil
}

func chatTokens(req ai.ChatRequest) int {
	n := 0
	for _, m := range req.Messages {
		n += ai.EstimateTokens(m.Content)
	}
	return n
}

// Command runs "aiworker probe" with its arguments.
func Command(ctx context.Context, args []string, out io.Writer, pool *pgxpool.Pool, aiCfg ai.Config) error {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	stepsFlag := fs.String("steps", "embed,extract,answer", "synthetic requests to send")
	execute := fs.Bool("execute", false, "send the requests (default: print them)")
	maxUSD := fs.Float64("max-usd", 0, "with -execute: the most the probe may cost")
	eligibility := fs.Bool("eligibility", false, "only check the configured models against the public ZDR list (no key, no cost)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *eligibility {
		return Eligible(ctx, out, aiCfg)
	}
	steps, err := probeSteps(aiCfg, strings.Split(*stepsFlag, ","))
	if err != nil {
		return err
	}
	if !*execute {
		return probeDryRun(out, steps)
	}
	if aiCfg.Provider != "openrouter" {
		return errors.New("-execute needs AI_PROVIDER=openrouter and AI_EXTERNAL_CALLS=authorized")
	}
	total := 0.0
	for _, s := range steps {
		total += s.estimateUSD
	}
	if *maxUSD <= 0 || total > *maxUSD {
		return fmt.Errorf("-execute needs -max-usd of at least the estimate $%.6f", total)
	}
	if err := Eligible(ctx, out, aiCfg); err != nil {
		return err
	}
	client := openrouter.New(aiCfg.OpenRouterURL, aiCfg.OpenRouterKey)
	ok, err := runProbe(ctx, out, client, aijobs.NewLedger(pool, aiCfg.BudgetUSD), steps)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the probe found problems: do not proceed")
	}
	return nil
}

// Eligible checks the configured models against OpenRouter's current public
// ZDR list and fails closed. Every paid run calls it first.
func Eligible(ctx context.Context, out io.Writer, cfg ai.Config) error {
	el, err := openrouter.CheckEligibility(ctx, &http.Client{Timeout: 30 * time.Second}, cfg.OpenRouterURL, cfg)
	if err != nil {
		return fmt.Errorf("endpoint eligibility could not be verified: %w", err)
	}
	if err := write(out, "Endpoint eligibility (public ZDR list, checked now):\n  "+strings.Join(el.Lines, "\n  ")+"\n"); err != nil {
		return err
	}
	if len(el.Problems) > 0 {
		return fmt.Errorf("not eligible, nothing was sent:\n  %s", strings.Join(el.Problems, "\n  "))
	}
	return nil
}

func probeDryRun(out io.Writer, steps []probeStep) error {
	var b strings.Builder
	b.WriteString("Dry run: the exact request bodies the probe would send (synthetic inputs only; the key is sent only as a header).\n")
	for _, s := range steps {
		var body map[string]any
		var err error
		path := "/chat/completions"
		if s.embed != nil {
			path = "/embeddings"
			body, err = (&openrouter.Client{}).EmbedBody(*s.embed)
		} else {
			body, err = openrouter.ChatBody(*s.chat)
		}
		if err != nil {
			return err
		}
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "\n== %s: POST %s (estimate at most $%.6f)\n%s\n", s.name, path, s.estimateUSD, data)
	}
	return write(out, b.String())
}

// probeCheck is one verified property.
type probeCheck struct {
	step, check, detail string
	pass                bool
}

// runProbe sends each step, records its cost in the ledger, validates the
// response with the application's own validators and verifies OpenRouter's
// generation record: who served it, any other provider attempted, model,
// API type, tokens and cost.
func runProbe(ctx context.Context, out io.Writer, client *openrouter.Client, ledger spender, steps []probeStep) (bool, error) {
	var checks []probeCheck
	add := func(step, check string, pass bool, format string, a ...any) {
		checks = append(checks, probeCheck{step: step, check: check, pass: pass, detail: fmt.Sprintf(format, a...)})
	}
	for _, s := range steps {
		r, err := ledger.Reserve(ctx, 0, s.operation, client.Name(), s.settings.Model, s.estimateUSD)
		if err != nil {
			return false, err
		}
		var id, provider, model string
		var usage ai.Usage
		var callErr error
		if s.embed != nil {
			var resp ai.EmbedResponse
			resp, callErr = client.Embed(ctx, *s.embed)
			if callErr == nil {
				id, provider, model, usage = resp.ID, resp.Provider, resp.Model, resp.Usage
				dims, distinct := true, len(resp.Vectors) == 2 && !slices.Equal(resp.Vectors[0], resp.Vectors[1])
				norms := make([]string, len(resp.Vectors))
				for i, v := range resp.Vectors {
					dims = dims && len(v) == s.embed.Dimensions
					sq := 0.0
					for _, x := range v {
						sq += float64(x) * float64(x)
					}
					norms[i] = fmt.Sprintf("%.4f", math.Sqrt(sq))
				}
				got := 0
				if len(resp.Vectors) > 0 {
					got = len(resp.Vectors[0])
				}
				add(s.name, "vectors", dims && distinct, "%d vectors of %d dimensions (want %d), distinct %v, L2 norms %s",
					len(resp.Vectors), got, s.embed.Dimensions, distinct, strings.Join(norms, ", "))
			}
		} else {
			var resp ai.ChatResponse
			resp, callErr = client.Chat(ctx, *s.chat)
			if callErr == nil {
				id, provider, model, usage = resp.ID, resp.Provider, resp.Model, resp.Usage
				var verr error
				if s.operation == "extract" {
					var res extract.Result
					if res, verr = extract.Validate(resp.Content, probeChunk, "forkcast:probe/0"); verr == nil {
						add(s.name, "structured output", true, "valid for the extraction schema: %d edges accepted, %d rejected", len(res.Edges), len(res.Rejected))
					}
				} else if _, verr = rag.Validate(resp.Content, probeQuestion, probeHits); verr == nil {
					add(s.name, "structured output", true, "valid for the answer schema")
				}
				if verr != nil {
					add(s.name, "structured output", false, "%v", verr)
				}
				add(s.name, "finish reason", resp.FinishReason == "stop", "%q; reasoning tokens %d", resp.FinishReason, usage.ReasoningTokens)
			}
		}
		if err := ledger.Settle(context.WithoutCancel(ctx), r, usage, 1); err != nil {
			return false, err
		}
		if callErr != nil {
			add(s.name, "request", false, "%v", callErr)
			continue
		}
		add(s.name, "response provider", provider == "" || allowed(provider, s.settings.Route), "%q (empty: verified from the generation record)", provider)
		add(s.name, "response model", strings.HasPrefix(model, s.settings.Model), "%q", model)
		add(s.name, "usage", usage.InputTokens > 0 && usage.CostReported, "input %d, output %d, reasoning %d tokens; cost $%.8f reported %v",
			usage.InputTokens, usage.OutputTokens, usage.ReasoningTokens, usage.CostUSD, usage.CostReported)
		if id == "" {
			add(s.name, "generation record", false, "the response has no generation ID")
			continue
		}
		g, err := lookupGeneration(ctx, client, id)
		if err != nil {
			add(s.name, "generation record", false, "%s: %v", id, err)
			continue
		}
		others := []string{}
		for _, pr := range g.ProviderResponses {
			if !allowed(pr.ProviderName, s.settings.Route) {
				others = append(others, pr.ProviderName)
			}
		}
		add(s.name, "served by", allowed(g.ProviderName, s.settings.Route) && len(others) == 0,
			"%q (allowed %v); %d provider attempts, outside the allow-list: %v", g.ProviderName, s.settings.Route.Providers, len(g.ProviderResponses), others)
		add(s.name, "generation model and type", strings.HasPrefix(g.Model, s.settings.Model) && g.APIType == s.apiType && !g.IsBYOK,
			"model %q, api_type %q (want %q), byok %v", g.Model, g.APIType, s.apiType, g.IsBYOK)
		maxCost := s.settings.CostUSD(g.TokensPrompt, g.TokensCompletion) + 1e-9
		add(s.name, "actual cost", g.TotalCost <= maxCost && (!usage.CostReported || math.Abs(g.TotalCost-usage.CostUSD) < 1e-7),
			"$%.8f (at most $%.8f at the configured prices; response reported $%.8f); tokens %d in, %d out",
			g.TotalCost, maxCost, usage.CostUSD, g.TokensPrompt, g.TokensCompletion)
	}
	var b strings.Builder
	ok := true
	for _, c := range checks {
		mark := "PASS"
		if !c.pass {
			mark, ok = "FAIL", false
		}
		fmt.Fprintf(&b, "%s  %-8s %-26s %s\n", mark, c.step, c.check, c.detail)
	}
	return ok, write(out, b.String())
}

func lookupGeneration(ctx context.Context, client *openrouter.Client, id string) (openrouter.Generation, error) {
	var last error
	for range generationLookupAttempts {
		g, err := client.Generation(ctx, id)
		if err == nil && g.ProviderName != "" {
			return g, nil
		}
		last = err
		if last == nil {
			last = errors.New("no provider recorded yet")
		}
		select {
		case <-ctx.Done():
			return openrouter.Generation{}, ctx.Err()
		case <-time.After(generationLookupDelay):
		}
	}
	return openrouter.Generation{}, last
}

func allowed(provider string, r ai.Route) bool {
	for _, p := range r.Providers {
		slug, _, _ := strings.Cut(p, "/")
		if strings.EqualFold(provider, slug) || strings.EqualFold(provider, p) {
			return true
		}
	}
	return false
}

func write(out io.Writer, s string) error {
	_, err := io.WriteString(out, s)
	return err
}
