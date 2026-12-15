# M4 execution plan: final submission (Phase 1 + Phase 2)

Status: **APPROVED with corrections (senior review of dc41113, 2026-12-08).** The free engineering work E2–E5 and E7 was authorized and is executed (§12 execution log). **Not authorized:** paid calls, live crawls, destructive cleanup, volume removal, production-corpus changes, retrieval tuning, prompt changes, repeat evaluation, PRs, merges. Every later step that needs approval is marked **[approval]**.

Senior review corrections and decisions (2026-12-08): (1) B-1 dedicated project name instead of the directory name, so Phase 1 containers cannot be recreated by accident; guard kept as defence in depth — **revised the same day** because Compose's top-level `name:` is rejected by the installed Compose v2.2.1: `BGW_DATA_ENV` stays required and the one command is `BGW_DATA_ENV=release docker compose -p bgw-release up --build` (§1 B-1); (2) reconcile the guard mounts with `compose.sh` without broadly relaxing it, and test that Phase 1 stays untouched and every script still resolves; (3) test fresh start separately from authenticated use, fail-closed authentication, no default application passwords; (4) one combined video ≤ 10 min, option A preferred subject to separate authorization and compliance re-check, the strongest verified multi-source example even if partial; (5) chromedp and pypdf approved as build tools, Carlito installed locally (no font binaries committed), Phase 1 PDF preserved, combined PDF visually inspected (contents, pagination, bookmarks); (6) bounded synthetic changed-page demo approved with strict isolation and mock verification; (7) sanitized export approved, answer texts and notes out of Git, the Phase 1 sample export packaged explicitly; (8) total additional M4 spend ≤ $0.15 across both ledgers; (9) hosting later (private dump link, one unlisted or restricted video).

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

### B-1 One-command start that cannot open the wrong data (approved; revised 2026-12-08; IMPLEMENTED)

**Problem.** `docker-compose.yml` requires `BGW_DATA_ENV` (D-89), so a clean checkout's plain `docker compose up` aborts. Defaulting it is unsafe: in this working directory the default project is `blockchain-governance-watch`, whose `pgdata` volume holds the Phase 1 database, and plain Compose there would also recreate the Phase 1 containers.

**Design as implemented (senior reviewer's decision after the Compose v2.2.1 finding):**

1. `BGW_DATA_ENV` **stays required** (no default): any plain Compose command without it still fails before anything starts. The documented one command names the data environment and a dedicated project: `BGW_DATA_ENV=release docker compose -p bgw-release up --build`. No top-level `name:` (rejected by Compose v2.2.1), no Docker upgrade, no change to the owner's `.env`. README: export `BGW_DATA_ENV=release COMPOSE_PROJECT_NAME=bgw-release` once per shell for the other commands.
2. **Data-directory guard (defence in depth):** `postgres` and `redis` run `sh /bgw/data-guard.sh DATA_DIR initdb|now -- docker-entrypoint.sh`, then the images' own command. Empty directory → start (PostgreSQL: `scripts/compose/initdb/00-bgw-data-env.sh` writes `bgw-data-env` at first initialization; Redis: the guard writes it); marker equal → start; marker different → refuse (exit 78); no marker and `release` → refuse; no marker and another explicit environment → start unchanged, nothing written (bgw-p2, bgw-m8-demo volumes). The guard only reads existing data. The init script is executable with a shebang and safe to source (Docker Desktop's file sharing reports the mount as executable for the container user).
3. **Wrapper reconciliation:** `scripts/phase2/compose.sh` accepts exactly three bind mounts — the two guard scripts in `postgres` and the guard in `redis`, read-only, at their fixed targets, from this repository — and refuses every other bind mount (writable, other source, other target, other service: tested). It also refuses `AI_DEMO_SITE` in `.env.phase2` and clears it from the shell.
4. `scripts/demo/*.env`, `scripts/bench/bench.env` and `.env.phase2` unchanged; all resolve to their own projects and volumes with the guard (`scripts/compose/environments_test.sh`).

**Verification (done 2026-12-08, §12):** shell unit tests (`data-guard_test.sh`, 30 checks); configuration of every environment (`environments_test.sh`); Docker tests on new disposable projects only (`guard-docker_test.sh bgw-guardtest2`: 12/12 — release start marks both volumes, restart, refusal under another environment, Phase 1-like PostgreSQL and Redis volumes refused and unchanged, legacy pgvector volume starts without a marker); clean clone of `b4ac00b`, images built one at a time, then the one command (`release-start_test.sh bgw-release-check2`: fresh start without accounts, then authenticated use); container and volume snapshots of `blockchain-governance-watch`, `bgw-p2` and `bgw-m8` identical before and after. CI: new job "Release start from a clean checkout" and config steps. **Not yet run:** a start of the production `bgw-p2` stack with the guard (legacy mode; its first start recreates the postgres and redis containers, volumes unchanged), because it needs the Phase 1 containers stopped [owner].

### B-2 One combined video, at most 10 minutes (approved)

Script in §3. Covers every mandatory video item of both specifications (Phase 1 p.6: start with one command, crawls of all three sites, scaling up, each failure scenario of Task 3.2, an incremental re-crawl with version history, the UI; Phase 2 p.11: single-fact, multi-source and multi-hop questions with working citations, an unanswerable question refused, a changed page updating the answer, the graph view, the evaluation results). Narrated (Phase 1 requires narration).

### B-3 Report: PDF supplement, one coherent document (approved)

Design in §4. The Phase 1 pages are carried over byte-for-byte; a Phase 2 part continues sections, figures, pagination and bookmarks. Reviewer decisions: chromedp (existing dependency) and pypdf (build-only) approved; Carlito from a local installation, no font binaries committed; the Phase 1 PDF stays unchanged in Git; the combined PDF is inspected visually (readable contents, consistent pagination, working bookmarks) before submission. Not started (E8 follows the paid rehearsal).

### B-4 Changed-page demonstration (approved; IMPLEMENTED and mock-verified 2026-12-08, real run not authorized yet)

As implemented (differences from the design below): the demo pages carry 36 specification rules each, so an edit of one section leaves the other chunks unchanged (otherwise every chunk of a small page changes and no reuse is visible); the site is gated in `internal/index/demo.go` (`EnableDemoSite` at aictl and ai-worker startup; `DefaultSites`, `Indexed`, the database re-checked on every listing), used by indexing, graph planning and jobs, and retrieval; the project may be `bgw-demo` or `bgw-demo-*`, always from new volumes (the script never removes any), and that name is also its `BGW_DATA_ENV`; Phase 1 containers may keep running (memory only), bgw-p2 and bgw-m8 may not. Mock rehearsal results in §12.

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

### B-5 Sanitized evaluation results in Git (approved; IMPLEMENTED 2026-12-08)

As implemented: `evalrun sanitize` and `evalrun columns`; `scripts/phase2/eval-export.sh` builds `eval/results/` read-only from the private runs and fails unless summarize (M1 A/B, M3 R/G), compare (with M1 B and grades) and agreement are byte-identical on originals and sanitized files; the M3 outputs also equal the recorded closure files. Also removed: refusal reasons (model text). The Phase 1 sample export is packaged explicitly (private, beside the dump; §6.2).

**Goal:** the instructor can recompute every reported metric from files in Git with the repository's own tool; complete results stay private.

1. **`evalrun sanitize -in <results.jsonl> -out <sanitized.jsonl>`** (new subcommand, small): keeps the `Result` schema and every field the metrics use (ids, category, mode, config, job IDs, status, ranked hits with URLs/ranks/scores/in-context flags, answerable/partial, citation numbers, URLs and edge IDs, the counts, usage and cost, timings, prompt/validation versions, graph record with entity keys/types/via, fact edge IDs/types/evidence URLs/source kinds, cited edges, all computed fractions). It **removes** answer text, `missing` texts, citation snippets and fact statements, claims (excerpts and forum speakers), entity display names and question text spans, and `graph_raw` supporting texts and node property values (if `compare` needs `graph_raw` for its consistency check, only its structure, IDs and URLs are kept). Question, gold answer and facts already live in `eval/questions.json`.
2. **Acceptance test:** on the private originals, `evalrun summarize` and `evalrun compare` produce **byte-identical output** on the sanitized files (recorded in the plan's execution log); unit test with fixtures.
3. **Files in Git** (`eval/results/`):
   - `m1/results-A.sanitized.jsonl`, `m1/results-B.sanitized.jsonl`, `m1/grades-A.csv`, `m1/grades-B.csv` (id, mode, config, grade; rationale and answer text removed);
   - `m3/results-R.sanitized.jsonl`, `m3/results-G.sanitized.jsonl`, `m3/grades.csv` (unblinded: id, mode, config, label, grade), `m3/key.csv` (label → id, mode, config; publishing is safe after unblinding), `m3/ai-proposed-grades.labels.csv` and `m3/owner-handcheck.labels.csv` (label, grade only) so `evalrun agreement` reproduces 12/12 and κ 1.00;
   - `SHA256SUMS` of these files and `SOURCES.md` listing the SHA-256 of every private original (results, journals, graded sheets, packages) and the exact commands (`summarize`, `compare`, `agreement`) with their expected outputs.
4. **Private, complete (on request):** the run directories as they are, with their existing checksum files; nothing in them is edited.
5. Excluded from Git: answer texts, excerpts, snippets, grader notes, provider generation IDs, logs, ledgers, `.env*`.

### B-6 Disk space (owner action; updated 2026-12-08)

Update: the owner cleared about 10 GB of build cache; macOS reported about 11 GiB free; Docker's reclaim utility failed (architecture error) and is not retried. The 20 GiB minimum is relaxed: storage is measured before and after builds and restores, images are built one at a time and reused, and storage-intensive steps pause below 5 GiB free. Measured during E3–E5: 9.7 GiB free before the builds; one cold build of every image (Go base image, Chromium) peaked at about 8 GiB free; 11.1 GiB free at the end (macOS reports purgeable space variably). New: 26 small disposable volumes (≈ 610 MB, §12) awaiting approval for removal; build cache ≈ 2 GB (rebuildable).

Original assessment:

Measured read-only: host volume 11 GiB free (98 %); the project workspace (`Assignments/`, all private run, backup and evidence directories) is only **1.7 GB**; Docker's disk image uses 46 GB of its 64 GB limit: images 5.7 GB (2.96 GB not used by any container), build cache **10.6 GB** (all reclaimable), volumes 4.35 GB.

- *(Superseded by the update above.)* **Minimum practical free host space before execution: 20 GiB; recommended 30 GiB.** Needs: clean-checkout images ≈ 3–4 GB, `bgw-demo` images and volumes ≈ 1–2 GB (fewer if images are reused), restore test ≈ 2 GB inside the VM, screen recording and editing ≈ 5–8 GB, final dump copies ≈ 0.5 GB.
- **Safe candidates (owner's choice, owner runs them):** Docker build cache (`docker builder prune`; only cost: slower rebuilds); dangling/unused images not tagged for `bgw-p2_*`, `bgw-m8_*` or the Phase 1 project (rebuildable); macOS user caches and downloads outside this project.
- **Never:** `docker volume prune` or `docker system prune --volumes` (Docker counts the stopped `bgw-p2_pgdata` and Phase 1 volumes as "reclaimable"); anything under `../bgw-phase2-backups/`, the evaluation, production, closure or evidence directories; `docs/assignment/`.

## 2. Compliance audit (both phases, against the PDFs)

Status: **OK** met and verified; **PARTIAL** met with an M4 action; **GAP** not met yet; **DEF** deferred by decision.

### 2.1 Phase 1 (PDF Phase 1)

| Area (points) | Requirement | Evidence | Status | M4 action |
|---|---|---|---|---|
| Ground rules | individual work; no LLM extraction in Phase 1; no secrets, `.env.example`; **one-command start from a clean checkout** | D-3; `.env.example`; GR-4: `BGW_DATA_ENV=release docker compose -p bgw-release up --build` verified on a clean clone with Compose v2.2.1 (§12) | **OK** locally (CI job pending its first run) | release CI |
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
| Deliverables | repo link + **CI passing on the submitted commit**; README setup + scaling; sample export ≥ 100/site incl. multi-version; report PDF + video link | DEL-1 IN PROGRESS; DEL-2 README updated (E7); DEL-3 packaged explicitly (private, beside the dump); DEL-4 DONE; DEL-5 PLANNED | **PARTIAL** | release CI; video link |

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
| | **re-indexing** of a changed page only; old chunks not retrieved | integration tests + B-4 mock rehearsal (§12) | **PARTIAL** (real run pending) | B-4 real demonstration [approval] |
| | hybrid retrieval with RRF and site filter | P2-RAG-4 | OK | video: site filter on `/search/hybrid` or UI |
| | cited answers only from retrieved chunks, snippets, unretrieved citations removed, "not in sources" | validation v2; 0 unverified excerpts | OK | — |
| | **multi-source answers citing two sites** | Q11, Q13, Q16 cite bips.dev and bitcointalk.org in M3 R and G (Q13, Q16 also in M1 B) | **PARTIAL**: all graded 0.5, none fully correct | disclosed in report and video (Q13 shown) |
| | bonus re-ranking | — | DEF | — |
| Part B (15) | 30 checked questions 10/6/8/2/4 in `eval/questions.json` | four verification rounds, frozen | OK | — |
| | script vs API; Recall@5, correctness, refusals per category | evalrun; RESULTS-M1/M3 | OK | — |
| | judge → hand-check ≥ 10 and agreement | 12 pre-registered, 12/12, κ 1.00, AI-assisted consistency check disclosed | OK | report §21 |
| Part C (30) | ontology before coding (4–8 / 5–10, identity rules, closed types) | `graph/ontology.md` (6/8), D-96 | OK | — |
| | extraction per chunk as jobs, validated JSON, rejects logged, selector fields reused, provenance | 870/870, 1,136 rejected edges logged, 6,172 structured evidence | OK, quality gate not met (disclosed) | report §17 |
| | entity resolution with aliases; **hand-check 20 merges** | 20 accepted, 2 rejected, 1 partly rejected, 8 negatives accepted | OK | report §18 wording |
| | plain PG tables; WITH RECURSIVE | migration 13; `Traverse` | OK | — |
| | **updates**: old evidence removed, re-extract, unsupported edges deleted | integration tests + B-4 mock rehearsal (§12) | **PARTIAL** (real run pending) | B-4 [approval] |
| | graph retrieval ≥ 2 hops, facts + chunks, cited, subgraph returned | D-101, smoke tests, M3 | OK | — |
| | comparison per category; explain if no multi-hop win | RESULTS-M3 §6 | OK | report §20–22 |
| | bonus link-table edges | — | DEF | — |
| API & UI (10) | **Phase 1 endpoints and views stay, same auth** | CI tests; P2-API-0; release start test (503/401/403/200) | **PARTIAL** (real-data check at release) | release smoke (§5) |
| | `GET /search/hybrid`, `POST /ask` (mode), `GET /graph/nodes/:id/neighbors` | P2-API-1..3 | OK | — |
| | Ask page with numbered citations opening the source; RAG/GraphRAG toggle | mock-verified; **not run on real data** | **PARTIAL** | rehearsal (E6) |
| | graph view: search, neighbourhood, edge click → source URLs | BIP 157 real data | OK | video |
| Report & video (15) | report items 1–5 (diagram + sequence, chunking, models + alternatives + cost, ontology + merge check, per-category RAG vs GraphRAG + three failures) | inputs ready | **GAP** (not written) | §4 |
| | video items | — | **GAP** | §3 |
| Engineering (5) | queued jobs with retries, caching, **cost reported** | — | **PARTIAL** (cost in report) | §4 |
| Deliverables | repo; `eval/questions.json` **with results**; ontology doc; prompt templates in repo; **database dump**; report; video link | questions, sanitized results (`eval/results/`, D-106), ontology, five prompt files in Git; dump restore-verified (post-production) | **PARTIAL** | final dump (E9); report; video |

### 2.3 Gaps in `docs/requirements.md` to fix in E2 (done 2026-12-08: P2-ST-0, P2-API-0, P2-DEL-1 split, GR-4, DEL-2, DEL-3, DEL-5, VID-*, P2-VID-1, P2-ST-3 reconciliation, P2-RAG-3 and P2-GR-5 mock evidence; P2-GR-3 wording already matched)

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
| 6:15–6:55 | **P2 multi-source + citations** | **Q13** (a BitcoinTalk user's Testnet 4 problems and how BIP 95's Testnet 5 addresses them), mode RAG; citations to bitcointalk.org **and** bips.dev | FORMAL EVALUATION; recorded grade **partial (0.5)**; say: no multi-source answer was fully correct. Chosen over Q11 (reviewer item 4): Q13 genuinely joins the forum report with the BIP's explanation and cites both sites in all three recorded runs (M1 B, M3 R, M3 G), while Q11's answer states that half of it is not in the sources |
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
- **Font:** Carlito (SIL OFL) from a local installation (reviewer decision: no font binaries committed); the build fails if it is missing.
- **Merging:** `pypdf` (approved as a build-only tool; installed locally, outside the Go module) in a short documented script `reports/src/merge.py` run with `python3 -I`; it takes page 1 from Part II's build, pages 2–16 from the Phase 1 PDF, then Part II, and writes the outline.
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
- **Phase 1 sample data export** (DEL-3), packaged explicitly: `bgw-m4-submission/phase1-sample-export.zip` (SHA-256 `f0c6c78c…890e`; README with reuse and personal-data notes; verified with `crawlctl export-verify`), graders only.
- On request: complete evaluation run directories.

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
| E1 | Owner prepares: free disk (done: build cache cleared, 20 GiB minimum relaxed), decide §9 items, crawl authorization if option A | E0 | — | §9 answered | **yes** |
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

Resolved by the senior review (2026-12-08): report tooling (chromedp, pypdf, local Carlito); answer texts stay out of Git; video option A preferred subject to authorization; hosting later; B-1 revised (no `name:`, `BGW_DATA_ENV` required).

Open:

1. **Live crawls for VID-2 (option A):** a separate authorization per site with renewed compliance checks (robots.txt, terms, budgets); option B remains the fallback.
2. **Hosting** of the private dump, the Phase 1 sample export and the video; graders' access to the private repository. **Decision (2026-12-16): the repository stays public**; only the dump, the sample export, the video link and run records are shared privately, outside Git.
3. **Authorization moments:** paid steps E6 and E10 (caps below); the first start of the production `bgw-p2` stack with the guard (needs the Phase 1 containers stopped); removal of the disposable volumes listed in §12; PRs, merges, tag.

## 10. Costs (caps reconciled across both ledgers)

The M4 total is enforced outside both databases by a private journal (`scripts/phase2/m4-budget.sh`, `M4_JOURNAL=../bgw-m4-submission/m4-spend.tsv`, mode 600): each paid step is opened with its ledger's value before and its cap, the worker runs with `AI_BUDGET_USD` = before + cap, and the step is closed with the ledger's value after. An open step counts at its full cap. Shares: `bgw-demo` (all demonstration databases together, since each new one starts at $0) ≤ $0.05; `bgw_p2` ≤ $0.10; total ≤ $0.15.

| Step | Ledger | Estimate | Cap |
|---|---|---:|---:|
| E6a changed-page rehearsal (real models, new `bgw-demo-*` project) | bgw-demo | ≈ $0.008 | $0.025 |
| E10a changed-page recording | bgw-demo | ≈ $0.008 | $0.025 |
| E6b Ask page check + Q01, Q13, FR01, Q28 rehearsal | bgw_p2 | ≈ $0.006 | $0.03 |
| E10b the same questions in the recording | bgw_p2 | ≈ $0.006 | $0.03 |
| Contingency (one labelled repeat after a technical failure) | bgw_p2 | — | $0.04 |
| **M4 total** | both | **≈ $0.03** | **$0.15** |

Estimates from recorded unit costs: an answer ≈ $0.0009 (M3: $0.061453 for 70 answer calls), an extraction call ≈ $0.00014 (production: $1.358070 for 9,638 calls), embeddings < $0.001 per demo pass (≈ 30,000 tokens). Ledger `bgw_p2` $1.721379 → at most $1.821379 of the $4.50 application budget; key usage $1.6430 of $5. Everything else is free.

## 11. Risks

| Risk | Mitigation |
|---|---|
| Guard misconfiguration blocks the production stack | legacy explicit environments keep today's behaviour; guard tests; verification step 6 before any further step |
| Plain Compose in this directory recreates Phase 1 containers' configuration | README warning; owner keeps using `compose.sh`/`start-phase1`; Phase 1 data protected by the guard |
| Live answers differ from recorded grades | stated on screen; recorded grade shown; no re-asking |
| Ten minutes too short for 15 items | segment budget in §3.2; time-lapses labelled; intro and UI shortened first |
| Report continuity | Phase 1 pages byte-identical; style matched (A4, Carlito, headers, numbering) |
| Disk exhaustion | measure before and after builds and restores; pause below 5 GiB free; images built one at a time and reused; disposable images and volumes removed only with approval |
| 2 GB VM | one stack at a time; images built one by one |
| Overstating GraphRAG | fixed-fact wording rules; senior review of report and narration |

## 12. Execution log (E2–E5, E7; 2026-12-08)

Authorized free work only: no paid call, no live crawl, no volume removal, no production-corpus change, no PR. Commits on `docs/phase2-m4-submission`: `fe8348f` (D-104 guard and release start), `02ff3f2` (D-106 sanitized results), `874f126` (D-105 gated demo site), `b4ac00b` (changed-page runner, M4 spending cap), `8653d4b` (fixes from the rehearsals), then the documentation commit.

**E2 requirements and costs.** Requirement rows updated (§2.3). Cost reconciliation from the recorded values (requirements P2-ST-3): the components add up to the recorded ledger $1.721379, with an unexplained $0.000007 at the Batch B step; the read-only `ai_usage` query is pending (needs the `bgw-p2` stack, i.e. Phase 1 stopped). For the report: the current index also contains the pilot's vectors ($0.018561), so its embedding cost is $0.166036 including the pilot, $0.147475 without.

**E3 B-1.** Shell tests 30/30, configuration tests 10/10 (`environments_test.sh`), wrapper tests 21/21 (`compose_test.sh`, incl. three refused guard-mount variants and `AI_DEMO_SITE`). Docker tests: a first run (`bgw-guardtest`) found that Docker Desktop reports the mounted init script as executable, so the image ran it instead of sourcing it (exit 126, PostgreSQL volume left unmarked); fixed (shebang, executable); second run `bgw-guardtest2` 12/12. Clean clone of `b4ac00b`, images built one at a time (Go base image and Chromium downloaded once), then `BGW_DATA_ENV=release docker compose -p bgw-release-check2 up -d --build` with Compose v2.2.1: all default services, schema 13, pgvector, markers `release`, mock provider without key, 503 without accounts; then accounts generated for the test: 401, 401 (wrong password), 200 (viewer), 403 (viewer on `/dlq`), 200 (admin), practice crawl (3 documents), search, mock `POST /ask` succeeded, `aictl index` dry run. A first run (`bgw-release-check`) had a test bug (`wait` above 30 s) and recreated PostgreSQL through `crawlctl run` dependencies (the guard accepted the matching marker); fixed with `--no-deps`. Snapshots of `blockchain-governance-watch`, `bgw-p2` and `bgw-m8` containers and volumes: identical before and after. Phase 1 PostgreSQL and Redis kept running throughout.

**E4 B-5.** `eval/results/` built by `scripts/phase2/eval-export.sh`: summarize (M1 A, M1 B, M3 R, M3 G), compare (M3 with M1 B and grades) and agreement byte-identical on originals and sanitized files, and equal to the recorded closure files; no answer text, snippet, claim, reason, entity name or raw graph left (checked). Phase 1 sample export packaged (§6.2).

**E5 B-4.** Unit tests (golden hashes of the benchmark site unchanged; demo pages valid Site A documents; revision 2 changes only page 9003); integration tests with the mock provider (`TestDemoSiteGate`, `TestDemoChangedPageUpdatesIndexGraphAndAnswer`); regression: index, graph, rag, extract and api integration suites pass. Mock rehearsal `scripts/demo/changed-page.sh` (project `bgw-demo-r5`; earlier attempts `bgw-demo`, `-r2` to `-r4` stopped on script bugs, each fixed): crawl 2 = 1 × 200 + 5 × 304, only page 9003 gets version 2; re-index A 1 embedded + 6 from the cache (8 chunks), B 2 + 3 (5 chunks); re-extraction 1 model call + 3 cache hits (4 content chunks), 2 evidence rows of version 1 and the `DEPENDS_ON BIP-9003 → BIP-9001` edge removed; graph checks of `graph-verify` all pass (its provider audit fails by design under the mock); answers cite version 1 before and version 2 after (the mock's wording is extractive, not meaningful). Evidence: `../bgw-m4-submission/evidence-20261208/changed-page-mock/`.

**E7.** README (release start, exports, guard, Phase 2 section, CI, deliverables), `.env.example`, architecture §9, compliance (DEL-3 packaging), this plan.

**Storage.** Host free 9.7 GiB before the builds, about 8 GiB at the lowest, 11.1 GiB at the end. Left for an approved removal (≈ 610 MB, disposable only): volumes of `bgw-guardtest-{fresh,phase1,legacy}`, `bgw-guardtest2-{fresh,phase1,legacy}`, `bgw-release-check`, `bgw-release-check2`, `bgw-demo`, `bgw-demo-r2` to `-r5` (pgdata and redisdata each); their stopped containers; images `bgw-release-check*_*`, `bgw-demo*_*` (shared layers); build cache ≈ 2 GB.

**Not done (needs the owner):** the first `bgw-p2` start with the guard and the read-only ledger query (Phase 1 must be stopped; stopping it from this session was refused by the permission system); everything paid, live, destructive or release-related.


## 13. Execution log (E6 and E8; 2026-12-08)

Authorized: guarded `bgw-p2` start, rehearsal caps $0.025 (changed page) and $0.03 (questions), report. No crawl, tuning, graph change, PR or merge.

- **Guarded start and ledger:** `bgw-p2` postgres and redis recreated (guard in legacy mode, nothing written), volumes kept. Corpus and graph fingerprints equal to the post-correction backup except the 60 M3 ask jobs and 70 ledger rows. Ledger $1.721379 reconciled exactly by read-only query; the $0.000007 note is the Batch B run summaries ($0.014743) against its ledger rows ($0.014750).
- **E6b questions** (`scripts/demo/ask-page.go`, each once): Q01 correct, Q13 partial as recorded, FR01 correct, Q28 refused; $0.003954; fingerprints unchanged apart from 4 jobs and 4 ledger rows.
- **E6a changed page:** first attempt (`bgw-demo-r6`) stopped before extraction because the plan's worst-case bound $0.0262 exceeded the cap ($0.000459 spent); `changed-page.sh` now extracts in `aictl`'s bounded batches with a real provider; rerun (`bgw-demo-r7`, cap $0.0245) completed, $0.006222. One wrong RAG claim after the edit (report §23), not re-asked.
- **M4 spend:** $0.010635 (journal). Phase 1 restored; mock mode; real-provider workers removed. Volumes of `bgw-demo-r6`/`r7` join the removal list of §12.
- **E8 report:** `reports/Blockchain_Governance_Watch_Final_Report.pdf`, 33 pages, built by `reports/src/` (checks: Phase 1 pages 2–16 identical, fonts embedded, 56 bookmarks, 33 contents links); every page inspected.
- **Report revision (2026-12-16):** after an independent acceptance review the report was revised and re-typeset in HTML (34 pages, `reports/src/parts/`, `assemble.py`; the Phase 1 report PDF is kept unchanged as a separate file). The E8 description above (33 pages, Phase 1 pages 2–16 merged unchanged, `merge.py`) is superseded; the approved PDF's SHA-256 is recorded in the submission package `SHA256SUMS`.

## 14. Execution log (E9 and packaging; 2026-12-08)

Senior review: combined report approved, CI green on `a4b597d`. Authorized: report corrections, final dump, packaging, E9, stopping Phase 1 and starting Phase 2 (volumes preserved), commits and pushes. No paid call, crawl, tuning, destructive cleanup, PR or merge.

- **Dump:** `bgw_p2-final.dump`, snapshot 2026-12-08T19:34:11Z, SHA-256 `b16939be464bc7c6ed884ec8d3f1e55b11d3878be493057721c13c03524d647e`. Restored into a throwaway `--rm` container (not a database inside `bgw_p2`'s server): corpus, graph and evaluation fingerprints and `graph-stats.sql` identical; no chunk without an embedding, no model evidence without a cache row. `graph-verify` on the source passed all checks. Since the post-correction backup only the 60 M3 and 4 rehearsal ask jobs and their ledger rows were added (ledger $1.725333).
- **Reproducibility:** `eval/results/` checksums OK; summarize, compare and agreement outputs identical to `expected/`; Phase 1 sample export verified (300 documents, 310 versions); recorded snapshot and backup checksum files OK.
- **Phase 1 compatibility (real data, `bgw-p2` API and web, mock mode):** 401 without or with wrong credentials, 403 for a viewer on `/dlq`, 200 on sites, crawls, documents, versions and search; web login page served; corpus and graph unchanged. Practice crawl and release start: CI on `a4b597d` (6/6). The `bgw-m8` demonstration scripts were not rerun (they delete that project's volumes; they run during the recording).
- **Secrets and hygiene:** no key or private-key pattern in the history of any ref, none of the current Phase 2 passwords or key in the history or the dump; no `.env` file other than `.env.example`, dump, archive or assignment file tracked.
- **Tests:** not rerun locally (documentation and report text only); CI covers them.
- **Report:** pages 24 and 31 corrected (entity-resolution wording, `cd` after clone, submission dump); text identical on the other 31 pages; Phase 1 pages unchanged.
- **Package:** private `bgw-m4-submission/` (`SUBMISSION.md`, `RECORDING-RUNBOOK.md`, `database/`, sample export, report copy, `SHA256SUMS`). Phase 1 restored; mock mode.


**Live demonstration crawls (option A), authorized 2026-12-08:** limits and conditions in [compliance.md](../compliance.md), "Video demonstration crawls". Run by the owner from the private recording runbook; none run yet.
