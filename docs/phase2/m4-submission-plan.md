# M4 execution plan: final submission (Phase 1 + Phase 2)

Status: **FINAL DRAFT for senior review (2026-12-08). Not approved for execution.** Owner decisions B-1 to B-6 are approved in principle (§1); their designs below need senior review. Authorized so far: branch creation, this plan, commits and pushes of the plan. **Not authorized:** implementation, paid calls, destructive cleanup, production-corpus changes, retrieval tuning, prompt changes, repeat evaluation, PRs, merges. Every later step that needs approval is marked **[approval]**.

Branch `docs/phase2-m4-submission`, cut from `phase-2` at `7249357` (merge of PR #41; parents `9180ca5` and `21d58a4`; tree identical to `21d58a4`; CI green, run 48048032901). `main` unchanged at `bd6cb8c`; tags `phase1-baseline` and `phase1-final` unchanged.

Authoritative sources (Git-ignored, never modified): `docs/assignment/Distributed Web Scraper — Phase 1 Crawling, Queuing & Distributed Workers.pdf` (7 pages) and `docs/assignment/Distributed Web Scraper — Phase 2 RAG and GraphRAG.pdf` (11 pages), plus the Phase 1 notes. Also read: the Phase 1 report (`reports/Blockchain_Governance_Watch_Phase_1_Report.pdf`, 16 pages, A4, Carlito, 28 bookmarks, SHA-256 `862786ba…faed5`), `docs/requirements.md`, `docs/architecture.md`, `graph/ontology.md`, `eval/RESULTS-M1.md`, `eval/RESULTS-M3.md`, `docs/phase2/production-results.md`.

Fixed facts used throughout (never restated differently):

- **Evaluation outcome (M3):** GraphRAG **tied** RAG on overall partial-credit correctness (16.5 vs 16.5 of 30) and on multi-hop (strict 0/8 and credit 1.5/8 in both), **improved listing** (credit 1.0 vs 0.0 of 2) and was **slightly worse on single fact** (strict 6 vs 7, credit 7.5 vs 8.5). Strict overall 10 vs 11; paired 4 better, 3 worse, 23 equal; sign test p = 1.00.
- **Coverage metrics (per-question shares of expected URLs, averaged over the 26 answerable questions):** graph evidence URL share **74 %** (expected URLs that are the evidence of a graph fact given to the model); combined context coverage **86 %** (chunk context **or** that fact evidence; chunk context alone 64 %); graph-only coverage **22 %**. None of them is Recall@5 (73 % in both modes), and coverage is not correctness (4/30 answers cite a graph fact).
- **Entity resolution hand-check:** **20 accepted merge cases, 2 rejected (ER01, ER26) and 1 partly rejected (ER11), plus 8 accepted negative cases** (31 cases).
- **Extraction quality:** extract_v3 precision 0.70 / recall 0.59 on the frozen validation sample, target 0.85 **not met** (D-102); no production error rate claimed.
- **Both bonuses deferred** (Phase 2 re-ranking, link-table edges). The Phase 1 autoscaling bonus is already delivered (D-87).
- **Preserved, never edited or deleted:** all evaluation snapshots (`../bgw-phase2-eval-20261207/`, `../bgw-phase2-m3-eval-20261208/`, M1 run logs), all verified backups (`../bgw-phase2-backups/`), M2 closure evidence, and the volumes `bgw-p2_pgdata`, `blockchain-governance-watch_pgdata` and their Redis volumes.

## 1. Owner decisions and designs

### B-1 One-command start that cannot open the wrong data (approved in principle)

**Problem.** `docker-compose.yml` requires `BGW_DATA_ENV` (D-89), so a clean checkout's `docker compose up` aborts (Phase 1 T1-4 and DEL-2). Simply defaulting the variable is unsafe: in this working directory the default Compose project is `blockchain-governance-watch`, whose `pgdata` volume holds the Phase 1 database (postgres:17-alpine, schema 7), and the pgvector image must never open it.

**Design (data-directory marker guard).** Safety is enforced on the data itself, not on naming:

1. `BGW_DATA_ENV` gets the default `release` (`${BGW_DATA_ENV:-release}`) on the `postgres` label and is passed into the `postgres` and `redis` containers.
2. **Marker written only at first initialization:** a read-only bind-mounted init script `scripts/compose/initdb/00-bgw-data-env.sh` (run by the image's `/docker-entrypoint-initdb.d` only when the data directory is empty) writes `$PGDATA/bgw-data-env` containing `BGW_DATA_ENV`. Redis: the guard writes `/data/bgw-data-env` only when `/data` is empty.
3. **Guard before the server starts:** `postgres` and `redis` get `entrypoint: ["sh", "/bgw/data-guard.sh", ...]` (read-only bind mount of `scripts/compose/data-guard.sh`, POSIX sh, ≈ 30 lines), which then `exec`s the image's normal entrypoint:
   - empty data directory → normal start (initialization writes the marker);
   - marker present and equal to `BGW_DATA_ENV` → normal start;
   - marker present and different → **refuse** (exit 78, message naming the marker, the expected value and the volume path);
   - **no marker and `BGW_DATA_ENV=release` (the default path) → refuse.** This is the Phase 1 volume case and any other pre-existing data reached without an explicit environment;
   - no marker and an explicit, non-default `BGW_DATA_ENV` (`bgw-p2`, `bgw-m8-demo`, …) → start unchanged (legacy volumes created before the guard keep working exactly as today; no marker is written into them, nothing in them is modified).
   The guard only reads (`test -s`, `cat`); it never deletes, moves or chmods anything.
4. `scripts/phase2/compose.sh`, `scripts/demo/*.env` and `scripts/bench/bench.env` are unchanged (they already set explicit projects and `BGW_DATA_ENV`).
5. README: "Start the system" becomes `docker compose up --build` again for a clean checkout. A warning box tells developers who ran Phase 1 **from the same directory** to use `scripts/phase2/compose.sh` or `-p <new project>`: in such a directory, plain Compose would recreate the Phase 1 containers' configuration, and the guard (not the naming) is what keeps the data safe.

**Why this satisfies the assignment:** a grader's clean checkout has no volumes, so one command builds, initializes fresh `release` volumes and starts everything (Phase 1 and Phase 2 services, mock provider, schema 13).

**Scope (files):** `docker-compose.yml` (default, two entrypoints, two read-only mounts, env pass-through), `scripts/compose/data-guard.sh`, `scripts/compose/initdb/00-bgw-data-env.sh`, `scripts/compose/data-guard_test.sh` (pure shell, temp directories, no Docker), one CI step, `scripts/phase2/compose_test.sh` (static checks still pass), `.env.example`, README, architecture **D-104**, requirements T1-4/DEL-2 note. No Go code.

**Verification (no existing volume is ever used for a negative test):**

1. Shell unit tests (CI and local): empty dir → allowed and marker written (redis) / left to initdb (postgres); matching marker → allowed; different marker → refused; no marker + default → refused; no marker + explicit env → allowed; the guard never changes a pre-existing file (checksums of a populated temp dir before/after).
2. CI step (fresh runner, no volumes): `docker compose up -d postgres redis` with no `.env` → both healthy, marker `release` present; then a throwaway volume initialized by `postgres:17-alpine` mounted under the release configuration with project `bgw-guard-ci` → postgres exits 78, volume file listing unchanged.
3. Local, before anything else: record `docker volume ls` and `docker volume inspect` of every `bgw*`/`blockchain-governance-watch*` volume, the Phase 1 schema/document counts and the `bgw_p2` `eval-fingerprint.sql` output.
4. Local negative test on **disposable** volumes only: project `bgw-guardtest`, a volume initialized with `postgres:17-alpine` → the release configuration refuses; then remove **only** `bgw-guardtest_*` **[approval, destructive on disposable volumes]**.
5. Local positive test: fresh clone into a temporary directory (`…/bgw-clean-check/`, so its default project name is new), no `.env`, images built one at a time, then the single command `docker compose up -d` → health, migrations to 13, marker `release`, Phase 1 practice crawl on `fixture-server`, `aictl index` dry run, mock `POST /ask`; then `docker compose down` (containers only); its volumes are removed only with **[approval]**.
6. Repeat step 3 and compare: no volume added except the disposable ones, Phase 1 counts and the `bgw_p2` fingerprint identical; `start-phase1` and `compose.sh` still work.

Acceptance: all six steps pass; nothing in `blockchain-governance-watch_*`, `bgw-p2_*` or `bgw-m8_*` changed.

### B-2 One combined video, at most 10 minutes (approved)

Script in §3. Covers every mandatory video item of both specifications (Phase 1 p.6: start with one command, crawls of all three sites, scaling up, each failure scenario of Task 3.2, an incremental re-crawl with version history, the UI; Phase 2 p.11: single-fact, multi-source and multi-hop questions with working citations, an unanswerable question refused, a changed page updating the answer, the graph view, the evaluation results). Narrated (Phase 1 requires narration).

### B-3 Report: PDF supplement, one coherent document (approved)

Design in §4. The Phase 1 pages are carried over byte-for-byte; a Phase 2 part continues sections, figures, pagination and bookmarks.

### B-4 Changed-page demonstration (approved in principle)

**Goal:** on real models, show that a new version of one page (1) is re-chunked and re-embedded alone, (2) changes the cited answer, (3) replaces the page's old graph evidence and deletes an edge no longer supported, (4) reuses cached embeddings and extractions for unchanged content. **Never** in `bgw_p2`.

**Content (synthetic, labelled):** the existing local benchmark site (`internal/benchsite`, Site A adapter, D-72) in a new **demo mode** that is off by default:

- `BENCH_DEMO=1`: 5 pages, proposal numbers rendered as **9001–9005** (outside the real BIP range, so no key can resemble a real BIP), a banner and title suffix "SYNTHETIC DEMONSTRATION CONTENT — not a real proposal", preamble with `Status` and `Requires`, and one factual sentence (an activation threshold).
- Page 9003 revision 1: `Status: Draft`, `Requires: 9001`, "activation requires 90 % of blocks". Revision 2 (`BENCH_EDITED=3`): `Status: Final`, no `Requires`, "activation requires 75 % of blocks". All other sections and pages byte-identical between revisions.
- With `BENCH_DEMO` unset, the bench site's output is **byte-identical** to today (benchmark, Phase 1 versioning demo and their evidence stay valid; enforced by a golden-hash test).

**Code changes (minimal):**

1. `internal/benchsite`: demo mode as above (+ tests: default output golden hash unchanged; demo rev 1 vs rev 2 differ only in the three intended places).
2. **Gate** for indexing and graph extraction of the synthetic site, one function used at the four places that read the site list today (`internal/index/plan.go`, `internal/index/index.go`, `internal/graph/plan.go`, `internal/graph/job.go`):
   - default: `index.Sites` unchanged (bips, bitcointalk, forkcast);
   - `bench-fixtures` is added **only if all** hold: `AI_DEMO_SITE=bench-fixtures`; `BGW_DATA_ENV` (now passed to `ai-worker` and `aictl`) starts with `bgw-demo`; and a database check finds **no page of a production site** (`SELECT EXISTS (… pages WHERE site IN ('bips','bitcointalk','forkcast'))` is false). Any failed condition → refuse with an error naming it (never a silent fallback).
   This makes it impossible to index synthetic content into the production database even with a wrong environment file.
3. `scripts/demo/changed-page.env` (project `bgw-demo`, `BGW_DATA_ENV=bgw-demo`, own ports, `AI_DEMO_SITE=bench-fixtures`, mock provider by default) and `scripts/demo/changed-page.sh` (reuses `scripts/demo/lib.sh`), steps: start `bgw-demo` → crawl v1 → `aictl index -execute` → `aictl graph-extract` → ask (rag and graph) → serve revision 2 → incremental re-crawl (304 for unchanged pages, v2 for 9003) → `aictl index` dry run, then execute → `aictl graph-extract` → `aictl graph-verify` → ask again → write evidence (versions, chunk counts, embedding calls vs cache hits, extraction calls vs cache hits, evidence rows of 9003 before/after, the removed `DEPENDS_ON 9003 → 9001` edge, ledger delta, answers and citations before/after) into a private evidence directory.
4. Real models only with explicit per-command variables (`AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD=0.05`) **[approval]**; strict ZDR unchanged; the `bgw-demo` ledger is separate from `bgw_p2`'s and its spend is added to the reported total; key usage read before and after.

**Tests (mock provider, disposable test database):** gate refused without the flag, with a non-demo `BGW_DATA_ENV`, and when a production-site page exists; gate accepted in a demo database; production behaviour unchanged (existing index/graph tests); one integration test of the full mock flow asserting: only the changed chunks embedded, unchanged chunks served from the cache, only the changed chunks sent for extraction, old evidence of 9003 removed, the `DEPENDS_ON` edge deleted, retrieval returns no v1 chunk, the answer cites v2.

**Isolation safeguards:** separate Compose project and volumes (`bgw-demo_*`), B-1 guard (marker `bgw-demo`), the three-part gate, Phase 2 production stack stopped while `bgw-demo` runs (2 GB VM), `.env.phase2` untouched, no real site contacted (bench site is internal to the Docker network).

**Cleanup:** after the recording and the evidence export, `docker compose -p bgw-demo down -v` removes only `bgw-demo_*` volumes **[approval at that moment, destructive]**; images can stay or be removed with the owner's choice. Nothing else is removed.

**Expected cost:** embeddings < $0.001, ≈ 10–15 extraction calls < $0.005, ≈ 8 answers ≈ $0.01 per pass; rehearsal + recording ≤ $0.05.

### B-5 Sanitized evaluation results in Git (approved)

**Goal:** the instructor can recompute every reported metric from files in Git with the repository's own tool; complete results stay private.

1. **`evalrun sanitize -in <results.jsonl> -out <sanitized.jsonl>`** (new subcommand, small): keeps the `Result` schema and every field the metrics use (ids, category, mode, config, job IDs, status, ranked hits with URLs/ranks/scores/in-context flags, answerable/partial, citation numbers, URLs and edge IDs, the counts, usage and cost, timings, prompt/validation versions, graph record with entity keys/types/via, fact edge IDs/types/evidence URLs/source kinds, cited edges, all computed fractions). It **removes** answer text, `missing` texts, citation snippets and fact statements, claims (excerpts and forum speakers), entity display names and question text spans, and `graph_raw` supporting texts and node property values (if `compare` needs `graph_raw` for its consistency check, only its structure, IDs and URLs are kept). Question, gold answer and facts already live in `eval/questions.json`.
2. **Acceptance test:** on the private originals, `evalrun summarize` and `evalrun compare` produce **byte-identical output** on the sanitized files (recorded in the plan's execution log); unit test with fixtures.
3. **Files in Git** (`eval/results/`):
   - `m1/results-A.sanitized.jsonl`, `m1/results-B.sanitized.jsonl`, `m1/grades-A.csv`, `m1/grades-B.csv` (id, mode, config, grade; rationale and answer text removed);
   - `m3/results-R.sanitized.jsonl`, `m3/results-G.sanitized.jsonl`, `m3/grades.csv` (unblinded: id, mode, config, label, grade), `m3/key.csv` (label → id, mode, config; publishing is safe after unblinding), `m3/ai-proposed-grades.labels.csv` and `m3/owner-handcheck.labels.csv` (label, grade only) so `evalrun agreement` reproduces 12/12 and κ 1.00;
   - `SHA256SUMS` of these files and `SOURCES.md` listing the SHA-256 of every private original (results, journals, graded sheets, packages) and the exact commands (`summarize`, `compare`, `agreement`) with their expected outputs.
4. **Private, complete (on request):** the run directories as they are, with their existing checksum files; nothing in them is edited.
5. Excluded from Git: answer texts, excerpts, snippets, grader notes, provider generation IDs, logs, ledgers, `.env*`.

### B-6 Disk space (owner action)

Measured read-only: host volume 11 GiB free (98 %); the project workspace (`Assignments/`, all private run, backup and evidence directories) is only **1.7 GB**; Docker's disk image uses 46 GB of its 64 GB limit: images 5.7 GB (2.96 GB not used by any container), build cache **10.6 GB** (all reclaimable), volumes 4.35 GB.

- **Minimum practical free host space before execution: 20 GiB; recommended 30 GiB.** Needs: clean-checkout images ≈ 3–4 GB, `bgw-demo` images and volumes ≈ 1–2 GB (fewer if images are reused), restore test ≈ 2 GB inside the VM, screen recording and editing ≈ 5–8 GB, final dump copies ≈ 0.5 GB.
- **Safe candidates (owner's choice, owner runs them):** Docker build cache (`docker builder prune`; only cost: slower rebuilds); dangling/unused images not tagged for `bgw-p2_*`, `bgw-m8_*` or the Phase 1 project (rebuildable); macOS user caches and downloads outside this project.
- **Never:** `docker volume prune` or `docker system prune --volumes` (Docker counts the stopped `bgw-p2_pgdata` and Phase 1 volumes as "reclaimable"); anything under `../bgw-phase2-backups/`, the evaluation, production, closure or evidence directories; `docs/assignment/`.

## 2. Compliance audit (both phases, against the PDFs)

Status: **OK** met and verified; **PARTIAL** met with an M4 action; **GAP** not met yet; **DEF** deferred by decision.

### 2.1 Phase 1 (PDF Phase 1)

| Area (points) | Requirement | Evidence | Status | M4 action |
|---|---|---|---|---|
| Ground rules | individual work; no LLM extraction in Phase 1; no secrets, `.env.example`; **one-command start from a clean checkout** | D-3; `.env.example`; T1-4 DONE on `main` | **PARTIAL** on `phase-2` (B-1) | B-1 |
| Sites | 3 sites, one theme; A static, B JS, C pagination 500+; ≤ 1 sandbox | bips.dev (217), forkcast.org (118), bitcointalk.org (535) | OK | — |
| Compliance | robots.txt, terms, descriptive UA with contact, no login/paywall/CAPTCHA/bypass | docs/compliance.md; report §9 | OK | Video: show robots/stop evidence briefly |
| Task 1 Environment (10) | language justified; meaningful history; CI lint+unit+builds on push; one container per component, `--scale worker=4`, env settings; unit tests on saved HTML | CI 5 jobs; report §2 | OK (start: B-1) | CI green on release commit |
| Task 2 Scraping (20) | HTTP + headless per site; parser not regex; URL normalization, shared seen set, limits; robots before fetch; shared per-domain rate limit; backoff + jitter + Retry-After; content hash, versions only on change, ETag/Last-Modified | D-13, D-62, report §4 | OK | — |
| Task 3 Distributed (25) | queue justified; separate stateless worker containers; idempotent writes; failure scenarios (kill, timeout, 429, always-fail→DLQ); DLQ with URL, error, attempts, admin retry; benchmark 1/2/4 with chart; bonus autoscaling | M8 evidence; report §5, §7–8.1 | OK | Video |
| Task 4 Data (15) | raw HTML/status/time; cleaning keeps structure; schema validation with logged rejects; required document fields + site fields; tables; versioning, removed not deleted; links | report §6 | OK | — |
| Task 5 API (10) | OpenAPI; auth on all but health; admin/viewer; listed endpoints; real full-text index | D-65–67 | OK | Phase 1 API smoke on release (§5) |
| Task 6 UI (5) | login with roles; live dashboard; admin start/retry; search with snippets + site filter; document page with history | M7 | OK | Video |
| Report (15) | REP-1..8 | Phase 1 report | OK | carried unchanged (§4) |
| **Video** | **VID-1..6** (narrated, ≤ 10 min) | — | **GAP** (deferred by instructor) | combined video (§3) |
| Deliverables | repo link + **CI passing on the submitted commit**; README setup + scaling; sample export ≥ 100/site incl. multi-version; report PDF + video link | DEL-1 IN PROGRESS, DEL-2/3/4 DONE, DEL-5 DEFERRED | **PARTIAL** | release CI; README rewrite; video link |

### 2.2 Phase 2, Track 1 (PDF Phase 2)

| Area (points) | Requirement | Evidence | Status | M4 action |
|---|---|---|---|---|
| Starting point | fix Phase 1 gaps that block Phase 2, **noted in the report** | D-88 restore fix, D-89 isolation | **PARTIAL** (report note) | report §12 |
| | AI work as queued jobs on workers, reusing retries/backoff/DLQ | D-91, P2-ST-2 | OK | — |
| | models behind one interface; justified with one alternative each; **total indexing cost reported** | D-90, D-92; ledger | **PARTIAL** (cost not consolidated in report) | report §19, read-only ledger query (E2) |
| | cache by content hash (embed + extract) | P2-ST-4 | OK | demo shows cache hits |
| | track declared in README by end of week 1 | PR #38 | OK (no requirements row) | add row P2-ST-0 |
| Part A (25) | structure-aware chunking, no table split, chunk metadata; **compare two settings** | D-94, RESULTS-M1 | OK | — |
| | vector store justified vs one alternative | pgvector vs Qdrant (D-90) | OK | — |
| | **re-indexing** of a changed page only; old chunks not retrieved | integration test (mock) | **PARTIAL** | B-4 real demonstration |
| | hybrid retrieval with RRF and site filter | P2-RAG-4 | OK | video: site filter on `/search/hybrid` or UI |
| | cited answers only from retrieved chunks, snippets, unretrieved citations removed, "not in sources" | validation v2; 0 unverified excerpts | OK | — |
| | **multi-source answers citing two sites** | Q11, Q13, Q16 cite bips.dev and bitcointalk.org | **PARTIAL**: all graded 0.5, none fully correct | disclosed in report and video |
| | bonus re-ranking | — | DEF | — |
| Part B (15) | 30 checked questions 10/6/8/2/4 in `eval/questions.json` | four verification rounds, frozen | OK | — |
| | script vs API; Recall@5, correctness, refusals per category | evalrun; RESULTS-M1/M3 | OK | — |
| | judge → hand-check ≥ 10 and agreement | 12 pre-registered, 12/12, κ 1.00, AI-assisted consistency check disclosed | OK | report §21 |
| Part C (30) | ontology before coding (4–8 / 5–10, identity rules, closed types) | `graph/ontology.md` (6/8), D-96 | OK | — |
| | extraction per chunk as jobs, validated JSON, rejects logged, selector fields reused, provenance | 870/870, 1,136 rejected edges logged, 6,172 structured evidence | OK, quality gate not met (disclosed) | report §17 |
| | entity resolution with aliases; **hand-check 20 merges** | 20 accepted, 2 rejected, 1 partly rejected, 8 negatives accepted | OK | report §18 wording |
| | plain PG tables; WITH RECURSIVE | migration 13; `Traverse` | OK | — |
| | **updates**: old evidence removed, re-extract, unsupported edges deleted | integration test (mock) | **PARTIAL** | B-4 |
| | graph retrieval ≥ 2 hops, facts + chunks, cited, subgraph returned | D-101, smoke tests, M3 | OK | — |
| | comparison per category; explain if no multi-hop win | RESULTS-M3 §6 | OK | report §20–22 |
| | bonus link-table edges | — | DEF | — |
| API & UI (10) | **Phase 1 endpoints and views stay, same auth** | CI tests; no requirements row | **PARTIAL** (untracked; real-data check missing) | row P2-API-0; release smoke |
| | `GET /search/hybrid`, `POST /ask` (mode), `GET /graph/nodes/:id/neighbors` | P2-API-1..3 | OK | — |
| | Ask page with numbered citations opening the source; RAG/GraphRAG toggle | mock-verified; **not run on real data** | **PARTIAL** | rehearsal (E6) |
| | graph view: search, neighbourhood, edge click → source URLs | BIP 157 real data | OK | video |
| Report & video (15) | report items 1–5 (diagram + sequence, chunking, models + alternatives + cost, ontology + merge check, per-category RAG vs GraphRAG + three failures) | inputs ready | **GAP** (not written) | §4 |
| | video items | — | **GAP** | §3 |
| Engineering (5) | queued jobs with retries, caching, **cost reported** | — | **PARTIAL** (cost in report) | §4 |
| Deliverables | repo; `eval/questions.json` **with results**; ontology doc; prompt templates in repo; **database dump**; report; video link | questions, ontology, five prompt files in Git; results private; dump restore-verified (post-production) | **PARTIAL** | B-5; final dump (E9); report; video |

### 2.3 Gaps in `docs/requirements.md` to fix in E2

1. Add **P2-ST-0** (track declared in README, PR #38) and **P2-API-0** (Phase 1 endpoints and views stay, same authentication).
2. Split **P2-DEL-1** into questions+results, ontology, prompts, dump, report, video.
3. Record that T1-4 and DEL-2 regressed on `phase-2` until B-1 lands; VID-1..6 move from DEFERRED to the combined video.
4. P2-RAG-3 and P2-GR-5 move from "DONE (mock)" to DONE only after the B-4 real demonstration.
5. P2-GR-3 wording: "20 accepted, 2 rejected, 1 partly rejected; 8 negatives accepted".

### 2.4 Phase 1 preservation

`main`, both Phase 1 tags and the Phase 1 project with its volumes are untouched; `phase-2` CI runs the full Phase 1 unit, integration and e2e suites (green on `7249357`). M4 adds a release-commit check of the Phase 1 README flows (practice crawl, scaling, demos) and of the Phase 1 API/UI with the same authentication (§5).

## 3. Combined video (≤ 10:00, narrated)

### 3.1 Rules

- **Labels on screen, always visible in a corner:** `REAL DATA (crawled corpus)`, `SYNTHETIC (local test site)`, `DEVELOPMENT/SMOKE QUESTION (not evaluation)`, `FORMAL EVALUATION (frozen 30 questions)`, `RECORDED EARLIER (date)`, `ACCELERATED ×N`.
- Application behaviour first; architecture is one 15-second diagram.
- Examples are fixed **before** rehearsal (this table). Each live question is asked **once in rehearsal and once in the recording**; whatever the answer, its outcome is stated (correct / partial / refused / wrong) against the gold or recorded grade. A live answer that differs from the recorded grade is shown as it is, with the recorded grade beside it. No re-asking for a better answer.
- Real sites are not crawled live unless separately authorized (§3.3 option A).
- Long waits (builds, crash recovery ≈ 60–130 s, benchmark) are time-lapsed and labelled; never cut so that a result appears faster than it was.
- Credentials never on screen (login fields typed off-screen or masked; viewer account for Phase 2 segments).

### 3.2 Timed outline

| Time | Spec item | What is shown | Data label / source |
|---|---|---|---|
| 0:00–0:20 | intro | theme (protocol governance), three sites, label legend, one architecture figure | — |
| 0:20–1:05 | **P1 one-command start** | fresh clone, no `.env`, `docker compose up -d --build` (time-lapse), `docker compose ps`, `GET /health` | SYNTHETIC/empty fresh project; ACCELERATED |
| 1:05–2:00 | **P1 crawls of all three sites** | option A or B (§3.3): crawl progress on the dashboard per site, document counts per site, a JS-rendered Forkcast call document, a paginated BitcoinTalk listing | REAL DATA (A) or RECORDED/SYNTHETIC + REAL counts (B) |
| 2:00–2:40 | **P1 scaling workers up** | `docker compose up -d --scale worker=4`, dashboard active workers 1 → 4, benchmark chart 44.2 / 23.7 / 14.9 s (814 / 1,521 / 2,417 docs/min), autoscaler 1 → 2 → 4 → 1 (5 s clip) | SYNTHETIC bench site; RECORDED 2026-11-30 / 12-03 (verified results) |
| 2:40–4:10 | **P1 failure scenarios** (Task 3.2) | `scripts/demo/faults.sh` in `bgw-m8`: worker `docker kill` mid-task → another worker completes it, one stored version (time-lapse of recovery); network timeout → retry → success; 429 with `Retry-After` honoured; always-failing URL → 4 attempts → DLQ with URL, error, attempts → admin retry, viewer denied | SYNTHETIC local fault server; ACCELERATED |
| 4:10–4:50 | **P1 incremental re-crawl + version history** | `scripts/demo/versioning.sh`: incremental crawl (304s, no new version), edited page → version 2, document page with v1/v2 history; removed and restored page (5 s) | SYNTHETIC bench site |
| 4:50–5:20 | **P1 UI** | login admin vs viewer, dashboard (queue, workers, errors), search with highlighted snippets and site filter, DLQ retry button (admin only) | REAL DATA (search) |
| 5:20–5:35 | P2 intro | Ask page, RAG/GraphRAG toggle, what "configuration B" means (one line) | — |
| 5:35–6:15 | **P2 single fact + citations** | **Q01** (BIP 110 signalling threshold and active duration), mode RAG; click citation [1] → bips.dev/110 opens | FORMAL EVALUATION; recorded grade **correct** in RAG, GraphRAG and M1 B (owner hand-checked) |
| 6:15–6:55 | **P2 multi-source + citations** | **Q11** (BIP 360 name vs the BitcoinTalk opening post), mode RAG; citations to bips.dev **and** bitcointalk.org | FORMAL EVALUATION; recorded grade **partial (0.5)**; say: no multi-source answer was fully correct |
| 6:55–7:40 | **P2 multi-hop + citations** | **FR01** (common authors of BIP 157 and 158), mode GraphRAG; cited AUTHORED graph facts; returned subgraph | DEVELOPMENT/SMOKE QUESTION; recorded **correct** (chunk retrieval missed both BIPs; the graph facts carried the answer). Say: on the formal set, multi-hop was 0/8 strict in both modes |
| 7:40–8:05 | **P2 unanswerable refused** | **Q28** (authors of the EIP-7805 specification; no EIP specification is stored), mode RAG | FORMAL EVALUATION; recorded **refused** (automatic and graded) |
| 8:05–8:55 | **P2 changed page updates the answer** | `bgw-demo`: ask about proposal 9003 (90 %, requires 9001) → serve revision 2 → incremental re-crawl → re-index (calls vs cache hits) → re-extract → `DEPENDS_ON` edge gone → ask again (75 %, cites v2) | SYNTHETIC DEMONSTRATION CONTENT; ACCELERATED |
| 8:55–9:20 | **P2 graph view** | `/graph`, search "BIP 157", depth 1, click an edge → source URL, kind, version, supporting text | REAL DATA |
| 9:20–10:00 | **P2 evaluation results** | per-category table (RAG / GraphRAG / M1 B); tie overall and on multi-hop, listing better, single fact slightly worse; 74 % / 86 % / 22 % with one sentence each; one-sentence multi-hop reason; agreement 12/12 | FORMAL EVALUATION |

Reserve: none; if over time, shorten the intro and the UI segment, never a mandatory item. A backup clip of the same segment recorded during rehearsal may replace a failed live take only if it is labelled with its date.

### 3.3 Remaining decision: "crawls of all three sites" (Phase 1 VID-2)

- **Option A (recommended if authorized):** one short, live, incremental crawl per real site into the Phase 1 database (project `blockchain-governance-watch`, never `bgw_p2`), with explicit budgets (e.g. ≤ 5 requests per site), robots.txt, the existing per-site rate limits and stop rules, conditional requests; Site B through the authorized host browser worker. Requires the owner's **crawl authorization** (compliance, as for every earlier live run) **[approval]**.
- **Option B:** live crawls of the local synthetic copies that Compose serves (`fixture-server` for Site A, `forkcast-fixture` for Site B rendered in the browser container), plus the stored records of the real crawls (crawls 32, 36, 40–42) on the dashboard, clearly labelled. **Site C has no served local copy** (its synthetic paginated forum, `internal/sites/bitcointalk/synthetic.go`, exists for tests only), so Site C would be shown from the stored crawl 36 records only. No real traffic. Risk: a grader may expect real-site crawls, and Site C would not be crawled on screen.

### 3.4 Recording logistics

2 GB Docker VM → one stack at a time: fresh project (segments 0:20–1:05, 2:00), Phase 1 project or `bgw-m8` (Phase 1 segments; note: `faults.sh` and `versioning.sh` reset the disposable `bgw-m8` project with `down -v` **[approval, destructive on bgw-m8 only]**), `bgw-p2` with a real-provider worker capped at its ledger + $0.10 for P2 questions **[approval]**, `bgw-demo` for the changed page. Record per segment, edit with labels, export one file. Narration script reviewed by the senior reviewer before recording.

## 4. Final report (B-3)

### 4.1 Approach

1. **Phase 1 pages 2–16 copied byte-for-byte** from `reports/Blockchain_Governance_Watch_Phase_1_Report.pdf` (their printed page numbers 2–16, headers and figures 1–15 stay valid). The Phase 1 file itself stays in Git unchanged.
2. **New page 1:** a combined cover in the same style (track name, student, date, repository, project overview table extended with Phase 2 results) **and the combined table of contents** (Part I sections 1–11 and appendices A–E with their existing page numbers; Part II sections 12–24 and appendices F–I from page 17). Phase 1's own contents on page 2 remains as the Part I contents (no rewrite of Phase 1 pages).
3. **Part II (pages 17 onwards):** Phase 2 sections continuing the numbering at **12**, figures at **16**, tables continuing the Phase 1 style; running header "Blockchain governance watch - phase 2 technical report - Layla Abboud"; page numbers continuing at 17; A4; Carlito (regular/bold), same table rules, same terminology (worker containers, site stop, dead-letter queue, configuration A/B, mode rag/graph).
4. **Bookmarks:** the merged PDF keeps the 28 Phase 1 bookmarks under "Part I" and adds Part II bookmarks; document title "Blockchain Governance Watch - Technical Report (Phase 1 and Phase 2)".

### 4.2 Tools

- **Part II and the new page 1:** HTML + CSS from a Markdown source under `reports/src/` (text, tables, figure references), rendered to PDF with **headless Chrome's print-to-PDF** through the existing `chromedp` dependency (a small Go program `reports/src/build/`, no new Go module dependency). Page numbers and headers from CSS paged-media rules Chrome supports (`@page` margins + running header via `displayHeaderFooter` templates).
- **Diagrams:** hand-written SVG (architecture, sequence diagram), matching Figure 1's boxes and colours; charts as SVG from recorded numbers.
- **Font:** Carlito (SIL OFL) embedded from a font file committed under `reports/src/fonts/` with its licence, or from a local LibreOffice installation **[owner decision]**.
- **Merging:** `pypdf` (already installed locally, outside the Go module) in a short documented script `reports/src/merge.py` run with `python3 -I`; it takes page 1 from Part II's build, pages 2–16 from the Phase 1 PDF, then Part II, and writes the outline. **[owner decision: approve pypdf as a build-only tool; alternative: `qpdf` if installed]**.
- **Checks:** page count, text extraction of every page, Phase 1 pages' content streams identical to the original (hash per page), bookmarks resolve, fonts embedded, file size.

### 4.3 Part II outline (≈ 12–14 pages + appendices)

12. **Phase 2 overview and Phase 1 fixes** — Track 1; data flow summary; Phase 1 gaps fixed: restorable dumps (D-88), isolated Phase 2 environment (D-89), one-command start with data guard (D-104).
13. **Updated architecture** (Figure 16) — ai-worker, queues `ai-index`/`ai-query`, pgvector in PostgreSQL, graph tables, API/web additions, OpenRouter strict-ZDR boundary, ledger.
14. **Sequence diagram: URL to cited answer** (Figure 17) — crawl → version → chunk → embed (cache) → extract (cache, validate, policy) → graph write → `POST /ask` job → hybrid retrieval (keyword + vector + RRF) → graph mode: match, traverse, facts → answer → citation validation (regenerate/drop) → API/UI.
15. **Chunking** — engine and site policies; configurations A (400/600/50) and B (800/1200/100); M1 comparison table; choice of B (D-99) and its caveat.
16. **Vector store, models and costs** — pgvector vs Qdrant; embedding and answer/extraction models with one alternative each (D-92); strict ZDR; budget ledger; **cost table** (indexing $0.147475; production extraction $1.358070; evaluations and smoke; cumulative ledger; provider-reported) — values re-read read-only from `ai_usage` in E2.
17. **Ontology, extraction and provenance** — 6 node / 8 edge types; deterministic first; extract_v1 → v3; validation and rejections; **quality gate not met** (P 0.70 vs 0.85) and `graph_policy_v1`; provenance fields; updates.
18. **Entity resolution** — rules; hand-check: **20 accepted merge cases, 2 rejected, 1 partly rejected, 8 negatives accepted**; 96 alias decisions; limitations.
19. **Production graph** — 5,339 nodes, 12,650 edges, 16,743 evidence rows; by type and method; 870/870 versions; 9,638 calls; failures and retries; independent verification.
20. **Evaluation: RAG vs GraphRAG** — method (paired, fresh jobs, fingerprints, guards); per-category table with M1 B; outcome stated exactly as in the fixed facts; refusals (3/4 automatic, 4/4 semantic); latency and cost; coverage metrics 74 % / 86 % / 22 % with definitions.
21. **Grading agreement and disclosures** — blinding; pre-registered 12; 12/12, κ 1.00; the owner's AI-assisted consistency check (no access to AI grades or system identities); partial blinding; small n; not held-out (B selected on the same 30).
22. **Failure analyses** — Q18 (fact cap; second-hop edges at ranks 107–128 of 273), Q23 (missing CFI stage + chunk displacement → "Proposed"), Q03 (generic alias seed + displaced metadata chunk → false refusal); Q24 summarized.
23. **Changed-page demonstration** — B-4 results (synthetic, labelled).
24. **Limitations and future work** — measured limitations; untested improvements explicitly marked as not implemented or evaluated; both bonuses deferred.
Appendix F prompt templates (index + versions + SHA-256); G per-question results (text-free, from `eval/results/`); H screenshots (Ask page, graph view; real data attributed, or synthetic); I reproducibility (commits, image IDs, checksums, dump fingerprint, commands).

### 4.4 Wording rules

Never state or imply that GraphRAG outperformed RAG overall or on multi-hop; always give the three coverage numbers with their definitions when any is quoted; entity resolution and extraction quality exactly as in the fixed facts; development/smoke results never presented as evaluation results. The senior reviewer checks Part II and the narration script against these rules.

## 5. Final engineering and security checks

| Check | Procedure | Acceptance |
|---|---|---|
| Clean-checkout reproducibility | B-1 step 5 on the release candidate | one command starts everything; health, schema 13, mock ask, Phase 1 practice crawl |
| Database restoration | final `pg_dump -Fc` of `bgw_p2` → restore into disposable `bgw_p2_restore_test` → corpus, graph and eval fingerprints equal the live ones; `graph-verify` (production window); drop **only** the disposable DB | identical fingerprints; dump SHA-256 recorded |
| Environment | `.env.example` covers both phases; mock default; real provider needs both flags + budget; eligibility check documented | review |
| Secrets & hygiene | scan full history for key patterns, passwords, private emails; check `.gitignore` (`.env*`, `.DS_Store`, private dirs); check dump for credentials (none stored); no corpus text beyond licensed fixtures and short quotations | zero findings or each explained |
| Tests | `go vet`, `go test -race ./...`, integration `-tags integration -p 1`, `compose_test.sh`, `eval-run_test.sh`, `data-guard_test.sh` | pass (known local flakes re-run once and reported) |
| CI | M4 PR head and the release merge commit | 5/5 (+ guard step) green |
| Phase 1 compatibility | release commit: Phase 1 API/UI with the same auth (401/403/200), practice crawl, `--scale worker=4`, demo scripts in `bgw-m8` | pass |
| Mock vs real | after each real-provider step: worker removed, `.env.phase2` in mock mode, key never printed, ledger and key usage recorded | verified each time |
| Snapshots & backups | `shasum -c` of M1, M3, production and backup checksum files before and after M4 | all OK |

## 6. Submission packaging

### 6.1 In Git (release commit, tag `phase2-final`)

```
README.md                         final: both phases, one-command start, mock/real provider, Phase 2 usage, evaluation reproduction, dump restore, limitations, links (report, video)
.env.example  docker-compose.yml  scripts/compose/ (data guard)
graph/ontology.md
eval/questions.json               frozen (b6c18ae7…), unchanged
eval/README.md  eval/RESULTS-M1.md  eval/RESULTS-M3.md  eval/verification/
eval/results/                     sanitized results, grades, key, labelled agreement sheets, SHA256SUMS, SOURCES.md (B-5)
internal/rag/prompts/             answer_v2.md, answer_graph_v1.md
internal/extract/prompts/         extract_v1.md, extract_v2.md, extract_v3.md
reports/Blockchain_Governance_Watch_Phase_1_Report.pdf   unchanged (862786ba…)
reports/Blockchain_Governance_Watch_Final_Report.pdf     combined
reports/src/                      Part II source, SVG figures, build + merge scripts, font + licence
docs/ (requirements, architecture, compliance, benchmark, phase2/…)
scripts/ (phase2/, demo/ incl. changed-page.sh, bench/)  cmd/  internal/ …
```

### 6.2 Submitted separately (private links; owner chooses hosting)

- `bgw_p2-final.dump` + `SHA256SUMS` + `RESTORE.md` + fingerprints (corpus, graph, eval). Public corpus text and public forum usernames; no credentials.
- Video link (unlisted).
- On request: complete evaluation run directories, sample data export (Phase 1).

### 6.3 Never shared

`.env`, `.env.phase2`, API keys, provider logs with generation IDs, worker logs, ledgers, owner credentials, `docs/assignment/`.

## 7. Release governance

1. M4 implementation on `docs/phase2-m4-submission` in small commits (§8). **M4 PR → `phase-2` [approval]**, senior review, owner merges.
2. **Release PR `phase-2` → `main` [approval]**: merge commit (no squash, no rebase), so Phase 1 and Phase 2 history stay intact; CI green on the merge result.
3. **Annotated tag `phase2-final`** on the release merge commit (message: report SHA-256, dump SHA-256, video link) **[approval]**. `phase1-baseline` and `phase1-final` untouched; no force-push; branches kept.
4. Submission: repository link (graders' access confirmed by the owner), combined report in the repository, video link, private dump link.

## 8. Execution order, dependencies and acceptance

| Step | Work | Depends on | Paid | Acceptance | Owner |
|---|---|---|---|---|---|
| E0 | Senior review of this plan; owner authorization of M4 | — | — | approved | approve |
| E1 | Owner prepares: free disk (≥ 20 GiB), decide §9 items, crawl authorization if option A | E0 | — | §9 answered | **yes** |
| E2 | Requirements rows (§2.3); read-only cost query; checksums of all snapshots and backups (baseline) | E0 | no | rows updated; costs reconcile with the ledger | review |
| E3 | **B-1** guard + tests + CI step + README start section; verification steps 1–6 | E1 | no | §1 B-1 acceptance | approve disposable-volume removals |
| E4 | **B-5** `evalrun sanitize` + tests; `eval/results/` files; byte-identical summarize/compare/agreement | E0 | no | identical outputs; no text fields | review |
| E5 | **B-4** demo mode + gate + tests (mock); `changed-page.sh` mock rehearsal in `bgw-demo` | E3 | no | tests pass; mock flow evidence | review |
| E6 | Real-data rehearsal: B-4 on `bgw-demo`; Ask page and the five video questions on `bgw-p2` (worker cap ledger + $0.10) | E5, E1 | **yes** | outcomes recorded as they are; spend within caps | **authorize** |
| E7 | README rewrite (both phases), `.env.example`, architecture D-104..D-106 | E3–E5 | no | fresh-reader review | review |
| E8 | Report Part II + combined PDF (§4) | E2, E4, E6 | no | §4.2 checks; senior review of wording | review |
| E9 | Final dump + restore verification; clean-checkout run; Phase 1 compatibility; secrets scan; full tests | E3–E7 | no | §5 table | approve restore-DB drop |
| E10 | Video: narration script → recording → edit (§3) | E6, E8 (figures), E9 | **yes** | every mandatory item shown, ≤ 10:00, labels | **record and narrate** |
| E11 | Cleanup of `bgw-demo` volumes (only them) | E10 | no | other volumes unchanged | **authorize** |
| E12 | M4 PR → `phase-2`, senior review, merge | E7–E10 | no | CI green | **approve + merge** |
| E13 | Release PR → `main`, CI, tag `phase2-final`, submit | E12 | no | §7 | **approve + merge + submit** |

E3 and E4 can proceed in parallel after E0; E5 needs E3 (the guard protects the demo project's volumes).

## 9. Remaining decisions (owner) and genuine blockers

Blockers: none on the plan itself. Execution is blocked only on E0 (review and authorization) and E1 (disk space and the decisions below).

1. **VID-2 crawls of the real sites:** option A (small authorized live crawls) or option B (synthetic copies + stored real-crawl records) (§3.3).
2. **Report tooling:** approve headless Chrome via `chromedp` for Part II and `pypdf` as a build-only merge tool; Carlito from a committed OFL font file or local LibreOffice (§4.2).
3. **Hosting** of the private dump and the video; graders' access to the private repository.
4. **Answer texts in Git:** excluded by default (B-5); include them (without excerpts) only if the owner wants graders to read answers without requesting the private files.
5. Authorization moments: paid steps E6/E10 (total cap below), destructive steps on disposable projects (`bgw-guardtest`, clean-check project, `bgw-demo`, `bgw-m8` resets, the restore-test DB), PRs, merges, tag.

## 10. Costs

| Item | Estimate | Cap |
|---|---:|---:|
| B-4 changed-page demo, rehearsal + recording (`bgw-demo` ledger) | ≈ $0.02 | $0.05 |
| Ask page check and the five video questions, rehearsal + recording (`bgw-p2` ledger) | ≈ $0.02 | $0.05 |
| Contingency (one repeated take after a technical failure, labelled) | — | $0.05 |
| **M4 total** | **≈ $0.04–0.05** | **$0.15**, pending separate owner authorization |

Ledger `bgw_p2` $1.721379 → at most $1.871 of the $4.50 application budget (plus the separate `bgw-demo` ledger, ≤ $0.05, reported with it); key usage $1.6430 of $5. Everything else is free (mock provider, read-only SQL, documentation, local builds).

## 11. Risks

| Risk | Mitigation |
|---|---|
| Guard misconfiguration blocks the production stack | legacy explicit environments keep today's behaviour; guard tests; verification step 6 before any further step |
| Plain Compose in this directory recreates Phase 1 containers' configuration | README warning; owner keeps using `compose.sh`/`start-phase1`; Phase 1 data protected by the guard |
| Live answers differ from recorded grades | stated on screen; recorded grade shown; no re-asking |
| Ten minutes too short for 15 items | segment budget in §3.2; time-lapses labelled; intro and UI shortened first |
| Report continuity | Phase 1 pages byte-identical; style matched (A4, Carlito, headers, numbering) |
| Disk exhaustion | ≥ 20 GiB free before E3; clean-check and demo images removed after use with approval |
| 2 GB VM | one stack at a time; images built one by one |
| Overstating GraphRAG | fixed-fact wording rules; senior review of report and narration |
