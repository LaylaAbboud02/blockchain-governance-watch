package webui

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAskSubmitsAndRedirectsToTheJob(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	page := u.get("/ask")
	if page.Status != 200 || !strings.Contains(page.Body, `name="question"`) || !strings.Contains(page.Body, `href="/ask" aria-current="page"`) {
		t.Fatalf("ask page %d", page.Status)
	}
	token := csrfFrom(t, page.Body)
	if r := u.do(u.client, "POST", "/ask", url.Values{"question": {"x"}}); r.Status != http.StatusForbidden {
		t.Errorf("without CSRF: %d", r.Status)
	}
	r := u.do(u.client, "POST", "/ask", url.Values{"question": {"Who wrote BIP 341?"}, "site": {"bips"}, "config": {"B"}, "csrf": {token}})
	if r.Status != http.StatusSeeOther || r.Location != "/ask/5" {
		t.Fatalf("submit: %d %q", r.Status, r.Location)
	}
	if !strings.Contains(string(u.api.lastBody), `"site":"bips"`) || !strings.Contains(string(u.api.lastBody), `"config":"B"`) {
		t.Errorf("API body %s", u.api.lastBody)
	}
	if r := u.do(u.client, "POST", "/ask", url.Values{"question": {"  "}, "csrf": {token}}); r.Status != 400 || !strings.Contains(r.Body, "Enter a question") {
		t.Errorf("empty question: %d", r.Status)
	}
}

func TestAskPageShowsProgressThenCitedAnswer(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.askJob = map[string]any{"job_id": 5, "kind": "ask", "status": "running"}
	r := u.get("/ask/5")
	if r.Status != 200 || !strings.Contains(r.Body, `data-ask-events="/ask/5/events"`) {
		t.Fatalf("unfinished page %d", r.Status)
	}
	u.api.askJob = map[string]any{"job_id": 5, "kind": "ask", "status": "succeeded", "result": map[string]any{
		"question": "Who wrote <b>BIP 341</b>?", "config": "A",
		"answer": map[string]any{"answerable": true, "answer": "x", "claims": []map[string]any{{"text": "Pieter Wuille wrote it.", "citations": []int{1}}},
			"missing": []string{"the <i>date</i>", "the status"}, "citations": []map[string]any{{"n": 1, "url": "https://bips.dev/341/", "title": "BIP 341", "site": "bips", "heading_path": []string{"Metadata"},
				"provenance": "structured_metadata", "snippet": "authors: <script>x</script>Pieter Wuille", "document_id": 7, "version": 2},
				{"n": 2, "url": "javascript:alert(1)", "title": "bad", "site": "bips", "provenance": "forum_post", "snippet": "s", "document_id": 8, "version": 1}}},
		"retrieval": map[string]any{"hits": []map[string]any{{"in_context": true}}}}}
	r = u.get("/ask/5")
	for _, want := range []string{
		"Pieter Wuille wrote it.", `<a class="cite" href="#cite-1"`, `id="cite-1"`, `href="https://bips.dev/341/"`,
		"document metadata", "forum post (opinion)", `href="/documents/7/versions/2"`, "&lt;script&gt;x&lt;/script&gt;", "Who wrote &lt;b&gt;BIP 341&lt;/b&gt;?",
		"Not found in the indexed sources: the &lt;i&gt;date&lt;/i&gt;; the status.",
	} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("answer page lacks %q", want)
		}
	}
	if strings.Contains(r.Body, "javascript:alert") || strings.Contains(r.Body, "data-ask-events") {
		t.Error("unsafe URL rendered, or a finished job still streams")
	}
	u.api.askJob["result"].(map[string]any)["answer"] = map[string]any{"answerable": false,
		"answer": "The indexed sources do not contain enough evidence to answer this question.", "reason": "not in the sources"}
	if r := u.get("/ask/5"); !strings.Contains(r.Body, "do not contain enough evidence") || strings.Contains(r.Body, "<h3>Sources</h3>") {
		t.Error("refusal not shown as such")
	}
}

func TestAskEventsAreProxiedWithTheSession(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.askEvents = "retry: 2000\n\nid: 1\nevent: queued\ndata: {}\n\nid: 2\nevent: succeeded\ndata: {\"answer\":{}}\n\n"
	r := u.do(u.client, "GET", "/ask/5/events", nil, "Last-Event-ID", "1")
	if r.Status != 200 || r.Header.Get("Content-Type") != "text/event-stream" || r.Body != u.api.askEvents {
		t.Fatalf("proxied stream %d %q", r.Status, r.Body)
	}
	if u.api.lastEvent != "1" || u.api.called("GET /ask/5/events "+viewerUser) != 1 {
		t.Errorf("Last-Event-ID %q, calls %v", u.api.lastEvent, u.api.calls)
	}
	anon := u.newClient()
	if r := u.do(anon, "GET", "/ask/5/events", nil); r.Status == 200 {
		t.Error("events without a session")
	}
}
