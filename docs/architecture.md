# Architecture Brief — Blockchain Governance Watch

> **Status: updated 2026-11-27 (Milestone 3, Checkpoint E3).** Component status is shown in §2: **PLANNED** (nothing built), **SKELETON** (service runs but has no real functionality yet), **RUNNING** (infrastructure container configured), **IMPLEMENTED**.
> As components land, mark them **IMPLEMENTED** in place and keep [requirements.md](requirements.md) in sync.
> This is not a detailed specification: database schemas, API payloads and internal interfaces are decided per milestone.

## 1. Purpose and scope

Blockchain Governance Watch is a **distributed, fault-tolerant web crawler** that collects blockchain governance proposals, technical improvement proposals and community discussions, then serves them through an **authenticated REST API** and a **basic web UI** (search, document view with version history, crawl dashboard).

It is the Phase 1 deliverable of an individual course assignment. Phase 2 will extend the same codebase and data with embeddings, AI-powered extraction, RAG and GraphRAG, so Phase 1 must preserve page structure, document versions, links and metadata rather than flattening pages into text.

**In scope (Phase 1):** crawling three sites, distributed job processing, fault tolerance, cleaning into structured blocks, versioning, links, full-text search, API with roles, UI, CI, report and video.
**Out of scope (Phase 1):** any LLM/AI-based extraction, embeddings, RAG; Kubernetes; separate object storage.
**Optional bonus:** queue-driven worker autoscaling — designed for, built only after all mandatory requirements work.

### Sites

| Site | URL | Assignment role | Fetch method | Content | Status |
|---|---|---|---|---|---|
| A | `https://bips.dev/` | Mostly static HTML | Plain HTTP | Bitcoin Improvement Proposals: specs, authors, status, references | Selected |
| B | `https://gov.tools/` | JavaScript-rendered | Headless browser | Cardano governance actions, history, voting information | **Provisional** (see R-1, R-2) |
| C | `https://bitcointalk.org/` | Pagination, 500+ pages | Plain HTTP | Bitcoin development / technical discussion boards | Selected (see R-3) |

Theme: **blockchain governance and improvement proposals.** No site has been crawled yet; selection is a plan, not authorization to crawl. Preliminary robots.txt and terms checks are recorded in §8; each site's permissions and restrictions must be fully documented before its adapter is used for live crawling.

## 2. High-level architecture

Each component runs in its own container, started by one `docker compose up` (requirement T1-4, GR-4).

```
                    ┌──────────────┐
   Browser ───────▶ │ Web UI (Go)  │
                    └──────┬───────┘
                           │ HTTP (auth)
                    ┌──────▼───────┐        ┌──────────────┐
                    │  API (chi)   │───────▶│  PostgreSQL  │◀──────────┐
                    └──────┬───────┘        │ source of    │           │
                           │ queue stats    │ truth        │           │
                    ┌──────▼───────┐        └──────▲───────┘           │
                    │    Redis     │◀──────────────┼───────────┐       │
                    │ Asynq queue, │        ┌──────┴───────┐   │       │
                    │ rate limits  │◀──────▶│  Dispatcher  │   │       │
                    └──────▲───────┘        └──────────────┘   │       │
                           │ jobs                              │       │
              ┌────────────┼────────────┐                      │       │
         ┌────▼────┐  ┌────▼────┐  ┌────▼────┐                 │       │
         │ Worker  │  │ Worker  │  │ Worker  │ … (--scale)  ───┴───────┘
         └────┬────┘  └────┬────┘  └────┬────┘
              └────────────┼────────────┘
                           ▼  HTTP / headless browser (rate-limited, robots-checked)
            Sites A, B, C   — or —   Local test server (benchmark & failure demos)
```

| Component | Responsibility | Status |
|---|---|---|
| **API** (Go + chi) | Authentication with `admin` / `viewer` roles; start crawls; read crawls, raw pages, documents, versions; full-text search; DLQ listing and retry; public health (queue length, active workers); OpenAPI documentation. | SKELETON (M1: `GET /health` only) |
| **Dispatcher** (Go) | Reconciles pending work recorded in PostgreSQL with Asynq, so work that is in PostgreSQL but missing from the queue (e.g. after a Redis loss or failed enqueue) is re-enqueued. | IMPLEMENTED (M2: claims pending rows, enqueues tasks, reconciles missing and archived tasks, finishes crawls) |
| **Worker** (Go, stateless, horizontally scaled) | Executes crawl jobs: robots.txt check, shared rate limit, fetch (HTTP or headless), raw storage, site-adapter extraction, cleaning, validation, change detection, versioning, link storage, discovery of new URLs. | IMPLEMENTED in part (M2: fetch, extraction, cleaning, validation, raw storage, versioning, retries with backoff and Retry-After; M3 Checkpoint A: link storage and discovery within depth, page and domain limits; M3 Checkpoint B: robots.txt enforcement and the shared per-host rate limit; M3 Checkpoint E1: the site-wide stop) |
| **PostgreSQL** | Durable crawl state, raw HTML and fetch metadata, cleaned documents and blocks, versions, links, full-text index. | RUNNING (M2: schema applied by the `migrate` service — crawls, crawl_urls, pages, fetches, document_versions; no links or full-text index yet) |
| **Migrate** (Go, one-shot) | Applies the embedded goose migrations, then exits; services that use the database start after it succeeds (D-21). | IMPLEMENTED (M2) |
| **Redis** | Asynq queues, retries and archived (failed) tasks; shared per-domain rate-limit state; other temporary coordination. Not the source of truth. | RUNNING (M1: container, health check, AOF on `redisdata` volume) |
| **Web UI** (Go, `html/template`, vanilla JS + CSS) | Separate Go service and container. Server-renders login, live dashboard (small vanilla JS polling), search with snippets and site filter, document page with version history. Gets its data from the REST API; the API does not depend on the UI (D-14). | SKELETON (M1: one page showing API status) |
| **Local test server** (Go) | Serves 500+ synthetic pages for the 1/2/4-worker benchmark (crawled with a permissive, explicitly configured rate limit — see §7); editable copies of a few pages for the versioning demo; delays, timeouts, 429 + `Retry-After` and always-failing URLs on demand for failure demos. Used for testing and demos only. | PLANNED (approved 2026-11-25) |

## 3. Technology choices

| Component | Choice | Rationale | Alternative to discuss in the report |
|---|---|---|---|
| Language | Go | Strong concurrency primitives, small static binaries and images, good HTTP stack, one language across API, worker, dispatcher and test server. | To confirm (candidate: Python) |
| Job queue | Asynq on Redis (`hibiken/asynq` v0.26.0) | Go-native; built-in retries, configurable retry delay, task deadlines, archived tasks for failed jobs, inspector API for queue stats; reuses Redis we need anyway for rate limiting. | To confirm (candidate: RabbitMQ) |
| Database | PostgreSQL | Transactions and unique constraints for idempotent writes; built-in full-text search; one store for raw HTML, documents and versions keeps the stack small. | To confirm |
| HTML parsing | goquery | CSS selectors over a real HTML parser (assignment forbids regex parsing). | — |
| JS rendering | chromedp | Drives headless Chrome from Go without a Node/Python sidecar. | To confirm (candidate: Playwright) |
| API | chi | Lightweight, idiomatic `net/http` router with middleware for auth. | — |
| Web UI | Go `html/template`, minimal vanilla JavaScript, CSS — as a separate Go service | The assignment needs a small functional admin UI (four views), not an SPA. Server-rendered templates cover login, dashboard, search and document pages; a little JS handles dashboard polling. No Node.js toolchain or frontend build pipeline; one language across all services. | **Rejected: React + Vite** — richer client-side interactivity and component ecosystem, but adds a second language, Node.js build pipeline, extra CI steps and client-side state for a UI graded on function, not looks (D-14). |
| Orchestration | Docker Compose | Required one-command start and `--scale worker=N`; no Kubernetes. | — |
| CI | GitHub Actions | Repo is on GitHub; runs lint, unit tests and container builds on every push. | — |

The report must justify each main technology choice against one rejected alternative (REP-6; T1-1 and T3-2 for language and queue specifically). The alternatives above are candidates, not yet decided; they are documented incrementally during development (O-9).

## 4. Crawling and job-processing flow (planned)

1. An admin starts a crawl (full or incremental) through the API. The crawl and its seed URLs are recorded in PostgreSQL as pending work.
2. The dispatcher enqueues pending work into Asynq.
3. A worker takes a job for one URL and:
   1. checks the URL against the site's `robots.txt`;
   2. acquires a token from the **per-domain rate limiter in Redis**, shared by all workers;
   3. fetches with plain HTTP or the headless browser, as configured for the site, sending the descriptive User-Agent and conditional headers (`ETag` / `Last-Modified`) when known;
   4. stores the raw HTML, status code and fetch time;
   5. runs the **site adapter** to extract structured blocks and site-specific fields, then cleans and validates the document (invalid documents are rejected with a logged reason);
   6. compares the content hash with the latest version and creates a **new version only if content changed**;
   7. stores the page's outgoing links (source page, target URL, link text);
   8. normalizes discovered URLs, applies crawl limits (domain, depth, page count) and records new URLs as pending work. The shared seen set is a PostgreSQL uniqueness constraint on the normalized URL within the crawl run (D-13), so concurrent workers discovering the same URL produce only one pending entry.
4. Retryable failures (429, 503, timeouts, connection errors) are retried with exponential backoff and jitter, honoring `Retry-After`. After N attempts the job moves to the dead-letter queue with its URL, last error and attempt count; admins can retry it.

## 5. Shared infrastructure vs. site-specific adapters

**Shared crawling infrastructure** (site-agnostic, reused by every site): URL normalization, robots.txt cache and checks, shared rate limiter, HTTP fetcher, headless fetcher, retry/backoff policy, crawl-limit enforcement, seen set, generic HTML cleaning into blocks, table extraction, content hashing, change detection, versioning and persistence.

**Site adapters** (one per site, small and rule-based): site configuration (allowed hosts, start URLs, fetch method, rate limit, crawl limits), which links to follow (e.g. pagination on Site C), content-area selectors, and site-specific fields:

- Site A: BIP number, title, authors, status, type, references.
- Site B: governance action type, status, dates, voting information (to be confirmed once the site is verified).
- Site C: board, topic, author, post date, pagination position.

Adapters use goquery selectors only — **no LLM/AI extraction in Phase 1**. Each adapter is unit-tested against saved HTML fixtures.

**Implemented (Milestone 2, Checkpoint B):**

- `internal/sites`: the code-defined site registry (D-26). A site has one allowed scheme and host (host plus any non-default port), a fetch method (plain HTTP so far), a live-fetch gate (D-32) and an extractor. `internal/sites/production` lists the real sites (only bips.dev, with fetching disabled); tests build their own sites for local `httptest` servers.
- `internal/sites/bips`: the Site A adapter. The page's single `<article>` is the content root; its leading `<pre>` preamble becomes the title (`BIP <n>: <Title>`) and fields (D-34); the rest of the article goes through the generic cleaner.
- `internal/fetch`: the generic HTTP fetcher. It checks the site (origin and gate) before every request and redirect, bounds the whole fetch with `FETCH_TIMEOUT` and the body with `FETCH_MAX_BYTES` (after decompression), sends the descriptive User-Agent, follows at most 5 same-site redirects and reports the final URL (D-35). Every completed response is returned with an outcome — OK (200 HTML), retryable (408, 429 and every 5xx — including CDN codes such as Cloudflare's 520–527 — except 501, 505 and 511, with any `Retry-After`) or permanent (403, 404, 410, other 4xx, 501, 505, 511, non-HTML) — so permanent outcomes can be stored as raw fetches (D-23). Refusals, oversized bodies, timeouts, network and TLS failures are returned as typed errors marked retryable or not.

**Implemented (Milestone 2, Checkpoint C):** the first end-to-end crawler.

- `internal/queue`: the crawl task (`crawl:url`, payload `{"crawl_url_id": N}`, task ID `crawl-url-N`, queue `crawl`) and the retry delay policy (D-39).
- `internal/worker` + `cmd/worker`: the task handler. It loads the row, skips finished rows, fetches through the site's fetcher, extracts with the site adapter and records the outcome through `CompleteCrawlURL` (D-37).
- `internal/dispatcher` + `cmd/dispatcher`: claim, enqueue, reconcile and finish crawls (D-24).
- `internal/submit` + `cmd/crawlctl`: atomic crawl submission (D-41) and status.
- `cmd/fixtureserver` and the `bips-fixtures` site: the local Compose demo (D-38).
- `internal/e2e`: end-to-end integration tests against local `httptest` servers; `internal/testenv`: their safety checks (D-40).

**Implemented (Milestone 3, Checkpoint A):** link storage and discovery.

- `internal/links`: generic `<a href>` extraction (resolved against the served URL or `<base href>`, normalized; fragment-only, non-http(s), invalid and self links dropped; text bounded to 500 characters).
- Site adapters declare listing pages (`IsListing`) and a link extractor (`Links`) that marks each link *record only*, *follow* (depth + 1) or *follow at the same depth* (pagination). bips.dev follows only BIP pages, in canonical form: `/34`, `/34/` and `/034/` all become `/34/`.
- The worker turns followed links on the site's own origin into children (the domain limit); the store adds them to the crawl run in the parent's completion transaction (D-42), within the crawl's `max_depth` and `max_pages`, and stores every link in `page_links` (D-43). Listing pages are stored with their fetch and links but no version (D-44).
- `crawlctl submit -max-pages N -max-depth N`; without flags a crawl uses its site's limits (bips.dev and, since Checkpoint D, the demo fixture site: 250 pages, depth 1).

**Implemented (Milestone 3, Checkpoint B):** robots.txt and the shared rate limit.

- `internal/robots`: the RFC 9309 parser and matcher (D-45) and the `Checker`, the fetcher's page gate. Results are cached in Redis per origin (`bgw:robots:<origin>`) and shared by all workers; the first fetch per origin takes a Redis lock (`bgw:robots-lock:<origin>`) so simultaneous cache misses send one request, and other workers wait for its result (bounded; an abandoned lock expires). An explicit `Disallow` fails the URL with no request; an unavailable robots.txt (429, 5xx, network error, a redirect off the site) is cached for at least a minute or the server's `Retry-After`, and the URL is retried no sooner than that (D-45, D-46).
- `internal/ratelimit`: the per-host request-slot reservation in Redis (Lua, Redis clock), key `bgw:rate:<host>`; a worker that wakes late for its slot reserves a new one instead of sending (D-47).
- `internal/fetch`: before the first request and every redirect, the page gate (robots.txt) and then the limiter; robots.txt itself is fetched ungated but rate-limited (`FetchRobots`, up to 500 KiB, any content type). Waiting for a slot happens before the fetch timeout starts. With a limiter, a site without a rate is refused; every production site has one (bips.dev 1 request/s, the demo fixture site 20/s).
- Workers fail a URL at once on an explicit `Disallow`, and retry robots.txt unavailability or a busy limiter with their delay; after the last attempt the URL fails with the reason. No fetch is stored for URLs that were never requested.

**Implemented (Milestone 3, Checkpoint C):** conditional requests and incremental crawls (D-48).

- `crawlctl submit -mode full|incremental` (full by default). A full crawl never sends validators.
- An incremental crawl looks up each page's **latest successful fetch** from any crawl run (`store.LatestRepresentation`: the newest 200 or 304 fetch whose crawl URL is done). Only that fetch's validators are used, because an older fetch's would validate an older representation; it is used only if it has an `ETag` or `Last-Modified` and, for a document page, the page has a version. The fetcher then sends `If-None-Match` / `If-Modified-Since` (also on same-site redirects).
- A **304 to a conditional request** stores the fetch metadata (status 304, empty body, the response's validators or, if it omitted them, the ones sent), completes the crawl URL as `not_modified`, creates **no version**, and continues discovery from the **latest link set**: the links that representation fetch saw, re-stamped with the 304 fetch, so later 304s find them again. Each stored link now keeps its follow decision (migration `00003_link_follow_kind.sql`, `page_links.follow`), since there is no body to re-run the site's link rules on. Listing pages work the same way, without a version.
- The store re-checks the representation **inside the completion transaction**: it must still be a successful fetch of the page (with a version, for a document page) **and still the page's latest one**. If another crawl stored a newer fetch after the worker loaded it, its links and validators are stale, so the 304 is rejected (`ErrNoRepresentation`) and nothing is written. The page upsert at the start of every completion locks the page row until commit, so completions of the same page are serialized and the check sees every newer fetch.
- An **unusable 304** (to an unconditional request, or when the store rejects the representation, `ErrNoRepresentation`) is never treated as done: the worker sends **one** unconditional request with `Cache-Control: no-cache`, through the same robots.txt check and rate limit. A second 304 fails the URL with the reason.
- Sites without validators are fetched unconditionally; the content hash still decides whether a new version is created.

**Implemented (Milestone 3, Checkpoint D):** Site A live-crawl readiness and the local practice run. No live request was made; bips.dev fetching stays disabled.

- **Crawler contact, fail closed (D-50).** Sites gain a `Local` flag, accepted only for loopback, `localhost`, single-label (Docker service) and `.test` hosts; only the demo fixture site has it in production. The fetcher takes `CRAWLER_CONTACT` as its only identity input (it builds the User-Agent from it) and refuses every non-local site, robots.txt included, when the contact is empty, before any network access. The worker also refuses to start if a real site has fetching enabled and no contact is set (`Registry.RequireContact`).
- **Site A configuration:** seed `bips.SeedURL` = `https://bips.dev/` (the home page, a listing page), only canonical BIP URLs `/<n>/` followed, 250 pages, depth 1, 1 request/s; `production.TestSiteAReadiness` guards all of it together with the closed live-fetch gate and the contact requirement.
- **Practice site:** the `bips-fixtures` demo site now mirrors Site A (same adapter, link rules, listing home page and limits; only the origin, the `Local` flag and a 20 requests/s rate differ). The fixture server serves a **synthetic home page** (written for the project, not copied from bips.dev; it links to the three saved BIPs) at `/`, bips.dev's recorded robots.txt, and every page with a weak `ETag` and a `Last-Modified` date, answering matching conditional requests with **304** (`http.ServeContent`). A practice crawl from `http://fixture-server:8080/` discovers exactly the three BIPs; an incremental re-crawl gets four real 304s.
- `internal/e2e` `TestSiteAPracticeRun` runs the same flow with the **unchanged production bips.dev definition** (including its 1 request/s rate) pointed at a local server, through the real robots.txt checker and shared limiter.

**Implemented (Milestone 3, Checkpoint E1):** the site-wide stop (D-51 to D-53). No live request was made; bips.dev fetching stays disabled.

- `internal/sitestop` implements `fetch.Stopper`. A stop is a row in `site_stops` (migration `00004_site_stops.sql`; at most one active stop per site, history kept). The fetcher calls `Authorize` **immediately before every request** — after the robots.txt check and the rate-limit wait, for the first request, every redirect and robots.txt — and `Observe` exactly once with every response, including one whose body is too large or cannot be read (its status and headers still count). A real site is never fetched without a stopper (`fetch.ErrNoStopper`, fail closed like D-50).
- **Stop rules** (`sitestop.Classify`, headers, status and goquery selectors only): 403; 401, 407, 511; 451; a bot challenge (`cf-mitigated` header, an interstitial title such as "Just a moment...", a challenge form, Turnstile, reCAPTCHA or hCaptcha element) whatever the status; a `Retry-After` longer than 6 h; and **2 consecutive 429 or 5xx responses** across all workers, judged in the order the requests were sent.
- **Waiting URLs:** a task of a stopped site sends nothing, moves its row `queued → pending` (`store.ParkCrawlURL`) and completes; the dispatcher does not claim a stopped site's rows. A task acts only on a queued row. A stopped site's crawl stays `running`, and new crawls for it are refused.
- **Resume** (`crawlctl resume-site -note … SITE`, manual only) deletes the site's robots.txt cache and throttling state in Redis, then clears the stop; if Redis fails, the site stays stopped. `crawlctl stop-site -reason … SITE` stops a site by hand; `crawlctl status` shows an active stop with its evidence.

**Implemented (Milestone 3, Checkpoint E2):** bips.dev fetching is enabled in the production registry only (`production.SiteA`; `bips.Site()` stays disabled, so no test can reach bips.dev). Its 1 request/s shared limit, robots.txt enforcement, 250 pages / depth 1 and the site-wide stop are unchanged. Without `CRAWLER_CONTACT` the worker now starts with a warning and the fetcher refuses bips.dev before any network access; `crawlctl submit` refuses it too (D-54). No request was sent to bips.dev.

**Completed (Milestone 3, Checkpoint E3):** one authorized live crawl of bips.dev on 2026-11-27 (crawl 32): 217 cleaned BIP documents, 2 extraction failures (BIPs 32 and 62, whose notices precede the preamble), no site stop. Details in [compliance.md](compliance.md).

**Still future work after Checkpoint E3:** the BIPs adapter does not yet handle a notice before the preamble (BIPs 32 and 62); any further live crawl, including an incremental re-crawl to show several versions (DEL-3), needs its own authorization; full dead-letter queue administration — listing and admin retry under D-31 (Milestone 4). In the Compose demo, one or two of four workers may handle all of the three fixture pages, because tasks take milliseconds and idle Asynq servers poll about once a second; scaling is verified with the 500+ page benchmark.

## 6. Data storage and versioning (planned)

All persistent data lives in PostgreSQL; no separate object storage.

- **Raw fetches:** HTML, status code, fetch time, response validators (`ETag`, `Last-Modified`).
- **Documents:** at least ID, URL, site, title, content blocks, content hash, crawl time, version, plus site-specific fields. Validated before persistence.
- **Content blocks:** ordered, typed blocks (title, heading, paragraph, list, table). **Tables are stored as rows and columns** — our chosen extra content type (decided 2026-11-25).
- **Versions:** a re-crawl creates a new version only when the content hash changes; previous versions are kept. Pages that disappear are marked **removed**, never deleted.
- **Links:** source page, target URL, link text — kept for the "which pages link to which" view and Phase 2 graph work.
- **Search:** a real full-text index with highlighted snippets (not `LIKE '%term%'`).

Change detection: conditional requests (`ETag` / `Last-Modified`) where the site supports them; content hash otherwise. Versioning is demonstrated with editable pages on the local test server, since real sites may not change during the course.

**Implemented (Milestone 2, Checkpoint A):** the five tables of D-22 in `internal/migrations/00001_initial_schema.sql`, written through `internal/store`. Migration `00003_link_follow_kind.sql` (Milestone 3, Checkpoint C) adds `page_links.follow` (existing links get 0, record only) and an index on each page's link set per fetch. Migration `00002_links_and_crawl_limits.sql` (Milestone 3, Checkpoint A) adds crawl `mode`, `max_pages` and `max_depth` (existing crawls get `full`, 1000 and 0, i.e. seed URLs only, which is what they did), `crawl_urls.parent_id`, and the `page_links` table. Removed-page tracking and the full-text index are added by later migrations.

## 7. Fault tolerance and distributed processing

- **Stateless workers:** workers share only the queue, database and cache, and are scaled with `docker compose up --scale worker=N`. Manual scaling to 1, 2 and 4 workers is demonstrated before any autoscaling work.
- **At-least-once processing:** a job may run more than once (retries, worker crashes). We accept occasional duplicate execution rather than lost work.
- **Idempotent writes:** unique constraints and hash-based version checks ensure a repeated job produces the same database state — no duplicate versions or links.
- **Worker crash recovery:** a job held by a killed worker is recovered by Asynq and handed to another worker once its lease expires.
- **Durable state:** PostgreSQL is the source of truth; Redis/Asynq hold job distribution and temporary coordination state. The dispatcher re-enqueues pending PostgreSQL work missing from Asynq.
- **Retries and DLQ:** exponential backoff with jitter, `Retry-After` honored, bounded attempts, dead-letter handling with admin retry.

Failure scenarios to demonstrate (video): worker killed mid-task, network timeout, throttling (429), always-failing URL — reproduced with the local test server.

**Scaling benchmark.** The 1/2/4-worker benchmark runs against the local test server. Its domain must have a **sufficiently permissive, explicitly configured request rate** so that the rate limit does not cap throughput and the speedup from adding workers can be measured. This is a configuration value for the test-server domain only, not a bypass: the shared per-domain rate limiter stays active for every domain, real sites keep their conservative limits, and the limiter remains **functional and independently testable** (e.g. by configuring a low limit for the test-server domain and verifying that the total request rate across all workers stays within it).

## 8. Security, compliance and resource constraints

- **Compliance:** robots.txt checked before every fetch; terms of service reviewed per site; descriptive User-Agent with a contact address taken from configuration; no crawling behind logins, paywalls or CAPTCHAs; no bot-detection evasion.
- **Politeness:** per-domain rate limit shared across all workers (Redis), conservative defaults, `Retry-After` honored.
- **Site-wide stop:** a 403, a bot challenge, an authentication or legal block, a very long `Retry-After` or repeated throttling stops every request to the site from every worker until a person resumes it (D-51 to D-53).
- **Secrets:** none in the repository; all settings come from environment variables, documented in `.env.example`.
- **API security:** every endpoint except health requires authentication; `viewer` is read-only, `admin` additionally manages crawls and the DLQ.
- **Resources:** headless browser use is limited to sites configured for it, with bounded browser concurrency per worker; crawl limits by domain, depth and page count.

### Preliminary compliance findings (2026-11-25)

Checks performed manually by the user. These are **preliminary findings, not final compliance approval.** Each site's permissions and restrictions (robots.txt, terms of service, rate limits) must be documented before any live crawling of that site.

| Site | robots.txt | Terms / other guidance | Still required before live crawling |
|---|---|---|---|
| A — bips.dev | **Reviewed 2026-11-26 — see [compliance.md](compliance.md).** All paths allowed; sitemap advertised; no `Crawl-delay`. | No terms of service found; content licensed per BIP by its authors; site code MIT. | Milestone 3 robots.txt enforcement and shared rate limiter (planned 1 req/s), then explicit authorization. |
| B — gov.tools | `/robots.txt` returns the application's HTML with HTTP 200, **not a valid robots.txt file**. | Published terms and documentation reviewed preliminarily. | Document the terms review outcome; decide and document how the crawler treats an invalid robots.txt for this site; choose and document the rate limit; verify the 100-document minimum (R-2). |
| C — bitcointalk.org | Contains a sitemap directive; no explicit disallow rules. | Historical forum-administrator guidance on polite scraping and rate limiting found. | Document the terms and administrator guidance; set the rate limit accordingly; define the board scope. |

## 9. Phase 2 considerations

Phase 2 adds workers for embeddings, data extraction and RAG / GraphRAG on top of this system. Phase 1 supports that by keeping:

- structured content blocks (headings and tables give natural chunk boundaries and context);
- document versions (answers can cite or compare a specific version);
- the link graph (input for GraphRAG);
- site-specific metadata (filtering and entity extraction);
- a job-queue design where new task types and worker types can be added without changing the crawl pipeline.

No Phase 2 functionality is built in Phase 1.

## 10. Approved decisions

| # | Decision | Date |
|---|---|---|
| D-1 | Stack: Go, Asynq + Redis, PostgreSQL, goquery, chromedp, chi, ~~React + Vite~~ (superseded by D-14), Docker Compose, GitHub Actions. No Kubernetes, no MinIO/object storage, no extra infrastructure without discussion. | Before 2026-11-25 |
| D-2 | Shared crawling infrastructure separated from per-site adapters; fetch method chosen per site. | Before 2026-11-25 |
| D-3 | Conventional rule-based extraction only; no LLM extraction in Phase 1. | Before 2026-11-25 |
| D-4 | Asynq/Redis distributes jobs to independent, stateless worker containers; at-least-once processing with idempotent writes; retries with exponential backoff + jitter; crash recovery; dead-letter handling. | Before 2026-11-25 |
| D-5 | PostgreSQL is the source of truth for durable crawl state; a simple dispatcher reconciles it with Asynq. | Before 2026-11-25 |
| D-6 | Raw HTML, cleaned documents, metadata and versions stored in PostgreSQL. | Before 2026-11-25 |
| D-7 | Versions created only on meaningful content change (ETag/Last-Modified, content hash); old versions kept; removed pages tracked. | Before 2026-11-25 |
| D-8 | Per-domain rate limit shared across workers; robots.txt and `Retry-After` honored; bounded headless concurrency. | Before 2026-11-25 |
| D-9 | Autoscaling is an optional bonus, attempted only after mandatory requirements work; manual 1/2/4-worker scaling first. | Before 2026-11-25 |
| D-10 | Add a **local Go test server** as its own Compose service for the scaling benchmark, failure demos and versioning demo. | 2026-11-25 |
| D-11 | Extra content type: **tables** (rows and columns). Linked PDFs not planned. | 2026-11-25 |
| D-12 | Keep gov.tools as provisional Site B; track theme coherence and feasibility as risks (R-1, R-2). | 2026-11-25 |
| D-13 | **Shared seen set:** a PostgreSQL uniqueness constraint scoped to each crawl run (normalized URL unique per crawl) is the shared URL deduplication mechanism for all workers. No Redis-based deduplication initially. Detailed schema is left to its implementation milestone. | 2026-11-25 |
| D-14 | **Web UI: server-rendered Go `html/template` + minimal vanilla JavaScript + CSS**, replacing React + Vite. The UI is its own Go service and container, separate from the API; the REST API stays independent of the UI. JS is limited to dashboard polling and small interactions. No HTMX or other frontend library without explicit approval. Rejected alternative: React + Vite (see §3). | 2026-11-26 |
| D-15 | **One-command start:** `docker-compose.yml` uses `${VAR:-default}` fallbacks with clearly labelled local-development-only values (e.g. the Postgres password), so `docker compose up` works from a clean checkout without `.env` (GR-4). `.env` overrides them; real credentials are never committed. | 2026-11-26 |
| D-16 | **Linting:** `gofmt` check, `go vet` and golangci-lint v2 (pinned) with the conservative `standard` linter set, run in CI. | 2026-11-26 |
| D-17 | **Images:** one multi-stage `Dockerfile` with `ARG SERVICE` builds every Go service; Alpine runtime image so Compose health checks can use `wget`. The worker may get its own stage when headless Chrome arrives (O-4). | 2026-11-26 |
| D-18 | **API ↔ web UI:** backend-for-frontend. The browser talks only to the web UI; the web UI calls the REST API server-side over the Compose network (`API_BASE_URL`) and will forward the user's credential, kept in an HttpOnly session cookie, on each call. Dashboard polling hits the web UI, which fetches from the API. No CORS; credentials never reach browser JavaScript. The API enforces roles itself and remains usable without the UI. The credential mechanism itself remains O-5. | 2026-11-26 |
| D-19 | **Dependencies are added with the milestone that uses them.** Milestone 1 adds only chi (used by both API and web UI routers); PostgreSQL and Redis clients arrive with the storage and queue milestones. | 2026-11-26 |
| D-20 | **Compose defaults:** one Go module; only `api` (8080) and `web` (8081) publish host ports; PostgreSQL 17 with a named volume; Redis 7 with append-only persistence on a named volume; ~~Go 1.25~~ Go 1.26 (amended by D-30). | 2026-11-26 |
| D-21 | **Migrations:** goose (library) with SQL files embedded in the binary, run by a one-shot `migrate` Compose service; services that use the database start only after it completes successfully. | 2026-11-26 |
| D-22 | **Milestone 2 schema:** five tables — `crawls` (crawl runs), `crawl_urls` (per-run URL list and state; `UNIQUE (crawl_id, url)` implements D-13), `pages` (stable document identity, `UNIQUE (url)`), `fetches` (raw HTML and fetch metadata), `document_versions` (`UNIQUE (page_id, version)`; content blocks and site-specific fields as JSONB). The content hash is computed from the cleaned content (title, blocks, fields), not the raw HTML. Database access is hand-written SQL with pgx. | 2026-11-26 |
| D-23 | **Immutable raw data:** `fetches` rows are insert-only and never updated or deleted. A fetch is written only in the transaction that moves its crawl URL to `done` or `failed`, so each terminal outcome has exactly one fetch and every `document_versions.fetch_id` points to raw HTML that cannot change. Temporary failures are recorded in `crawl_urls.last_error`, not as fetches. | 2026-11-26 |
| D-24 | **Dispatcher consistency:** rows are marked `queued` (with `enqueued_at`) in a `FOR UPDATE SKIP LOCKED` transaction *before* the Asynq task is created, with task ID `crawl-url-<id>`. Every state change is guarded by the expected current state, so `done` never regresses. Rows `queued` for longer than `DISPATCH_STALE_AFTER` are reconciled: re-enqueued if the task is missing; on a task-ID conflict the dispatcher inspects the task, and an **archived (exhausted) task marks the row `failed`** with the task's last error instead of leaving it `queued`. The worker also marks the row `failed` on its final attempt. | 2026-11-26 |
| D-25 | **Worker idempotency:** the HTTP fetch happens outside any transaction. The write transaction locks the `crawl_urls` row and rechecks its state (duplicate → no-op), then locks the `pages` row before comparing hashes and inserting a version. | 2026-11-26 |
| D-26 | **Sites are defined in code:** each site declares its allowed hosts and schemes; no environment variable or flag can add hosts. Tests build their own site list pointing at local `httptest` servers. Hosts are checked at submission and again before fetching, and redirects to other hosts are refused. | 2026-11-26 |
| D-27 | **No real-site fetching before Milestone 3.** Until robots.txt enforcement and the shared per-domain rate limiter exist, the crawler refuses to fetch real sites (submission and worker both reject them); Milestone 2 end-to-end processing runs only against local test servers. Live crawling needs explicit user authorization even after that. | 2026-11-26 |
| D-28 | **Tooling:** URLs are submitted with `cmd/crawlctl` (Compose `tools` profile) until authenticated `POST /crawls` exists. Integration tests use the `integration` build tag and run in a separate CI job with PostgreSQL and Redis service containers; `go test ./...` never contacts external websites: unit tests may use local `httptest` servers on loopback interfaces (127.0.0.1 / ::1) only. | 2026-11-26 |
| D-29 | **Milestone boundaries:** M2 = first vertical slice on local servers (schema, normalization, cleaner, BIPs adapter, fetcher, crawlctl, dispatcher with reconciliation, worker). M3 = politeness and discovery (robots.txt, shared rate limiter, links, crawl limits, ETag/Last-Modified, first authorized live crawl). M4 = fault tolerance (Retry-After and custom backoff, DLQ administration, crash-recovery verification, local test server, failure demos, removed pages). | 2026-11-26 |
| D-30 | **Go 1.26.** Go 1.25 is no longer supported upstream, and the current goquery (v1.14) and goose (v3.30) require Go 1.26. `go.mod`, the Dockerfile builder image and CI (via `go.mod`) use Go 1.26. Amends D-20. | 2026-11-26 |
| D-31 | **Admin retry of failed crawl URLs is an explicit, controlled transition.** `failed` is terminal for the crawler: workers, the dispatcher and duplicate jobs can never move a row out of it (D-24, D-25). A future admin retry (Milestone 4, with the DLQ) must be a separate, dedicated operation that moves exactly one row `failed → pending` in a transaction guarded by `WHERE state = 'failed'`, is limited to admins, and is logged. It must never be a side effect of a duplicate job, a retry or reconciliation, and `done` rows are never retried. Not implemented yet. | 2026-11-26 |
| D-32 | **Live-fetch gate in the site registry.** Each site carries a `FetchEnabled` flag in code; the fetcher refuses a disabled site before any network access. bips.dev (and every real site) stays disabled until robots.txt enforcement, the shared rate limiter, a required crawler contact (D-33) and 429/`Retry-After` handling (D-36) exist and live crawling is explicitly authorized; enabling it is a reviewed code change, guarded by a test. Tests enable fetching only for their own local `httptest` sites. Rejected: an environment variable or build tag, which could be switched on by accident and would contradict D-26. Implements D-27. | 2026-11-26 |
| D-33 | **User-Agent and crawler contact (COMP-3).** Every request sends `BlockchainGovernanceWatch/0.1 (+<repository URL>; <CRAWLER_CONTACT>)`. `CRAWLER_CONTACT` comes from configuration with no default in code; it is optional while only local test servers are fetched and **mandatory before any live crawling**; enforced in code since Checkpoint D (D-50). No browser-like User-Agent is ever sent (COMP-5). | 2026-11-26 |
| D-34 | **BIP preamble as fields.** The preamble is stored only as document fields, not as a content block. Known BIP 2 and BIP 3 headers are kept (`authors`, `deputies`, `status`, `type`, `layer`, `created`, `assigned`, `license`, `license_code`, `version`, `discussion` (also from `Post-History`), `comments_uri`, `comments_summary`, `requires`, `replaces`, `superseded_by`, `proposed_replacement`, plus `bip`); other headers stay only in the raw HTML. People are stored as **names without e-mail addresses**. Parsing is plain string splitting of `Key: value` lines with indented continuation lines. | 2026-11-26 |
| D-35 | **Page identity is the requested normalized URL** for now. The fetcher returns the final URL after same-site redirects in its result; persisting canonical URLs and deduplicating redirect targets is deferred to Milestone 3 (link discovery). | 2026-11-26 |
| D-36 | **429 and `Retry-After` before live crawling.** No real site may be fetched until the worker handles HTTP 429 and `Retry-After` appropriately: the attempt is not repeated before the server's delay, and repeated throttling backs off rather than retrying immediately. The fetcher already classifies 429/503 as retryable and parses `Retry-After` (seconds or HTTP date); the full retry and backoff policy and its failure demo remain Milestone 4 (POL-3, POL-4, FAIL-3). | 2026-11-26 |
| D-37 | **Task lifecycle and outcomes.** Asynq runs a task at most `CRAWL_MAX_RETRY`+1 times; a run is the last when its retry count (`asynq.GetRetryCount`) equals `asynq.GetMaxRetry`. The worker maps outcomes as follows: success → `done`; permanent failure (404, 403, 501, non-HTML, invalid document, refused fetch, unknown site) → `failed` and `SkipRetry`, so the task is archived at once; retryable failure with attempts left → `last_error` only, error returned for an Asynq retry; retryable failure on the last attempt → `failed`, error returned so Asynq archives the exhausted task. A response on a terminal failure is stored as the failed fetch (D-23). **Database errors are always returned as retryable errors, never as permanent failures.** Tasks are not retained after completion, so a task-ID conflict means the task is still pending, scheduled, active, retrying or archived. Every terminal failure therefore exists both as a `failed` row and as an archived task (the future DLQ). *Amended by D-52: with the site-wide stop, a 403 (and every other stop condition) stops the site and the URL waits as pending instead of failing; a task acts only on a queued row.* | 2026-11-26 |
| D-38 | **Local demo fixture site.** A `fixture-server` Compose service (`demo` profile, no published port) serves only the saved, licensed BIP fixtures; since Checkpoint D also a synthetic home page at `/` (D-44), bips.dev's recorded robots.txt, and weak `ETag` / `Last-Modified` validators with real 304 responses, and the demo site uses Site A's limits (250 pages, depth 1) so a crawl from its home page rehearses the live crawl. The production registry contains the code-defined site `bips-fixtures` fixed to exactly `http://fixture-server:8080`, which is the **only** site with fetching enabled; a guard test fails if any other site is enabled or this origin changes. bips.dev stays disabled (D-27). An early piece of the local test server (D-10). | 2026-11-26 |
| D-39 | **Retry delays.** Exponential backoff from `RETRY_BASE_DELAY` (doubling per retry, capped at 15 min) with equal jitter, and **never sooner than a server's `Retry-After`**, which is never shortened or ignored: numeric values of any size and HTTP dates are honored, and values too large to represent are treated as the longest possible delay. Because Asynq stores retry times in whole seconds, a 1 s margin is added to `Retry-After` so a retry can never run early. The crawler waits at most 6 h (`queue.MaxRetryAfter`): a longer `Retry-After` is handled explicitly — the crawl URL is marked `failed` with the requested delay in its reason and the task is archived (for admin retry later, D-31), instead of being retried early. Covers part of D-36; failure demos remain Milestone 4. *Amended by D-51/D-52: with the site-wide stop, such a response stops the site and the URL waits instead of failing.* | 2026-11-26 |
| D-40 | **Integration-test isolation.** PostgreSQL: the database name must end in `_test`, and test packages serialize on a PostgreSQL advisory lock (CI also runs `-p 1`). Redis: `TEST_REDIS_ADDR` must be set explicitly and be a loopback address; tests use only database 15 (the services use 0) and refuse to wipe it if it holds keys without the tests' marker key. The Compose Redis is never published to the host. | 2026-11-26 |
| D-41 | **Atomic submission.** A crawl run and all its seed URLs are inserted in one transaction, after validating that every URL normalizes, belongs to the same registered site, has fetching enabled and is listed once. The dispatcher therefore never sees, or finishes, a partially submitted crawl. The same applies later to discovered URLs (Milestone 3): they must be inserted in the transaction that completes their parent. | 2026-11-26 |
| D-42 | **Discovery and enqueueing** (resolves O-2). The worker adds a page's discovered URLs as `pending` crawl URLs **in the same transaction that completes the page**; only the dispatcher enqueues them. The `(crawl_id, url)` constraint is the shared seen set (D-13). The site adapter marks each link record-only, follow (depth + 1) or follow-at-same-depth (pagination); only links on the site's own origin are ever crawled (domain limit, T2-8). The store locks the crawl row while adding children and enforces `max_depth` (T2-9) and `max_pages`, counting every crawl URL including seeds (T2-10), so concurrent workers never exceed the limit. Because children appear in the transaction that completes their parent, a crawl always has a pending or queued URL until its last children exist, and the existing `FinishCrawls` statement cannot finish it early (covered by a regression test). | 2026-11-27 |
| D-43 | **Link storage.** `page_links` holds one row per distinct (source page, normalized target URL, link text), with `internal` and the first and last fetch that saw it. A repeated job writes nothing; a re-crawl only moves `last_seen_fetch_id` and adds new links. Works for listing pages, which have no version. | 2026-11-27 |
| D-44 | **Site A scope and listing pages.** The bips.dev crawl starts at the home page, a *listing page*: it is stored with its raw response and links, completes successfully, and creates **no document version**. Only BIP pages are followed, in canonical form `/<n>/`; limits 250 pages, depth 1. **Home page fixture (amended 2026-11-27, user decision):** instead of an authorized fetch of the real home page, tests and the demo use a **synthetic** home page written for the project, linking to the three saved BIPs; it imitates only what the compliance check recorded about the real page. Its structure is therefore an assumption, checked during the authorized live crawl (preflight checklist in [compliance.md](compliance.md): the home page must yield about 219 BIP links). | 2026-11-27 |
| D-45 | **robots.txt rules**. A hand-written parser for the core of RFC 9309: groups by user agent (`BlockchainGovernanceWatch`, then `*`), longest match wins, `Allow` wins ties, `*` and `$` wildcards, files up to 500 KiB; 2xx is parsed, 4xx allows everything. **An explicit `Disallow` is a permanent outcome** (the URL fails, no request is sent). **An unavailable robots.txt (429, 5xx, network error) is temporary:** no page is fetched while it is unavailable, and the crawl URL is retried with backoff, honoring `Retry-After`, instead of failing immediately. *Amended by D-53: 401 and 403 no longer allow everything; they stop the site (or, without the stop, count as unavailable).* | 2026-11-27 |
| D-46 | **robots.txt cache**. Cached in Redis and shared by all workers: 24 h for a parsed or 4xx result, a short time for "unavailable". The first fetch for a host is coordinated across workers with a short Redis lock, so simultaneous cache misses send one request while the others wait for the result; the lock winner re-checks the cache first, in case another worker finished between its cache miss and its lock. robots.txt requests and redirects go through the shared rate limiter. Failures that say nothing about the site (our own rate limit being busy, shutdown, Redis errors) are not cached; if the cache cannot be read, nothing is fetched and the URL is retried. A robots.txt redirect that leaves the site is treated as unavailable (stricter than RFC 9309, which allows following it). | 2026-11-27 |
| D-47 | **Shared rate limiter**. A per-host "next free slot" in Redis, reserved atomically with a Lua script; every request (pages, robots.txt, redirects) reserves a slot and waits for it, so all workers together never exceed the site's rate (bips.dev: 1 request/s). A slot more than 45 s away retries the task later instead of waiting. **Late wake-ups:** a worker that wakes more than 10 ms after its slot (`ratelimit.LateTolerance`) gives up that slot and reserves a new one, so a delayed worker cannot send its request just before the next worker's; requests to a host leave the workers at least `interval − 10 ms` apart. After 3 late wake-ups in a row the task is retried later. | 2026-11-27 |
| D-48 | **Crawl mode and conditional requests** (implemented in Checkpoint C). Incremental crawls send `If-None-Match` / `If-Modified-Since` from the page's latest successful fetch; full crawls send none. A 304 stores a fetch without a body, completes the URL as unchanged, and discovers children from the page's stored links. **An unexpected 304** (no valid stored representation to compare with, a representation superseded by a newer fetch before the 304 is recorded, or a 304 to an unconditional request) is never treated as done: the worker fetches the page again without conditional headers. The validators come only from the page's latest successful fetch; links keep their follow decision (`page_links.follow`) so a 304 can continue discovery; the recovery request after an unusable 304 is unconditional with `Cache-Control: no-cache`, and a second 304 fails the URL. | 2026-11-27 |
| D-49 | **Turning on live fetching** for bips.dev is its own checkpoint and pull request, made only after explicit authorization, with `CRAWLER_CONTACT` enforced in code and conservative limits (Checkpoint E). | 2026-11-27 |
| D-51 | **Site-wide stop** (Checkpoint E1). A stop is a PostgreSQL row (`site_stops`, one active stop per site, history kept), so it survives a Redis loss; only a person clears it. **Checked immediately before every network request** (after the robots.txt check and the rate-limit wait; first request, each redirect, robots.txt) and **fails closed**: if the stop cannot be checked, or a response's stop rules cannot be applied, nothing is sent or used and the task is retried. **Stops at once on:** 403; 401, 407, 511; 451; a bot challenge or CAPTCHA (`cf-mitigated` header or HTML markers found with CSS selectors, whatever the status); a `Retry-After` over 6 h. **Throttling:** 2 consecutive 429 or 5xx responses (except 501, 505), a fixed threshold. Consecutive means in **send order**: each authorized request gets the site's next sequence number in Redis, which also keeps the numbers of recent throttled and successful requests; the site stops when two throttled requests are known with no success sent between them, so responses arriving out of order can bring a stop forward, never delay it. Redis losing that state loses only the count, never a recorded stop. **Unavoidable race:** a request authorized just before another worker commits a stop is still sent and its response handled (a further stop is a no-op); it is not cancelled. At 1 request/s the window is about one response time: usually no extra request, at most one per second of the triggering response's latency, bounded by `FETCH_TIMEOUT`. After the commit, no new request is authorized. A real site is never fetched without the stop. | 2026-11-27 |
| D-52 | **Waiting URLs and queued-only tasks** (Checkpoint E1; amends D-37 and D-39 for stopped sites). A task of a stopped site sends nothing, moves its row `queued → pending` (guarded by `state = 'queued'`) and **completes**, so the task is removed, no retry is used and nothing is archived; this includes the URL whose response caused the stop and a `Retry-After` over 6 h, which therefore wait instead of failing. The dispatcher does not claim rows of a stopped site, and reconciliation only ever looks at queued rows, so nothing is re-enqueued during a stop; queued rows whose task Redis lost get a new task that simply waits. After a resume the dispatcher claims the rows and creates new tasks with the same IDs, starting again at attempt 1 (`last_error` is kept). **A task acts only on a queued row:** a pending row belongs to the dispatcher, so a leftover task never fetches a waiting URL. If a resume lands while a parked task is still being removed, the claim conflicts with the old task ID, the existing conflict handling keeps the row queued, and reconciliation re-enqueues it after `DISPATCH_STALE_AFTER`: delayed, never lost. Tasks waiting for a retry are left alone; when they run, they wait (still stopped) or fetch (resumed), never before their `Retry-After`. Without a stopper (tests of the retry machinery) D-37 and D-39 apply unchanged. | 2026-11-27 |
| D-53 | **robots.txt 401/403 and resuming** (Checkpoint E1; amends D-45, stricter than RFC 9309). A 401 or 403 (or a bot challenge) on robots.txt stops the site instead of being cached as "allow everything"; a stopped site's robots.txt result is never cached, and without a stopper a 401/403 is cached as *unavailable* (fetch nothing), never as allow-all. Other 4xx still allow everything. **Resume is manual only** (`crawlctl resume-site`, with a note): it first deletes the site's cached robots.txt result and its throttling state in Redis, then clears the PostgreSQL stop; if the Redis step fails the site stays stopped. The first request after a resume is therefore a fresh, rate-limited robots.txt check. Rejected: automatic resume or a cool-down timer (the checklist requires the cause to be understood first), and a Redis-only stop flag (lost with Redis data). | 2026-11-27 |
| D-54 | **bips.dev enabled; the contact gate is per request** (Checkpoint E2; amends D-50 and D-32's "disabled until"). `FetchEnabled` is set for bips.dev in `production.SiteA` only; the shared `bips.Site()` definition stays disabled for tests. The worker no longer refuses to start without `CRAWLER_CONTACT` (that would stop the local demo from a clean checkout, GR-4): it logs a warning, and the fetcher still refuses every real-site request (pages, robots.txt, redirects) before any network access without a contact or without the site-wide stop; `crawlctl submit` refuses a real site without a contact. Enabling fetching does not authorize a crawl: the live crawl (E3) needs explicit authorization. | 2026-11-27 |
| D-50 | **Crawler contact fails closed** (implements D-33; Checkpoint D). A site is either *local* (`Site.Local`: a local test server or the Compose demo fixture server; validation accepts it only for loopback, `localhost`, single-label and `.test` hosts) or real, which is the default. A real site is never contacted without `CRAWLER_CONTACT`: the fetcher, which builds the User-Agent from the contact and nothing else, refuses it before any network access (pages, robots.txt and redirects), and the worker refuses to start while a real site has fetching enabled and no contact is set. Rejected: deciding by scheme or host pattern at fetch time (implicit, easy to get wrong), and a check only at startup (a fetcher built elsewhere would not be covered). | 2026-11-27 |

## 11. Open decisions

To be decided with the user before the milestone that depends on them.

| # | Decision | Notes |
|---|---|---|
| ~~O-1~~ | ~~**Seen set:** PostgreSQL unique constraint vs. Redis set (or both).~~ | **Resolved → D-13** (PostgreSQL uniqueness constraint per crawl run). |
| ~~O-2~~ | ~~**Who enqueues discovered URLs:** workers enqueue directly with the dispatcher as a safety net, or only the dispatcher enqueues.~~ | **Resolved → D-42** (workers insert discovered URLs; only the dispatcher enqueues). |
| O-3 | **Dead-letter queue storage:** Asynq archived tasks vs. a PostgreSQL table (or archived tasks mirrored to PostgreSQL). | Must show URL, last error, attempt count and support admin retry. Partly settled by D-24: exhausted jobs are archived in Asynq and their `crawl_urls` row becomes `failed`; admin listing and retry are Milestone 4, and retry must follow D-31. Since D-37 every terminal failure is also an archived Asynq task (payload = crawl URL ID, last error, retry count). |
| O-4 | **Headless browser deployment:** Chrome inside the worker image vs. a separate headless-browser container reached over CDP. | Image size, isolation, bounded concurrency; "each component in its own container". |
| O-5 | **API authentication mechanism** (e.g. sessions vs. tokens) and how admin/viewer users are provisioned without committing secrets. | Must work for API and UI login. |
| O-6 | **Full-text search implementation.** | Likely PostgreSQL full-text search (no new infrastructure) — to confirm. |
| O-7 | **OpenAPI approach:** hand-written spec vs. generated from code. | Must stay in sync with endpoints. |
| ~~O-8~~ | ~~**Linters** for Go in CI.~~ | **Resolved → D-16** (golangci-lint). |
| O-9 | **Rejected alternatives** for each main technology choice in the report — not only language (Go) and queue (Asynq), but also database, HTML parser, headless rendering, API framework, web UI (React + Vite already rejected, D-14), orchestration and CI. | Required by REP-6 ("each main technology choice with one alternative you rejected and why"), plus T1-1 and T3-2. Documented incrementally during development, as each technology is first used. |
| O-10 | **Sample data export format** (≥100 documents per site, ≥1 multi-version). | Deliverable DEL-3. |
| O-11 | **Autoscaler design** (bonus): how a queue-length-driven scaler controls Compose workers. | Only after mandatory work. |

## 12. Risks

| # | Risk | Mitigation |
|---|---|---|
| R-1 | **Theme coherence:** Sites A and C are Bitcoin; Site B is Cardano. The assignment requires a shared theme so Phase 2 can combine information across sites; Bitcoin–Cardano cross-site answers may be weak. | Frame the theme as governance/improvement processes across ecosystems; justify it in the report; revisit Site B if verification fails. |
| R-2 | **Site B feasibility:** the ≥100 usable individual documents minimum is **still unverified**. `/robots.txt` returns the app's HTML (HTTP 200) instead of a valid robots.txt, so there are no machine-readable crawl rules; terms and documentation are only preliminarily reviewed. Rendering stability is untested. | Verify the document count and finish the terms review before building its adapter; document how the invalid robots.txt is handled; replace the site if any check fails. |
| R-3 | **Site C compliance:** robots.txt has a sitemap directive and no explicit disallow rules, and historical forum-administrator guidance asks for polite scraping and rate limiting. Terms and any bot protection are not yet fully documented; the crawl must stay limited to relevant boards. | Document terms and administrator guidance first; conservative rate limit consistent with that guidance; never bypass protection; choose another site if crawling turns out to be disallowed. |
| R-9 | **Site A compliance:** reviewed 2026-11-26 ([compliance.md](compliance.md)). robots.txt allows all paths; no terms of service were found, which is not the same as permission; BIP content is licensed per BIP, and some older BIPs declare no licence. | Polite 1 req/s shared limit, robots.txt enforced (Milestone 3) before any live crawl; commit only fixtures with an explicit permissive licence; stop if a bot challenge appears. |
| R-4 | **Benchmark realism:** a shared per-domain rate limit caps throughput on real sites, so speedup can only be measured against the local test server. | Benchmark on the local test server (D-10) with a permissive, explicitly configured rate limit (see §7, Scaling benchmark) and explain the rate-limit ceiling in the report. |
| R-5 | **Headless browser cost:** Chrome increases image size, memory and CI build time. | Use only for Site B; bound concurrency; decide O-4 early. |
| R-6 | **Crash-recovery timing:** recovery of a killed worker's job depends on Asynq's lease expiry, which must be short enough to demonstrate clearly. | Verify behavior and timing with a test before recording the video. |
| R-7 | **Asynq maturity:** Asynq is pre-1.0. | Pin versions; keep queue use behind a small internal interface only if needed (no speculative abstraction). |
| R-8 | **Schedule:** 2–3 weeks for code plus report and 10-minute video. | Work milestone by milestone against requirements.md; keep bonus last. |
