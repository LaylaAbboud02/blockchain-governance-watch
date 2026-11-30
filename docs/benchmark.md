# Scaling benchmark (BEN-1 to BEN-3)

Measured on 2026-11-30, Milestone 8 (decision D-72). The raw measurements (one JSON file per run, queue and `docker stats` samples, service logs, `runs.csv`, `summary.csv`, `chart.svg`) are kept outside the repository in the evidence folder; this page summarizes them. Reproduce with:

```bash
scripts/bench/run.sh ../bgw-m8-evidence/benchmark 3 1 2 4
```

## Setup

| Item | Value |
|---|---|
| Page set | The local benchmark site `http://bench-server:8080` (`internal/benchsite`): a home listing plus **600 distinct synthetic document pages** with a preamble, headings, paragraphs, a list, a table and two links each, extracted by the unchanged Site A adapter. Identical in every run. |
| Server delay | Fixed per page, 150–350 ms (mean ≈ 250 ms), chosen from a hash of the path. |
| Requests per run | **602**, all through the shared per-host rate limiter (5 ms interval, 200 requests/s, never disabled; its release counter shows 602 in every run): **600 document pages**, **1 listing page** (the home page, stored with its links but no document, D-44) and **1 robots.txt** request. |
| Crawl | One **full** crawl from the home page (depth 1, max 1,000 pages), on a **fresh dataset** each run (`docker compose -p bgw-m8 down -v`, then up), so no earlier content, validators or versions exist. |
| Workers | **1, 2 and 4 separate worker containers** (`--scale worker=N`), `WORKER_CONCURRENCY=4` each (4 / 8 / 16 tasks in flight). Every other setting is identical (`scripts/bench/bench.env`). |
| Repeats | 3 per worker count, interleaved (1, 2, 4, 1, 2, 4, …); medians reported. |
| Machine | MacBook (Apple silicon), Docker VM with 4 CPUs and ≈ 2 GB memory; Compose v2.2.1. |
| Completion time | From the crawl's creation to its last crawl URL's completion, both PostgreSQL timestamps. |

## Results

| Worker containers | Median completion (min–max) | Pages per minute | Speedup vs. 1 | Efficiency | Documents per run | Failed | Duplicates | DLQ |
|---|---|---|---|---|---|---|---|---|
| 1 | 44.2 s (44.1–44.8) | 814 | 1.00× | 100% | 600 / 600 | 0 | 0 | 0 |
| 2 | 23.7 s (23.5–24.2) | 1,521 | 1.87× | 93% | 600 / 600 | 0 | 0 | 0 |
| 4 | 14.9 s (14.7–16.7) | 2,417 | 2.97× | 74% | 600 / 600 | 0 | 0 | 0 |

Every run: 601 crawl URLs done (1 listing page + 600 document pages), 600 documents and 600 versions, no crawl URL fetched twice, no page with two versions, and **601 page requests for 601 distinct paths at the server** (robots.txt, served separately, is the 602nd request), so nothing was missing, lost or duplicated. "Pages per minute" counts the 600 documents only. Work was spread over the containers (for example 153 / 152 / 162 / 134 tasks with 4 workers).

Resource use (median of the per-run means; peak in brackets):

| Worker containers | PostgreSQL CPU | PostgreSQL memory | All workers CPU | All workers memory | Redis CPU | Benchmark server CPU |
|---|---|---|---|---|---|---|
| 1 | 29% (48%) | 71 MiB | 9% | 8 MiB | 5% | 1% |
| 2 | 45% (74%) | 107 MiB | 14% | 16 MiB | 6% | 2% |
| 4 | 66% (169%) | 196 MiB | 18% | 30 MiB | 5% | 2% |

(100% = one CPU. The sampling itself, `docker stats` and `docker exec` every ≈ 1–2 s, adds the same small load to every run.)

## Where the speedup stops, and why

Time per crawl splits into a **serial start** and a **parallel phase** (from the benchmark server's request log):

| Worker containers | Home page served | First document served | Documents served over | Parallel-phase rate |
|---|---|---|---|---|
| 1 | +0.4–0.9 s | +2.6–3.3 s | 41.5 s | 14.5 pages/s |
| 2 | +0.6–1.0 s | +2.4–2.5 s | 21.0–21.7 s | 28.2 pages/s |
| 4 | +0.7 s (one run 2.7 s) | +2.4 s (one run 4.5 s) | 12.2–12.3 s | **48.8 pages/s** |

1. **Dispatcher throughput ceiling: the most likely limit from 4 workers on, supported by the measurements but not proven to be the only cause.** The dispatcher moves at most `DISPATCH_BATCH` = 100 crawl URLs into the queue every `DISPATCH_INTERVAL` = 2 s, that is **50 tasks/s** by configuration. With 4 containers the parallel phase ran at 48.8 pages/s, within 3% of it. In the 8-container diagnostic (below), the samples show 0 rows queued in PostgreSQL and only 8–27 of the 32 worker slots busy, so the workers were waiting for work. No run with a higher dispatch rate was made, so how much the other two factors would limit a faster dispatcher is not measured.
2. **Serial start (Amdahl).** About 2.4–2.7 s of every run cannot be parallelized: the home page is fetched first, and its 600 links reach the queue on the dispatcher's next round (≤ 2 s). That is 6% of the 1-worker time but 17% of the 4-worker time. With a perfect parallel phase, 4 workers could not go below ≈ 2.4 s + 41.5 s / 4 ≈ 12.8 s (3.4×).
3. **Rising per-task cost from shared PostgreSQL.** The fetch itself stays the same (mean `fetch_ms` 252 ms at 1 and 2 workers, 254 ms at 4, 259 ms at 8; this includes the robots.txt check and the shared rate-limit wait). The time per task implied by throughput grows from 295 ms (4 slots) to 316 ms (8) and 397 ms (16), and PostgreSQL's CPU rises from 29% to 66% (peak 169%). The completion transaction (fetch, version, links and discovery for every page) is the per-task work all workers share. Samples of `pg_stat_activity` in diagnostic runs showed **no** sessions waiting on locks, so this is load, not measured lock contention.

What is **not** the limit: the rate limiter (200 requests/s against ≈ 49 used, and constant fetch times), the benchmark server (≈ 2% CPU), the worker containers (≈ 5% CPU and 8 MiB each), Redis (≈ 5% CPU) and memory (PostgreSQL peak ≈ 200 MiB of the ≈ 2 GB VM).

**In short:** 2 containers give 1.87× and 4 give 2.97×. The speedup stops growing at about 4 containers. The evidence points to the dispatcher's configured 50 tasks/s as the likely main cause, with the fixed serial start and the growing PostgreSQL load as contributing factors.

### Diagnostic: 8 worker containers (not part of BEN-1)

A separate diagnostic, run after the 1/2/4 benchmark with the same page set and settings, 3 repeats: **15.6 s median (15.4–15.7)**, 2,312 pages per minute, every run 600/600 documents, no failures, duplicates or DLQ entries. It is no faster than 4 containers (14.9 s); mean fetch time 259 ms. It is reported only to locate where the speedup stops, not as a fourth benchmark point. Raising the ceiling would mean dispatching faster (a larger batch, a shorter interval, or dispatching again immediately while rows are pending), which was not changed in Phase 1.

## Limitations

- One machine, so all containers share the same 4 CPUs; real separate hosts would scale the workers' share differently, but the shared PostgreSQL and the dispatcher would stay the same.
- The server delay stands in for network and server time on a local network; real sites are limited by their rate limits long before this (bips.dev: 1 request/s, R-4).
- Docker stats and queue samples are taken about every 1–2 s, so short bursts between samples are not seen.
