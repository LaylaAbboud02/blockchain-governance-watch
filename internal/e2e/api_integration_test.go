//go:build integration

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/api"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// The REST API (Milestone 6) over the real pipeline: PostgreSQL, Redis,
// Asynq workers, the dispatcher and local fixture servers only. Every step
// goes through HTTP with Basic credentials, as a client would.

// Test-only accounts.
var apiCreds = api.Credentials{
	AdminUser: "e2e-admin", AdminPassword: "e2e-admin-password",
	ViewerUser: "e2e-viewer", ViewerPassword: "e2e-viewer-password",
}

type apiClient struct {
	t   *testing.T
	url string
}

func (p *pipeline) startAPI() *apiClient {
	p.t.Helper()
	accounts, err := api.NewAccounts(apiCreds)
	if err != nil {
		p.t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewRouter(api.Deps{
		Logger: testLogger(), Store: p.store, Inspector: p.inspector, Enqueuer: p.client,
		RedisPing: func(ctx context.Context) error { return p.rdb.Ping(ctx).Err() },
		Registry:  p.registry, Accounts: accounts, MaxRetry: p.opts.maxRetry,
		TaskTimeouts: queue.NewTaskTimeouts(30*time.Second, 30*time.Second),
	}))
	p.t.Cleanup(srv.Close)
	return &apiClient{t: p.t, url: srv.URL}
}

// call sends a request as "admin", "viewer" or "" (no credentials), checks
// the status and decodes the JSON body into out (if not nil).
func (c *apiClient) call(method, path, as, body string, want int, out any) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	switch as {
	case "admin":
		req.SetBasicAuth(apiCreds.AdminUser, apiCreds.AdminPassword)
	case "viewer":
		req.SetBasicAuth(apiCreds.ViewerUser, apiCreds.ViewerPassword)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	if resp.StatusCode != want {
		c.t.Fatalf("%s %s as %q: status %d, want %d: %s", method, path, as, resp.StatusCode, want, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("%s %s: decoding %s: %v", method, path, data, err)
		}
	}
}

// JSON shapes the test reads (a client's view of openapi.json).
type (
	apiCrawl struct {
		ID       int64  `json:"id"`
		Site     string `json:"site"`
		Status   string `json:"status"`
		Mode     string `json:"mode"`
		Progress struct {
			Total, Pending, Queued, Done, Failed, Finished int
		} `json:"progress"`
		Errors struct {
			Total int `json:"total"`
			Items []struct {
				CrawlURLID int64  `json:"crawl_url_id"`
				URL        string `json:"url"`
				State      string `json:"state"`
				Error      string `json:"error"`
			} `json:"items"`
		} `json:"errors"`
	}
	apiDoc struct {
		ID           int64             `json:"id"`
		URL          string            `json:"url"`
		Site         string            `json:"site"`
		Title        string            `json:"title"`
		Version      int               `json:"version"`
		VersionCount int               `json:"version_count"`
		FetchID      int64             `json:"fetch_id"`
		ContentHash  string            `json:"content_hash"`
		Fields       map[string]any    `json:"fields"`
		Blocks       []json.RawMessage `json:"blocks"`
	}
	apiList[T any] struct {
		Total int `json:"total"`
		Items []T `json:"items"`
	}
	apiHit struct {
		DocumentID      int64  `json:"document_id"`
		Version         int    `json:"version"`
		Snippet         string `json:"snippet"`
		SnippetSegments []struct {
			Text  string `json:"text"`
			Match bool   `json:"match"`
		} `json:"snippet_segments"`
	}
	apiDLQEntry struct {
		CrawlURLID int64  `json:"crawl_url_id"`
		Queue      string `json:"queue"`
		Attempts   int    `json:"attempts"`
		LastError  string `json:"last_error"`
		Status     string `json:"status"`
		CrawlURL   *struct {
			URL   string `json:"url"`
			State string `json:"state"`
		} `json:"crawl_url"`
	}
)

func (c *apiClient) waitFinished(id int64) apiCrawl {
	c.t.Helper()
	var cr apiCrawl
	waitFor(c.t, 20*time.Second, fmt.Sprintf("crawl %d to finish (API)", id), func() bool {
		c.call("GET", fmt.Sprintf("/crawls/%d", id), "viewer", "", 200, &cr)
		return cr.Status == "finished"
	})
	return cr
}

func (c *apiClient) search(query string) apiList[apiHit] {
	c.t.Helper()
	var r apiList[apiHit]
	c.call("GET", "/search?q="+url.QueryEscape(query), "viewer", "", 200, &r)
	return r
}

// TestAPIEndToEnd: a local crawl started through the API, its progress and
// errors, documents found by search and read with their raw HTML, a
// re-crawl that adds a version, the dead-letter queue and a successful
// admin retry, and the health check, all through HTTP.
func TestAPIEndToEnd(t *testing.T) {
	p := newPipeline(t, options{workers: 2, concurrency: 2, maxRetry: 1, dispatch: true, local: true})
	c := p.startAPI()
	p.fixtures.setPage("/1/", bipPage(1, "Treasury governance proposals need community deliberation."))
	p.fixtures.setPage("/2/", bipPage(2, "Soft fork activation uses miner signalling."))
	p.fixtures.setPage("/3/", bipPage(3, "Recovered after an administrator retried it."))

	// The health check sees both worker processes and their 2 slots each.
	var h struct {
		Status        string `json:"status"`
		QueueLength   *int   `json:"queue_length"`
		ActiveWorkers *int   `json:"active_workers"`
		Workers       struct {
			Processes        int `json:"processes"`
			ConcurrencySlots int `json:"concurrency_slots"`
		} `json:"workers"`
	}
	waitFor(t, 15*time.Second, "both workers in GET /health", func() bool {
		c.call("GET", "/health", "", "", 200, &h)
		return h.ActiveWorkers != nil && *h.ActiveWorkers == 2
	})
	if h.Status != "ok" || h.Workers.ConcurrencySlots != 4 || h.QueueLength == nil {
		t.Errorf("health %+v", h)
	}

	// 1. Start a crawl: three seeds; /3/ answers 404 once (a permanent
	// failure: the URL fails and its task is archived at once).
	body := fmt.Sprintf(`{"urls":[%q,%q,%q],"mode":"full","max_depth":0}`,
		p.fixtures.url("/1/"), p.fixtures.url("/2/"), p.fixtures.url("/3/?fail=404&times=1"))
	c.call("POST", "/crawls", "viewer", body, 403, nil) // a viewer cannot
	var created apiCrawl
	c.call("POST", "/crawls", "admin", body, 201, &created)
	if created.Status != "running" || created.Progress.Total != 3 || created.Site != testSiteName {
		t.Errorf("created %+v", created)
	}
	cr := c.waitFinished(created.ID)
	if cr.Progress.Done != 2 || cr.Progress.Failed != 1 || cr.Errors.Total != 1 || !strings.Contains(cr.Errors.Items[0].Error, "404") {
		t.Errorf("finished crawl %+v", cr)
	}
	t.Logf("crawl %d: %+v", cr.ID, cr.Progress)

	// 2. Search finds the new documents, with highlighted snippets.
	r := c.search("governance deliberation")
	if r.Total != 1 || len(r.Items) != 1 {
		t.Fatalf("search: %+v", r)
	}
	hit := r.Items[0]
	var marked []string
	for _, s := range hit.SnippetSegments {
		if s.Match {
			marked = append(marked, strings.ToLower(s.Text))
		}
	}
	if strings.Join(marked, ",") != "governance,deliberation" {
		t.Errorf("highlighted %v in %q", marked, hit.Snippet)
	}
	t.Logf("search hit: document %d, snippet %q, matches %v", hit.DocumentID, hit.Snippet, marked)
	if r := c.search("activation signalling"); r.Total != 1 || r.Items[0].DocumentID == hit.DocumentID {
		t.Errorf("second document: %+v", r)
	}

	// 3. The document, its raw HTML and the document list.
	var doc apiDoc
	c.call("GET", fmt.Sprintf("/documents/%d", hit.DocumentID), "viewer", "", 200, &doc)
	if doc.URL != p.fixtures.url("/1/") || doc.Version != 1 || len(doc.Blocks) == 0 || doc.Fields["bip"] == nil || len(doc.ContentHash) != 64 {
		t.Errorf("document %+v", doc)
	}
	var raw struct {
		StatusCode int `json:"status_code"`
		FetchID    int64
		Body       *struct{ Encoding, Content string } `json:"body"`
	}
	c.call("GET", fmt.Sprintf("/pages/%d/raw", doc.ID), "viewer", "", 200, &raw)
	if raw.StatusCode != 200 || raw.Body == nil || !strings.Contains(raw.Body.Content, "community deliberation") {
		t.Errorf("raw page %+v", raw)
	}
	var docs apiList[apiDoc]
	c.call("GET", "/documents?site="+testSiteName, "viewer", "", 200, &docs)
	if docs.Total != 2 {
		t.Errorf("documents: %d", docs.Total)
	}

	// 4. The DLQ holds the failed URL; an admin retries it and it completes.
	var dlqPage apiList[apiDLQEntry]
	c.call("GET", "/dlq", "viewer", "", 403, nil)
	c.call("GET", "/dlq", "admin", "", 200, &dlqPage)
	if dlqPage.Total != 1 || dlqPage.Items[0].Status != "consistent" || dlqPage.Items[0].Queue != queue.Name ||
		dlqPage.Items[0].CrawlURL == nil || dlqPage.Items[0].CrawlURL.State != "failed" {
		t.Fatalf("DLQ %+v", dlqPage)
	}
	failedID := dlqPage.Items[0].CrawlURLID
	c.call("POST", fmt.Sprintf("/dlq/%d/retry", failedID), "viewer", "", 403, nil)
	var retried struct {
		CrawlURLID int64  `json:"crawl_url_id"`
		State      string `json:"state"`
	}
	c.call("POST", fmt.Sprintf("/dlq/%d/retry", failedID), "admin", "", 200, &retried)
	if retried.CrawlURLID != failedID || retried.State != "queued" {
		t.Errorf("retry %+v", retried)
	}
	c.call("POST", fmt.Sprintf("/dlq/%d/retry", failedID), "admin", "", 409, nil) // not archived any more
	cr = c.waitFinished(created.ID)
	if cr.Progress.Done != 3 || cr.Progress.Failed != 0 {
		t.Errorf("after the retry %+v", cr)
	}
	c.call("GET", "/dlq", "admin", "", 200, &dlqPage)
	if dlqPage.Total != 0 {
		t.Errorf("DLQ after the retry: %+v", dlqPage)
	}
	if r := c.search("administrator retried"); r.Total != 1 {
		t.Errorf("retried document not searchable: %+v", r)
	}

	// 5. The page changes and a re-crawl adds version 2; history is kept.
	p.fixtures.setPage("/1/", bipPage(1, "Treasury withdrawals now require a constitutional committee vote."))
	var second apiCrawl
	c.call("POST", "/crawls", "admin", fmt.Sprintf(`{"urls":[%q],"max_depth":0}`, p.fixtures.url("/1/")), 201, &second)
	c.waitFinished(second.ID)
	var versions apiList[apiDoc]
	c.call("GET", fmt.Sprintf("/documents/%d/versions", doc.ID), "viewer", "", 200, &versions)
	if versions.Total != 2 || versions.Items[0].Version != 1 || versions.Items[1].Version != 2 {
		t.Fatalf("versions %+v", versions)
	}
	var v1 apiDoc
	c.call("GET", fmt.Sprintf("/documents/%d/versions/1", doc.ID), "viewer", "", 200, &v1)
	v1Blocks, _ := json.Marshal(v1.Blocks)
	if v1.FetchID != doc.FetchID || !strings.Contains(string(v1Blocks), "deliberation") {
		t.Errorf("version 1 %+v", v1)
	}
	if r := c.search("deliberation"); r.Total != 0 {
		t.Errorf("an old version matched by default: %+v", r)
	}
	var all apiList[apiHit]
	c.call("GET", "/search?all_versions=true&q=deliberation", "viewer", "", 200, &all)
	if all.Total != 1 || all.Items[0].Version != 1 {
		t.Errorf("all versions: %+v", all)
	}
	if r := c.search("constitutional committee"); r.Total != 1 || r.Items[0].Version != 2 {
		t.Errorf("new version not searchable: %+v", r)
	}
	c.call("GET", "/documents?site="+testSiteName, "viewer", "", 200, &docs)
	if docs.Total != 3 || len(docs.Items) != 3 {
		t.Errorf("documents after the re-crawl (latest versions only): %+v", docs)
	}

	// 6. A crawl listing for the dashboard, newest first.
	var crawls apiList[apiCrawl]
	c.call("GET", "/crawls", "viewer", "", 200, &crawls)
	if crawls.Total != 2 || crawls.Items[0].ID != second.ID {
		t.Errorf("crawls %+v", crawls)
	}
}

// TestAPIRefusesRealSites: neither a crawl submission nor a DLQ retry of
// a real site changes anything, and nothing is fetched.
func TestAPIRefusesRealSites(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 1, local: true})
	c := p.startAPI()

	// A bips.dev job in the DLQ, created directly (no worker runs here).
	_, id, err := p.store.CreateCrawl(bgctx, "bips", "https://bips.dev/32/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.store.ClaimPending(bgctx, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.store.FailQueued(bgctx, id, "invalid document"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	task, err := queue.NewTask(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.client.Enqueue(task, queue.EnqueueOptions(id, queue.Name, 1, time.Minute)...); err != nil {
		t.Fatal(err)
	}
	if err := p.inspector.ArchiveTask(queue.Name, queue.TaskID(id)); err != nil {
		t.Fatal(err)
	}

	before := p.snapshot()
	for _, urls := range []string{`["https://bips.dev/"]`, `["https://bips.dev/9/"]`,
		fmt.Sprintf(`[%q,"https://bips.dev/9/"]`, p.fixtures.url("/1/"))} {
		var e struct{ Error struct{ Code string } }
		c.call("POST", "/crawls", "admin", `{"urls":`+urls+`}`, 403, &e)
		if e.Error.Code != "real_site_refused" {
			t.Errorf("%s: code %q", urls, e.Error.Code)
		}
	}
	var e struct {
		Error struct{ Code, Message string }
	}
	c.call("POST", fmt.Sprintf("/dlq/%d/retry", id), "admin", "", 409, &e)
	if e.Error.Code != "not_eligible" || !strings.Contains(e.Error.Message, "real site") {
		t.Errorf("retry refusal %+v", e)
	}
	if after := p.snapshot(); after != before {
		t.Errorf("refusals changed state:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if info, err := p.inspector.GetTaskInfo(queue.Name, queue.TaskID(id)); err != nil || info.State != asynq.TaskStateArchived {
		t.Errorf("the archived task changed: %v %v", info, err)
	}
	if h := len(p.fixtures.allHits()); h != 0 {
		t.Errorf("%d requests to the local server", h)
	}
}

// TestAPIHealthWithRedisDown: the health check reports Redis unavailable
// (503) while PostgreSQL still answers; the API keeps serving.
func TestAPIHealthWithRedisDown(t *testing.T) {
	p := newPipeline(t, options{local: true})
	accounts, _ := api.NewAccounts(apiCreds)
	broken := asynq.NewInspector(asynq.RedisClientOpt{Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = broken.Close() })
	srv := httptest.NewServer(api.NewRouter(api.Deps{Logger: testLogger(), Store: p.store, Inspector: broken, Enqueuer: p.client,
		RedisPing: func(context.Context) error { return fmt.Errorf("dial tcp 127.0.0.1:1: connection refused") },
		Registry:  p.registry, Accounts: accounts, TaskTimeouts: queue.NewTaskTimeouts(time.Second, time.Second)}))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, url: srv.URL}
	var h struct {
		Status   string
		Postgres struct{ Status string }
		Redis    struct{ Status string }
		Backlog  *struct{ Pending int } `json:"crawl_backlog"`
	}
	c.call("GET", "/health", "", "", 503, &h)
	if h.Status != "degraded" || h.Postgres.Status != "ok" || h.Redis.Status != "unavailable" || h.Backlog == nil {
		t.Errorf("health %+v", h)
	}
	c.call("GET", "/documents", "viewer", "", 200, nil)
}
