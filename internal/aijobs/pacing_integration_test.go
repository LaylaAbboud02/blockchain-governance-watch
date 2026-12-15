//go:build integration

package aijobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

type timedMock struct {
	ai.Mock
	mu    sync.Mutex
	times map[string][]time.Time
}

func (m *timedMock) Chat(ctx context.Context, r ai.ChatRequest) (ai.ChatResponse, error) {
	m.mu.Lock()
	m.times[r.Model] = append(m.times[r.Model], time.Now())
	m.mu.Unlock()
	return m.Mock.Chat(ctx, r)
}

// Two paced providers (two ai-workers) share one model's rate; another
// model is not slowed down; a slot beyond the max wait fails unbilled.
func TestPacingIsSharedPerModel(t *testing.T) {
	opt := testenv.ResetRedis(t)
	rdb := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	t.Cleanup(func() { _ = rdb.Close() })
	cfg, err := ai.LoadConfig(func(k string) string { return map[string]string{"AI_ANSWER_RPM": "300", "AI_EXTRACT_RPM": "600"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	mock := &timedMock{times: map[string][]time.Time{}}
	a, b := NewPaced(mock, ratelimit.New(rdb, time.Minute), cfg), NewPaced(mock, ratelimit.New(rdb, time.Minute), cfg)
	if a.RPM[cfg.Answer.Model] != 300 || a.RPM[cfg.Embed.Model] != 0 {
		t.Fatalf("limits %v: the stricter limit of a shared model applies, embeddings unpaced by default", a.RPM)
	}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := a
			if i%2 == 1 {
				p = b
			}
			if _, err := p.Chat(context.Background(), ai.ChatRequest{Model: cfg.Answer.Model}); err != nil {
				t.Error(err)
			}
		}()
	}
	start := time.Now()
	for range 3 {
		if _, err := a.Chat(context.Background(), ai.ChatRequest{Model: "other/unpaced"}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 150*time.Millisecond {
		t.Errorf("an unpaced model waited %v", d)
	}
	wg.Wait()
	ts := mock.times[cfg.Answer.Model]
	for i := 1; i < len(ts); i++ {
		if gap := ts[i].Sub(ts[i-1]); gap < 200*time.Millisecond-ratelimit.LateTolerance-5*time.Millisecond {
			t.Errorf("requests %d and %d only %v apart at 300 per minute", i-1, i, gap)
		}
	}
	// A slot further away than the max wait is not taken: rate limited,
	// certainly not billed.
	short := NewPaced(mock, ratelimit.New(rdb, 10*time.Millisecond), cfg)
	_, _ = short.Chat(context.Background(), ai.ChatRequest{Model: cfg.Answer.Model})
	_, err = short.Chat(context.Background(), ai.ChatRequest{Model: cfg.Answer.Model})
	var e *ai.Error
	if reason, ok := ai.Unbilled(err); !errors.As(err, &e) || e.Class != ai.ClassRateLimited || e.RetryAfter <= 0 || !ok || reason != ReleaseNotSent {
		t.Errorf("busy pacing: %v (unbilled %v %q)", err, ok, reason)
	}
}
