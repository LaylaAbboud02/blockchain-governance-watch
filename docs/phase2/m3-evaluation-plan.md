# M3 evaluation execution plan: hybrid RAG versus GraphRAG (P2-GR-7)

Status: **DRAFT for senior review (2026-12-08); owner decisions Q2–Q4 preliminary, Q1 pending (§12). Nothing in this plan has been executed.** No question, retrieval setting, extraction, graph or prompt is changed by it, and no paid call is made before the owner authorizes step E.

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
| Corpus snapshot | latest non-removed versions of bips, forkcast, bitcointalk (870 documents) | `scripts/phase2/corpus-fingerprint.sql` equals `fp-corpus-after.txt` of `../bgw-phase2-backups/phase2-db-20261208b-identity-corrections/`, before and after |
| Index | configuration B, 10,512 chunks, all with vectors | count query before the run |
| Graph | after the 2026-12-08 identity corrections: 5,339 nodes, 12,650 edges | `scripts/phase2/graph-fingerprint.sql` equals `fp-graph-after.txt` of the same backup, before and after; `aictl graph-verify` passes |
| Answer model | `openai/gpt-6-luna`, reasoning low, Azure only, strict ZDR; query embeddings `openai/text-embedding-3-small` | eligibility check (no model call) |
| Context | 6,000 tokens in both arms; in G, graph facts take at most 1,500 tokens and 20 facts, chunks the rest | constants `DefaultContextTokens`, `GraphContextTokens`, `MaxGraphFacts` unchanged from `9180ca5` |
| Validation | citation validation v2 in both arms | every result records `validation_version: 2` |
| Depth | 2 (the default since D-101; not tuned) | recorded per result |
| Code | `feat/phase2-m3-evaluation` at the approved commit (harness changes only, §6); images rebuilt from it | `git rev-parse`, image IDs recorded |

Known, disclosed asymmetry: G's prompt is `answer_v2` plus one rule on citing graph facts. This is part of the GraphRAG method (D-101) and is not equalized.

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
- **Subgraph statistics:** reachable edges, truncated (more than 200 reachable), facts in context, fact tokens, cited edges; check that every cited edge is in the returned subgraph.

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
- **Proposed cap:** `AI_BUDGET_USD=1.860` on the worker (≈ $0.20 above the current ledger, about twice the high estimate, so per-call reservations never block a question). Expected ledger afterwards ≈ $1.73.
- Abort rule: stop if either arm exceeds $0.10, if any call is served by a provider other than Azure, or on any 429 storm (> 3 consecutive), and report before continuing.

## 6. Harness changes needed before the run (code only, mock-tested, no paid call)

`evalrun` currently decodes only the chunk retrieval, answer and usage of a job; it drops the `graph` block and `timings_ms`. Without the following, §4.3 and the server timings cannot be measured. None of them changes how answers are produced.

1. **Record G's graph context** in each result: matched entities (key, type, via), depth, reachable edges, truncated, facts in context with edge ID, evidence URL and chunk ID, fact tokens, cited edges; plus `timings_ms`, `prompt_version` and `validation_version`.
2. **Score** the §4.3 metrics and the in-context chunk share; the R/G ranked-hit identity check.
3. **`evalrun compare`:** per-question paired table (grades, G − R, retrieval and graph metrics) and the per-category table with the M1 B column read from the unchanged M1 files; p90 latency.
4. **Blinded grading sheets and agreement:** `evalrun grades -blind` writes one sheet with the 60 answers under seeded random labels (mode, config, prompt fields removed) and a separate key file; `evalrun agreement` computes exact agreement, a confusion table and weighted Cohen's kappa between two grade files.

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

Each step writes its log to the private run directory `RUN=../bgw-phase2-m3-eval-<date>/`. Steps A–D are free; **E needs the owner's authorization**; F–H follow after E.

**A. Preserve M1 (free).** `cd ../bgw-phase2-eval-20261207 && shasum -a 256 -c SHA256SUMS && shasum -a 256 -c SHA256SUMS.closure`; record `eval/RESULTS-M1.md` SHA-256.

**B. Harness (free).** Implement §6 with tests; `go vet ./...`; `go test -race ./...`; focused integration `go test -tags integration -p 1 ./internal/rag/... ./internal/eval/... ./cmd/evalrun/...` against the disposable `bgw-test-pg`/`bgw-test-redis`. Local commit(s); push and PR review per the usual approval.

**C. Pre-flight on the real stack (free, no model call).**

```bash
scripts/phase2/compose.sh stop-phase1
scripts/phase2/compose.sh check
scripts/phase2/compose.sh build api        # one image at a time (2 GB VM)
scripts/phase2/compose.sh build ai-worker
scripts/phase2/compose.sh build aictl
scripts/phase2/compose.sh up -d postgres redis api
```

Then, recorded in `$RUN`: questions SHA-256; corpus and graph fingerprints (`scripts/phase2/corpus-fingerprint.sql`, `graph-fingerprint.sql`) compared with the 2026-12-08 values; `compose.sh run --rm --no-deps aictl graph-verify`; chunk/vector counts for B; ledger and open reservations; `compose.sh run --rm --no-deps ai-worker key-status -need 0.20`; the strict-ZDR eligibility check of the three models (as in the smoke run, no model call); git SHA and image IDs.

**D. Mock rehearsal (free).** Covered by the step B integration test (mock provider, disposable database). No mock run against `bgw_p2` (it would mix mock rows into the real ledger and embedding cache).

**E. Paid run (owner authorization required).** Real provider only on the worker, per command:

```bash
AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD=1.860 scripts/phase2/compose.sh up -d ai-worker
```

Credentials from `.env.phase2` via the environment (never printed):

```bash
EVAL_API_USER="$API_VIEWER_USER" EVAL_API_PASSWORD="$API_VIEWER_PASSWORD" go run ./cmd/evalrun run -questions eval/questions.json -config B -mode rag -out "$RUN/results-R.jsonl" | tee "$RUN/run-R.txt"
```

```bash
EVAL_API_USER="$API_VIEWER_USER" EVAL_API_PASSWORD="$API_VIEWER_PASSWORD" go run ./cmd/evalrun run -questions eval/questions.json -config B -mode graph -out "$RUN/results-G.jsonl" | tee "$RUN/run-G.txt"
```

Both runs are resumable through `<results>.jobs` (an interruption never pays twice). Afterwards: `scripts/phase2/compose.sh stop ai-worker` and `scripts/phase2/compose.sh rm -f ai-worker`; ledger after; `ai_usage` rows of the run (all Azure, generation IDs, 0 open reservations); `key-status`; fingerprints and `graph-verify` again; `shasum -a 256 results-* > SHA256SUMS`; `.env.phase2` still in mock mode; Phase 2 stopped, `compose.sh start-phase1`.

**F. Automatic metrics (free).** `evalrun summarize` per arm (automatic columns) and `evalrun compare -r results-R.jsonl -g results-G.jsonl -m1 ../bgw-phase2-eval-20261207/results-B.jsonl -m1-grades .../grades-B.approved.csv`.

**G. Grading (free).** `evalrun grades -blind -seed <recorded> -results ... -out grades-blind.csv -key grades-key.csv`; AI-proposed grades; owner's blind hand-check of the 12 (§7); `evalrun agreement`; owner review and approval of all 60; unblinded approved sheets; `evalrun compare` with grades.

**H. Report (free).** `eval/RESULTS-M3.md` (snapshot, method, tables per §4, paired comparison, agreement, at least three examined failures, the multi-hop explanation if G does not win there, limitations); requirements P2-EV-2..4 (GraphRAG part) and P2-GR-7 updated only after the owner approves the grades; architecture decision record. Private package with SHA256SUMS. Commit and PR only with authorization.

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
2. Fixed inputs (§3) verified before and after: question hash, corpus and graph fingerprints equal, `graph-verify` passes, `validation_version: 2` in all 60 results.
3. 60/60 results recorded (30 per arm) with no unresolved errors; ranked chunk hits identical between arms or every difference explained.
4. Spending within the cap: ledger delta ≤ $0.20, 0 open reservations, all rows Azure with generation IDs, results' usage reconciles with the ledger.
5. All §4 metrics reported per category and overall for R and G, with M1 B labelled historical; chunk Recall@5 and graph-assisted evidence retrieval reported under separate names.
6. All 60 answers graded and owner-approved; the 12 pre-registered answers hand-graded blind by the owner; agreement (exact, kappa, confusion) reported; the §7 gate applied.
7. Paired comparison per category; if G does not win on multi-hop, an evidence-based explanation (P2-GR-7); at least three failures examined (P2-REP-1).
8. Harness changes tested (unit with fixtures, mock integration); `go vet` and `go test -race ./...` pass; CI green on the PR.
9. Privacy checks of §9 recorded; no tuning, no question, extraction or graph change.

## 12. Decisions

Preliminary owner decisions (2026-12-08):

- **Q2 — one run per arm:** decided (no repeat run; single-run non-determinism stays a disclosed limitation, §10).
- **Q3 — hand-check sample:** approved as pre-registered in §7 (Q01, Q11, Q18, Q24, Q25, Q27 × both arms = 12 answers).
- **Q4 — agreement gate:** approved as in §7 (exact agreement ≥ 10/12 and no 0-versus-1 disagreement, otherwise full owner review).

Pending:

- **Q1 — authorize the plan** including the harness changes (§6), the budget cap `AI_BUDGET_USD=1.860` (≈ $0.06–0.09 expected) and the paid step E. **Waits for the senior reviewer's approval of this plan;** no harness change is implemented and no paid call is made before it.
