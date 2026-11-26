# Blockchain Governance Watch

A distributed, fault-tolerant web crawler for blockchain governance proposals, improvement proposals and technical discussions, with an authenticated REST API and a server-rendered web UI. Built in Go.

> **Status: Milestone 1 (development foundation).** The services start and talk to each other, but crawling, queue processing, storage, authentication and search are not implemented yet. See [docs/requirements.md](docs/requirements.md) for progress and [docs/architecture.md](docs/architecture.md) for the design.

## Services

| Service | What it does | Address |
|---|---|---|
| `api` | REST API (Go + chi). Currently only `GET /health`. | http://localhost:8080 |
| `web` | Web UI (Go `html/template`). Gets its data from the API. | http://localhost:8081 |
| `worker` | Crawl worker; scale it horizontally. Currently a placeholder. | — |
| `dispatcher` | Reconciles pending work in PostgreSQL with the queue. Currently a placeholder. | — |
| `postgres` | PostgreSQL 17, data kept in the `pgdata` volume. | internal only |
| `redis` | Redis 7 with append-only persistence in the `redisdata` volume. | internal only |

## Requirements

- Docker with Docker Compose v2 (`docker compose`)
- Go 1.25+ (only to run tests or services outside Docker)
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

Unit tests never contact live websites.

## Configuration

All settings come from environment variables. They are documented in [.env.example](.env.example).

## Continuous integration

GitHub Actions ([.github/workflows/ci.yml](.github/workflows/ci.yml)) runs on every push and pull request:

- **Lint:** `gofmt` check, `go vet`, golangci-lint
- **Unit tests:** `go test -race ./...`
- **Container builds:** validates `docker-compose.yml` and builds every service image

## Project layout

```
cmd/            entry points: api, web, worker, dispatcher
internal/
  config/       environment-variable configuration
  server/       logger and graceful HTTP server shared by the services
  api/          REST API handlers
  webui/        web UI handlers, templates and static files
docs/           architecture brief and requirements checklist
```
