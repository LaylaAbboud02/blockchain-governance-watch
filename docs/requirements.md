# Requirements Checklist — Phase 1

This is the traceable requirements checklist and progress tracker for **Blockchain Governance Watch**, Phase 1.

## Sources

Requirements are taken only from these two local reference files (Git-ignored, not committed):

| Ref | File |
|---|---|
| **PDF** | `docs/assignment/Distributed Web Scraper — Phase 1 Crawling, Queuing & Distributed Workers.pdf` (7 pages, dated Nov 22, 2026) |
| **Notes** | `docs/assignment/Distributed-web-scraper-phase-1-additional-notes.txt` (instructor notes) |

Page references like `PDF p.3` point to the PDF page. Paths, framework names and tools that the PDF gives "as examples" are marked as such; the requirement is the behavior, not the example tool.

## Status legend

| Status | Meaning |
|---|---|
| NOT STARTED | No work done |
| IN PROGRESS | Partially implemented |
| DONE | Implemented and verified against the acceptance criteria |
| BLOCKED | Waiting on a decision or external factor (reason noted) |

Every requirement starts as **NOT STARTED**. Update the status only when the acceptance criterion has actually been verified.

---

## 0. General context (Notes)

| ID | Requirement | Source | Status |
|---|---|---|---|
| CTX-1 | Individual assignment: the code, report and video must be our own work. | Notes l.6; PDF p.1 | NOT STARTED |
| CTX-2 | Completing the assignment is required to pass the bootcamp and receive the certificate. | Notes l.8 | — (informational) |
| CTX-3 | Phase 2 extends the same system with new workers for embeddings, data extraction and RAG / GraphRAG. Phase 1 must be solid; "shortcuts taken here will cost you later". | Notes l.9–10; PDF p.1 | NOT STARTED |
| CTX-4 | After Phase 2, two students present their project (what was built, approach, key decisions). Keep decisions documented and justifiable. | Notes l.13 | — (informational) |

## 1. Ground rules (PDF p.1)

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| GR-1 | Work individually. | Repository history and deliverables are our own. | NOT STARTED |
| GR-2 | **No LLM or AI-based extraction in Phase 1.** Parse and clean with conventional code (selectors, parsers, rules). | No LLM/AI calls anywhere in the scraping or cleaning path. | DONE — M8 audit 2026-11-30: no LLM/AI client or call anywhere in the code or `go.mod`; extraction is goquery selectors and rules (the only `regexp` matches ad class/id tokens in `internal/clean`, not HTML). |
| GR-3 | No secrets in the repository; provide a `.env.example`. | `.env.example` exists and documents every setting; no credentials, tokens or passwords committed (checked in review). | DONE — M8 audit 2026-11-30: every environment variable the Go code reads is documented in `.env.example` (`FIXTURE_MODE` and the `BENCH_*` values added in M8); no credentials, tokens or private data in tracked files (the only e-mail addresses are BIP authors' in the saved, licensed BIP fixtures); `.env` and `docs/assignment/` are Git-ignored and untracked. Demo accounts are generated per run outside the repository. |
| GR-4 | The whole system starts from a clean checkout with one command (e.g. `docker compose up`). | Fresh clone + `docker compose up` brings up all services healthy, with no other setup step. A `.env` file is optional and only overrides the local-development defaults (D-15). | IN PROGRESS — M8: the clean export starts and becomes healthy with no `.env` (T1-5), from images prebuilt one at a time with a warm build cache. **Not verified locally: a cold `docker compose up --build`** — on this ≈ 2 GB Docker VM the parallel build gets the Go compiler killed for lack of memory, so the README documents building one image at a time first; CI builds every image cold. The API answers 503 until accounts are set in `.env` (D-65, by design). Since D-85 the default stack also builds the `browser-worker` image (729 MB with Chromium; a one-time download, about 45 minutes on the development connection). To be re-checked on the submitted commit. |
| GR-5 | Keep the structure of each page (headings, tables, links, versions) instead of flattening it into one text blob. | Stored documents contain separate typed blocks, links and versions. | IN PROGRESS |

## 2. Sites and compliance (PDF p.1–2)

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| SITE-1 | Three websites that **share a common theme**, so Phase 2 can answer questions combining information from more than one site. | Theme and site overlap justified in the report. ⚠ See architecture risk R-1 (Site B is Ethereum since D-79: Forkcast's AllCoreDevs calls, where EIPs are decided for upgrades; A and C are Bitcoin). | NOT STARTED |
| SITE-2 | Site A: mostly static HTML. (Planned: bips.dev) | Site A crawled with plain HTTP fetching. | NOT STARTED |
| SITE-3 | Site B: content rendered by JavaScript. (Selected 2026-12-01, D-79: forkcast.org AllCoreDevs calls; GovTool replaced) | Site B crawled with the headless browser; content not present in raw HTML is extracted. | DONE (verified 2026-12-02; results pending senior review) — Forkcast adapter and browser safeguards (D-80) verified on sanitized real pages rendered by the 2026-12-01 feasibility probe (call content absent from the initial HTML) and on a synthetic site (`e2e.TestSiteBPracticeRun`: 120 documents, content only in the rendered DOM). Registered pilot-only. **Live pilot accepted 2026-12-01 (crawl 39):** the listing and 2 call documents rendered by the headless browser, with transcripts, summaries and decisions absent from the initial HTML; decisions de-duplicated afterwards (D-83). **Full crawl 40 (2026-12-01): 56 valid call documents rendered by the browser (transcripts, summaries, decisions; none in the initial HTML), accepted as a partial dataset; not a completed full crawl** (stopped at the second connection failure). **Continuation (D-84, 2026-12-02): crawls 41 and 42 added 3 + 59 valid call documents rendered by the browser, no failure; Site B holds 118 call documents** (transcripts, summaries on all, decisions where the page has them; none of it in the initial HTML). GovTool's adapter kept disabled (`e2e.TestGovToolPracticeRun`). |
| SITE-4 | Site C: a paginated or infinite-scroll website containing 500+ pages. (Planned: bitcointalk.org) The 500+ refers to the site's content pages, not necessarily 500 separate pagination screens. | A crawl of Site C discovers **500+ distinct content pages by following its pagination** (listing/board pages lead to the content pages), demonstrated by the stored page count for that crawl. | DONE — 2026-12-01 full crawl of bitcointalk.org board 6 (crawl 36, accepted): following the board's pagination, **535 distinct topic first pages** discovered from 65 listing pages (600 crawl URLs, depth 1), within a hard budget of exactly 601 requests (robots.txt + 600 pages, all HTTP 200, no redirect, no retry); 535 topics with stored documents, 529 substantive (excluding 6 MOVED notices), 532 versions stored by this crawl. Details and limitations (source encoding anomaly in one 2011 post, 3 relative reply dates, completion-time vs. send-time evidence) in [compliance.md](compliance.md). Before: synthetic forum (M5-B), pilot 2 (2026-11-30, 15 requests). |
| SITE-5 | Scraping sandboxes such as `books.toscrape.com` may be used for at most one site. | At most one sandbox site used (currently none planned). | NOT STARTED |
| COMP-1 | Honor each site's `robots.txt`. | See POL-1; documented per site in the report. Per-site record: [compliance.md](compliance.md) (Site A reviewed 2026-11-26; Site C reviewed 2026-11-30 and re-read 2026-12-01 before the full crawl: no rules, everything allowed; enforced live by the crawler (fetched once per crawl); Site B (Forkcast) recorded 2026-12-01 by the feasibility probe: plain text, everything allowed for this crawler, and a valid plain-text robots.txt is required at runtime (D-80); re-read before the pilot, and by the user on 2026-12-02 with the terms before the continuation). | IN PROGRESS |
| COMP-2 | Honor each site's terms of service; if the terms forbid crawling, pick another site. | ToS reviewed and recorded for each site before its adapter is built. Site A reviewed 2026-11-26 in [compliance.md](compliance.md); Site C reviewed 2026-11-30 (administrator guidance ≤ 1 request/s for bots, forum rules without conflict, **no separate terms of service located**); Site C crawled at 1 request / 2 s, half the guidance (2026-12-01); Site B (Forkcast): no terms page found; content reuse checked 2026-12-01 from public documentation (no explicit terms for transcripts and AI summaries; kept private and out of Git, compliance.md). | IN PROGRESS |
| COMP-3 | Use a descriptive `User-Agent` with a contact address. | All requests (HTTP and headless) send the configured UA; contact address comes from configuration, not hardcoded. HTTP: done, and since Milestone 3 Checkpoint D a real site is never fetched without `CRAWLER_CONTACT` (D-50; checked per request and at submission since Checkpoint E2, D-54). Headless: since M5-A every browser request is sent by the HTTP fetcher with the same User-Agent and contact rule, and Chrome's own User-Agent is set to it (D-59); verified on local fixtures only. | IN PROGRESS |
| COMP-4 | Do not crawl behind logins, paywalls or CAPTCHAs. | Crawl boundaries exclude such pages. Since Milestone 3 Checkpoint E1 a 401, 407 or 511, a CAPTCHA or a bot challenge stops the whole site until a person resumes it (D-51). Paywall detection and Sites B and C are still to come. | IN PROGRESS |
| COMP-5 | Do not try to bypass bot detection. | No evasion techniques (UA spoofing, fingerprint evasion, CAPTCHA solving). Since Milestone 3 Checkpoint E1 a detected challenge stops the site instead of being retried (D-51). | IN PROGRESS |

## 3. Task 1 — Environment setup (PDF p.2) — *Environment and CI, 10 pts*

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T1-1 | **Language:** choose one and justify it briefly against one alternative. | Report contains Go vs. one alternative with reasons. | NOT STARTED |
| T1-2 | **Git:** GitHub or GitLab with a meaningful commit history (not one giant commit). | Repo on GitHub; history of small, coherent commits. | IN PROGRESS |
| T1-3 | **CI:** on every push, run the linter, the unit tests and the container builds. | CI workflow triggers on push and runs lint, unit tests and all image builds; passes on the submitted commit. | IN PROGRESS — lint, unit tests, integration tests and image builds run on every push; since M8 the build job also builds the profiled images (`crawlctl`, `fixture-server`, `bench-server`). Passing on the submitted commit is still to be confirmed (DEL-1). |
| T1-4 | **Containers:** each component runs in its own container. | Every component (API, worker, dispatcher, UI, DB, Redis, etc.) is a separate Compose service. | DONE — D-85 (2026-12-02): every component is a separate Compose service, the browser worker included (`browser-worker`: the worker binary in browser mode in its own Chromium image, started by the default `docker compose up`). Verified by `scripts/demo/browser.sh` in the isolated project `bgw-m8`, on the local synthetic Forkcast site only: 39 of 39 checks passed (including the real-site refusal) (separate container, non-root, read-only, no capabilities, Chrome's sandbox on, browser queue only, budget enforced, 20 documents rendered in the container, 144 = 144 requests). Also run by the CI job "Browser worker container". The container is for local demonstration and testing: it refuses real sites (`BROWSER_REAL_SITES` pinned to false, `TestBrowserWorkerRefusesRealSitesByDefault`). The live Site B crawls (39 to 42) used the host browser worker, kept as the authorized fallback. |
| T1-5 | A `docker-compose.yml` starts everything and allows `docker compose up --scale worker=4`. | Command succeeds with 4 workers consuming jobs (no fixed container names/ports on the worker service). | DONE — M8: a clean export of the repository (no `.env`) started with `docker compose -p bgw-m8 up -d --scale worker=4`: all services healthy, `GET /health` reports 4 worker processes / 16 slots, and all 4 containers processed tasks of a 601-URL crawl (294/310/303/295). The images were built beforehand one at a time **with a warm Docker build cache** (layers from earlier builds of the same sources), so this verifies startup and scaling, not a cold image build; cold builds of every image run in CI. |
| T1-6 | Settings come from environment variables. | All configuration (DB/Redis URLs, rate limits, UA, crawl limits, credentials) read from env vars. | DONE — M8 audit 2026-11-30: database and Redis URLs, rate-limit-relevant crawl settings, User-Agent contact, crawl limits, retries, timeouts, API accounts and the benchmark site all come from environment variables (`internal/config`, `.env.example`); per-site rates and hosts are code-defined by design (D-26). |
| T1-7 | **Tests:** unit tests for URL normalization, using saved HTML files rather than live sites. | Tests exist and pass in CI; no network access. | DONE — `internal/urlnorm` unit tests (no network) and adapter tests on saved HTML fixtures; run in CI. |
| T1-8 | Unit tests for robots.txt checks. | As above. | DONE |
| T1-9 | Unit tests for change detection. | As above. | DONE |
| T1-10 | Unit tests for HTML cleaning, using saved HTML fixtures. | As above; fixtures for each site stored in the repo. | IN PROGRESS |

## 4. Task 2 — Scraping module (PDF p.2–3) — *20 pts*

### 2.1 Fetching

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T2-1 | Support plain HTTP fetching for static pages. | Static site pages fetched without a browser. | IN PROGRESS |
| T2-2 | Support a headless browser for JavaScript pages. | JS-rendered content obtained via headless browser. | DONE (verified 2026-12-02; results pending senior review) — M5-A: `internal/browser` (chromedp, D-59). Site B sprint: integrated in the worker (`BROWSER_WORKER`, queue `crawl-browser`, D-63) with the four M5-B gates (rendered challenge stop, task bound, rendered and initial HTML stored, browser closed on shutdown); synthetic end-to-end crawl of 150 rendered pages. 2026-12-01 (D-79, D-80): real browser sites allowed with the rendered-page check; resource scope, per-site render bounds, settle, challenge check before readiness, no conditional requests, robots.txt requirement; synthetic Forkcast crawl of 121 rendered pages; host browser worker for the pilot (O-4 smallest option). Live pilot accepted (crawl 39, D-82); full crawl 40 rendered 56 call documents (partial dataset). D-84: crawl-scoped, header-fresh script cache with per-page accounting, tested offline. Continuation run live (crawls 41, 42: 62 more rendered call documents; script cache verified live). D-85: the browser worker also runs in its own container with Chromium (validated on the local synthetic Forkcast site; Chrome's sandbox on). |
| T2-3 | Fetch method chosen **per site in configuration**. | Site config selects HTTP vs. browser. | DONE — `Site.Method` selects the fetcher (`fetch.Methods`) and, since D-63, the queue and worker kind (`queue.NameFor`, dispatcher routing; `e2e.TestSiteBPracticeRun`). Real browser site: Forkcast (crawls 39 to 42); since D-85 the `crawl-browser` queue is served by the `browser-worker` container and the plain-HTTP queue by `worker` (`scripts/demo/browser.sh`). |
| T2-4 | Do not render every page in a browser. | Only browser-configured sites use the headless browser. | IN PROGRESS — M5-A: the HTTP fetcher refuses browser sites and the browser fetcher refuses HTTP sites (`TestEachEntryPointRefusesTheOtherMethod`, `TestRefusesSitesOfOtherMethods`). |
| T2-5 | Parse with an HTML parsing library, not regex. | goquery (or similar) used; no regex-based HTML parsing. | DONE — M8 audit 2026-11-30: goquery (and `golang.org/x/net/html` through it) everywhere; no regex-based HTML parsing. |
| T2-6 | Normalize URLs. | Normalization covered by unit tests (T1-7). | DONE — `internal/urlnorm`, covered by unit tests (T1-7); the deduplication key of the seen set (D-13). |
| T2-7 | Keep a **"seen" set shared by all workers**. | Two workers never both enqueue/process the same normalized URL as new within a crawl (beyond tolerated at-least-once retries). | DONE |
| T2-8 | Limit each crawl by **domain**. | Off-domain links are recorded but not crawled. | DONE |
| T2-9 | Limit each crawl by **depth**. | Links beyond configured depth are not fetched. | DONE |
| T2-10 | Limit each crawl by **page count**. | Crawl stops scheduling after the configured page count. | DONE |

### 2.2 Politeness

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| POL-1 | Check **every** URL against the site's `robots.txt` before fetching. | Disallowed URLs are never fetched; covered by unit tests (T1-8). | DONE |
| POL-2 | **Rate-limit per domain (host name), shared by all workers.** With 8 workers and 1 req/s, the site gets at most 1 req/s in total. A per-worker delay does not satisfy this; use a shared store (e.g. Redis token bucket). | Measured request rate to a host stays at the limit regardless of worker count (demonstrable against the local test server). | DONE — shared Redis limiter at send time (D-47, D-62 merged in PR #19). R-10 resolved: `TestRateLimitIsSharedByAllWorkers` and `TestRateLimitHoldsWhenARequestIsDelayedAfterItsSlot` pass in CI and, since the fix, locally on the development Mac (10/10 each under `-race`, 2026-11-30; the original test failed 8/8 there before PR #19). Measured in the M8 benchmark: 602 limiter releases for 602 requests per run. Residual: connection set-up after the claim (R-10). |
| POL-3 | On **429, 503 or connection errors**, retry with **exponential backoff and jitter**. | Retries observed with growing, jittered delays. Since Milestone 3 Checkpoint E1, 2 consecutive 429/5xx responses stop the site instead (D-51); isolated ones and connection errors are still retried. | DONE — M4-A: `TestFailAlwaysTimingOutIsDeadLettered` observes request gaps within the equal-jitter envelope [B·2ⁿ/2, B·2ⁿ] (±1 s Asynq scheduling) and growing (e.g. 1.2 s, 2.0 s, 6.0 s with B = 2 s); `TestServerSchedulesRetriesWithThePolicy` shows the worker server uses the policy for handler errors and crash recovery; jitter itself by `TestRetryPolicyJitterVaries`. Isolated 429/503: `TestFailRetryAfterIsHonored`, `TestRetryableFailureThenSuccess`. |
| POL-4 | Honor `Retry-After`. | Next attempt is not earlier than `Retry-After`. **Must be handled, together with 429, before any live crawling (D-36).** | DONE — M4-A: `TestFailRetryAfterIsHonored` (429 with `Retry-After: 2` retried ≥ 2 s later; 503 with an HTTP date retried after that date, with the site-wide stop active); never shortened for large values (`TestRetryPolicyNeverShortensLongRetryAfter`); over 6 h stops the site (`TestLongRetryAfterStopsTheSite`). |

### 2.3 Deduplication and re-crawls

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| DED-1 | Store a content hash for each page and skip content you already have. | Unchanged content is not re-stored as a new version. | DONE |
| DED-2 | On a re-crawl, only pages whose content changed produce a new version. | Incremental re-crawl creates versions only for changed pages. | DONE |
| DED-3 | Use `ETag` / `Last-Modified` where the site supports them; content hash otherwise. | Conditional requests sent when validators exist; 304 handled as unchanged. | DONE |
| DED-4 | (Allowed approach) To show versioning, serve a copy of a few pages from a local test server and edit them between crawls. | Versioning demo possible via the local test server. | DONE — M8 (`scripts/demo/versioning.sh`, D-72/D-74): a 20-page copy of the local benchmark site; full crawl → 20 × version 1; unchanged incremental crawl → 21 × 304, no version; controlled fixture edit (`BENCH_EDITED=7`) → page 7 version 2 (1 × 200, 20 × 304); both versions read back through `GET /documents/{id}/versions/{n}` and shown in the web UI (screenshots). No real-site document touched. |

## 5. Task 3 — Distributed workers and fault tolerance (PDF p.3–4) — *25 pts*

### 3.1 Queue and workers

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T3-1 | Distribute crawl tasks through a job queue. | Crawl tasks flow through Asynq/Redis. | DONE |
| T3-2 | Justify the queue against one alternative. | Report contains Asynq vs. one alternative with reasons. | NOT STARTED |
| T3-3 | Workers are **separate, stateless containers** sharing only the queue, database and cache. Threads/processes inside one container do not count. | Worker service holds no local state; scaling to N containers works. | DONE — M8: workers are stateless containers sharing only Redis and PostgreSQL; 1, 2, 4 (and, diagnostically, 8) worker containers crawled the same 600 pages with tasks spread over all of them and identical results (BEN-1). |
| T3-4 | Jobs may run more than once → database writes must be **idempotent** (running a job twice = running it once). | Test or demo: running the same job twice yields identical DB state (no duplicate versions/links). | DONE |
| T3-5 | ⚠ Grading cap: workers as processes on one machine instead of separate containers score **at most 10 of 25** points. | Separate worker containers used. | DONE — every benchmark and failure demonstration uses separate worker containers (`--scale worker=N`), not processes or goroutines. |

### 3.2 Failure scenarios — each must be demonstrated in the video

| ID | Scenario | Expected behavior | Status |
|---|---|---|---|
| FAIL-1 | A worker is killed mid-task (`docker kill`) | Another worker picks the job up; nothing is lost or duplicated. | DONE — M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): the task running in worker **container** `bgw-m8-worker-1` (found in Asynq's running-task record) was SIGKILLed with `docker kill` (exit 137); `bgw-m8-worker-2` recovered and completed it 128 s later (Asynq lease); 1 stored fetch, 1 page, 1 version, nothing in the DLQ, no lost or duplicated work across the dataset. Before: `TestFailWorkerKilledMidTask` (process kill, M4-A). Still to be shown in the video (VID-4). |
| FAIL-2 | Network timeout | Retry with backoff, then success or the dead-letter queue. | DONE — M4-A: `TestFailTimeoutThenSuccess` (timeout, then success; nothing stored for the timeout) and `TestFailAlwaysTimingOutIsDeadLettered` (4 attempts with growing backoff, then archived). Not yet shown in the video (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): a 15 s delay against `FETCH_TIMEOUT=10s` timed out once and succeeded on attempt 2 (only the 200 stored); an always-delayed URL failed after 4 attempts with growing gaps and reached the DLQ. |
| FAIL-3 | Throttling (429) | Backoff, `Retry-After` honored. | DONE — M4-A: `TestFailRetryAfterIsHonored`; a second consecutive 429/5xx stops the site instead of being retried again (D-51): `TestFailRepeatedThrottlingStopsTheSite`, `TestThrottlingStopsTheSite`. Not yet shown in the video (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): 429 with `Retry-After: 5` was retried 9.25 s later at the server, then succeeded; no site stop. |
| FAIL-4 | A URL that always fails | After N attempts it moves to the dead-letter queue with its error. | DONE — M4-A: an always-timing-out URL fails after exactly `CRAWL_MAX_RETRY`+1 attempts; PostgreSQL (`failed`, `last_error` with URL and cause) and the archived Asynq task (same error, retry count, crawl URL ID) agree, and reconciliation leaves it alone (`TestFailAlwaysTimingOutIsDeadLettered`; always-503 without the stop: `TestRetriesAreExhaustedExactly`). With the site-wide stop, a URL that always answers 429/5xx stops the site after its second response and waits instead (D-51, `TestFailRepeatedThrottlingStopsTheSite`). Demonstration approach approved as D-55. Not yet shown in the video (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): the always-timing-out URL is in `GET /dlq` with URL, last error ("gave up after 4 attempts") and attempts. |
| FAIL-5 | (Suggested) A small local test server that returns delays and errors on demand reproduces these without stressing real sites. | Local test server supports delay / timeout / 429 + Retry-After / always-fail behaviors. | DONE — M4-A: `internal/failsim`, mounted in the demo `fixture-server` and the e2e test server: `fail=<status>`, `retry_after=`, `delay=`, `times=` query parameters (`internal/failsim` and `cmd/fixtureserver` tests). |

### Dead-letter queue

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| DLQ-1 | The DLQ keeps each failed job's **URL, last error and attempt count**. | DLQ entries show all three fields. | DONE (CLI and API) — M6: `GET /dlq` (admin) shows the same entries (API-7). Before: M4-B: `crawlctl dlq list` shows URL, last error and attempts (with retry limit, crawl ID and the PostgreSQL state, flagging discrepancies), paginated and read-only; it shows the tasks Asynq retains (90 days, at most 10,000), not the full failure history (D-57) (`internal/dlq` tests; `TestDLQListPagesTheArchiveReadOnly`; `TestR11WorkerKilledOnItsFinalAttempt`). |
| DLQ-2 | Admins can retry jobs from the DLQ. | Retried job runs again and, if it now succeeds, leaves the DLQ. | DONE (CLI and API) — M6: `POST /dlq/{id}/retry` (admin role) runs the same `dlq.Retry`; `TestAPIEndToEnd` shows a retried local job leaving the DLQ. Before: M4-C: `crawlctl dlq retry CRAWL_URL_ID` (D-58), local sites only; real sites are refused. `TestAdminRetryRecoversAnArchivedJob` (retried job leaves the DLQ, completes once, crawl finished), `TestAdminRetryRefusesIneligibleEntries`, `TestAdminRetryRefusesRealSites`, `TestInterruptedAdminRetryIsRecovered`, `TestConcurrentRequeuesMoveTheRowOnce`, `TestFinishCrawlsDuringRequeueOfARunningCrawl` / `…OfAFinishedCrawl` (no crawl finished while a retried URL is queued), `internal/dlq` unit tests. "Admins" means whoever can run `crawlctl` against the stack: no authentication, and the stderr log is not a durable audit history (D-58). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): a 404 went straight to the DLQ; `POST /dlq/{id}/retry` (admin) ran it again, it completed and left the DLQ; a viewer got 403. |

### 3.3 Scaling benchmark

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| BEN-1 | Crawl the **same 500+ pages** with **1, 2 and 4 workers**, using a local test server or a site whose limits allow it. | Three runs over an identical page set. | DONE — M8 (D-72): the same 600 synthetic pages of the local benchmark site, full crawl on a fresh dataset, with **1, 2 and 4 separate worker containers**, 3 repeats each: 600/600 documents, 0 failures, 0 duplicates, 0 DLQ entries in every run (601 requests for 601 distinct paths at the server). Results in [benchmark.md](benchmark.md); raw data outside the repository; `scripts/bench/run.sh`. |
| BEN-2 | Report **time** and **pages per minute** for each run **in a chart**. | Chart included in the report. | IN PROGRESS — measured: median 44.2 s / 23.7 s / 14.9 s, 814 / 1,521 / 2,417 pages per minute (speedup 1.87× / 2.97×); `scripts/bench/summarize.go` writes `chart.svg` and CSV ([benchmark.md](benchmark.md)). The chart still has to go into the report (DEL-4). |
| BEN-3 | Explain where the speedup stops growing and why. | Analysis paragraph in the report. | IN PROGRESS — analysis written from measurements in [benchmark.md](benchmark.md): most likely the dispatcher's configured 50 tasks/s (`DISPATCH_BATCH`/`DISPATCH_INTERVAL`; 4 workers already at 48.8 pages/s in the parallel phase; a separate 8-container diagnostic, 15.6 s, gave no gain, with workers waiting for work), with a ≈ 2.5 s serial start and rising shared-PostgreSQL load contributing; not the rate limiter, workers, server or memory. To be carried into the report (REP-7). |
| BONUS-1 | **Bonus (5 pts):** scale workers automatically based on queue length. *(Optional; only after mandatory work is complete.)* | Worker count changes automatically with queue length, demonstrated. | NOT STARTED |

## 6. Task 4 — Data processing and storage (PDF p.4) — *15 pts*

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T4-1 | **Raw data:** store each fetched page's HTML, status code and fetch time. | Raw record per fetch with all three fields. | DONE |
| T4-2 | **Cleaning:** remove scripts, styles, navigation, footers and ads. | Cleaned output contains none of these (fixture tests, T1-10). | IN PROGRESS |
| T4-3 | Keep the page's structure (title, headings, paragraphs, lists, tables) as **separate blocks**. | Documents store ordered, typed blocks. | IN PROGRESS |
| T4-4 | **Schema:** validate every cleaned document against a schema (e.g. Zod, Pydantic or DB constraints). | Validation runs before persistence. | IN PROGRESS |
| T4-5 | Reject invalid documents **with a logged reason**. | Invalid input produces a log entry stating why; nothing invalid is stored. | IN PROGRESS |
| T4-6 | A document has at least: **ID, URL, site, title, content blocks, content hash, crawl time, version**. | All fields present and required. | IN PROGRESS |
| T4-7 | Add **site-specific fields** extracted with selectors where the site has clear structure. | E.g. BIP number/status/authors; governance action type/status; forum board/author/post date. | IN PROGRESS |
| T4-8 | **Content types:** besides text, handle at least one of tables (stored as rows and columns) or linked PDFs. **Decision: tables.** | Tables stored as rows and columns. | IN PROGRESS |
| T4-9 | **Versioning:** a re-crawl that changes a page creates a new version; old versions are kept. | Version history shows all versions. | DONE — store tests (`TestRecrawlVersioning`), e2e (`TestAPIEndToEnd`) and the M8 versioning demonstration (DED-4): a changed page gets a new version, old versions stay readable in the API and UI. Multi-version evidence is the local fixture demo, as the assignment allows. Real multi-version evidence since 2026-12-01: 8 Site C topics got version 2 in the full crawl after pilot 2 (fix, new replies, edited posts), 3 unchanged topics got none. |
| T4-10 | Pages that disappear are **marked removed, not deleted**. | Removed page keeps its history and is flagged. | DONE — M8 (D-73): migration 00007 (`pages.removed_at`, `removed_fetch_id`, `crawls.recheck_known`); only a direct, non-redirected 404/410 for a page with a document marks it; history and raw fetches kept; restored by a later success, removed pages always requested unconditionally; an incremental crawl re-checks known documents only on explicit request (`-recheck-known`, `recheck_known`, admin checkbox; default off, so targeted crawls stay targeted); `removed`/`removed_at`/`removed_fetch_id` in the API (OpenAPI) and a banner on the document page. Tests: `internal/store` `TestNotFoundMarksADocumentRemovedAndKeepsHistory`, `TestTemporaryFailuresNeverMarkAPageRemoved`, `TestNotFoundWithoutADocumentIsNotARemoval`, `TestRemovedPageIsRestoredAndKeepsItsHistory`, `TestOlderResponsesNeverOverrideNewerEvidence`, `TestDelayedSuccessCannotClearNewerRemovalEvidence`, `TestGoneIsRemovalAndTheNewestEvidenceIsKept`, `TestRedirectedNotFoundIsNotARemoval`, `TestOnlyAnExplicitRecheckAddsKnownDocuments`; e2e `TestRemovedPageLifecycle` (targeted crawl does not touch a page that left its listing; the explicit re-check marks it; restored unconditionally), `TestRedirectToNotFoundIsNotARemoval`; `internal/api` `TestCreateCrawlRecheckKnownIsExplicit`; `internal/webui` `TestRemovedDocumentIsFlagged`, `TestAdminStartsALocalCrawl`; demonstrated by `scripts/demo/versioning.sh` (targeted crawl leaves it alone, `-recheck-known` marks it removed, then restored, still version 1). |
| T4-11 | **Links:** for each page store the links it contains (source page, target URL, link text). | Link records exist; "which pages link to which" can be shown. | IN PROGRESS |

## 7. Task 5 — API (PDF p.5) — *10 pts*

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T5-1 | API documented with **OpenAPI/Swagger**. | OpenAPI spec served or included and matches implemented endpoints. | DONE — M6 (D-67): handwritten OpenAPI 3.1 `internal/api/openapi.json`, served at `GET /openapi.json` (authenticated); `TestOpenAPIDescribesExactlyTheImplementedRoutes` (router ↔ spec, both directions), `TestOpenAPISecurityAndRoles`, `TestOpenAPIReferencesResolve`, `TestHandlerResponsesMatchTheSpec` (real responses validated against the schemas). |
| T5-2 | Every endpoint **except the health check** requires authentication. | Unauthenticated requests get 401. | DONE — M6 (D-65, HTTP Basic): `TestEveryRouteButHealthNeedsCredentials` (no, wrong, crossed, empty and bearer credentials → 401 with a Basic challenge on every route; the route table is checked against the router by `TestRouteTableIsComplete`); missing configuration fails closed with 503 (`TestMissingAuthConfigFailsClosed`); e2e over HTTP in `TestAPIEndToEnd`. |
| T5-3 | Two roles: **admin** (manages crawls and failed jobs) and **viewer** (read-only). | Viewer gets 403 on admin endpoints. | DONE — M6: `TestRoles` (viewer → 403 on `POST /crawls`, `GET /dlq`, `POST /dlq/{id}/retry`, nothing written); e2e `TestAPIEndToEnd`. |
| T5-4 | Admins can call every viewer endpoint too. | Admin succeeds on all viewer endpoints. | DONE — M6: `TestRoles` (admin passes every route). |

Required endpoints (paths are suggestions; the capability is required):

| ID | Endpoint | Role | Purpose | Status |
|---|---|---|---|---|
| API-1 | `POST /crawls` | admin | Start a crawl (**full or incremental**) | DONE for local fixture sites (D-68): reuses `internal/submit`; `mode`, `max_pages`, `max_depth`; `TestCreateCrawlAcceptsLocalSites`, `TestCreateCrawlValidation`, e2e `TestAPIEndToEnd` (full crawls started over HTTP and completed). Every real site (bips.dev included) is refused with 403 before any database or network access by design (`TestCreateCrawlRefusesRealSites`, `TestAPIRefusesRealSites`); real crawls stay `crawlctl`-only with their own authorization. |
| API-2 | `GET /crawls/:id` | viewer | See a crawl's progress and errors | DONE — M6: status, mode, limits, created and last-activity times, counts by URL state, the site's active stop, the first 10 errors; all errors paged at `GET /crawls/{id}/errors`; `GET /crawls` lists crawls for the dashboard. `TestGetCrawlHasProgressStopAndErrors`, `TestGetFetchAndCrawlReads`, e2e `TestAPIEndToEnd` (2 done, 1 failed with its 404 error, then 3 done after the retry). |
| API-3 | `GET /pages/:id/raw` | viewer | Raw HTML and fetch details | DONE — M6: newest or `fetch_id` fetch with status code, fetch time, validators; raw body inside JSON (UTF-8, or base64 if not UTF-8), `initial_body` for browser sites, 304 without body pointing to the newest body fetch. `TestRawPageIsReturnedAsData`, `TestGetFetchAndCrawlReads`, e2e. |
| API-4 | `GET /documents`, `GET /documents/:id` | viewer | Cleaned documents, **filterable and paginated** | DONE — M6: latest version of each document (one entry per document), ordered by ID, `site` filter, `page`/`page_size`; one document with blocks, fields and the T4-6 fields. `TestDocumentReads`, `TestDocumentEndpoints`, e2e. |
| API-5 | `GET /documents/:id/versions` | viewer | Version history | DONE — M6: versions oldest first, and `GET /documents/{id}/versions/{n}` returns any stored version's content from PostgreSQL. `TestDocumentReads`, e2e `TestAPIEndToEnd` (a changed page gives version 2; version 1 still readable). |
| API-6 | `GET /search?q=` | viewer | Keyword search using a **real full-text index (not `LIKE '%term%'`)**, with **highlighted snippets** | DONE — M6 (D-66): GIN-indexed tsvector generated column (migration 00006), `websearch_to_tsquery`, latest versions by default, site filter, ranking, `ts_headline` snippets as plain-text match segments. `TestSearch*` (store), `TestMigration6IndexesExistingDocuments` (existing documents indexed by the migration), `TestSearchValidatesTheQuery`, `TestSearchSnippetsAreSegments`, e2e (newly crawled and re-crawled documents found). On a copy of the development database, all 220 stored versions were indexed. |
| API-7 | `GET /dlq`, `POST /dlq/:id/retry` | admin | Failed jobs and retry | DONE — M6: `dlq.List` and `dlq.Retry` reused (both queues, D-57/D-58 unchanged). e2e `TestAPIEndToEnd` (archived local job listed, retried, completed, DLQ empty; a second retry refused), `TestAPIRefusesRealSites` (bips.dev retry refused, nothing changed), `TestDLQRetryRefusesRealSites`. |
| API-8 | `GET /health` | public | Health, **queue length, active workers** | DONE — M6: API, PostgreSQL and Redis status (503 when one is down), queue length and per-queue counts for `crawl` and `crawl-browser`, worker processes vs. concurrency slots vs. running tasks (per queue), PostgreSQL backlog. `TestHealthReportsQueuesAndWorkers`, `TestHealthReportsUnavailableDependencies`, e2e `TestAPIEndToEnd` (2 workers, 4 slots), `TestAPIHealthWithRedisDown`. |

Additional endpoints for the web UI (Milestone 7, D-70, not required by the PDF): `GET /me` (viewer: the caller's user name and role) and `GET /sites` (viewer: registered sites, whether API crawls accept them, default limits, active site stop), both in OpenAPI and covered by `TestMeReturnsTheCallersRole`, `TestSitesListsRegistryWithStops` and the contract tests.

## 8. Task 6 — Web UI (PDF p.5) — *5 pts*

Function matters, not looks.

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| UI-1 | **Login**, with admin and viewer views. | Both roles can log in; admin-only controls hidden/blocked for viewers. | DONE — M7 (D-69, D-70): login through the API's `GET /me`; server-side sessions (HttpOnly cookie, idle and absolute expiry, logout), CSRF on every form, viewers never see admin controls and get 403 on admin routes. Verified: `internal/webui` tests (`TestLoginAsEachRole`, `TestLoginFailures`, `TestSessionExpiryAndLogout`, `TestViewerIsRefusedAdminActions`, `TestStateChangingFormsNeedCSRF`, `TestLoginTokensAreBoundToTheBrowserAndExpire`, `TestLoginAlwaysStartsAFreshSession`, `TestAbsoluteLifetimeIsNotExtendedByPolling`) and `TestWebUIEndToEnd` in Chrome (both roles). |
| UI-2 | **Dashboard:** everyone sees crawl progress, queue length, active workers and errors, **updating live** (polling is fine). | Values refresh without manual reload. | DONE — M7: health, queue length and per-queue table, worker processes vs. slots vs. running tasks, backlog, site stops, crawl progress and counts, crawl errors; refreshed every 4 s by polling the web service; unavailable values shown as unavailable, never 0. Verified: `TestDashboardShowsLiveMetrics`, `TestDashboardNeverShowsUnavailableMetricsAsZero`, and `TestWebUIEndToEnd` (a crawl page reached "3/3 finished" by polling without reloading; session expiry and API outage shown). |
| UI-3 | Dashboard (admin): start crawls and retry failed jobs. | Admin actions work from the UI. | DONE — M7 for local fixture sites (D-68): crawl form (full or incremental, max pages and depth) and the failed-jobs page with retry, through the API with all eligibility rules; real sites refused, with the reason shown. Verified: `TestAdminStartsALocalCrawl`, `TestDLQListAndRetry`, `TestWebUIRefusesRealSites` (no real-site crawl or retry through the UI; nothing changed, nothing fetched), and `TestWebUIEndToEnd` (crawl started from the form, failed job retried from the DLQ page, crawl completed). |
| UI-4 | **Search:** keyword search with snippets and a site filter. | Search results show highlighted snippets; site filter works. | DONE — M7: highlighted titles and snippets from the API's segments (escaped), site filter, older versions option, pagination keeping the query, links to documents and matched versions, empty and error states. Verified: `TestSearchShowsHighlightsFiltersAndPages` and `TestWebUIEndToEnd` (two highlighted words with the site filter); also checked in a browser on a migrated copy of the Site A data ("segregated witness": 24 results). |
| UI-5 | **Document page:** cleaned content, source URL and version history. | All three shown. | DONE — M7: title, site, source URL (http(s) only, no referrer), version, crawl times, site-specific fields, content blocks with their structure, version history with historical versions read from the database (no re-fetch), raw HTML as escaped text. Verified: `TestDocumentPageRendersStructureSafely`, `TestRawHTMLIsShownAsText`, and `TestWebUIEndToEnd` (version 2 after an incremental re-crawl, version 1 still shown; hostile scraped markup never executed). |

## 9. Report (PDF p.5–6) — *Report and video, 15 pts*

The report (PDF) covers:

| ID | Section | Status |
|---|---|---|
| REP-1 | Theme and the three sites. | NOT STARTED |
| REP-2 | Architecture diagram (containers, queue, database, cache). | NOT STARTED |
| REP-3 | Flowchart of a URL's life, including retries. | NOT STARTED |
| REP-4 | One sequence diagram: a worker crashing mid-job and the job being recovered. | NOT STARTED |
| REP-5 | Data model, including versioning. | NOT STARTED |
| REP-6 | Each main technology choice with one rejected alternative and why. | NOT STARTED |
| REP-7 | Fault tolerance and the scaling benchmark results. | NOT STARTED |
| REP-8 | Compliance: robots.txt, terms of service and rate limits **for each site**. | NOT STARTED |

## 10. Video (PDF p.6)

At most **10 minutes, narrated**. It shows:

| ID | Content | Status |
|---|---|---|
| VID-1 | The system starting with one command. | NOT STARTED |
| VID-2 | Crawls of all three sites. | NOT STARTED |
| VID-3 | Scaling workers up. | NOT STARTED |
| VID-4 | Each failure scenario from Task 3.2 (FAIL-1 to FAIL-4). | NOT STARTED |
| VID-5 | An incremental re-crawl with a page's version history. | NOT STARTED |
| VID-6 | The UI. | NOT STARTED |

## 11. Deliverables (PDF p.6)

| ID | Deliverable | Acceptance criteria | Status |
|---|---|---|---|
| DEL-1 | Repository link, **CI passing**. | Green CI on the submitted commit. | NOT STARTED |
| DEL-2 | `README.md` with setup and how to scale workers. | Fresh reader can start the system and scale workers from the README alone. | IN PROGRESS |
| DEL-3 | Sample data export: **at least 100 cleaned documents per site**, including **one with several versions**. | Export file(s) with ≥100 documents for each of A, B, C and ≥1 multi-version document. Site A: 217 cleaned documents crawled on 2026-11-27 (Checkpoint E3, crawl 32). **Site C: 535 topic documents (529 substantive) crawled on 2026-12-01 (crawl 36), including 8 real multi-version documents (version 2 after pilot 2).** The export file and Site B remain (Site B: Forkcast, D-79; full-crawl plan targets 110–120 substantive call documents; synthetic documents do not count). | IN PROGRESS |
| DEL-4 | Report (PDF). | Covers REP-1 to REP-8. | NOT STARTED |
| DEL-5 | Video link. | Covers VID-1 to VID-6, ≤10 min, narrated. | NOT STARTED |

## 12. Grading weights (PDF p.6–7)

| Area | Points | Full marks when | Requirement IDs |
|---|---|---|---|
| Distributed workers and fault tolerance | 25 | Separate worker containers, idempotent jobs, all failure scenarios recover, working dead-letter queue | T3-*, FAIL-*, DLQ-*, BEN-* |
| Scraping module | 20 | Static and JS pages, shared per-domain rate limit, robots.txt, backoff, re-crawls of changed pages only | T2-*, POL-*, DED-* |
| Data processing and storage | 15 | Structure kept, schema validation, one extra content type, versioning, links | T4-* |
| Report and video | 15 | All sections, justified choices, clear demo | REP-*, VID-* |
| Environment and CI | 10 | Meaningful history, CI, one-command start, tests | T1-*, GR-3, GR-4 |
| API | 10 | Auth with roles, required endpoints, full-text search | T5-*, API-* |
| Web UI | 5 | All four views working | UI-* |
| **Total (mandatory)** | **100** | | |
| **Bonus** | 5 | Autoscaling on queue length | BONUS-1 |

⚠ Workers run as processes on one machine instead of separate containers → at most **10 of 25** for distributed workers (PDF p.7).
