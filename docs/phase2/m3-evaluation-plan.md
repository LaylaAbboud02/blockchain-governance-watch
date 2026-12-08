# M3 evaluation execution plan: hybrid RAG versus GraphRAG (P2-GR-7)

Status: **APPROVED with corrections (senior review of `f6e37002`, owner authorization 2026-12-08; §12). Steps A–F executed 2026-12-08 (§13); steps G–H done 2026-12-08 (§14), results in [eval/RESULTS-M3.md](../../eval/RESULTS-M3.md); awaiting senior review.** Authorized: harness implementation, mock rehearsal, pre-flight and one paid paired evaluation (steps A–F) with at most $0.20 of additional cumulative ledger spending. Not authorized: grading integration beyond the blinded package, repeat evaluation, tuning, PR or merge. No question, retrieval algorithm, extraction, graph, model or prompt is changed.

Reviewer corrections incorporated: (1) immutable fingerprints separated from expected mutable records (§3.1); (2) `reachable_edges` labelled as the bounded neighbourhood size, graph evidence metrics taken from the exact facts given to the model (§4.3); (3) fresh answer jobs in both arms, resumability within each new run, cached question embeddings (§6.5); (4) spending and provider rules enforced during execution, unanswered requests distinguished from answered provider violations (§5.1).

Branch `feat/phase2-m3-evaluation`, cut from `phase-2` at `9180ca5` (merge of PR #40; tree identical to the reviewed head `eceaf33`).

## 1. Purpose and scope

Answer P2-GR-7 ("compare RAG and GraphRAG per category; explain if GraphRAG does not win on multi-hop") and P2-EV-2..4 for GraphRAG with a **fresh, paired** run:

- **Arm R:** hybrid RAG, configuration B, mode `rag`, prompt `answer_v2`.
- **Arm G:** GraphRAG, configuration B, mode `graph`, default depth 2, prompt `answer_graph_v1`.

Both arms use the same frozen 30 questions, corpus snapshot, index, answer model and settings, citation validation and total context budget, run back to back on the same images. The comparison is paired by question.

Out of scope: any change to the questions, retrieval (k, fusion, budgets, depth), extraction, prompts, aliases or entity resolution, the graph, models or routing. No result of this run is used to tune anything.

## 2. Why a fresh RAG baseline (M1 is kept, not reused)

The M1 RAG results (`eval/RESULTS-M1.md`, 2026-12-07) were produced with **citation validation v1**. Citation validation v2 (`b968b9c`) changed how answers are produced: a claim without an excerpt found in its cited evidence is regenerated or dropped. GraphRAG answers are produced with v2, so comparing them with M1 would mix the method change with the validator change and with run-to-run model variance.

Therefore:

- **M1 stays the historical record**, unchanged: `eval/RESULTS-M1.md` and the private `../bgw-phase2-eval-20261207/` files (checksums in `SHA256SUMS` and `SHA256SUMS.closure`) are not edited, regenerated or re-graded. Step A re-verifies their checksums.
- **The primary comparison is M3 R versus M3 G** (same day, same validator v2, same images).
- M1 B is shown as a third, clearly labelled column ("M1 B, historical, validation v1"). M1 B versus M3 R is reported as a descriptive difference only; it combines the validator change and model non-determinism and is not attributed to either.

## 3. Fixed inputs (checked before and after the run)

| Item | Value | Check |
|---|---|---|
| Questions | `eval/questions.json`, SHA-256 `b6c18ae7b4cb72571acdb5109efe780398fcc934aa2693c816478f37a3546152`; 10/6/8/2/4 | `shasum -a 256`; `evalrun run` validates the full set |
| Corpus snapshot | latest non-removed versions of bips, forkcast, bitcointalk (870 documents) | immutable fingerprint (§3.1) identical before and after |
| Index | configuration B, 10,512 chunks, all with vectors | immutable fingerprint (§3.1): chunks and document embeddings |
| Graph and extraction cache | after the 2026-12-08 identity corrections: 5,339 nodes, 12,650 edges | immutable fingerprint (§3.1) identical before and after; its graph lines equal those of `fp-graph-after.txt` in `../bgw-phase2-backups/phase2-db-20261208b-identity-corrections/`; `aictl graph-verify` passes |
| Answer model | `openai/gpt-6-luna`, reasoning low, Azure only, strict ZDR; query embeddings `openai/text-embedding-3-small` | eligibility check (no model call) |
| Context | 6,000 tokens in both arms; in G, graph facts take at most 1,500 tokens and 20 facts, chunks the rest | constants `DefaultContextTokens`, `GraphContextTokens`, `MaxGraphFacts` unchanged from `9180ca5` |
| Validation | citation validation v2 in both arms | every result records `validation_version: 2` |
| Depth | 2 (the default since D-101; not tuned) | recorded per result |
| Code | `feat/phase2-m3-evaluation` at the approved commit (harness changes only, §6); images rebuilt from it | `git rev-parse`, image IDs recorded |

Known, disclosed asymmetry: G's prompt is `answer_v2` plus one rule on citing graph facts. This is part of the GraphRAG method (D-101) and is not equalized.

### 3.1 Immutable fingerprints versus expected changes (reviewer correction 1)

The existing `corpus-fingerprint.sql` and `graph-fingerprint.sql` include records that an evaluation run legitimately changes: all embeddings (query embeddings live in the same table as document embeddings), non-graph `ai_jobs` (every question creates an ask job) and `ai_usage` (every paid call adds a row). They stay unchanged for their M2 purposes. M3 uses two new read-only scripts:

- **`scripts/phase2/eval-fingerprint.sql` — must be identical before and after:** schema version; pages; document versions; chunks; **document embeddings** (embeddings whose key is a chunk's `embedding_hash`); page links; graph nodes, aliases, edges and evidence; the extraction cache (`graph_extractions`); graph-extraction and indexing jobs (every `ai_jobs` kind except `ask`/`search`).
- **`scripts/phase2/eval-reconcile.sql` — expected changes, reconciled separately against a baseline taken before the run:** new ask jobs (exactly 60, 30 per mode, all `succeeded`, none older than the baseline); new `ai_usage` rows (only `answer` and `embed` operations, only for the run's ask jobs; settled, released and open counts; answered versus unanswered; served-by provider; generation IDs); query embeddings (embeddings not belonging to any chunk; expected +0 because the 30 questions are cached for space B); ledger delta (equals the sum of the run's `ai_usage` rows and reconciles with the results' recorded usage).


## 4. Metrics

All per category (single_fact 10, multi_source 6, multi_hop 8, listing 2, unanswerable 4) and overall, for R and G, with M1 B alongside.

### 4.1 Correctness (graded; §7)

- Strict correct (grade 1) and partial credit (1 / 0.5 / 0), unchanged scale (`eval/README.md`).
- **Paired comparison:** per-question grade G − R; wins/ties/losses per category; an exact two-sided sign test on the non-tied pairs, reported as descriptive only (n = 30; see §10).

### 4.2 Chunk retrieval (same definitions as M1)

- **Recall@5:** an expected URL among the first five ranked **chunk** hits.
- **Expected URLs retrieved:** share of expected URLs anywhere in the ranked chunk hits.
- **Expected URLs in chunk context:** share among the chunks actually given to the model.

Chunk ranking does not depend on the context budget (`selectContext` only marks which ranked chunks fit), so ranked hits should be **identical in R and G**; the run checks this per question and reports any difference. Recall@5 is therefore one number for both arms; only "in chunk context" can differ, because G leaves fewer tokens for chunks.

### 4.3 Graph-assisted evidence retrieval (G only, never called Recall@5)

Graph facts are edges ordered by connectivity, depth and support, not a relevance ranking of documents, so they get separate names:

- **Entity match rate:** questions with ≥ 1 matched entity; entities per question; matches via key vs alias.
- **Graph evidence hit:** an expected URL is the source of a graph fact given to the model (the fact's first current evidence, exactly what the prompt shows).
- **Graph evidence URL share:** share of expected URLs among the facts' evidence URLs.
- **Combined context coverage:** share of expected URLs in chunk context ∪ graph-fact evidence; and **graph-only coverage:** expected URLs reached only through graph facts.
- **Subgraph statistics:** **retrieved neighbourhood size** (the API field `reachable_edges`: edges returned by the bounded traversal, at most 200; *not* the total number of edges reachable in the graph), whether the traversal was truncated at that bound, facts in context, fact tokens, cited edges; check that every cited edge is among the facts given to the model.
- **Exact facts (reviewer correction 2):** the facts given to the model are the edges of the returned supporting subgraph (`Subgraph.Restrict` of the fact edge IDs), and each fact's evidence is that edge's first evidence row (`Subgraph.Facts`). The harness takes the graph evidence URLs only from these edges' first evidence rows and checks per result that the number of subgraph edges equals `facts_in_context` and that each has evidence; any mismatch is reported and excludes the result from the graph evidence metrics.

### 4.4 Refusals

- **Automatic refusal accuracy:** unanswerable questions with `answerable: false` (the API flag).
- **Semantic refusal accuracy:** unanswerable questions graded 1 (the answer does not give the non-existent fact). Q27 showed in M1 that the two differ.
- **False refusals:** answerable questions with `answerable: false`; also reported: answers marked `partial` with `missing` parts.

### 4.5 Latency and cost

- End-to-end latency per question (client-side, includes queue wait) p50 and p90; server-side retrieval and generation times (`timings_ms`) p50.
- Cost per question and per arm from each job's usage; cross-checked against the ledger delta (`ai_usage`, settled rows of the run, all Azure with generation IDs) and against the provider's key usage before and after.

## 5. Cost estimate and budget cap

| Item | Basis | Estimate |
|---|---|---|
| Arm R, 30 answers | M1 B $0.028038 (30 answers); v2 regenerations may add a few calls | $0.028–0.040 |
| Arm G, 30 answers | smoke 2026-12-08: $0.011438 for 11 graph answers ($0.00104 each) | $0.031–0.045 |
| Query embeddings | the 30 questions are cached for space B since M1 | ≈ $0.0000 |
| Mock rehearsal, harness tests | mock provider | $0 |
| AI-assisted grading | done in the review session, outside the application (as in M1) | $0 on the application ledger |
| **Total** | | **≈ $0.06–0.09** |

- Ledger now $1.659926 of the $4.50 cumulative application budget; key limit $5 (provider-reported use $1.5701 at the last check).
- **Cap:** the worker's `AI_BUDGET_USD` is the baseline ledger + $0.20 (≈ $1.860 at today's ledger; about twice the high estimate, so per-call reservations never block a question). Expected ledger afterwards ≈ $1.73.
- **Authorized limit:** at most **$0.20 of additional cumulative ledger spending** (settled costs plus open reservations above the baseline).

### 5.1 Enforcement during execution (reviewer correction 4)

Three layers, all active while the run is in progress:

1. **Worker hard cap (before every call):** the real-provider worker runs with `AI_BUDGET_USD` = baseline ledger + $0.20. The ledger refuses a reservation that would exceed it, before the call is sent.
2. **Runner guard before each question** (`scripts/phase2/eval-run.sh`, one question at a time): the next question is submitted only if the run's spending plus a per-question reserve ($0.010) stays within $0.20 in total and $0.10 for the current arm, and no earlier check failed.
3. **Runner guard after each question**, on the `ai_usage` rows created since the baseline, classified as in M2 (`aictl graph-verify`):
   - *answered* call (tokens, provider or generation ID recorded): **served by any provider other than Azure → immediate stop (privacy violation)**; answered without a generation ID → immediate stop (audit failure);
   - *unanswered* call (settled with its estimate, no tokens, provider or generation ID: sent, no response): not a privacy violation; stop when more than 2;
   - *released* reservation (`rate_limited` 429 or `not_sent`, not billed): stop when more than 5 (rate-limit storm);
   - any `ai_usage` row not belonging to an ask job of this run, or any `extract` operation → stop;
   - open reservations left after a finished question → stop;
   - a question that does not end `succeeded` → stop (the result is kept; investigated before anything else).
   On a stop the worker is removed at once; nothing resumes without a report to the owner.

## 6. Harness changes needed before the run (code only, mock-tested, no paid call)

`evalrun` currently decodes only the chunk retrieval, answer and usage of a job; it drops the `graph` block and `timings_ms`. Without the following, §4.3 and the server timings cannot be measured. None of them changes how answers are produced.

1. **Record G's graph context** in each result: matched entities (key, type, via), depth, retrieved neighbourhood size, truncated, facts in context with edge ID, evidence URL and chunk ID, fact tokens, cited edges; plus `timings_ms`, `prompt_version` and `validation_version`.
2. **Score** the §4.3 metrics (with the exact-facts check) and the in-context chunk share; the R/G ranked-hit identity check.
3. **`evalrun compare`:** per-question paired table (grades, G − R, retrieval and graph metrics) and the per-category table with the M1 B column read from the unchanged M1 files; p90 latency.
4. **Blinded grading package and agreement:** `evalrun blind` writes the 60 answers under seeded random labels (mode, configuration, prompt and graph fields removed), a separate AI-proposed-grades sheet and owner hand-check sheet, and a key file kept apart; `evalrun agreement` computes exact agreement, a confusion table and linearly weighted Cohen's kappa between two grade sheets; `evalrun unblind` maps grades back to question, mode and configuration for `summarize`/`compare`.

5. **Fresh answer jobs, resumable within the new run (reviewer correction 3):** `POST /ask` has no deduplication and no answer cache, so every submission is a new paid job; `evalrun run` resumes only from its own new results file and job journal (`<results>.jobs`) in the new run directory, never from M1's. The runner records the highest `ai_jobs` ID before the run; `evalrun compare -min-job-id` fails unless all 60 results carry distinct job IDs above it (so no M1 job, ID ≤ the baseline, can appear). Each result records `query_embedding_cached`; the reconciliation expects 30/30 cached per arm and no new query embedding.
6. **Runner** `scripts/phase2/eval-run.sh` (§5.1): baseline, worker with the hard cap, one `evalrun run -ids <Q>` per question (R first, then G), guards before and after each question, worker removed on every exit. `evalrun validate` checks the full frozen set first (a run with `-ids` skips that check).

Tests: unit tests with saved JSON fixtures of a mock graph-mode job (no live site, no paid call); the existing ask integration test extended to check that evalrun records a mock graph result. Docs: `eval/README.md` (new metrics and commands). The frozen question file is untouched.

## 7. Grading: AI-assisted, with a pre-registered owner hand-check

Requirement P2-EV-3 allows an LLM judge with ≥ 10 hand-checked answers and the agreement reported. As in M1, grades are **proposed by an AI reviewer outside the application** and approved by the owner; there is no LLM judge in the system.

1. **Blinding:** the AI reviewer grades the blinded sheet (§6.4) against the frozen gold (mandatory facts, optional facts, sources). Limitation: citations of graph facts can reveal arm G; this is disclosed, not hidden.
2. **Pre-registered hand-check sample (12 answers, fixed now, before any answer exists):** questions selected per category by the lowest SHA-256 of `bgw-m3-handcheck-v1:<id>`, both arms each:
   - single_fact **Q01**, multi_source **Q11**, multi_hop **Q18** and **Q24**, listing **Q25**, unanswerable **Q27** → 6 questions × 2 arms = 12 answers.
   Multi-hop gets two questions because it is the category P2-GR-7 asks about.
3. **Owner grades the 12 independently and blind** (no AI grade, no arm label visible), with the same sheet format.
4. **Agreement** on the 12: exact agreement, confusion table, weighted Cohen's kappa. Reported whatever the value.
   - **Gate:** if exact agreement < 10/12, or any 0-versus-1 disagreement, the owner reviews all 60 AI-proposed grades before integration (or, at the owner's choice, all answers of the affected categories).
5. The owner then reviews and approves all 60 proposed grades (priority on flagged cases, as in M1). The owner's grade is final for the 12; disagreements and their reasons are listed in the results.
6. Integrity checks as in M1: graded sheets equal the generated sheets in every non-grade field; grades only 0, 0.5, 1; totals computed by `evalrun summarize`/`compare` from unchanged results.

## 8. Execution steps and commands

Each step writes its log to the private run directory `RUN=../bgw-phase2-m3-eval-20261208/`. Authorized: A–F. G (grading integration) and H (report) follow after the owner's grading.

**A. Preserve M1 (free).** `cd ../bgw-phase2-eval-20261207 && shasum -a 256 -c SHA256SUMS && shasum -a 256 -c SHA256SUMS.closure`; record `eval/RESULTS-M1.md` SHA-256. Repeated after the run.

**B. Harness (free).** Implement §6 with tests; `go vet ./...`; `go test -race ./...`; integration `go test -tags integration -p 1 ./...` against the disposable `bgw-test-pg`/`bgw-test-redis`. Commit and push.

**C. Pre-flight on the real stack (free, no model call).**

```bash
scripts/phase2/compose.sh stop-phase1
scripts/phase2/compose.sh check
scripts/phase2/compose.sh build api        # one image at a time (2 GB VM)
scripts/phase2/compose.sh build ai-worker
scripts/phase2/compose.sh build aictl
scripts/phase2/compose.sh up -d --no-deps postgres redis api
```

Then, recorded in `$RUN/preflight/`: questions SHA-256; `eval-fingerprint.sql` (before) and its graph lines compared with `fp-graph-after.txt`; `eval-reconcile.sql` baseline; `aictl graph-verify -since 2026-12-07T12:24:13Z` (the production audit window, as at the M2 closure; without `-since` the audit also counts pilot-era extraction rows that predate the audit columns); ledger and open reservations; `ai-worker key-status -need 0.20`; the strict-ZDR eligibility check of the three models (`ai-worker probe -eligibility` with the real-provider environment: public ZDR list only, no key, no cost, nothing submitted); git SHA and image IDs.

**D. Mock rehearsal (free).** The step B integration test drives `evalrun` against a real API and worker with the mock provider on the disposable database, in both modes; `eval-run.sh` is rehearsed with a stub (`EVALRUN`, `PSQL` overridable) in `scripts/phase2/eval-run_test.sh`. No mock run against `bgw_p2` (it would mix mock rows into the real ledger and embedding cache).

**E. Paid paired run (authorized once).**

```bash
RUN_DIR=../bgw-phase2-m3-eval-20261208 scripts/phase2/eval-run.sh
```

The runner (§5.1, §6.6) takes the baseline, starts the real-provider worker with `AI_BUDGET_USD` = baseline + 0.20, validates the frozen set, then runs R (30 questions) and G (30 questions) one question at a time with guards before and after each, and removes the worker on every exit. API credentials are read from `.env.phase2` inside the runner and passed to `evalrun` through its environment only (never printed). An interruption resumes from the new run's own journals (never pays twice for a submitted job). Afterwards: `eval-fingerprint.sql` (after, must be identical), `eval-reconcile.sql` (after), `aictl graph-verify`, `key-status`, `shasum -a 256` of all results and journals into `$RUN/SHA256SUMS`; Phase 2 stopped, `compose.sh start-phase1`, `.env.phase2` still in mock mode.

**F. Automatic metrics and blinded grading package (free).**

```bash
go run ./cmd/evalrun summarize -results "$RUN/results-R.jsonl"
go run ./cmd/evalrun summarize -results "$RUN/results-G.jsonl"
go run ./cmd/evalrun compare -r "$RUN/results-R.jsonl" -g "$RUN/results-G.jsonl" -min-job-id <baseline> -m1 ../bgw-phase2-eval-20261207/results-B.jsonl
go run ./cmd/evalrun blind -results "$RUN/results-R.jsonl,$RUN/results-G.jsonl" -seed <recorded> -handcheck Q01,Q11,Q18,Q24,Q25,Q27 -dir "$RUN/grading"
```

`blind` writes, never overwriting: `ai-proposed-grades.csv` (all 60 answers under random labels, blank grade column, for the AI reviewer), `owner-handcheck.csv` (only the 12 pre-registered answers, same labels, blank grades, no AI grade column), `answers.jsonl` (the blinded answers with citations and claim excerpts for grading), and `key.csv` (label → question, mode, configuration, job ID), which is kept apart from what the graders receive. The package is zipped with SHA256SUMS. The two grade sheets are separate files and are never merged before the agreement is measured.

**G. Grading (after owner action; not part of this authorization).** AI-proposed grades on `ai-proposed-grades.csv`; owner's blind hand-check on `owner-handcheck.csv`; `evalrun agreement -a ai.csv -b owner.csv`; gate (§7); owner approval of all 60; `evalrun unblind -key key.csv -grades … -out grades-{R,G}.csv`; `evalrun compare` with grades.

**H. Report.** `eval/RESULTS-M3.md` (snapshot, method, tables per §4, paired comparison, agreement, at least three examined failures, the multi-hop explanation if G does not win there, limitations); requirements P2-EV-2..4 (GraphRAG part) and P2-GR-7 updated only after the owner approves the grades; architecture decision record. Commit and PR only with authorization.

## 9. Privacy and safety checks

- Only the question text reaches the application (`evalrun` sends `question`, `mode`, `config`); gold answers, facts and evidence never enter a prompt. The harness change keeps this (tested).
- Strict ZDR, Azure only, for all three models: eligibility checked before the run; after it, every `ai_usage` row of the run is Azure with a generation ID. Any other provider stops the run (§5).
- Redaction of the question input unchanged. Safety Retention is never enabled.
- The key is never printed: no `compose config`, `docker inspect` of the environment or `env` inside containers; credentials passed through the environment only.
- The real-provider worker is removed after the run; `.env.phase2` stays in mock mode; no real-provider container is kept.
- Results, grading sheets and packages contain corpus text and stay private outside Git (`../bgw-phase2-m3-eval-<date>/`); Git gets aggregates, IDs and short quotations only.
- The AI-assisted grading uses the private package in the review session, as in M1 (public-source corpus text; no credentials, no personal data beyond public forum speaker names).
- No live website is fetched; no crawl.

## 10. Reproducibility and threats to validity

Recorded for replay: git SHA, image IDs, question SHA-256, corpus and graph fingerprints, model IDs, reasoning setting, prompt versions (`answer_v2`, `answer_graph_v1`) with file hashes, validation version, context constants, depth, results checksums, ledger before/after, eligibility snapshot, blinding seed.

Disclosed limitations:

- **Not a held-out test:** configuration B was selected on these 30 questions (D-99); the questions were inspected during verification. They were never used to tune retrieval, extraction or prompts.
- **Small n:** 30 questions (8 multi-hop, 2 listing); the sign test is descriptive, not a significance claim.
- **Model non-determinism:** one run per arm (owner decision Q2); run-to-run variance is not measured.
- **Graph quality:** extract_v3 validation precision 0.70 (below the 0.85 target), 54 unmerged upgrade variants and concept fragmentation (R-13); results are reported as measured.
- **Prompt asymmetry:** one extra rule in `answer_graph_v1` (§3).
- **Partial blinding:** graph-fact citations can reveal the arm (§7).
- **Grading:** AI-proposed, owner-approved; agreement measured on 12 answers only.

## 11. Acceptance criteria (M3 is done when)

1. M1 files and `eval/RESULTS-M1.md` unchanged (checksums verified before and after).
2. Fixed inputs (§3) verified before and after: question hash, the immutable fingerprint (§3.1) identical, `graph-verify` passes, `validation_version: 2` in all 60 results; the expected changes reconciled (§3.1): exactly 60 new ask jobs, only the run's `ai_usage` rows, no new query embedding (or every new one explained).
3. 60/60 results recorded (30 per arm) with no unresolved errors, from fresh jobs (distinct IDs above the baseline); ranked chunk hits identical between arms or every difference explained; graph context consistent with the facts given to the model in all 30 G results.
4. Spending within the cap, enforced during the run (§5.1): ledger delta ≤ $0.20 (≤ $0.10 per arm), 0 open reservations, every answered call Azure with a generation ID, unanswered and released calls reported separately, results' usage reconciles with the ledger.
5. All §4 metrics reported per category and overall for R and G, with M1 B labelled historical; chunk Recall@5 and graph-assisted evidence retrieval reported under separate names.
6. All 60 answers graded and owner-approved; the 12 pre-registered answers hand-graded blind by the owner; agreement (exact, kappa, confusion) reported; the §7 gate applied.
7. Paired comparison per category; if G does not win on multi-hop, an evidence-based explanation (P2-GR-7); at least three failures examined (P2-REP-1).
8. Harness changes tested (unit with fixtures, mock integration, runner stub test); `go vet` and `go test -race ./...` pass; CI green on the branch.
9. Privacy checks of §9 recorded; no tuning, no question, extraction or graph change.

## 12. Decisions

Owner decisions (2026-12-08), after senior review of `f6e37002`:

- **Q1 — authorized, with the reviewer's corrections 1–4** (incorporated above): harness implementation, mock rehearsal, pre-flight checks and **one** paid paired evaluation, at most **$0.20 additional cumulative ledger spending**; steps A–F only. Not authorized: tuning, a repeat evaluation, a PR or merge, any change to the frozen questions, graph, retrieval algorithms, models or prompts.
- **Q2 — one run per arm.**
- **Q3 — hand-check sample approved** as pre-registered in §7 (Q01, Q11, Q18, Q24, Q25, Q27 × both arms = 12 answers).
- **Q4 — agreement gate approved** as in §7 (exact agreement ≥ 10/12 and no 0-versus-1 disagreement, otherwise full owner review).

## 13. Execution record (steps A–F, 2026-12-08)

Code `c51c8a3` (CI green), api and ai-worker images rebuilt from it. Private run directory `../bgw-phase2-m3-eval-20261208/` (results, journals, guard log, pre-flight and post-run evidence, `SHA256SUMS`).

**Verification**

- M1 checksums 11/11 OK before and after; `eval/RESULTS-M1.md` and `eval/questions.json` unchanged.
- Immutable fingerprint (§3.1) identical before and after; its graph and extraction-cache lines equal the post-correction backup; graph-verify 25/25 before and after (production audit window).
- Strict-ZDR eligibility: embed, extract and answer models all Azure, strict ZDR. Key: $1.5815 used before, $1.6430 after.
- Run 01:10:52–01:16:23Z: 60/60 succeeded; guards before and after every question all zero (no answered call outside Azure, none without a generation ID, no unanswered or released call, no row outside the run, no open reservation).
- Reconciled changes: exactly 60 new ask jobs (IDs 2934–2993, 30 per mode, all succeeded); 70 answer calls (10 citation-validation regenerations, 5 per arm), all answered by Azure with generation IDs; no embedding call (query embeddings 41 before and after: all 60 questions cached); ledger $1.659926 → $1.721379 (+$0.061453 = the run's rows; per-job usage sums agree to rounding).
- `evalrun compare`: all checks passed (fresh jobs above the baseline, modes, configuration B, prompts, validation v2, 30/30 consistent graph contexts); ranked chunk hits identical between R and G for every question (and identical to M1 B's, 30/30).
- Phase 2 stopped, Phase 1 restarted, `.env.phase2` in mock mode, no real-provider container left.

**Automatic results** (R / G / M1 B historical; correctness ungraded)

| Category | n | Recall@5 | Expected URLs retrieved | Expected URLs in chunk context | False refusals | Partial answers | p50 latency (s) | Cost (USD) |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| single_fact | 10 | 80% / 80% / 80% | 100% / 100% / 100% | 100% / 90% / 100% | 0 / 1 / 0 | 0 / 0 / 0 | 3.8 / 4.1 / 3.8 | 0.0086 / 0.0105 / 0.0086 |
| multi_source | 6 | 83% / 83% / 83% | 83% / 83% / 83% | 67% / 67% / 67% | 0 / 0 / 0 | 4 / 4 / 4 | 7.2 / 8.5 / 8.2 | 0.0062 / 0.0075 / 0.0063 |
| multi_hop | 8 | 75% / 75% / 75% | 66% / 66% / 66% | 46% / 42% / 46% | 5 / 3 / 4 | 2 / 4 / 3 | 4.1 / 6.4 / 6.6 | 0.0073 / 0.0091 / 0.0075 |
| listing | 2 | 0% / 0% / 0% | 37% / 37% / 37% | 17% / 17% / 17% | 1 / 0 / 1 | 0 / 1 / 1 | 3.3 / 4.1 / 4.3 | 0.0019 / 0.0022 / 0.0019 |
| unanswerable | 4 | n/a | n/a | n/a | 0 / 0 / 0 | 1 / 1 / 1 | 4.6 / 3.4 / 3.6 | 0.0037 / 0.0044 / 0.0036 |
| **all** | 30 | **73%** (19/26, all three) | 81% | 69% / 64% / 69% | **6 / 4 / 5** | 7 / 10 / 9 | 4.1 / 4.1 / 3.8 (p90 6.6 / 8.4 / 8.2) | **0.0277 / 0.0338** / 0.0280 |

- Automatic refusal accuracy 3/4 in all three (Q27 again flagged answerable). False refusals: R Q18, Q20, Q21, Q22, Q24, Q25; G Q03, Q18, Q20, Q21.
- **Graph-assisted evidence retrieval (G; not Recall@5):** an entity matched for 30/30 questions; every question filled the 20-fact limit; the bounded neighbourhood reached its 200-edge bound in 27/30 (mean 188.9 edges); graph evidence hit 88% of answerable questions (multi-hop 88%, listing 100%), graph evidence URL share 74%, combined context coverage 86% (chunk context alone 64%), graph-only coverage 22%. Only 4/30 answers cite a graph fact (18 cited edges, 15 of them in the listing questions).
- No unverified excerpt in either arm.

**Grading package** (step F, not graded): `../bgw-phase2-m3-eval-20261208/grading/` — `m3-ai-reviewer-package.zip` (60 blinded answers and the AI-proposed-grades sheet) and `m3-owner-handcheck-package.zip` (the 12 pre-registered answers and the owner's sheet), checksums in `SHA256SUMS.packages`; the label key and seed are in `../bgw-phase2-m3-eval-20261208/grading-key/`, outside both packages. Labels balanced (X: 16 GraphRAG, 14 RAG).

## 14. Grading and report (steps G–H, 2026-12-08)

Owner action: the 12-answer blind hand-check completed (finalized after an AI-assisted consistency check that had no access to the AI-proposed grades or system identities) and all 60 AI-proposed grades approved (independent AI proposals made from the AI package, without the key). Authorized for G–H: verification, unblinding, comparison, documentation, commits and pushes; **not** authorized: paid calls, repeat evaluation, tuning, prompt or graph changes, PR, merge.

**Verification before unblinding**

- Checksums OK: run files (9/9), both grading packages, the key and its README, the packages' extracted contents (3/3 each), M1 (11/11 and the closure files).
- Completed sheets against their templates (independent Python check, outside `evalrun`): identical header, row order and every non-grade field; 60/60 and 12/12 labels; grades only 0, 0.5, 1; the hand-check labels are the pre-registered 12. `ai-proposed-grades.csv` `a630d797…c73b`, `owner-handcheck.completed.csv` `cf9aad5e…a0d35`.
- Agreement recomputed independently and with `evalrun agreement`: 12/12 exact, no 0-versus-1, weighted kappa 1.00 (equals the senior reviewer's figures). Gate (§7) passed.

**Unblinding and comparison** (private `graded/`, checksums in `SHA256SUMS.closure`)

- `evalrun unblind -key grading-key/key.csv -grades grading/ai-proposed-grades.csv -out graded/grades-M3.approved.csv`: 60 rows, one per question and mode, each matching the key; the owner's 12 grades equal the unblinded ones.
- `evalrun compare … -min-job-id 2933 -m1 … -grades-r/-grades-g graded/grades-M3.approved.csv -grades-m1 grades-B.approved.csv`: all checks passed; graded tables in `graded/compare-graded.txt`; per-arm summaries `summary-graded-{R,G}.txt`. Totals recomputed independently (same per-category grades and sign test).
- Low-impact deviation from §8 G: one unblinded file `grades-M3.approved.csv` (it carries the mode column) instead of separate `grades-{R,G}.csv`; `compare` reads it for both arms.

**Failure analysis** (free, read-only): the recorded facts of each G result, plus SQL that ranks edges with the traversal's ordering, run once in a `READ ONLY` transaction on `bgw_p2` (Phase 1 stopped for its duration and restarted; only the Phase 2 postgres container started; `eval-fingerprint.sql` identical to the post-run fingerprint before and after; mock mode unchanged). Queries and output: private `analysis/` (`rank.sql`, `rank2.sql`, `traversal-ranks.txt`).

**Report:** [eval/RESULTS-M3.md](../../eval/RESULTS-M3.md) (snapshot, grading and agreement, per-category tables with M1 B, paired comparison, graph-assisted metrics, multi-hop explanation, four examined failures, limitations, reproduction commands); requirements P2-EV-2..4 and P2-GR-7 updated, P2-REP-1 inputs noted; architecture D-103 and R-13.

Acceptance (§11): 1–5, 7 and 9 met (see §13 and RESULTS-M3.md); 6 met (60 graded and owner-approved, 12 hand-checked, agreement reported, gate applied); 8 met (harness unit, mock integration and runner stub tests at `c51c8a3`, CI green; `go vet`, `go test -race ./...` and CI re-run on the closure commits).
