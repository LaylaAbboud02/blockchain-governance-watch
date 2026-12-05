package ai

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"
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
