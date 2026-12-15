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

type fakeLedger struct {
	reserved int
	settled  []ai.Usage
}

func (l *fakeLedger) Reserve(context.Context, int64, string, string, string, float64) (aijobs.Reservation, error) {
	l.reserved++
	return aijobs.Reservation{}, nil
}

func (l *fakeLedger) Settle(_ context.Context, _ aijobs.Reservation, b ai.Billed, _ int) error {
	l.settled = append(l.settled, b.Usage)
	return nil
}

// firstProbe replays what OpenRouter returned in the first real probe
// (2026-12-06 18:18 UTC): an embeddings response naming the model without
// its vendor prefix, and chat generation records whose normalized token
// counts differ from the native, billed ones.
type firstProbe struct {
	embModel string // model field of the embeddings response
	servedBy string
	attempts []string
}

func fakeOpenRouter(t *testing.T, dims int, fp firstProbe) (*openrouter.Client, *[]string) {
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
	records := map[string]map[string]any{
		"gen-emb-1": {"model": "openai/text-embedding-3-small", "api_type": "embeddings", "total_cost": 0.0000006,
			"tokens_prompt": 28, "tokens_completion": 0, "native_tokens_prompt": 30, "native_tokens_completion": 0},
		"gen-chat-ex": {"model": "openai/gpt-6-luna-20260922", "api_type": "completions", "total_cost": 0.0000891,
			"tokens_prompt": 685, "tokens_completion": 3, "native_tokens_prompt": 831, "native_tokens_completion": 12},
		"gen-chat-an": {"model": "openai/gpt-6-luna-20260922", "api_type": "completions", "total_cost": 0.0000729,
			"tokens_prompt": 530, "tokens_completion": 27, "native_tokens_prompt": 529, "native_tokens_completion": 40},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embeddings":
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			_, _ = fmt.Fprintf(w, `{"id":"gen-emb-1","model":%q,"data":[{"index":0,"embedding":%s},{"index":1,"embedding":%s}],"usage":{"prompt_tokens":30,"cost":0.0000006}}`,
				fp.embModel, vec(0), vec(1))
		case "/chat/completions":
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			content, id, in, out, cost := `{\"edges\":[]}`, "gen-chat-ex", 831, 12, 0.0000891
			if strings.Contains(string(b), "grounded_answer") {
				content, id, in, out, cost = `{\"answerable\":true,\"claims\":[{\"text\":\"The value is 42.\",\"citations\":[{\"id\":\"E1\",\"excerpt\":\"The synthetic probe value is 42.\"}]}],\"missing\":[],\"reason\":\"\"}`, "gen-chat-an", 529, 40, 0.0000729
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"model":"openai/gpt-6-luna","choices":[{"message":{"content":"%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"cost":%g}}`,
				id, content, in, out, cost)
		case "/generation":
			id := r.URL.Query().Get("id")
			rec := map[string]any{"id": id, "provider_name": fp.servedBy, "is_byok": false, "provider_responses": []map[string]any{},
				"app_id": 12345, "external_user": "acct-ext-user-7f3"} // account details that must not reach the evidence
			for k, v := range records[id] {
				rec[k] = v
			}
			for _, a := range fp.attempts {
				rec["provider_responses"] = append(rec["provider_responses"].([]map[string]any), map[string]any{"provider_name": a, "status": 200})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rec})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return openrouter.New(srv.URL, "test-key"), &bodies
}

func steps(t *testing.T) (ai.Config, []probeStep) {
	t.Helper()
	cfg, err := ai.LoadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	s, err := probeSteps(cfg, []string{"embed", "extract", "answer"})
	if err != nil {
		t.Fatal(err)
	}
	return cfg, s
}

// TestFirstProbeFailuresAreFixed reproduces the first real probe: the
// unprefixed embedding model name and the normalized token counts no longer
// fail, costs are checked on native tokens, and the evidence is kept.
func TestFirstProbeFailuresAreFixed(t *testing.T) {
	cfg, st := steps(t)
	client, bodies := fakeOpenRouter(t, cfg.EmbedDims, firstProbe{embModel: "text-embedding-3-small", servedBy: "Azure", attempts: []string{"Azure"}})
	var out strings.Builder
	ledger := &fakeLedger{}
	ok, err := runProbe(context.Background(), &out, client, ledger, st)
	report, evidence, _ := strings.Cut(out.String(), EvidenceMarker)
	if err != nil || !ok || strings.Contains(report, "FAIL") || ledger.reserved != 3 || len(ledger.settled) != 3 {
		t.Fatalf("ok %v err %v ledger %+v\n%s", ok, err, ledger, report)
	}
	for _, want := range []string{
		`PASS  embed    response model             "text-embedding-3-small"`,
		"2 vectors of 1536 dimensions",
		"831 in, 12 out, 0 reasoning (response usage 831/12; normalized 685/3)",
		"$0.00008910 (list price on native tokens $0.00008910; response reported $0.00008910)",
		"529 in, 40 out, 0 reasoning (response usage 529/40; normalized 530/27)",
		"$0.00007290 (list price on native tokens $0.00007290",
		"generation gen-chat-an",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if ledger.settled[1].CostUSD != 0.0000891 || ledger.settled[2].CostUSD != 0.0000729 {
		t.Errorf("ledger settled %+v", ledger.settled)
	}
	var ev []stepEvidence
	if err := json.Unmarshal([]byte(evidence), &ev); err != nil || len(ev) != 3 {
		t.Fatalf("evidence %v: %s", err, evidence)
	}
	if ev[1].Response["content"] != `{"edges":[]}` || string(ev[1].Generation["native_tokens_prompt"]) != "831" || ev[0].Request["model"] != "openai/text-embedding-3-small" {
		t.Errorf("evidence %+v", ev[1])
	}
	for _, leak := range []string{"test-key", "app_id", "external_user", "acct-ext-user-7f3"} {
		if strings.Contains(out.String(), leak) {
			t.Errorf("output contains %q", leak)
		}
	}
	for _, b := range *bodies {
		if strings.Contains(b, "temperature") || strings.Contains(b, "bitcointalk.org/index.php") || strings.Contains(b, "bips.dev/") || strings.Contains(b, "forkcast.org/calls") {
			t.Errorf("body %s", b)
		}
	}
}

// TestRejectedButBilledResponseKeepsItsEvidence: a response the
// application rejects (here another model) was still charged; its usage
// reaches the ledger and its generation record is still verified.
func TestRejectedButBilledResponseKeepsItsEvidence(t *testing.T) {
	cfg, st := steps(t)
	client, _ := fakeOpenRouter(t, cfg.EmbedDims, firstProbe{embModel: "text-embedding-3-large", servedBy: "Azure"})
	var out strings.Builder
	ledger := &fakeLedger{}
	ok, err := runProbe(context.Background(), &out, client, ledger, st[:1])
	report, evidence, _ := strings.Cut(out.String(), EvidenceMarker)
	if err != nil || ok {
		t.Fatalf("ok %v err %v\n%s", ok, err, report)
	}
	for _, want := range []string{"FAIL  embed    request", `served by model "text-embedding-3-large"`, `FAIL  embed    response model             "text-embedding-3-large"`,
		`PASS  embed    served by                  "Azure"`, "generation gen-emb-1"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if u := ledger.settled[0]; u.InputTokens != 30 || !u.CostReported || u.CostUSD != 0.0000006 {
		t.Errorf("billed usage not settled: %+v", u)
	}
	if !strings.Contains(evidence, `"rejected_by_application": true`) || !strings.Contains(evidence, `"provider_name": "Azure"`) {
		t.Errorf("evidence:\n%s", evidence)
	}
}

func TestProbeFailsWhenServedOrAttemptedElsewhere(t *testing.T) {
	cfg, st := steps(t)
	for _, fp := range []firstProbe{{embModel: "text-embedding-3-small", servedBy: "OpenAI"},
		{embModel: "text-embedding-3-small", servedBy: "Azure", attempts: []string{"OpenAI", "Azure"}}} {
		client, _ := fakeOpenRouter(t, cfg.EmbedDims, fp)
		var out strings.Builder
		ok, err := runProbe(context.Background(), &out, client, &fakeLedger{}, st)
		if err != nil || ok || !strings.Contains(out.String(), "FAIL  embed    served by") {
			t.Errorf("%+v: ok %v err %v\n%s", fp, ok, err, out.String())
		}
	}
}

func TestProbeDryRunPrintsTheExactBodies(t *testing.T) {
	_, st := steps(t)
	var out strings.Builder
	if err := probeDryRun(&out, st); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"POST /embeddings", `"max_completion_tokens":2000`, `"max_completion_tokens":1200`, `"reasoning":{"effort":"none"}`,
		`"reasoning":{"effort":"low"}`, `"only":["azure"]`, `"zdr":true`, `"require_parameters":true`, `"data_collection":"deny"`, `"allow_fallbacks":false`} {
		if !strings.Contains(s, want) {
			t.Errorf("dry run lacks %s", want)
		}
	}
	if strings.Contains(s, "temperature") || strings.Contains(s, "test-key") {
		t.Errorf("dry run output:\n%s", s)
	}
	cfg, _ := ai.LoadConfig(func(string) string { return "" })
	if _, err := probeSteps(cfg, []string{"index"}); err == nil {
		t.Error("unknown step accepted")
	}
}
