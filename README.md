# Blockchain Governance Watch

> **Final technical report, Phase 1 and Phase 2 (PDF): [reports/Blockchain_Governance_Watch_Final_Report.pdf](reports/Blockchain_Governance_Watch_Final_Report.pdf)**.
>
> **Phase 1 technical report (PDF): [reports/Blockchain_Governance_Watch_Phase_1_Report.pdf](reports/Blockchain_Governance_Watch_Phase_1_Report.pdf)**. It covers the theme and the three sites, the architecture, the URL lifecycle and crash-recovery diagrams, the data model, the technology choices, fault tolerance, the scaling benchmark, compliance and the optional automatic worker scaling (§8.1).

> **Phase 2 track: Track 1 — GraphRAG.** Phase 2 (RAG and GraphRAG) follows Track 1, GraphRAG, as defined in the Phase 2 assignment. `main` holds both completed phases; the Phase 1 submission is kept at the tags `phase1-baseline` and `phase1-final`. Phase 2 status: hybrid RAG, the knowledge graph (5,339 nodes, 12,650 edges with provenance) and GraphRAG are built on the crawled corpus; the frozen 30-question evaluation compares them ([eval/RESULTS-M3.md](eval/RESULTS-M3.md), sanitized results in [eval/results/](eval/results/)). See [Phase 2: RAG and GraphRAG](#phase-2-rag-and-graphrag).

A distributed, fault-tolerant web crawler for blockchain governance proposals, improvement proposals and technical discussions, with an authenticated REST API and a server-rendered web UI. Built in Go.

> **Status: Phase 1 and Phase 2 complete (final release, 2026-12-16).** Crawl runs flow from the API (`POST /crawls`, local test sites) or `crawlctl` through the dispatcher, the Asynq queues and scalable worker containers into PostgreSQL. Along the way: link discovery within crawl limits, robots.txt on every request, a per-domain rate limit shared by all workers, conditional (incremental) re-crawls, versioning, removed-page tracking, and a site-wide stop on 403s, bot challenges or repeated throttling. Plain-HTTP sites go to the `worker` containers, JavaScript sites to the `browser-worker` container (headless Chromium). The authenticated REST API (admin and viewer roles) and the web UI serve crawl progress, raw pages, documents and versions, full-text search with highlighted snippets, and the dead-letter queue with admin retry.
>
> **Data:** all three sites were crawled live, each under its own explicit authorization ([docs/compliance.md](docs/compliance.md)):
>
> - **Site A, bips.dev** (static HTML): 217 BIP documents.
> - **Site B, forkcast.org** AllCoreDevs calls (rendered by JavaScript): 118 call documents.
> - **Site C, bitcointalk.org** board 6 (pagination, 535 topics): 535 topic documents.
>
> The scaling benchmark is in [docs/benchmark.md](docs/benchmark.md), and the sample data export is produced privately with `crawlctl export` ([Sample data export](#sample-data-export)). Progress: [docs/requirements.md](docs/requirements.md); design and decisions: [docs/architecture.md](docs/architecture.md); see also [Deliverables and known limitations](#deliverables-and-known-limitations).

## Services

| Service | What it does | Address |
|---|---|---|
| `api` | REST API (Go + chi): crawls, raw pages, documents, versions, full-text search, dead-letter queue; HTTP Basic with admin and viewer roles; public `GET /health`. See [REST API](#rest-api). | http://localhost:8080 |
| `web` | Web UI (Go `html/template`, a little vanilla JavaScript). Gets all its data from the API. See [Web UI](#web-ui). | http://localhost:8081 |
| `worker` | Crawl worker (Asynq server) for plain-HTTP sites: fetches, extracts and stores pages. Stateless; scale it horizontally. | — |
| `browser-worker` | The same worker in browser mode, in its own image with Chromium: renders JavaScript sites from the `crawl-browser` queue, one tab per container; local test sites only (real sites refused). Every request goes through the same robots.txt, rate-limit, budget and site-stop checks; Chrome itself has no network. Non-root, read-only root filesystem, no capabilities, memory capped at 1 GB. See [Headless browser](#headless-browser-site-b). | — |
| `dispatcher` | Moves pending crawl URLs from PostgreSQL into the queue and recovers missing or archived tasks. | — |
| `crawlctl` | Command-line tool to submit crawls, show their status, and stop or resume a site (`tools` profile, run on demand). | — |
| `fixture-server` | Local demo only: serves a synthetic home page and the saved BIP fixtures as `http://fixture-server:8080`, with `ETag`/`Last-Modified` and 304 responses (`demo` profile). | internal only |
| `forkcast-fixture` | Local demo only: the same image serving a synthetic Forkcast archive (invented calls, no real transcript) as `http://forkcast-fixture:8080`, a local browser site with Site B's safeguards (`demo` profile). | internal only |
| `bench-server` | Local benchmark and demos only: the same image in bench mode, serving 600 synthetic Site A-style pages with fixed 150-350 ms delays as `http://bench-server:8080` (`bench` profile). | internal only |
| `ai-worker` | Phase 2: runs every embedding, graph extraction and answer as a queued job (queues `ai-index`, `ai-query`); offline mock provider by default. See [Phase 2](#phase-2-rag-and-graphrag). | — |
| `aictl` | Phase 2 operator tool: indexing and graph-extraction plans and job submission, status, graph verification (`tools` profile, run on demand). | — |
| `migrate` | Applies database migrations once, then exits. Other services wait for it. | — |
| `postgres` | PostgreSQL 17 with pgvector, data kept in the `pgdata` volume, behind the data-directory guard (D-104). | internal only |
| `redis` | Redis 7 with append-only persistence in the `redisdata` volume. | internal only |

## Phase 2 environment (isolated)

The crawled Phase 2 data (index, graph, evaluation) lives in its own Compose project, `bgw-p2`, so the Phase 1 data and containers stay untouched (D-89). PostgreSQL uses the pinned `pgvector/pgvector` PostgreSQL 17 image with the built-in `C.UTF-8` locale. `docker-compose.yml` requires `BGW_DATA_ENV`, which a Phase 1 `.env` does not set, so a plain `docker compose` command without it fails. That project is operated through a wrapper, configured by the Git-ignored `.env.phase2` (see the Phase 2 section of `.env.example`):

```bash
scripts/phase2/compose.sh check          # isolation checks only
scripts/phase2/compose.sh stop-phase1    # stop (never remove) running Phase 1 containers
scripts/phase2/compose.sh up -d postgres redis
scripts/phase2/compose.sh stop
scripts/phase2/compose.sh start-phase1   # start the stopped Phase 1 containers again
```

A new, empty system (for example a grader's clean checkout) starts with the one command in [Start the system](#start-the-system).

## Requirements

- Docker with Docker Compose v2 (`docker compose`)
- Go 1.26+ (only to run tests or services outside Docker)
- Optional: [golangci-lint](https://golangci-lint.run/) v2 to lint locally

## Start the system

From a clean checkout, with one command:

```bash
BGW_DATA_ENV=release docker compose -p bgw-release up --build
```

This builds every image, creates new volumes, applies all migrations (schema 13, with pgvector) and starts every service: API, web UI, crawl workers, browser worker, dispatcher and the Phase 2 `ai-worker`, with the offline mock AI provider (no external call, no key). `BGW_DATA_ENV` names the data environment and `-p bgw-release` gives the release its own Compose project, so it never shares containers or volumes with another checkout of this repository (D-104).

Then open http://localhost:8081 and log in with an account from your `.env` (see [REST API](#rest-api); without accounts the login page explains the setup and every API route except `GET /health` answers 503: authentication fails closed, and no default passwords exist). Check the API directly with:

```bash
curl http://localhost:8080/health
```

**Every other Compose command in this README** runs against the same project. Export both values once per shell, and the commands work as written:

```bash
export BGW_DATA_ENV=release COMPOSE_PROJECT_NAME=bgw-release
```

On a Docker VM with little memory (about 2 GB), `--build` compiles all images in parallel and the Go compiler can be killed. Build one image at a time first, then start without `--build`:

```bash
for s in migrate api web dispatcher worker browser-worker ai-worker; do docker compose build "$s"; done
```

No `.env` file is needed. `docker-compose.yml` contains **local-development-only** defaults. To override them (for example, to change ports or the database password, or to add API accounts), copy the example file and edit it:

```bash
cp .env.example .env
```

`.env` is Git-ignored. Never commit real credentials.

Stop everything with `docker compose down`. **Never add `-v` to a stack holding crawled data:** it deletes the database and Redis volumes.

**Data-directory guard (defence in depth, D-104).** `BGW_DATA_ENV` is required: a Compose command without it fails before anything starts. In addition, PostgreSQL and Redis start behind `scripts/compose/data-guard.sh`: a new volume is marked with its `BGW_DATA_ENV`, a volume marked for another environment is refused, and `BGW_DATA_ENV=release` never opens older, unmarked data such as a Phase 1 volume (exit code 78, nothing in the volume is changed). If you ran Phase 1 from this same directory, keep using its own setup for that data; the release start above uses its own project and new volumes.

A cold build also builds the `browser-worker` image with Chromium (about 745 MB; the download took about 45 minutes on a slow connection). CI starts the release from a clean checkout on every push with the same command, detached and under its own project name (`scripts/compose/release-start_test.sh`: fresh start without accounts, then authenticated use with accounts generated for the test), and tests the guard on real volumes (`scripts/compose/guard-docker_test.sh`).

## Scale workers

Workers are stateless and have no container names or published ports, so you can run several:

```bash
docker compose up --build --scale worker=4
```

Change the count on a running stack without restarting other services:

```bash
docker compose up -d --no-recreate --scale worker=2
```

List the worker containers:

```bash
docker compose ps worker browser-worker
```

The browser worker scales the same way (`--scale browser-worker=N`, `BROWSER_WORKER_CONCURRENCY` tabs each). Each browser container runs its own Chrome; on a Docker VM with about 2 GB, keep one.

### Automatic scaling (optional bonus, D-87)

`cmd/autoscaler` is a small host-side program, not a container. It polls the project's public `GET /health` and scales the HTTP `worker` service of one Compose project to match the plain-HTTP crawl queue. Run it from the repository root next to a running stack, passing the same Compose and env files the stack was started with:

```bash
go run ./cmd/autoscaler -project blockchain-governance-watch
```

The policy:

- **Demand:** `ceil(pending / 25)` worker containers, kept between 1 and 4. `pending` counts the pending tasks in the `crawl` queue only. Browser tasks, scheduled tasks and retries don't add demand.
- **Maximum:** 4 by default, configurable up to 8 (`AUTOSCALE_MAX_WORKERS`). Keep 4 on the current hardware: in the benchmark, 8 containers were no faster than 4 (15.6 s against 14.9 s, [docs/benchmark.md](docs/benchmark.md)), and each container uses memory in the ~2 GB Docker VM. A more powerful machine can configure more.
- **Scale-up:** polls every 2 s and allows at most one scaling command every 10 s.
- **Scale-down:** goes back to 1 worker only after 30 s with no crawl work at all. That means no waiting, scheduled, retrying or active task in either crawl queue, no running task, and no unfinished crawl URL for the dispatcher. Any activity, and any poll without usable metrics, restarts those 30 s.
- **Extra capacity started by hand:** if you start more workers than the maximum (for example `--scale worker=6`), they are not removed while work is active. They are scaled down to the minimum only after the same 30 s of idleness.
- **Work arriving at scale-down:** the decision uses the last idle sample. New work can arrive between that sample and the moment Compose stops the extra workers, a window of about one poll plus the command's duration. A removed worker that picked up a task then gets the normal graceful shutdown: Asynq stops taking new tasks, waits up to 10 s for running ones and returns any unfinished task to the queue for the remaining worker. If the container is killed after its 15 s grace period, the task's lease expires and Asynq's recovery retries it (about a minute, R-6). Writes are idempotent. Such a task is delayed or run again, and it stays subject to the existing retry limit (`CRAWL_MAX_RETRY`) and dead-letter queue like any other task: if its retries run out, it ends in the DLQ rather than disappearing. The demonstration did not exercise this window.
- **Configuration:** the thresholds and intervals come from the `AUTOSCALE_*` variables in [.env.example](.env.example), each with validated bounds.

Safeguards:

- **No action on bad metrics:** a degraded, missing, malformed or inconsistent `/health` response means no scaling. So does a health report of more HTTP worker processes than running containers.
- **Right project:** the API address comes from `docker compose -p PROJECT port api 8080`, so the metrics are this project's.
- **Real container count:** `docker ps` supplies the actual count. A failed or partial scaling command is never taken as having reached its target.
- **Only the worker service:** scaling runs `docker compose up -d --no-deps --no-recreate -t 15 --scale worker=N worker`. It touches no other service, recreates no running worker and gives removed workers their full 15 s graceful stop.
- **Image preflight check (no builds):** before each scaling command, the autoscaler lists the images Compose would use for the worker and its dependencies (`docker compose config --images worker`) and checks that each exists locally. If one is missing, it takes no action and logs `no_action_image_missing`. Compose builds or pulls only missing images, so when they are all present nothing is built. This is a preflight check, not an absolute guarantee: an image deleted by someone else between the check and the scaling command (for example `docker image rm` or `docker image prune`) would be missing when Compose runs, and Compose would then build or pull it. `--no-build` is not used because Compose 2.2.1 rejects it for services that have `build:` but no `image:` (`invalid service "worker". Must specify either image or build`). The demonstration script applies the same check before starting the stack and verifies at the end that no image ID changed.
- **One instance per project:** an exclusive `flock` in the temporary directory refuses a second autoscaler for the same project.
- **Crawler safeguards unchanged:** the rate limiter, robots.txt, site stops and request budgets work exactly as before.

Stop the autoscaler with Ctrl-C. It leaves the current worker count in place. It logs one JSON line per poll: pending, scheduled, retrying and active tasks, the backlog, the actual, demanded and target worker counts, and the decision with its reason.

Demonstration on the local benchmark site (isolated project `bgw-m8`, existing images; stops the project's containers at the end but keeps its volumes):

```bash
EVIDENCE_DIR=../bgw-m10-evidence/autoscaling scripts/demo/autoscale.sh
```

The script starts the stack with one worker and checks that a second autoscaler for the project is refused. It then runs one full crawl of 900 slow pages (0.8–1.2 s each; a dispatch batch of 30 so the queue fills gradually; [autoscale.env](scripts/demo/autoscale.env)). Finally it checks the crawl and the graceful stop of the removed workers. Its evidence includes the autoscaler's JSON log, `timeline.csv` and `decisions.jsonl`, the database progress every 2 s (`progress.csv`), the worker logs and `transcript.txt`. Measured on 2026-12-03 (crawl 2):

| Time (UTC) | Pending HTTP tasks | Decision |
|---|---|---|
| 17:22:27 | 26 | scale up 1 → 2 |
| 17:22:31–35 | 56–86 | hold: cooldown (demand 3, then 4) |
| 17:22:37 | 101 | scale up 2 → 4 (10 s after the first) |
| 17:23:42 | 0 | crawl finished (75.7 s) |
| 17:24:15 | 0 | scale down 4 → 1 after 30 s idle |

All 901 URLs were done and 900 documents stored. There was no failure, duplicate fetch, duplicate server request, lost job or DLQ entry, and all 3 removed workers stopped gracefully. This shows the scaling works; it is not a performance measurement, since no fixed-worker comparison was run.

## Headless browser (Site B)

JavaScript sites are rendered in headless Chromium. The `browser-worker` container (D-85) runs the browser worker as its own Compose service, started by `docker compose up` with the rest of the stack, for **local demonstration and testing**. Chrome starts on the first browser task, not at startup. The container **refuses real websites**: `BROWSER_REAL_SITES` is pinned to `false` in `docker-compose.yml`, so every non-local site, Site B included, is refused before any request. It uses `seccomp=unconfined` so that Chrome keeps its own sandbox (Docker's default filter blocks it), and that was accepted for local use only.

Check the container against the local synthetic Forkcast site only (isolated project `bgw-m8`; see [Scaling benchmark and demonstrations](#scaling-benchmark-and-demonstrations-local-only)):

```bash
EVIDENCE_DIR=../bgw-m8-evidence/browser scripts/demo/browser.sh
```

**Real Site B crawls: host browser worker.** The live Site B crawls (crawls 39 to 42) ran with a browser worker on the host, using the installed Chrome, through `scripts/siteb/crawl.sh` with `COMPOSE_FILE=docker-compose.yml:docker-compose.host-browser.yml` (PostgreSQL and Redis published on 127.0.0.1). That is the authorized path for real Site B crawls: the script starts the worker with `BROWSER_REAL_SITES=true` and checks it. Forkcast is also pilot-only: without a request budget set with `crawlctl pilot-set -scope`, nothing is sent to it, and every live crawl needs its own authorization ([docs/compliance.md](docs/compliance.md)). The script refuses to start while the `browser-worker` container is running (`docker compose stop browser-worker`), so only one browser worker uses the queue.

## Run the Site A practice crawl (local fixtures only)

This practice crawl uses only the local fixture server on the Compose network, a practice copy of Site A: a **synthetic home page** (written for this project, not copied from bips.dev) links to the three saved, licensed BIP pages (BIP 3, 9 and 173), and the demo site uses the same adapter, link rules and limits as bips.dev (250 pages, depth 1). Every page has a weak `ETag` and a `Last-Modified` date, and the server answers matching conditional requests with 304. The real sites are refused without `CRAWLER_CONTACT` (the worker logs a warning at startup), and a live crawl is run only after explicit authorization ([docs/compliance.md](docs/compliance.md)). No `CRAWLER_CONTACT` is needed for the local demo.

**1. Start** the stack with the fixture server and four workers:

```bash
docker compose --profile demo up --build -d --scale worker=4
```

`up --build` does not rebuild `crawlctl` (it is in the `tools` profile and not started by `up`), so build it too, or an older image may submit crawls with outdated site limits:

```bash
docker compose --profile tools build crawlctl
```

**2. Full crawl from the home page.** Only the seed is given; the three BIPs are found through link discovery:

```bash
docker compose run --rm crawlctl submit http://fixture-server:8080/
```

It prints the crawl ID, e.g. `crawl 21 (full) started for site bips-fixtures with 1 seed URL(s), max 250 pages, max depth 1`. Check it (use your crawl ID):

```bash
docker compose run --rm crawlctl status 21
```

When it is finished it shows `done 4`: the home page (depth 0, stored with its links but no document) and the three BIPs (depth 1). The BIPs' own links are depth 2, beyond the limit, so they are recorded but not crawled. The fixture server's log shows four `"status":200` responses, and a robots.txt request unless the workers still have one cached from an earlier run (robots.txt results are kept in Redis for 24 hours):

```bash
docker compose logs fixture-server | grep -E 'fixture served|robots.txt served'
```

**3. Incremental crawl.** Each page is requested with `If-None-Match` / `If-Modified-Since` from its latest successful fetch:

```bash
docker compose run --rm crawlctl submit -mode incremental http://fixture-server:8080/
```

Check it with `crawlctl status` as above (`done 4` again). This time every page answers **304**, no new document version is created, and the BIPs are still discovered from the home page's stored links:

```bash
docker compose logs fixture-server | grep '"status":304'
```

```bash
docker compose logs worker | grep '"result":"not_modified"'
```

To count the responses per crawl in PostgreSQL (read-only; use your two crawl IDs):

```bash
docker compose exec postgres psql -U bgw -d bgw -c "SELECT cu.crawl_id, f.status_code, count(*) FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id IN (21, 22) GROUP BY 1, 2 ORDER BY 1, 2"
```

**4. Stop** the stack. This keeps the database and Redis volumes; never add `-v`, which deletes them:

```bash
docker compose --profile demo down
```

Other things to try:

- Simulate failures on demand (local fixture server only) with query parameters on a BIP URL: `fail=<status>`, `retry_after=<seconds or HTTP date>`, `delay=<duration>` (a timeout when longer than `FETCH_TIMEOUT`) and `times=<n>` (fail only the first n requests, then serve the page). For example `docker compose run --rm crawlctl submit -max-depth 0 'http://fixture-server:8080/9/?fail=503&times=1'` is retried once and then succeeds. Two consecutive 429/5xx responses stop the site until it is resumed, as for a real site.
- Seed a BIP page directly with `-max-depth 0`, for example `docker compose run --rm crawlctl submit -max-depth 0 http://fixture-server:8080/9/`. With the default depth 1, its links would lead to BIPs the fixture server does not have (recorded as failed with HTTP 404).
- Without `CRAWLER_CONTACT`, submitting a real site is refused before anything is recorded: `crawlctl submit https://bips.dev/` fails with "CRAWLER_CONTACT is required to fetch a real site". Do not set a contact and submit bips.dev unless the live crawl has been authorized ([docs/compliance.md](docs/compliance.md)).
- Stop a site by hand and resume it (D-51 to D-53). Stop it, then submit a crawl, which is refused while the site is stopped; a crawl that was already running keeps its waiting URLs as `pending`:

  ```bash
  docker compose run --rm crawlctl stop-site -reason "trying the stop" bips-fixtures
  ```

  ```bash
  docker compose run --rm crawlctl resume-site -note "done trying" bips-fixtures
  ```

  The crawler also stops a site by itself on a 403, a bot challenge, a login or legal block, a `Retry-After` over 6 hours, or 2 consecutive 429/5xx responses. Only a person resumes it.
- Pilot stages of a pilot-only site (Site C, D-77): `crawlctl pilot-set -budget N -stage TEXT SITE URL...` (at most N requests, only robots.txt and these URLs; never replaces a stage), `crawlctl pilot-set -scope -budget N -stage TEXT SITE` (full-crawl mode, D-78: at most N requests to any URL in the site's page scope, N at most the page limit + 1), `crawlctl pilot-status SITE`, `crawlctl pilot-clear -note TEXT SITE`. Without a stage the site is sent nothing. The Site C full crawl is run with `scripts/sitec/full-crawl.sh` (check, setup, submit, finish; see docs/compliance.md).
- List the dead-letter queue (read-only): `docker compose run --rm crawlctl dlq list` (`-page N`, `-page-size N`, 1-100). Each archived crawl task is shown with its URL, crawl, last error, attempts and PostgreSQL state; entries where the PostgreSQL state disagrees with the archived task are marked DISCREPANCY. It shows the archived tasks Asynq retains (90 days, at most 10,000), not every failure ever recorded in PostgreSQL. For example, a crawl URL seeded as `'http://fixture-server:8080/9/?fail=404&times=1'` with `-max-depth 0` fails permanently (404 is not retried) and appears in the list.
- Retry one dead-letter entry of the local fixture site: `docker compose run --rm crawlctl dlq retry CRAWL_URL_ID`. Only an archived task whose PostgreSQL row is `failed`, on a local site that is not stopped, is retried; it gets a fresh task with the normal retry budget, and its crawl runs again until the URL finishes. Everything else is refused without any change, and **real sites (bips.dev included) are always refused**: a retry never authorizes live requests. Each attempt writes one JSON line to stderr (`admin retry`, or `admin retry not done` with the reason); this is not a durable audit history. `crawlctl` has no login: anyone who can run it against the stack can retry, so access to the Docker host is the access control; the authenticated alternative is `POST /dlq/{id}/retry` (admin role). For example, `crawlctl dlq retry <crawl URL ID>` for the `fail=404&times=1` seed above fetches it again; its one failure is used up, so this time the page is stored and the entry leaves the dead-letter queue.
- See which worker processed each page: `docker compose logs worker | grep "crawl URL done"`. With four tiny local pages, one or two worker containers usually process every task before the others poll the queue again (Asynq checks for new work about once a second when idle). That is expected; scaling across workers is measured properly in the 500+ page benchmark.

Live crawls of the real sites were run only with explicit authorization, through the operations scripts and preflight checklists in [docs/compliance.md](docs/compliance.md) (`scripts/sitec/full-crawl.sh`, `scripts/siteb/crawl.sh`). Every further live crawl needs its own authorization.

## Sample data export

`crawlctl export` writes the sample data export (DEL-3, D-86): **100 validated real documents per site** by default. Each document comes with its full version history, the content of older versions, a classification of every version change, links and fetch metadata. The export also has a `manifest.json` with the selection rules, counts, exclusions, provenance, reuse and personal-data notes, and each file's SHA-256.

- **Read-only:** everything is read in one PostgreSQL REPEATABLE READ READ ONLY transaction, so nothing is written.
- **Checked:** every exported version passes the document schema and matches its recomputed content hash.
- **Excluded:** local test sites, removed pages, "MOVED:" forum notices and encoding anomalies.
- **Version changes:** classified as a source change or an extractor correction by re-extracting both stored raw pages, with no request sent.

The output directory must be new or empty and **outside any Git repository**; it is created with mode 700 and its files with mode 600. `--no-deps` keeps `docker compose run` from starting the migration service. `--user "$(id -u):$(id -g)"` runs crawlctl as your own user. That matters on Linux: the image's default user (UID 10001) cannot read or write a private directory you own, and fails with `permission denied`. Docker Desktop on macOS does not enforce this, but the flag works there too.

```bash
mkdir -m 700 ../bgw-sample-export
```

```bash
docker compose --profile tools run --rm --no-deps --user "$(id -u):$(id -g)" -v "$(cd .. && pwd)/bgw-sample-export:/export" crawlctl export -out /export -source-commit "$(git rev-parse HEAD)"
```

Check an export offline (no database), for example after copying it:

```bash
docker compose --profile tools run --rm --no-deps --user "$(id -u):$(id -g)" -v "$(cd .. && pwd)/bgw-sample-export:/export:ro" crawlctl export-verify /export
```

**The export contains scraped content and personal data: never commit or publish it.** Reuse conditions and the open questions for a private hand-in are in [docs/compliance.md](docs/compliance.md#sample-data-export-del-3-d-86).

## Removed pages

A document page whose own URL answers **404 or 410** on a later crawl is **marked removed, never deleted** (`removed`, `removed_at` and `removed_fetch_id` on every document in the API; a banner on the web UI's document page). Every version and raw fetch stays readable. Timeouts, 401/403/429, 5xx, robots.txt refusals, site stops and pages a crawl did not reach never mark a page removed. A 404 reached through a redirect does not count. If the page comes back, the mark is cleared (a new version only if the content changed); a removed page is always requested without validators. Crawls stay **targeted** by default: to also re-request every page a site already has a document for, so that a page dropped from its listing is still checked, start an incremental crawl with the explicit re-check option (D-73):

```bash
docker compose run --rm crawlctl submit -mode incremental -recheck-known http://fixture-server:8080/
```

The API takes `"recheck_known": true` (incremental crawls only) and the admin crawl form has a checkbox for it.

## Scaling benchmark and demonstrations (local only)

All of them run in a separate, disposable Compose project, `bgw-m8` (own containers, network and volumes, API and web UI on 127.0.0.1:18080/18081), with settings from committed env files, never your `.env`. They **delete that project's volumes** (`docker compose -p bgw-m8 down -v`) before they start, after checking by name and Compose labels that every volume and container they would remove belongs to `bgw-m8` (and only `bgw-m8` is accepted); they stop with an error, before removing anything, on any Docker error or unclear ownership, and if the development project's containers or volumes change. `scripts/lib/safety_test.sh` tests these checks. Only local containers are contacted. Evidence is written to a directory you choose, outside the repository. On a Docker VM with about 2 GB, images are built one at a time.

**Scaling benchmark** (BEN-1 to BEN-3, D-72): the same 600 synthetic pages, full crawl, with 1, 2 and 4 worker containers, each run on a fresh dataset, 3 repeats each. It writes one JSON file per run, queue and `docker stats` samples, the service logs, `runs.csv`, `summary.csv` and `chart.svg`:

```bash
scripts/bench/run.sh ../bgw-m8-evidence/benchmark 3 1 2 4
```

**Fault tolerance** (FAIL-1 to FAIL-4, DLQ-1, DLQ-2): a timeout followed by success, a URL that always times out reaching the dead-letter queue, a 429 with `Retry-After` honored, a 404 going to the dead-letter queue and an admin retry through the API removing it, and `docker kill` of the worker container that is running a task, with another worker recovering it (about 1-2 minutes, Asynq's lease). Each scenario prints PASS/FAIL lines:

```bash
EVIDENCE_DIR=../bgw-m8-evidence/faults scripts/demo/faults.sh
```

Run single scenarios by name: `timeout`, `exhaust`, `throttle`, `dlq`, `kill`.

**Browser worker container** (D-85, T1-4, T2-2): builds the images one at a time and starts the stack with the `browser-worker` container and the synthetic Forkcast site. It checks the container hardening, that the browser worker serves only the browser queue, and that it refuses real sites. With no request budget, nothing is sent. With a budget, it crawls the listing and 20 calls, rendered in the container: all 20 documents come from the rendered DOM only, and the server receives exactly the expected 144 requests, all released by the budget and all with the crawler's User-Agent. Chrome runs without a network of its own and stops with the worker:

```bash
EVIDENCE_DIR=../bgw-m8-evidence/browser scripts/demo/browser.sh
```

**Versioning and removed pages** (DED-4, T4-9, T4-10): a 20-page copy of the benchmark site. A full crawl creates version 1, an unchanged incremental crawl creates nothing (304s), a controlled edit (`BENCH_EDITED=7`) creates version 2 of page 7 with version 1 still readable in the API and UI; page 8 is then removed (`BENCH_REMOVED=8`): a targeted incremental crawl leaves it alone, an incremental crawl with `-recheck-known` marks it removed, and it is restored when it comes back. It also saves web UI screenshots (local Chrome):

```bash
EVIDENCE_DIR=../bgw-m8-evidence/versioning scripts/demo/versioning.sh
```

**Development database:** back up the development database (read-only `pg_dump`) and rehearse every pending migration on a throwaway copy, checking that documents, versions, raw fetches, links and crawl history are unchanged:

```bash
BACKUP_DIR=../bgw-m8-evidence/devdb scripts/devdb/rehearse-migration.sh
```

To then migrate the development database itself: stop the writers (`docker compose stop worker dispatcher api web`), keep the backup from the rehearsal, run `docker compose run --rm migrate`, and start the services again. To go back, restore the backup into an empty database with `pg_restore`.

## REST API

Every endpoint except `GET /health` needs **HTTP Basic** authentication with one of two accounts from the environment: **admin** (starts crawls, lists and retries the dead-letter queue, and can call every viewer endpoint) and **viewer** (read-only). There are **no default credentials**: until all four settings are in your `.env`, the API starts and `GET /health` works, but every other endpoint answers **503** `auth_not_configured`. Choose your own values (passwords 12-256 characters, names and passwords different for the two accounts):

```bash
cp .env.example .env
```

Then set `API_ADMIN_USER`, `API_ADMIN_PASSWORD`, `API_VIEWER_USER` and `API_VIEWER_PASSWORD` in `.env` and restart the API (`docker compose up -d api`). Missing or wrong credentials get **401**, a viewer calling an admin endpoint **403**. Basic credentials travel with every request: use HTTPS in front of the API for anything beyond your own machine. The API never logs passwords or `Authorization` headers.

| Method and path | Role | What it returns |
|---|---|---|
| `GET /health` | public | API, PostgreSQL and Redis status; queue length and per-queue counts (`crawl`, `crawl-browser`); worker processes, their concurrency slots and running tasks; the crawl backlog. 503 when PostgreSQL or Redis is unavailable. |
| `POST /crawls` | admin | Starts a crawl: `{"urls": [...], "mode": "full"\|"incremental", "max_pages": N, "max_depth": N}`. **Local fixture sites only:** every real site, bips.dev included, is refused with 403 `real_site_refused` before anything is written. |
| `GET /crawls`, `GET /crawls/{id}`, `GET /crawls/{id}/errors` | viewer | Crawl runs with status, mode, limits, timestamps, URL counts by state, the site's active stop and errors (the first 10 inline, all of them paged). |
| `GET /pages/{id}/raw[?fetch_id=N]` | viewer | A stored fetch (newest by default): status code, fetch time, validators and the raw HTML **as data inside JSON** (UTF-8 text, or base64 for other encodings); `initial_body` for browser sites; a 304 has no body and `body_fetch_id` points to the earlier 200 response it confirmed. |
| `GET /documents[?site=]`, `GET /documents/{id}` | viewer | Cleaned documents (latest version of each, by ID) with their site-specific fields; one document with its content blocks. |
| `GET /documents/{id}/versions`, `GET /documents/{id}/versions/{n}` | viewer | Version history (oldest first) and any stored version's content. |
| `GET /search?q=...[&site=][&all_versions=true]` | viewer | PostgreSQL full-text search over titles and content, best first, with plain-text snippets split into matching and non-matching segments. `q` supports words, `"phrases"`, `OR` and `-excluded`. |
| `GET /dlq`, `POST /dlq/{crawl_url_id}/retry` | admin | The dead-letter queue of both crawl queues; admin retry with the same rules as `crawlctl dlq retry` (local sites only, real sites always refused). |
| `GET /me`, `GET /sites` | viewer | The caller's user name and role; the registered sites with their fetching state, whether `POST /crawls` accepts them, default limits and active site stop (used by the web UI). |
| `GET /openapi.json` | viewer | The OpenAPI 3.1 document, also in the repository at [internal/api/openapi.json](internal/api/openapi.json). |

Listings take `page` (from 1) and `page_size` (1-100, default 20). Errors have the body `{"error": {"code": "...", "message": "..."}}`. For example, with your own values from `.env`:

```bash
curl -u "$API_VIEWER_USER:$API_VIEWER_PASSWORD" 'http://localhost:8080/search?q=segregated+witness&site=bips'
```

```bash
curl -u "$API_ADMIN_USER:$API_ADMIN_PASSWORD" -H 'Content-Type: application/json' -d '{"urls":["http://fixture-server:8080/"]}' http://localhost:8080/crawls
```

Full-text search uses a GIN-indexed `tsvector` column (migration `00006_document_search.sql`) that PostgreSQL computes for every stored and every new document version, so existing documents become searchable when the migration runs.

## Web UI

http://localhost:8081 (published on 127.0.0.1 only). Log in with the API accounts from your `.env`: the web UI checks them with the API and keeps them in its own memory; the browser only gets an opaque session cookie (HttpOnly). Sessions end after 30 minutes without activity, after 8 hours in any case, on logout, and whenever the web service restarts.

| Page | Who | What it shows or does |
|---|---|---|
| Dashboard `/` | both roles | API, PostgreSQL and Redis health; queue length per queue; worker processes, their concurrency slots and running tasks; crawl backlog; active site stops; crawls with progress and pending, queued, completed and failed counts. Refreshes every 4 seconds; a value that is unavailable is shown as unavailable, never as 0. |
| Crawl `/crawls/{id}` | both roles | One crawl's progress, site stop and errors, refreshed live. |
| Start a crawl (on the dashboard) | admin | Full or incremental crawl of a **local fixture site**, with optional max pages and depth. Real websites are refused: crawling one needs separate authorization and is not available from the UI. |
| Failed jobs `/dlq` | admin | Jobs that failed every attempt, with their last error and attempts; **Retry** for local fixture sites (the same rules as the API). |
| Search `/search` | both roles | Full-text search with a site filter, highlighted titles and snippets, older versions on request, and pages that keep the query. |
| Document `/documents/{id}` | both roles | Title, site, source URL, version and crawl times, site-specific fields, the cleaned content with its headings, lists, tables, quotes and code, the version history (any older version opens without fetching the site again) and the raw HTML of each fetch, shown as text only. |

Documents from a local fixture site are labelled as such. Viewers never see the admin controls, and the web UI and the API both refuse them on admin routes. Every form is protected against CSRF.

Settings: `API_BASE_URL` (Compose: `http://api:8080`) and `WEB_COOKIE_SECURE`. Logins over plain HTTP are accepted only on localhost; to serve the UI to other machines, put it behind HTTPS and set `WEB_COOKIE_SECURE=true` (the session cookie then also gets the `Secure` flag).

## Phase 2: RAG and GraphRAG

Track 1, GraphRAG. Design and decisions: [docs/architecture.md](docs/architecture.md) §9; ontology: [graph/ontology.md](graph/ontology.md); prompt templates: `internal/rag/prompts/` (answers) and `internal/extract/prompts/` (graph extraction); progress: [docs/requirements.md](docs/requirements.md) (P2 rows).

**Services.** `ai-worker` runs every embedding, extraction and answer as a queued job (queues `ai-index` and `ai-query`, PostgreSQL job state, the Phase 1 retry and dead-letter policy); the API only submits and reads jobs. `aictl` (tools profile) plans and submits indexing and graph extraction (dry run unless `-execute`). Vectors are stored with pgvector in PostgreSQL; the graph is four plain tables (nodes, aliases, edges, evidence) traversed with `WITH RECURSIVE`.

**Provider.** The default is the offline, deterministic mock: everything works without a key and nothing leaves the machine. Real models (OpenRouter with strict zero-data-retention routing to Azure) need `AI_PROVIDER=openrouter`, `AI_EXTERNAL_CALLS=authorized`, a key and an `AI_BUDGET_USD` limit, set per command and only with the owner's authorization; the application ledger refuses anything beyond the limit.

**Use it** (with the shell exports from [Start the system](#start-the-system); `$VIEWER` stands for `user:password` of a viewer account):

```bash
docker compose --profile tools run --rm aictl index            # dry run: documents, chunks, tokens, cost
docker compose --profile tools run --rm aictl index -execute   # embed (mock provider: no cost)
docker compose --profile tools run --rm aictl graph-extract -execute
curl -u "$VIEWER" "http://localhost:8080/search/hybrid?q=taproot&site=bips"
curl -u "$VIEWER" -H 'Content-Type: application/json' -d '{"question":"Who wrote BIP 157?","mode":"graph","depth":2}' "http://localhost:8080/ask?wait=30"
curl -u "$VIEWER" "http://localhost:8080/graph/nodes?q=BIP%20157"
```

`POST /ask` answers with numbered citations (URL and verified snippet) from retrieved chunks only, or refuses ("not in the sources"); `mode: graph` adds graph facts with their evidence and returns the matched entities and the supporting subgraph. In the web UI, **Ask** (`/ask`) has the RAG/GraphRAG toggle and citations that open the source page, and **Graph** (`/graph`) searches a node, draws its neighbourhood and links every edge to its source URLs.

**Evaluation.** 30 frozen questions in [eval/questions.json](eval/questions.json); results: [eval/RESULTS-M1.md](eval/RESULTS-M1.md) (chunking configurations A and B) and [eval/RESULTS-M3.md](eval/RESULTS-M3.md) (RAG versus GraphRAG). Every reported metric can be recomputed from the sanitized results in [eval/results/](eval/results/) with `go run ./cmd/evalrun summarize|compare|agreement` (commands and expected outputs in [eval/results/README.md](eval/results/README.md)). Answer texts stay private.

**Changed-page demonstration (D-105).** `scripts/demo/changed-page.sh` shows a new page version being re-chunked, re-embedded and re-extracted alone (unchanged chunks from the caches), its unsupported graph edge removed and the answer citing the new version. It runs in its own project (`bgw-demo`, from new volumes) on five synthetic pages labelled "SYNTHETIC DEMONSTRATION CONTENT", never on the crawled corpus: the synthetic site is indexed only with `AI_DEMO_SITE=bench-fixtures`, a `bgw-demo` data environment and no page of a real site in the database. Mock provider by default:

```bash
EVIDENCE_DIR=../bgw-demo-evidence scripts/demo/changed-page.sh
```

**Database dump.** The Phase 2 database (`bgw_p2`: corpus, chunks, vectors, graph, evaluation jobs) is handed in as a private dump (snapshot 2026-12-08T19:34:11Z, SHA-256 `b16939be…647e`) with its checksum, fingerprints and restore instructions. It restores into an empty PostgreSQL 17 server with pgvector (the image pinned in `docker-compose.yml`) with `pg_restore --no-owner --no-privileges --exit-on-error` (D-88).

## Run tests and linters

```bash
go test -race ./...
```

```bash
gofmt -l .
```

```bash
go vet ./...
```

```bash
golangci-lint run ./...
```

Unit tests never contact live websites; they use saved HTML fixtures.

The headless-browser tests (`internal/browser`) start the locally installed
Google Chrome or Chromium against local test servers only; the browser has no
network of its own. Without a browser they are skipped, except in CI
(`CI` set), where a missing browser fails them.

### Integration tests

Integration tests (build tag `integration`) run the store and the whole crawl pipeline against a real PostgreSQL and Redis, with local HTTP test servers only. They **wipe their data**, so they need **dedicated, disposable** instances, and they check before touching anything:

- `TEST_DATABASE_URL` must name a database ending in `_test` (for example `bgw_test`). Never point it at the Compose development database (`bgw`).
- `TEST_REDIS_ADDR` must be set explicitly and be a **loopback** address. The tests use and wipe only Redis **database 15** (the services use database 0), and refuse to wipe it if it holds data the tests did not create.
- Test packages take turns on the database (a PostgreSQL advisory lock); run them with `-p 1` as well.

Start throwaway instances:

```bash
docker run --rm -d --name bgw-test-pg -e POSTGRES_USER=bgw -e POSTGRES_PASSWORD=bgw_test -e POSTGRES_DB=bgw_test -p 127.0.0.1:55432:5432 postgres:17-alpine
```

```bash
docker run --rm -d --name bgw-test-redis -p 127.0.0.1:56379:6379 redis:7-alpine
```

Run the tests:

```bash
TEST_DATABASE_URL="postgres://bgw:bgw_test@127.0.0.1:55432/bgw_test?sslmode=disable" TEST_REDIS_ADDR=127.0.0.1:56379 go test -race -p 1 -tags integration ./...
```

Stop the throwaway instances afterwards (their data is discarded):

```bash
docker stop bgw-test-pg bgw-test-redis
```

## Configuration

All settings come from environment variables. They are documented in [.env.example](.env.example).

## Continuous integration

GitHub Actions ([.github/workflows/ci.yml](.github/workflows/ci.yml)) runs on every push and pull request:

- **Lint:** `gofmt` check, `go vet`, golangci-lint
- **Unit tests:** `go test -race ./...`
- **Integration tests:** `go test -race -p 1 -tags integration ./...` against PostgreSQL and Redis service containers
- **Container builds:** validates `docker-compose.yml` (including the browser worker's hardening) and builds every service image
- **Browser worker container:** `scripts/demo/browser.sh` from a clean checkout: builds the images, starts the stack and crawls the local synthetic Forkcast site in the `browser-worker` container
- **Release start from a clean checkout:** the data-directory guard on real throwaway volumes (`scripts/compose/guard-docker_test.sh`), then the one-command start and authenticated use (`scripts/compose/release-start_test.sh`)
- **Configuration checks:** every Compose environment resolves to its own project, volumes and data environment (`scripts/compose/environments_test.sh`), the Phase 2 isolation checks (`scripts/phase2/compose_test.sh`), the guard's shell tests, the evaluation runner and the M4 spending cap

## Deliverables and known limitations

- **Report:** [reports/Blockchain_Governance_Watch_Final_Report.pdf](reports/Blockchain_Governance_Watch_Final_Report.pdf) (both phases); the earlier [Phase 1 report](reports/Blockchain_Governance_Watch_Phase_1_Report.pdf) is kept unchanged.
- **Video:** one combined, narrated video for Phase 1 and Phase 2, delivered in the private submission archive, not hosted. It runs 14:44, over the assignment's 10-minute limit. The demonstrations are scripted (`scripts/demo/`, `scripts/bench/`).
- **Sample data export:** generated privately with `crawlctl export` (300 documents, 100 per site, 10 multi-version) and never committed: it contains scraped content and personal data. It is handed in as a private package with the database dump, with its checksums and the reuse and personal-data notes ([Sample data export](#sample-data-export)).
- **Browser container security:** `browser-worker` runs with `seccomp=unconfined` so that Chrome keeps its own sandbox. That was accepted for local demonstration and testing only, so the container refuses real sites (`BROWSER_REAL_SITES` pinned to `false`, D-85).
- **Real Site B crawls:** these use the authorized host browser worker (`scripts/siteb/crawl.sh`, [Headless browser](#headless-browser-site-b)).
- **API and UI crawls:** limited to local test sites by design (D-68). Real sites are crawled only through `crawlctl` with their own authorization.
- **Site A:** 2 of 219 BIPs failed extraction (BIP 32 and BIP 62 start with a note before their preamble).
- **Site C:** only the first page of each multi-page topic is stored (D-61). Topic 34028 holds double-encoded text from its source.
- **Low-memory Docker:** on a Docker VM with about 2 GB, build the images one at a time ([Start the system](#start-the-system)).
- **Flaky test:** one local timing test, `internal/ratelimit` `TestRateIsSharedAcrossWorkers`, fails intermittently on a loaded machine. It is pre-existing and not a limiter regression (architecture R-10).
- **Autoscaling bonus (D-87):** `cmd/autoscaler` runs on the host and scales the HTTP `worker` service only. Browser workers are scaled by hand. Scale-down goes straight to the minimum, and only after 30 s of observed idleness. Work that arrives just after the last idle sample can be delayed or re-run by the graceful shutdown and recovery, under the existing retry and dead-letter rules. The image check is a preflight check: it cannot stop Compose building an image that is deleted concurrently, after the check. It was demonstrated on the local benchmark site, not on real sites. The Phase 1 report describes it in §8.1.

## Project layout

```
cmd/            entry points: api, web, worker (also the browser worker), dispatcher, migrate, crawlctl, fixtureserver, autoscaler (host-side)
scripts/        bench/ scaling benchmark, demo/ fault-tolerance, versioning, browser-container and autoscaling demos, devdb/ backup and migration rehearsal, siteb/ and sitec/ live-crawl operations
internal/
  config/       environment-variable configuration
  server/       logger and graceful HTTP server shared by the services
  api/          REST API handlers
  autoscale/    host-side HTTP worker autoscaler: policy, /health parsing, Compose commands, per-project lock
  webui/        web UI handlers, templates and static files
  migrations/   SQL schema migrations (goose), embedded in the binary
  store/        PostgreSQL access (pgx, hand-written SQL)
  urlnorm/      URL normalization (the deduplication key)
  document/     document model, validation and content hash
  clean/        generic HTML-to-blocks cleaning (goquery)
  fetch/        generic HTTP fetcher (limits, redirect checks, error classification) and fetch-method routing
  browser/      headless-browser fetcher (chromedp); every browser request goes through fetch/
  queue/        crawl task definition and retry delay policy (Asynq)
  worker/       crawl task handler and worker server setup
  dispatcher/   claims pending work, enqueues it and reconciles with the queue
  submit/       crawl submission (validation, limits, atomic insert)
  links/        generic link extraction from HTML
  robots/       robots.txt parser (RFC 9309) and the shared, Redis-cached checker
  ratelimit/    per-host request rate shared by all workers (Redis, Lua)
  sitestop/     site-wide stop: stop rules, the PostgreSQL stop record, manual resume
  dlq/          read-only dead-letter queue listing (Asynq archive joined with PostgreSQL)
  export/       read-only sample data export and its offline verification (crawlctl export, export-verify)
  failsim/      on-demand failures (delays, timeouts, error statuses, Retry-After) for the local test servers
  benchsite/    the local benchmark site: 600 deterministic synthetic pages with fixed delays and controlled edits
  e2e/          end-to-end pipeline integration tests, including the failure scenarios
  testenv/      safety checks and setup for integration tests
  sites/        code-defined site registry and live-fetch gate
    bips/       Site A adapter (bips.dev), its saved HTML fixtures and the synthetic home page
    bitcointalk/ Site C adapter (bitcointalk.org board 6; `bitcointalk.Site()` stays disabled for tests), sanitized snapshots, synthetic fixtures and a synthetic paginated forum
    forkcast/   Site B adapter (forkcast.org AllCoreDevs calls, rendered in the browser), sanitized snapshots and a synthetic archive
    production/ the sites the services know (bips.dev, forkcast.org and bitcointalk.org, enabled and needing `CRAWLER_CONTACT`; the local demo fixture, benchmark and synthetic Forkcast sites)
docs/           architecture, requirements, compliance and the scaling benchmark
reports/        the Phase 1 report, the final combined report (PDF) and its source (src/)
```
