# Blockchain Governance Watch

A distributed, fault-tolerant web crawler for blockchain governance proposals, improvement proposals and technical discussions, with an authenticated REST API and a server-rendered web UI. Built in Go.

> **Status: Milestone 4 (fault tolerance), Checkpoint C.** Crawl runs flow from `crawlctl` through the dispatcher, the Asynq queue and scalable workers (HTTP fetcher, BIPs adapter, cleaning, validation, versioning) into PostgreSQL, with link discovery and crawl limits, robots.txt enforcement, a per-domain rate limit shared by all workers, conditional (incremental) re-crawls, and a site-wide stop on 403s, bot challenges or repeated throttling. Site A (bips.dev) is enabled, and one explicitly authorized live crawl was run on 2026-11-27 (217 cleaned BIP documents); every further live crawl needs its own authorization ([docs/compliance.md](docs/compliance.md)). Day to day it crawls the local demo fixture server and test servers. Failures can be simulated on the local fixture server, and the dead-letter queue can be listed read-only with `crawlctl dlq list`. Authentication, the crawl API and search are not implemented yet. One failed local job can be retried from it with `crawlctl dlq retry`. See [docs/requirements.md](docs/requirements.md) for progress and [docs/architecture.md](docs/architecture.md) for the design.

## Services

| Service | What it does | Address |
|---|---|---|
| `api` | REST API (Go + chi). Currently only `GET /health`. | http://localhost:8080 |
| `web` | Web UI (Go `html/template`). Gets its data from the API. | http://localhost:8081 |
| `worker` | Crawl worker (Asynq server): fetches, extracts and stores pages. Stateless; scale it horizontally. | — |
| `dispatcher` | Moves pending crawl URLs from PostgreSQL into the queue and recovers missing or archived tasks. | — |
| `crawlctl` | Command-line tool to submit crawls, show their status, and stop or resume a site (`tools` profile, run on demand). | — |
| `fixture-server` | Local demo only: serves a synthetic home page and the saved BIP fixtures as `http://fixture-server:8080`, with `ETag`/`Last-Modified` and 304 responses (`demo` profile). | internal only |
| `migrate` | Applies database migrations once, then exits. Other services wait for it. | — |
| `postgres` | PostgreSQL 17, data kept in the `pgdata` volume. | internal only |
| `redis` | Redis 7 with append-only persistence in the `redisdata` volume. | internal only |

## Requirements

- Docker with Docker Compose v2 (`docker compose`)
- Go 1.26+ (only to run tests or services outside Docker)
- Optional: [golangci-lint](https://golangci-lint.run/) v2 to lint locally

## Start the system

From a clean checkout:

```bash
docker compose up --build
```

Then open http://localhost:8081. The page shows whether the web UI can reach the REST API. Check the API directly with:

```bash
curl http://localhost:8080/health
```

No `.env` file is needed. `docker-compose.yml` contains **local-development-only** defaults. To override them (for example, to change ports or the database password), copy the example file and edit it:

```bash
cp .env.example .env
```

`.env` is Git-ignored. Never commit real credentials.

Stop everything with `docker compose down`. Add `-v` to also delete the database and Redis volumes.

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
docker compose ps worker
```

## Run the Site A practice crawl (local fixtures only)

The only site the crawler may fetch today is the local fixture server on the Compose network. It is a practice copy of Site A: a **synthetic home page** (written for this project, not copied from bips.dev) links to the three saved, licensed BIP pages (BIP 3, 9 and 173), and the demo site uses the same adapter, link rules and limits as bips.dev (250 pages, depth 1). Every page has a weak `ETag` and a `Last-Modified` date, and the server answers matching conditional requests with 304. bips.dev fetching is enabled in code, but it is refused without `CRAWLER_CONTACT` (the worker logs a warning at startup), and a live crawl is run only after explicit authorization ([docs/compliance.md](docs/compliance.md)). No `CRAWLER_CONTACT` is needed for the local demo.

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
- List the dead-letter queue (read-only): `docker compose run --rm crawlctl dlq list` (`-page N`, `-page-size N`, 1-100). Each archived crawl task is shown with its URL, crawl, last error, attempts and PostgreSQL state; entries where the PostgreSQL state disagrees with the archived task are marked DISCREPANCY. It shows the archived tasks Asynq retains (90 days, at most 10,000), not every failure ever recorded in PostgreSQL. For example, a crawl URL seeded as `'http://fixture-server:8080/9/?fail=404&times=1'` with `-max-depth 0` fails permanently (404 is not retried) and appears in the list.
- Retry one dead-letter entry of the local fixture site: `docker compose run --rm crawlctl dlq retry CRAWL_URL_ID`. Only an archived task whose PostgreSQL row is `failed`, on a local site that is not stopped, is retried; it gets a fresh task with the normal retry budget, and its crawl runs again until the URL finishes. Everything else is refused without any change, and **real sites (bips.dev included) are always refused**: a retry never authorizes live requests. Each attempt writes one JSON line to stderr (`admin retry`, or `admin retry not done` with the reason); this is not a durable audit history. `crawlctl` has no login: anyone who can run it against the stack can retry, so access to the Docker host is the access control until the authenticated admin API exists. For example, `crawlctl dlq retry <crawl URL ID>` for the `fail=404&times=1` seed above fetches it again; its one failure is used up, so this time the page is stored and the entry leaves the dead-letter queue.
- See which worker processed each page: `docker compose logs worker | grep "crawl URL done"`. With four tiny local pages, one or two worker containers usually process every task before the others poll the queue again (Asynq checks for new work about once a second when idle). That is expected; scaling across workers is measured properly in the 500+ page benchmark.

### Not implemented yet

- **One authorized live crawl of bips.dev has been run** (2026-11-27, crawl 32: 217 cleaned BIP documents; results in [docs/compliance.md](docs/compliance.md)). Every further live crawl needs its own explicit authorization and the preflight checklist there.
- **Full dead-letter queue administration:** failed tasks are kept in Asynq's archive and their rows are marked `failed`, but listing and admin retry are future work.
- Authentication, the crawl API, search, and the web UI views.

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
- **Container builds:** validates `docker-compose.yml` and builds every service image

## Project layout

```
cmd/            entry points: api, web, worker, dispatcher, migrate, crawlctl, fixtureserver
internal/
  config/       environment-variable configuration
  server/       logger and graceful HTTP server shared by the services
  api/          REST API handlers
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
  failsim/      on-demand failures (delays, timeouts, error statuses, Retry-After) for the local test servers
  e2e/          end-to-end pipeline integration tests, including the failure scenarios
  testenv/      safety checks and setup for integration tests
  sites/        code-defined site registry and live-fetch gate
    bips/       Site A adapter (bips.dev), its saved HTML fixtures and the synthetic home page
    bitcointalk/ Site C adapter (bitcointalk.org board 6; disabled), sanitized snapshots, synthetic fixtures and a synthetic paginated forum
    production/ the sites the services know (bips.dev, bitcointalk.org with fetching disabled, local demo fixture site)
docs/           architecture, requirements and compliance
```
