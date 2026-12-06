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
| DEFERRED | Postponed by the instructor or by decision (reason noted) |

Every requirement starts as **NOT STARTED**. Update the status only when the acceptance criterion has actually been verified.

---

## 0. General context (Notes)

| ID | Requirement | Source | Status |
|---|---|---|---|
| CTX-1 | Individual assignment: the code, report and video must be our own work. | Notes l.6; PDF p.1 | DONE — individual work: the repository history (212+ commits, PRs #1–#35) is the author's own, with AI assistance disclosed in the report. |
| CTX-2 | Completing the assignment is required to pass the bootcamp and receive the certificate. | Notes l.8 | — (informational) |
| CTX-3 | Phase 2 extends the same system with new workers for embeddings, data extraction and RAG / GraphRAG. Phase 1 must be solid; "shortcuts taken here will cost you later". | Notes l.9–10; PDF p.1 | DONE — page structure, versions, links and metadata are stored separately (GR-5) and exported with their structure (DEL-3); Phase 2 builds on them. |
| CTX-4 | After Phase 2, two students present their project (what was built, approach, key decisions). Keep decisions documented and justifiable. | Notes l.13 | — (informational) |

## 1. Ground rules (PDF p.1)

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| GR-1 | Work individually. | Repository history and deliverables are our own. | DONE — see CTX-1. |
| GR-2 | **No LLM or AI-based extraction in Phase 1.** Parse and clean with conventional code (selectors, parsers, rules). | No LLM/AI calls anywhere in the scraping or cleaning path. | DONE — M8 audit 2026-11-30: no LLM/AI client or call anywhere in the code or `go.mod`; extraction is goquery selectors and rules (the only `regexp` matches ad class/id tokens in `internal/clean`, not HTML). |
| GR-3 | No secrets in the repository; provide a `.env.example`. | `.env.example` exists and documents every setting; no credentials, tokens or passwords committed (checked in review). | DONE — M8 audit 2026-11-30: every environment variable the Go code reads is documented in `.env.example` (`FIXTURE_MODE` and the `BENCH_*` values added in M8); no credentials, tokens or private data in tracked files (the only e-mail addresses are BIP authors' in the saved, licensed BIP fixtures); `.env` and `docs/assignment/` are Git-ignored and untracked. Demo accounts are generated per run outside the repository. |
| GR-4 | The whole system starts from a clean checkout with one command (e.g. `docker compose up`). | Fresh clone + `docker compose up` brings up all services healthy, with no other setup step. A `.env` file is optional and only overrides the local-development defaults (D-15). | DONE — M9 (2026-12-02): a clean checkout (`git archive` of `eb94bbe`, no `.env`) started with `docker compose up -d --scale worker=4` in the isolated project `bgw-m8`: every service up and healthy, `GET /health` reporting 4 HTTP worker processes (16 slots) and 1 browser worker (`crawl-browser`, real sites refused); the API answers 503 until accounts are set (D-65, by design). Locally the images were built one at a time with a warm build cache, because a parallel cold build exceeds the ≈ 2 GB Docker VM (README); CI builds every image cold and starts the stack from a clean checkout on every push ("Container builds", "Browser worker container"). The `browser-worker` image is 729 MB (a one-time Chromium download). |
| GR-5 | Keep the structure of each page (headings, tables, links, versions) instead of flattening it into one text blob. | Stored documents contain separate typed blocks, links and versions. | DONE — documents are ordered, typed blocks (heading, paragraph, list, table with rows and columns, code, quote) with site-specific fields, versions and page links (`internal/document`, `internal/clean`; 873 documents, 883 versions and 47,485 links in the development database, M9 audit 2026-12-02). |

## 2. Sites and compliance (PDF p.1–2)

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| SITE-1 | Three websites that **share a common theme**, so Phase 2 can answer questions combining information from more than one site. | Theme and site overlap justified in the report. ⚠ See architecture risk R-1 (Site B is Ethereum since D-79: Forkcast's AllCoreDevs calls, where EIPs are decided for upgrades; A and C are Bitcoin). | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §1 "Theme": protocol governance across sources (Bitcoin BIPs and BitcoinTalk, Ethereum AllCoreDevs calls), why the sites fit together, and the collection result per site (risk R-1). |
| SITE-2 | Site A: mostly static HTML. (Planned: bips.dev) | Site A crawled with plain HTTP fetching. | DONE — bips.dev crawled with plain HTTP fetching (crawl 32, 2026-11-27): 217 cleaned BIP documents. |
| SITE-3 | Site B: content rendered by JavaScript. (Selected 2026-12-01, D-79: forkcast.org AllCoreDevs calls; GovTool replaced) | Site B crawled with the headless browser; content not present in raw HTML is extracted. | DONE (accepted in the senior review, 2026-12-02) — Forkcast adapter and browser safeguards (D-80) verified on sanitized real pages rendered by the 2026-12-01 feasibility probe (call content absent from the initial HTML) and on a synthetic site (`e2e.TestSiteBPracticeRun`: 120 documents, content only in the rendered DOM). Registered pilot-only. **Live pilot accepted 2026-12-01 (crawl 39):** the listing and 2 call documents rendered by the headless browser, with transcripts, summaries and decisions absent from the initial HTML; decisions de-duplicated afterwards (D-83). **Full crawl 40 (2026-12-01): 56 valid call documents rendered by the browser (transcripts, summaries, decisions; none in the initial HTML), accepted as a partial dataset; not a completed full crawl** (stopped at the second connection failure). **Continuation (D-84, 2026-12-02): crawls 41 and 42 added 3 + 59 valid call documents rendered by the browser, no failure; Site B holds 118 call documents** (transcripts, summaries on all, decisions where the page has them; none of it in the initial HTML). GovTool's adapter kept disabled (`e2e.TestGovToolPracticeRun`). |
| SITE-4 | Site C: a paginated or infinite-scroll website containing 500+ pages. (Planned: bitcointalk.org) The 500+ refers to the site's content pages, not necessarily 500 separate pagination screens. | A crawl of Site C discovers **500+ distinct content pages by following its pagination** (listing/board pages lead to the content pages), demonstrated by the stored page count for that crawl. | DONE — 2026-12-01 full crawl of bitcointalk.org board 6 (crawl 36, accepted): following the board's pagination, **535 distinct topic first pages** discovered from 65 listing pages (600 crawl URLs, depth 1), within a hard budget of exactly 601 requests (robots.txt + 600 pages, all HTTP 200, no redirect, no retry); 535 topics with stored documents, 529 substantive (excluding 6 MOVED notices), 532 versions stored by this crawl. Details and limitations (source encoding anomaly in one 2011 post, 3 relative reply dates, completion-time vs. send-time evidence) in [compliance.md](compliance.md). Before: synthetic forum (M5-B), pilot 2 (2026-11-30, 15 requests). |
| SITE-5 | Scraping sandboxes such as `books.toscrape.com` may be used for at most one site. | At most one sandbox site used (currently none planned). | DONE — no scraping sandbox is used; the local test sites are our own and never count as one of the three sites. |
| COMP-1 | Honor each site's `robots.txt`. | See POL-1; documented per site in the report. Per-site record: [compliance.md](compliance.md) (Site A reviewed 2026-11-26; Site C reviewed 2026-11-30 and re-read 2026-12-01 before the full crawl: no rules, everything allowed; enforced live by the crawler (fetched once per crawl); Site B (Forkcast) recorded 2026-12-01 by the feasibility probe: plain text, everything allowed for this crawler, and a valid plain-text robots.txt is required at runtime (D-80); re-read before the pilot, and by the user on 2026-12-02 with the terms before the continuation). | DONE — robots.txt is fetched and enforced for every request (POL-1); each site's rules are recorded in [compliance.md](compliance.md) (A 2026-11-26, C 2026-11-30/12-01, B 2026-12-01/12-02). |
| COMP-2 | Honor each site's terms of service; if the terms forbid crawling, pick another site. | ToS reviewed and recorded for each site before its adapter is built. Site A reviewed 2026-11-26 in [compliance.md](compliance.md); Site C reviewed 2026-11-30 (administrator guidance ≤ 1 request/s for bots, forum rules without conflict, **no separate terms of service located**); Site C crawled at 1 request / 2 s, half the guidance (2026-12-01); Site B (Forkcast): no terms page found; content reuse checked 2026-12-01 from public documentation (no explicit terms for transcripts and AI summaries; kept private and out of Git, compliance.md). | DONE — terms and reuse conditions reviewed and recorded per site before its live crawl ([compliance.md](compliance.md)); none forbids crawling; no explicit terms were found for any of the three, which is treated conservatively (slow shared rate, private data, brief attributed quotes). |
| COMP-3 | Use a descriptive `User-Agent` with a contact address. | All requests (HTTP and headless) send the configured UA; contact address comes from configuration, not hardcoded. HTTP: done, and since Milestone 3 Checkpoint D a real site is never fetched without `CRAWLER_CONTACT` (D-50; checked per request and at submission since Checkpoint E2, D-54). Headless: since M5-A every browser request is sent by the HTTP fetcher with the same User-Agent and contact rule, and Chrome's own User-Agent is set to it (D-59); verified on local fixtures only. | DONE — every HTTP and browser request carries the configured User-Agent with `CRAWLER_CONTACT`; a real site is never fetched without it (D-50, D-54, D-59); used in all live crawls. |
| COMP-4 | Do not crawl behind logins, paywalls or CAPTCHAs. | Crawl boundaries exclude such pages. Since Milestone 3 Checkpoint E1 a 401, 407 or 511, a CAPTCHA or a bot challenge stops the whole site until a person resumes it (D-51). Paywall detection and Sites B and C are still to come. | DONE — no login, paywall or CAPTCHA pages are in scope for any site; a 401, 407, 511, CAPTCHA or bot challenge stops the site until a person resumes it (D-51, D-81). None was met in any live crawl. |
| COMP-5 | Do not try to bypass bot detection. | No evasion techniques (UA spoofing, fingerprint evasion, CAPTCHA solving). Since Milestone 3 Checkpoint E1 a detected challenge stops the site instead of being retried (D-51). | DONE — no evasion: the identified User-Agent only, no fingerprint changes, no CAPTCHA solving; a detected challenge stops the site (D-51). |

## 3. Task 1 — Environment setup (PDF p.2) — *Environment and CI, 10 pts*

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T1-1 | **Language:** choose one and justify it briefly against one alternative. | Report contains Go vs. one alternative with reasons. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §2: Go against Python. |
| T1-2 | **Git:** GitHub or GitLab with a meaningful commit history (not one giant commit). | Repo on GitHub; history of small, coherent commits. | DONE — GitHub repository with 212+ small, Conventional Commits in reviewed PRs (#1–#35). |
| T1-3 | **CI:** on every push, run the linter, the unit tests and the container builds. | CI workflow triggers on push and runs lint, unit tests and all image builds; passes on the submitted commit. | DONE — lint (gofmt, vet, golangci-lint), unit tests, integration tests, all image builds and the browser-container validation run on every push and pull request; green on main at `a38e6ae` (PR #34). To be confirmed on the submitted commit (DEL-1). |
| T1-4 | **Containers:** each component runs in its own container. | Every component (API, worker, dispatcher, UI, DB, Redis, etc.) is a separate Compose service. | DONE — D-85 (2026-12-02): every component is a separate Compose service, the browser worker included (`browser-worker`: the worker binary in browser mode in its own Chromium image, started by the default `docker compose up`). Verified by `scripts/demo/browser.sh` in the isolated project `bgw-m8`, on the local synthetic Forkcast site only: 39 of 39 checks passed (including the real-site refusal) (separate container, non-root, read-only, no capabilities, Chrome's sandbox on, browser queue only, budget enforced, 20 documents rendered in the container, 144 = 144 requests). Also run by the CI job "Browser worker container". The container is for local demonstration and testing: it refuses real sites (`BROWSER_REAL_SITES` pinned to false, `TestBrowserWorkerRefusesRealSitesByDefault`). The live Site B crawls (39 to 42) used the host browser worker, kept as the authorized fallback. |
| T1-5 | A `docker-compose.yml` starts everything and allows `docker compose up --scale worker=4`. | Command succeeds with 4 workers consuming jobs (no fixed container names/ports on the worker service). | DONE — M8: a clean export of the repository (no `.env`) started with `docker compose -p bgw-m8 up -d --scale worker=4`: all services healthy, `GET /health` reports 4 worker processes / 16 slots, and all 4 containers processed tasks of a 601-URL crawl (294/310/303/295). The images were built beforehand one at a time **with a warm Docker build cache** (layers from earlier builds of the same sources), so this verifies startup and scaling, not a cold image build; cold builds of every image run in CI. |
| T1-6 | Settings come from environment variables. | All configuration (DB/Redis URLs, rate limits, UA, crawl limits, credentials) read from env vars. | DONE — M8 audit 2026-11-30: database and Redis URLs, rate-limit-relevant crawl settings, User-Agent contact, crawl limits, retries, timeouts, API accounts and the benchmark site all come from environment variables (`internal/config`, `.env.example`); per-site rates and hosts are code-defined by design (D-26). |
| T1-7 | **Tests:** unit tests for URL normalization, using saved HTML files rather than live sites. | Tests exist and pass in CI; no network access. | DONE — `internal/urlnorm` unit tests (no network) and adapter tests on saved HTML fixtures; run in CI. |
| T1-8 | Unit tests for robots.txt checks. | As above. | DONE |
| T1-9 | Unit tests for change detection. | As above. | DONE |
| T1-10 | Unit tests for HTML cleaning, using saved HTML fixtures. | As above; fixtures for each site stored in the repo. | DONE — `internal/clean` (`TestBlocksDropsNoise`, `TestBlocksFromAllRealBIPPages`) and each adapter's saved fixtures: bips (`TestExtractFixtures`, `TestExtractKeepsTableStructure`), bitcointalk (`TestSnapshotTopicPage`), forkcast (`TestSnapshotCall`, `TestSnapshotsHoldNoRealTranscript`); no network access. |

## 4. Task 2 — Scraping module (PDF p.2–3) — *20 pts*

### 2.1 Fetching

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T2-1 | Support plain HTTP fetching for static pages. | Static site pages fetched without a browser. | DONE — Sites A and C crawled with the plain HTTP fetcher (crawls 32, 36). |
| T2-2 | Support a headless browser for JavaScript pages. | JS-rendered content obtained via headless browser. | DONE (accepted in the senior review, 2026-12-02) — M5-A: `internal/browser` (chromedp, D-59). Site B sprint: integrated in the worker (`BROWSER_WORKER`, queue `crawl-browser`, D-63) with the four M5-B gates (rendered challenge stop, task bound, rendered and initial HTML stored, browser closed on shutdown); synthetic end-to-end crawl of 150 rendered pages. 2026-12-01 (D-79, D-80): real browser sites allowed with the rendered-page check; resource scope, per-site render bounds, settle, challenge check before readiness, no conditional requests, robots.txt requirement; synthetic Forkcast crawl of 121 rendered pages; host browser worker for the pilot (O-4 smallest option). Live pilot accepted (crawl 39, D-82); full crawl 40 rendered 56 call documents (partial dataset). D-84: crawl-scoped, header-fresh script cache with per-page accounting, tested offline. Continuation run live (crawls 41, 42: 62 more rendered call documents; script cache verified live). D-85: the browser worker also runs in its own container with Chromium (validated on the local synthetic Forkcast site; Chrome's sandbox on). |
| T2-3 | Fetch method chosen **per site in configuration**. | Site config selects HTTP vs. browser. | DONE — `Site.Method` selects the fetcher (`fetch.Methods`) and, since D-63, the queue and worker kind (`queue.NameFor`, dispatcher routing; `e2e.TestSiteBPracticeRun`). Real browser site: Forkcast (crawls 39 to 42); since D-85 the `crawl-browser` queue is served by the `browser-worker` container and the plain-HTTP queue by `worker` (`scripts/demo/browser.sh`). |
| T2-4 | Do not render every page in a browser. | Only browser-configured sites use the headless browser. | DONE — only browser sites use the headless browser: the HTTP fetcher refuses browser sites and the browser fetcher refuses HTTP sites (`TestEachEntryPointRefusesTheOtherMethod`, `TestRefusesSitesOfOtherMethods`); separate queues and workers (D-63, D-85). |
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
| T3-2 | Justify the queue against one alternative. | Report contains Asynq vs. one alternative with reasons. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §2: Asynq + Redis against RabbitMQ. |
| T3-3 | Workers are **separate, stateless containers** sharing only the queue, database and cache. Threads/processes inside one container do not count. | Worker service holds no local state; scaling to N containers works. | DONE — M8: workers are stateless containers sharing only Redis and PostgreSQL; 1, 2, 4 (and, diagnostically, 8) worker containers crawled the same 600 pages with tasks spread over all of them and identical results (BEN-1). |
| T3-4 | Jobs may run more than once → database writes must be **idempotent** (running a job twice = running it once). | Test or demo: running the same job twice yields identical DB state (no duplicate versions/links). | DONE |
| T3-5 | ⚠ Grading cap: workers as processes on one machine instead of separate containers score **at most 10 of 25** points. | Separate worker containers used. | DONE — every benchmark and failure demonstration uses separate worker containers (`--scale worker=N`), not processes or goroutines. |

### 3.2 Failure scenarios — each must be demonstrated in the video

| ID | Scenario | Expected behavior | Status |
|---|---|---|---|
| FAIL-1 | A worker is killed mid-task (`docker kill`) | Another worker picks the job up; nothing is lost or duplicated. | DONE — M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): the task running in worker **container** `bgw-m8-worker-1` (found in Asynq's running-task record) was SIGKILLed with `docker kill` (exit 137); `bgw-m8-worker-2` recovered and completed it 128 s later (Asynq lease); 1 stored fetch, 1 page, 1 version, nothing in the DLQ, no lost or duplicated work across the dataset. Before: `TestFailWorkerKilledMidTask` (process kill, M4-A). The video is deferred until after Phase 2 (VID-4). |
| FAIL-2 | Network timeout | Retry with backoff, then success or the dead-letter queue. | DONE — M4-A: `TestFailTimeoutThenSuccess` (timeout, then success; nothing stored for the timeout) and `TestFailAlwaysTimingOutIsDeadLettered` (4 attempts with growing backoff, then archived). The video is deferred until after Phase 2 (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): a 15 s delay against `FETCH_TIMEOUT=10s` timed out once and succeeded on attempt 2 (only the 200 stored); an always-delayed URL failed after 4 attempts with growing gaps and reached the DLQ. |
| FAIL-3 | Throttling (429) | Backoff, `Retry-After` honored. | DONE — M4-A: `TestFailRetryAfterIsHonored`; a second consecutive 429/5xx stops the site instead of being retried again (D-51): `TestFailRepeatedThrottlingStopsTheSite`, `TestThrottlingStopsTheSite`. The video is deferred until after Phase 2 (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): 429 with `Retry-After: 5` was retried 9.25 s later at the server, then succeeded; no site stop. |
| FAIL-4 | A URL that always fails | After N attempts it moves to the dead-letter queue with its error. | DONE — M4-A: an always-timing-out URL fails after exactly `CRAWL_MAX_RETRY`+1 attempts; PostgreSQL (`failed`, `last_error` with URL and cause) and the archived Asynq task (same error, retry count, crawl URL ID) agree, and reconciliation leaves it alone (`TestFailAlwaysTimingOutIsDeadLettered`; always-503 without the stop: `TestRetriesAreExhaustedExactly`). With the site-wide stop, a URL that always answers 429/5xx stops the site after its second response and waits instead (D-51, `TestFailRepeatedThrottlingStopsTheSite`). Demonstration approach approved as D-55. The video is deferred until after Phase 2 (VID-4). M8 demonstration 2026-11-30 (`scripts/demo/faults.sh`, isolated project `bgw-m8`, D-74): the always-timing-out URL is in `GET /dlq` with URL, last error ("gave up after 4 attempts") and attempts. |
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
| BEN-2 | Report **time** and **pages per minute** for each run **in a chart**. | Chart included in the report. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §7: time and pages per minute for 1, 2 and 4 worker containers in a chart (Figures 5–6), with every run in Appendix A ([benchmark.md](benchmark.md)). |
| BEN-3 | Explain where the speedup stops growing and why. | Analysis paragraph in the report. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §8 "Scaling analysis": the dispatcher ceiling of about 50 tasks/s, the serial start and shared PostgreSQL load; 8 workers give no gain ([benchmark.md](benchmark.md)). |
| BONUS-1 | **Bonus (5 pts):** scale workers automatically based on queue length. *(Optional; only after mandatory work is complete.)* | Worker count changes automatically with queue length, demonstrated. | DONE — M10 (D-87, 2026-12-03): the host-side `cmd/autoscaler` scales the HTTP `worker` containers with the pending tasks of the `crawl` queue (`ceil(pending / 25)`, 1 to 4), with a 10 s cooldown between scaling commands and a scale-down to 1 only after 30 s of sustained idleness. Demonstrated by `scripts/demo/autoscale.sh` in the isolated project `bgw-m8` on 900 slow local benchmark pages (crawl 2). It scaled 1 → 2 at 26 pending tasks, 2 → 4 exactly 10 s later at 101 pending, and 4 → 1 after 30 s idle. Results: 901/901 URLs done, 900 documents, no failure, duplicate fetch, duplicate server request, lost job or DLQ entry, and all 3 removed workers stopped gracefully. Unit tests are in `internal/autoscale`. No performance claim: there was no fixed-count comparison run. Described in [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §8.1. |

## 6. Task 4 — Data processing and storage (PDF p.4) — *15 pts*

| ID | Requirement | Acceptance criteria | Status |
|---|---|---|---|
| T4-1 | **Raw data:** store each fetched page's HTML, status code and fetch time. | Raw record per fetch with all three fields. | DONE |
| T4-2 | **Cleaning:** remove scripts, styles, navigation, footers and ads. | Cleaned output contains none of these (fixture tests, T1-10). | DONE — scripts, styles, navigation, footers and ads are removed (`internal/clean` `TestBlocksDropsNoise`, `TestIsAd`; adapter fixture tests); verified on all live documents (no page chrome, no chat in Forkcast documents). |
| T4-3 | Keep the page's structure (title, headings, paragraphs, lists, tables) as **separate blocks**. | Documents store ordered, typed blocks. | DONE — ordered, typed blocks (title, headings with level, paragraphs, lists, tables, code, quotes) (`TestBlocksFromRealBIPPage`, adapter tests); kept in the API, UI and export. |
| T4-4 | **Schema:** validate every cleaned document against a schema (e.g. Zod, Pydantic or DB constraints). | Validation runs before persistence. | DONE — every document is validated before persistence (`document.Validate`, `TestValidateRejectsInvalidDocuments`) and by PostgreSQL constraints (`TestSchemaConstraintsRejectInvalidRows`); the export re-validates every exported version. |
| T4-5 | Reject invalid documents **with a logged reason**. | Invalid input produces a log entry stating why; nothing invalid is stored. | DONE — an invalid document fails its crawl URL with the logged reason "invalid document: …" and stores no version (`TestCompleteRejectsInvalidOutcomes`); live example: BIP 32 and BIP 62 in crawl 32 ("preamble not found"). |
| T4-6 | A document has at least: **ID, URL, site, title, content blocks, content hash, crawl time, version**. | All fields present and required. | DONE — ID (page ID), URL, site, title, content blocks, content hash, crawl time and version are required columns (`document_versions` NOT NULL and CHECK constraints, migration 00001) and fields of the API and export. |
| T4-7 | Add **site-specific fields** extracted with selectors where the site has clear structure. | E.g. BIP number/status/authors; governance action type/status; forum board/author/post date. | DONE — selector-extracted fields: bips (BIP number, status, type, layer, authors, licence, …), bitcointalk (topic ID, board, author, posted, posts, post authors and dates), forkcast (series, number, date, agenda, provenance, transcript statistics, summary and decisions flags). |
| T4-8 | **Content types:** besides text, handle at least one of tables (stored as rows and columns) or linked PDFs. **Decision: tables.** | Tables stored as rows and columns. | DONE — tables stored as header and rows of cells (`document.Block` `Header`/`Rows`; `TestExtractKeepsTableStructure`); 225 tables in the bips documents. |
| T4-9 | **Versioning:** a re-crawl that changes a page creates a new version; old versions are kept. | Version history shows all versions. | DONE — store tests (`TestRecrawlVersioning`), e2e (`TestAPIEndToEnd`) and the M8 versioning demonstration (DED-4): a changed page gets a new version, old versions stay readable in the API and UI. Multi-version evidence is the local fixture demo, as the assignment allows. Real multi-version evidence since 2026-12-01: 8 Site C topics got version 2 in the full crawl after pilot 2, 3 unchanged topics got none. Classified by the export (D-86) by re-extracting both stored raw pages: **3 source changes** (topics 5601219 and 5601164 with new replies, 5600972 with an edited post) and **5 extractor corrections** (the "Last edit" posting-date fix); the 2 Forkcast version 2s are extractor corrections (D-83). |
| T4-10 | Pages that disappear are **marked removed, not deleted**. | Removed page keeps its history and is flagged. | DONE — M8 (D-73): migration 00007 (`pages.removed_at`, `removed_fetch_id`, `crawls.recheck_known`); only a direct, non-redirected 404/410 for a page with a document marks it; history and raw fetches kept; restored by a later success, removed pages always requested unconditionally; an incremental crawl re-checks known documents only on explicit request (`-recheck-known`, `recheck_known`, admin checkbox; default off, so targeted crawls stay targeted); `removed`/`removed_at`/`removed_fetch_id` in the API (OpenAPI) and a banner on the document page. Tests: `internal/store` `TestNotFoundMarksADocumentRemovedAndKeepsHistory`, `TestTemporaryFailuresNeverMarkAPageRemoved`, `TestNotFoundWithoutADocumentIsNotARemoval`, `TestRemovedPageIsRestoredAndKeepsItsHistory`, `TestOlderResponsesNeverOverrideNewerEvidence`, `TestDelayedSuccessCannotClearNewerRemovalEvidence`, `TestGoneIsRemovalAndTheNewestEvidenceIsKept`, `TestRedirectedNotFoundIsNotARemoval`, `TestOnlyAnExplicitRecheckAddsKnownDocuments`; e2e `TestRemovedPageLifecycle` (targeted crawl does not touch a page that left its listing; the explicit re-check marks it; restored unconditionally), `TestRedirectToNotFoundIsNotARemoval`; `internal/api` `TestCreateCrawlRecheckKnownIsExplicit`; `internal/webui` `TestRemovedDocumentIsFlagged`, `TestAdminStartsALocalCrawl`; demonstrated by `scripts/demo/versioning.sh` (targeted crawl leaves it alone, `-recheck-known` marks it removed, then restored, still version 1). |
| T4-11 | **Links:** for each page store the links it contains (source page, target URL, link text). | Link records exist; "which pages link to which" can be shown. | DONE — links stored per page with source page, target URL, link text and internal flag (`page_links`; `TestCompleteStoresLinksIdempotently`, `TestDocumentPageStoresLinksAndChildren`); 47,485 links; exported with each document. |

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
| REP-1 | Theme and the three sites. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §1 "Theme": the theme and the three sites. |
| REP-2 | Architecture diagram (containers, queue, database, cache). | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §3, Figure 1: containers, queues, database, cache and the host-browser fallback. |
| REP-3 | Flowchart of a URL's life, including retries. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §4, Figure 2: URL lifecycle with retries, stops and the dead-letter queue. |
| REP-4 | One sequence diagram: a worker crashing mid-job and the job being recovered. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §5, Figure 3: sequence diagram of a worker killed mid-job and the job recovered (128 s, M8). |
| REP-5 | Data model, including versioning. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §6, Figure 4: data model with versioning, change and removal semantics. |
| REP-6 | Each main technology choice with one rejected alternative and why. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §2: each main technology choice with one rejected alternative and why. |
| REP-7 | Fault tolerance and the scaling benchmark results. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §5 fault tolerance, §7–§8 scaling benchmark and analysis, Appendix A. |
| REP-8 | Compliance: robots.txt, terms of service and rate limits **for each site**. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) §9: robots.txt, terms and rate limits for each site, plus lessons from the live runs. |

## 10. Video (PDF p.6)

At most **10 minutes, narrated**. It shows:

| ID | Content | Status |
|---|---|---|
| VID-1 | The system starting with one command. | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |
| VID-2 | Crawls of all three sites. | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |
| VID-3 | Scaling workers up. | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |
| VID-4 | Each failure scenario from Task 3.2 (FAIL-1 to FAIL-4). | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |
| VID-5 | An incremental re-crawl with a page's version history. | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |
| VID-6 | The UI. | DEFERRED — the instructor deferred the video until after Phase 2 (M9, 2026-12-02); the demonstration scripts (`scripts/demo/`, `scripts/bench/`) are ready for it. |

## 11. Deliverables (PDF p.6)

| ID | Deliverable | Acceptance criteria | Status |
|---|---|---|---|
| DEL-1 | Repository link, **CI passing**. | Green CI on the submitted commit. | IN PROGRESS — the instructor requires only the GitHub repository link, with the report in the repository. CI green on main at `fba3879` (all jobs); to be confirmed on the submitted commit, and the graders need access to this private repository. |
| DEL-2 | `README.md` with setup and how to scale workers. | Fresh reader can start the system and scale workers from the README alone. | DONE — README: one-command start, low-memory build, scaling workers (HTTP and browser), demonstrations, export, API and UI, tests, configuration and known limitations (M9, 2026-12-02). |
| DEL-3 | Sample data export: **at least 100 cleaned documents per site**, including **one with several versions**. | Export file(s) with ≥100 documents for each of A, B, C and ≥1 multi-version document. Site A: 217 cleaned documents crawled on 2026-11-27 (Checkpoint E3, crawl 32). **Site C: 535 topic documents (529 substantive) crawled on 2026-12-01 (crawl 36), including 8 real multi-version documents (version 2 after pilot 2).** The export file and Site B remain (Site B: Forkcast, D-79; full-crawl plan targets 110–120 substantive call documents; synthetic documents do not count). | DONE — `crawlctl export` (D-86): **100 validated real documents per site** (bips, forkcast, bitcointalk; 300 documents, 310 versions), 10 multi-version documents (3 source changes, 7 extractor corrections), JSON files and a manifest with selection rules, exclusions (6 MOVED notices, 1 encoding anomaly), provenance, version history and SHA-256s; verified offline (`crawlctl export-verify`). Generated read-only on 2026-12-02 outside the repository, private; kept private outside Git (the instructor requires only the repository link; the export is available on request), never committed ([compliance.md](compliance.md), "Sample data export"). |
| DEL-4 | Report (PDF). | Covers REP-1 to REP-8. | DONE — [the Phase 1 report](../reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) (PDF, 16 pages, in the repository; approved in the senior review on 2026-12-03; the updated version adds §8.1 on the autoscaling bonus): covers REP-1 to REP-8. |
| DEL-5 | Video link. | Covers VID-1 to VID-6, ≤10 min, narrated. | DEFERRED — video deferred by the instructor until after Phase 2. |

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

---

# Phase 2 — RAG and GraphRAG (Track 1)

Source: `docs/assignment/Distributed Web Scraper — Phase 2 RAG and GraphRAG.pdf` (11 pages, dated Nov 22, 2026; Git-ignored). Track 1 (GraphRAG) was declared in the README on `main` (PR #38). Statuses follow the legend above; "mock" means verified with the offline mock provider only, before any real model call. Implementation is on `feat/phase2-m1-rag` until merged into `phase-2`.

## P1. Starting point and models (PDF p.1–2)

| ID | Requirement | Source | Status |
|---|---|---|---|
| P2-ST-1 | Fix Phase 1 gaps that block Phase 2 and note the fix in the report. | PDF p.1 | IN PROGRESS — dumps were not restorable (pg_restore with an empty search_path); fixed by migration 8 (D-88), verified end to end; report note pending. |
| P2-ST-2 | All embedding and LLM work runs as queued jobs on workers, never in an API request, reusing retries, backoff and the dead-letter queue. | PDF p.1 | DONE — real provider 2026-12-07: 1,608 indexing jobs and 76 ask jobs on the ai-worker, paced per model, retries and resubmission of failed jobs used; `ai-worker`, queues ai-index and ai-query, PostgreSQL job state, Phase 1 retry policy, Retry-After, dead-letter queue, reconciliation (D-91); the API only submits and reads jobs. |
| P2-ST-3 | Model calls behind one interface; justify the models with one alternative each; report the total indexing cost. | PDF p.1 | IN PROGRESS — interface, mock and strict-routing OpenRouter client done; models and alternatives in D-92 and the pilot plan; dry-run cost estimate $0.15 (embeddings). Pilot 2026-12-06 (real models, strict ZDR, Azure): 2,121 vectors for 66 documents, 927,821 native tokens, **$0.018561**; whole pilot ≈ $0.0333 reported. **Full indexing 2026-12-07** (both configurations, pilot vectors reused): 1,428 embedding requests, 7,223,006 native tokens, **$0.146258** (ledger, incl. 4 rejected requests at their estimate); every served request from Azure with its generation ID (D-98). Repair of 2 topics with dense code (bounded inputs, D-98): 4 requests, $0.001217; all 25,788 current chunks have vectors. **Total indexing $0.147475.** Cumulative ledger $0.267232. Report write-up pending. |
| P2-ST-4 | Cache by content hash: unchanged content is never embedded or extracted twice. | PDF p.2 | DONE (embeddings, mock) — cache by embedding space and input-text hash, shared across versions and configurations; concurrent jobs claim texts (each embedded exactly once in tests). Extraction cache: Milestone 2. |

## P2. Part A — RAG core (PDF p.2)

| ID | Requirement | Source | Status |
|---|---|---|---|
| P2-RAG-1 | Structure-aware chunking (Phase 1 headings and blocks), not fixed-length character splits; never split a table mid-row; each chunk stores document ID, version, source URL and heading path. Compare two chunking settings with the Part B questions. | PDF p.2 | DONE — engine, site policies, metadata chunks and faithful spans done (D-94; every span verified on the corpus); configurations A and B compared on the 30 frozen questions (2026-12-07; [eval/RESULTS-M1.md](../eval/RESULTS-M1.md)): B selected for GraphRAG by the owner (D-99). |
| P2-RAG-2 | Store embeddings in a vector database and justify it against one alternative. | PDF p.2 | DONE — pgvector in PostgreSQL 17, justified against Qdrant (D-90); exact cosine search. |
| P2-RAG-3 | A new page version is re-chunked and re-embedded alone; its old chunks stop being retrieved. | PDF p.2 | DONE (mock) — incremental indexing and latest-version eligibility at query time; end-to-end test with a changed page. |
| P2-RAG-4 | Hybrid retrieval: Phase 1 keyword search plus vector search (e.g. RRF), with a site filter. | PDF p.2 | DONE — chunk-level full-text search with Phase 1's configuration (question lexemes OR-ed, D-98; before, no keyword match in the pilot), exact cosine similarity, RRF k = 60, site filter; `GET /search/hybrid`. Real run 2026-12-07: every question had 20 keyword candidates. |
| P2-RAG-5 | Cited answers only from retrieved chunks; each claim cites a source URL with a short snippet; citations to chunks not retrieved are removed; the system says so when the sources lack the answer. | PDF p.2 | DONE — real models 2026-12-07 (answer_v2: claim-level citations with excerpts verified against the cited chunk, validation v2 after the evaluation; eval/RESULTS-M1.md); strict JSON claims, citation validation, regeneration, insufficient-evidence refusals, snippets from stored text. Real-model pilot (2026-12-06, 8 development questions × A/B): no invented URLs or citations and correct refusals on the unanswerable question; Recall@5 6/7 (A) and 7/7 (B); 10 of 16 answers correct, one misattribution of a forum quotation, one incomplete answer and four false refusals (pilot plan §4). Final quality: evaluation. |
| P2-RAG-6 | Multi-source answers citing two different sites. | PDF p.2 | DONE — shown in the 2026-12-07 run: B's Q13 and Q16 cite bips.dev and bitcointalk.org (graded partial; no multi-source answer was strictly correct, eval/RESULTS-M1.md §5). |
| P2-RAG-B | Bonus: re-ranking and its effect on the metrics. | PDF p.2 | NOT STARTED — deferred until the mandatory work is complete. |

## P3. Part B — Evaluation (PDF p.2–3)

| ID | Requirement | Source | Status |
|---|---|---|---|
| P2-EV-1 | 30 questions in `eval/questions.json` (10 single fact, 6 multi-source, 8 multi-hop, 2 listing, 4 unanswerable), each with expected answer and source URLs, every one checked against the pages. | PDF p.2 | DONE — owner-verified in four rounds (16 unchanged, 14 revised), frozen (SHA-256 b6c18ae7…6152); all 156 evidence records checked against the Phase 2 database; see `eval/README.md`. |
| P2-EV-2 | A script runs all questions against the API and reports Recall@5 per category. | PDF p.3 | DONE — `evalrun` (run, grades, summarize; resumable) ran all 30 questions × A/B against the API on 2026-12-07: Recall@5 73% (19/26) in both configurations, per category in the private results (`../bgw-phase2-eval-20261207/`). |
| P2-EV-3 | Answer correctness graded by hand (or an LLM judge with 10 hand-checked answers and the agreement reported). | PDF p.3 | DONE — 60 answers graded (AI-assisted proposals, reviewed and approved by the owner; no LLM judge in the system): strict A 10/30, B 11/30; partial credit A 16/30, B 17.5/30 (eval/RESULTS-M1.md). |
| P2-EV-4 | Refusals: the share of unanswerable questions correctly refused. | PDF p.3 | DONE — automatic (answerable flag) 3 of 4 in both A and B; semantic (graded) 4 of 4 in both: Q27 states that no date exists but is flagged answerable (eval/RESULTS-M1.md §3). |

## P4. Part C — Track 1 GraphRAG (PDF p.3–4)

| ID | Requirement | Source | Status |
|---|---|---|---|
| P2-GR-1 | Ontology in `graph/ontology.md` before coding: 4–8 node types with properties, 5–10 edge types with allowed source and target types, identity rules; only these types are allowed. | PDF p.3 | DONE — 6 node types, 8 edge types, identity and provenance rules (D-96). |
| P2-GR-2 | Extraction per chunk as queued jobs, JSON matching the ontology, every response validated (invalid output rejected and logged); reuse Phase 1 fields; provenance per node and edge (chunk, version, URL, supporting text). | PDF p.3 | IN PROGRESS — real-model extraction pilot run on 2026-12-06 (43 frozen chunks): 42 of 43 outputs schema-valid, precision 0.78, recall 0.35, below the pilot acceptance criteria; prompt revision needed before production (pilot plan §4). Isolated pilot harness (mock-tested): queued jobs, strict schema, per-edge validation with reasons, evidence found in the stored chunk, deterministic edges from Phase 1 fields; graph storage and production extraction in Milestone 2. |
| P2-GR-3 | Entity resolution with identity rules, aliases kept; hand-check 20 merges. | PDF p.3 | NOT STARTED — Milestone 2. |
| P2-GR-4 | Plain PostgreSQL tables for nodes, edges, aliases and evidence; traversal with WITH RECURSIVE. | PDF p.3 | NOT STARTED — Milestone 2. |
| P2-GR-5 | Updates: remove old-version evidence, re-extract, delete unsupported edges. | PDF p.3 | NOT STARTED — Milestone 2. |
| P2-GR-6 | Graph retrieval: entities in the question, ≥ 2 hops, facts plus chunks to the LLM, cited answer, subgraph returned. | PDF p.3 | NOT STARTED — Milestone 2. |
| P2-GR-7 | Compare RAG and GraphRAG per category; explain if GraphRAG does not win on multi-hop. | PDF p.4 | NOT STARTED — Milestone 3. |
| P2-GR-B | Bonus: Phase 1 link table as extra edges. | PDF p.4 | NOT STARTED |

## P5. API, UI, report, video, deliverables (PDF p.10–11)

| ID | Requirement | Source | Status |
|---|---|---|---|
| P2-API-1 | `GET /search/hybrid?q=`: keyword plus vector results with scores. | PDF p.10 | DONE (mock) — ranks, scores and fused score per hit; asynchronous job with bounded wait. |
| P2-API-2 | `POST /ask`: answer with citations (URL and snippet); Track 1 adds `mode: rag or graph`. | PDF p.10 | IN PROGRESS — RAG mode done with status and SSE endpoints; `graph` answers 501 until Milestone 2. |
| P2-API-3 | `GET /graph/nodes/:id/neighbors?depth=`. | PDF p.10 | NOT STARTED — Milestone 2. |
| P2-UI-1 | Ask page: question box, answer with numbered citations that open the source page; Track 1 RAG/GraphRAG toggle. | PDF p.10 | IN PROGRESS — Ask page with live progress and numbered citations done; the toggle comes with GraphRAG. |
| P2-UI-2 | Graph view: search a node, see its neighbourhood (e.g. Cytoscape.js), click an edge for its source URLs. | PDF p.10 | NOT STARTED — Milestone 2. |
| P2-REP-1 | Report additions: updated architecture diagram and a sequence diagram from URL to cited answer; chunking choice and comparison; models, one alternative each, total cost; ontology and merge-check results; evaluation per category with RAG vs GraphRAG and three failures examined. | PDF p.10 | NOT STARTED — Milestone 4 (measurements recorded as they are made). |
| P2-VID-1 | Video (≤ 10 min): single-fact, multi-source and multi-hop questions with citations, an unanswerable question refused, a changed page updating the answer, the graph view, the evaluation results. | PDF p.11 | NOT STARTED — Milestone 4. |
| P2-DEL-1 | Deliverables: repository, `eval/questions.json` with results, ontology document, prompt templates in the repository, a database dump, the report and the video link. | PDF p.11 | IN PROGRESS — ontology and answer prompt template committed; dumps restorable (D-88); the rest in later milestones. |
