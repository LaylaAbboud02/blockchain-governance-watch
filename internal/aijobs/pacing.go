package aijobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
)

// pacingKeyPrefix namespaces model pacing in the Phase 1 limiter's keys
// (which are per "host"): one slot sequence per model.
const pacingKeyPrefix = "ai-model:"

// PacingMaxWait is how long a request may wait for its model's slot. A
// slot further away is not reserved; the call fails unbilled as rate
// limited and the job retries later.
const PacingMaxWait = 2 * time.Minute

// RateLimitWindow is the shortest retry delay after a rate-limited call:
// the providers' limits are per minute (OpenRouter's 20 requests per minute
// for GPT-6 Luna), so a retry inside the same minute is likely refused
// again.
const RateLimitWindow = time.Minute

// Paced spaces requests per model across every ai-worker (D-47's shared
// Redis slots, reused): a model with a requests-per-minute limit gets at
// most one request per 60s/limit. Models without a limit are not paced.
type Paced struct {
	ai.Provider
	Limiter *ratelimit.Limiter
	RPM     map[string]int // per model
}

// NewPaced wraps p with the per-model limits of cfg (the stricter one when
// two operations share a model).
func NewPaced(p ai.Provider, l *ratelimit.Limiter, cfg ai.Config) *Paced {
	rpm := map[string]int{}
	for _, m := range []struct {
		model string
		rpm   int
	}{{cfg.Embed.Model, cfg.Embed.RPM}, {cfg.Extract.Model, cfg.Extract.RPM}, {cfg.Answer.Model, cfg.Answer.RPM}} {
		if m.rpm > 0 && (rpm[m.model] == 0 || m.rpm < rpm[m.model]) {
			rpm[m.model] = m.rpm
		}
	}
	return &Paced{Provider: p, Limiter: l, RPM: rpm}
}

// Embed waits for the model's slot, then embeds.
func (p *Paced) Embed(ctx context.Context, req ai.EmbedRequest) (ai.EmbedResponse, error) {
	if err := p.wait(ctx, req.Model); err != nil {
		return ai.EmbedResponse{}, err
	}
	return p.Provider.Embed(ctx, req)
}

// Chat waits for the model's slot, then runs the chat request.
func (p *Paced) Chat(ctx context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	if err := p.wait(ctx, req.Model); err != nil {
		return ai.ChatResponse{}, err
	}
	return p.Provider.Chat(ctx, req)
}

func (p *Paced) wait(ctx context.Context, model string) error {
	rpm := p.RPM[model]
	if rpm <= 0 {
		return nil
	}
	err := p.Limiter.Wait(ctx, pacingKeyPrefix+model, time.Minute/time.Duration(rpm))
	var busy *ratelimit.BusyError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &busy):
		return &ai.Error{Class: ai.ClassRateLimited, RetryAfter: busy.Wait, NotBilled: ReleaseNotSent,
			Message: fmt.Sprintf("paced at %d requests per minute: next slot for %s in %s", rpm, model, busy.Wait.Round(time.Second))}
	case ctx.Err() != nil:
		return ctx.Err()
	}
	// Redis unavailable: not sent, retried later rather than sent unpaced.
	return &ai.Error{Class: ai.ClassRetryable, NotBilled: ReleaseNotSent, Err: err}
}
