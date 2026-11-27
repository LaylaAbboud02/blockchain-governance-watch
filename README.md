# Blockchain Governance Watch

A distributed, fault-tolerant web crawler for blockchain governance proposals, improvement proposals and technical discussions, with an authenticated REST API and a server-rendered web UI. Built in Go.

> **Status: Milestone 2 (first working crawler).** Crawl runs flow from `crawlctl` through the dispatcher, the Asynq queue and scalable workers (HTTP fetcher, BIPs adapter, cleaning, validation, versioning) into PostgreSQL. The crawler does **not** fetch real websites yet: it only crawls the local demo fixture server and test servers. Link discovery, robots.txt, rate limiting, authentication and search are not implemented yet. See [docs/requirements.md](docs/requirements.md) for progress and [docs/architecture.md](docs/architecture.md) for the design.

## Services

| Service | What it does | Address |
|---|---|---|
| `api` | REST API (Go + chi). Currently only `GET /health`. | http://localhost:8080 |
| `web` | Web UI (Go `html/template`). Gets its data from the API. | http://localhost:8081 |
| `worker` | Crawl worker (Asynq server): fetches, extracts and stores pages. Stateless; scale it horizontally. | — |
| `dispatcher` | Moves pending crawl URLs from PostgreSQL into the queue and recovers missing or archived tasks. | — |
| `crawlctl` | Command-line tool to submit crawls and show their status (`tools` profile, run on demand). | — |
| `fixture-server` | Local demo only: serves the saved BIP fixtures as `http://fixture-server:8080` (`demo` profile). | internal only |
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

## Run a demo crawl (local fixtures only)

The only site the crawler may fetch today is the local fixture server, which serves the three saved, licensed BIP pages (BIP 3, 9 and 173) on the Compose network. Real sites such as bips.dev are refused until live crawling is authorized ([docs/compliance.md](docs/compliance.md)).

Start the stack with the fixture server and four workers:

```bash
docker compose --profile demo up --build -d --scale worker=4
```

Submit one crawl with the three pages. The demo site crawls only the URLs you give it by default, because it serves just these three BIPs; add `-max-depth 1` (before the URLs) to also follow their links, which here mostly lead to BIPs the fixture server does not have (recorded as failed with HTTP 404):

```bash
docker compose run --rm crawlctl submit http://fixture-server:8080/3/ http://fixture-server:8080/9/ http://fixture-server:8080/173/
```

Re-crawl the same pages incrementally: each page is requested with `If-None-Match` / `If-Modified-Since` from its latest successful fetch, and an HTTP 304 stores no new version (the fixture server sends no validators, so there the content hash decides):

```bash
docker compose run --rm crawlctl submit -mode incremental http://fixture-server:8080/3/ http://fixture-server:8080/9/ http://fixture-server:8080/173/
```

Check its progress (use the crawl ID printed above):

```bash
docker compose run --rm crawlctl status 1
```

See which worker processed each page:

```bash
docker compose logs worker | grep "crawl URL done"
```

Submitting a real site is refused, for example `docker compose run --rm crawlctl submit https://bips.dev/9/` fails with "fetching is disabled for this site".

With only three tiny local pages, one or two worker containers usually process every task before the others poll the queue again (Asynq checks for new work about once a second when idle). That is expected; scaling across workers is measured properly in the 500+ page benchmark.

### Not implemented yet

- **Live crawling is disabled.** No real website is fetched; bips.dev is refused until every item of the live-crawl checklist in [docs/compliance.md](docs/compliance.md) holds (robots.txt enforcement and the shared rate limiter now exist; `CRAWLER_CONTACT` enforcement and explicit authorization do not yet).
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
  fetch/        generic HTTP fetcher (limits, redirect checks, error classification)
  queue/        crawl task definition and retry delay policy (Asynq)
  worker/       crawl task handler and worker server setup
  dispatcher/   claims pending work, enqueues it and reconciles with the queue
  submit/       crawl submission (validation, limits, atomic insert)
  links/        generic link extraction from HTML
  robots/       robots.txt parser (RFC 9309) and the shared, Redis-cached checker
  ratelimit/    per-host request rate shared by all workers (Redis, Lua)
  e2e/          end-to-end pipeline integration tests
  testenv/      safety checks and setup for integration tests
  sites/        code-defined site registry and live-fetch gate
    bips/       Site A adapter (bips.dev) and its saved HTML fixtures
    production/ the sites the services know (bips.dev disabled, local demo fixture site)
docs/           architecture, requirements and compliance
```
