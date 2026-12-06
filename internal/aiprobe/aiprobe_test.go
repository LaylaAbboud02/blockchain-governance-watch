package aiprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai/openrouter"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
)

type fakeLedger struct{ reserved, settled int }

func (l *fakeLedger) Reserve(context.Context, int64, string, string, string, float64) (aijobs.Reservation, error) {
	l.reserved++
	return aijobs.Reservation{}, nil
}

func (l *fakeLedger) Settle(context.Context, aijobs.Reservation, ai.Usage, int) error {
	l.settled++
	return nil
}

// fakeOpenRouter answers the probe's three requests without a provider field
// and records generations as served by servedBy (with attempts).
func fakeOpenRouter(t *testing.T, dims int, servedBy string, attempts []string) (*openrouter.Client, *[]string) {
	t.Helper()
	var bodies []string
	vec := func(hot int) string {
		v := make([]string, dims)
		for i := range v {
			v[i] = "0"
		}
		v[hot] = "1"
		return "[" + strings.Join(v, ",") + "]"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embeddings":
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			_, _ = fmt.Fprintf(w, `{"id":"gen-emb-1","model":"openai/text-embedding-3-small","data":[{"index":0,"embedding":%s},{"index":1,"embedding":%s}],"usage":{"prompt_tokens":30,"cost":0.0000006}}`, vec(0), vec(1))
		case "/chat/completions":
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			content, id := `{\"edges\":[]}`, "gen-chat-ex"
			if strings.Contains(string(b), "grounded_answer") {
				content, id = `{\"answerable\":true,\"claims\":[{\"text\":\"The value is 42.\",\"citations\":[\"E1\"]}],\"reason\":\"\"}`, "gen-chat-an"
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"model":"openai/gpt-6-luna-20260922","choices":[{"message":{"content":"%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":20,"cost":0.00011}}`, id, content)
		case "/generation":
			id := r.URL.Query().Get("id")
			api, cost, in, outTok, model := "completions", 0.00011, 1000, 20, "openai/gpt-6-luna-20260922"
			if id == "gen-emb-1" {
				api, cost, in, outTok, model = "embeddings", 0.0000006, 30, 0, "openai/text-embedding-3-small"
			}
			resp := map[string]any{"id": id, "model": model, "provider_name": servedBy, "api_type": api, "total_cost": cost,
				"tokens_prompt": in, "tokens_completion": outTok, "is_byok": false, "provider_responses": []map[string]any{}}
			for _, a := range attempts {
				resp["provider_responses"] = append(resp["provider_responses"].([]map[string]any), map[string]any{"provider_name": a, "status": 200})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": resp})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return openrouter.New(srv.URL, "test-key"), &bodies
}

func TestProbeVerifiesProviderFromTheGenerationRecord(t *testing.T) {
	cfg, err := ai.LoadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	steps, err := probeSteps(cfg, []string{"embed", "extract", "answer"})
	if err != nil {
		t.Fatal(err)
	}
	client, bodies := fakeOpenRouter(t, cfg.EmbedDims, "Azure", []string{"Azure"})
	var out strings.Builder
	ledger := &fakeLedger{}
	ok, err := runProbe(context.Background(), &out, client, ledger, steps)
	if err != nil || !ok || strings.Contains(out.String(), "FAIL") || ledger.reserved != 3 || ledger.settled != 3 {
		t.Fatalf("ok %v err %v ledger %+v\n%s", ok, err, ledger, out.String())
	}
	for _, want := range []string{"served by", `"Azure" (allowed [azure])`, "valid for the extraction schema", "valid for the answer schema",
		"2 vectors of 1536 dimensions", "api_type \"embeddings\""} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
	for _, b := range (*bodies)[1:] {
		if strings.Contains(b, "temperature") || strings.Contains(b, `"max_tokens"`) || !strings.Contains(b, `"max_completion_tokens"`) {
			t.Errorf("chat body %s", b)
		}
	}
	for _, b := range *bodies {
		if strings.Contains(b, "bitcointalk.org/index.php") || strings.Contains(b, "bips.dev/") || strings.Contains(b, "forkcast.org/calls") {
			t.Errorf("a probe body refers to the corpus: %s", b)
		}
	}

	// Served (or attempted) elsewhere: the probe fails.
	for _, tc := range []struct {
		served   string
		attempts []string
	}{{"OpenAI", nil}, {"Azure", []string{"OpenAI", "Azure"}}} {
		client, _ := fakeOpenRouter(t, cfg.EmbedDims, tc.served, tc.attempts)
		out.Reset()
		ok, err := runProbe(context.Background(), &out, client, &fakeLedger{}, steps)
		if err != nil || ok || !strings.Contains(out.String(), "FAIL  embed    served by") {
			t.Errorf("%+v: ok %v err %v\n%s", tc, ok, err, out.String())
		}
	}
}

func TestProbeDryRunPrintsTheExactBodies(t *testing.T) {
	cfg, _ := ai.LoadConfig(func(string) string { return "" })
	steps, err := probeSteps(cfg, []string{"embed", "extract", "answer"})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := probeDryRun(&out, steps); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"POST /embeddings", `"max_completion_tokens":800`, `"max_completion_tokens":1200`, `"reasoning":{"effort":"none"}`,
		`"reasoning":{"effort":"low"}`, `"only":["azure"]`, `"zdr":true`, `"require_parameters":true`, `"data_collection":"deny"`, `"allow_fallbacks":false`} {
		if !strings.Contains(s, want) {
			t.Errorf("dry run lacks %s", want)
		}
	}
	if strings.Contains(s, "temperature") || strings.Contains(s, "test-key") {
		t.Errorf("dry run output:\n%s", s)
	}
	if _, err := probeSteps(cfg, []string{"index"}); err == nil {
		t.Error("unknown step accepted")
	}
}
