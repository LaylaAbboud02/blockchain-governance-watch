# Controlled model pilot

Status: **EXECUTED 2026-12-06** under the owner's authorization (D-92). Embeddings and answers met their acceptance criteria only in part, and extraction did not meet its criteria (§5). Full indexing, production graph extraction, final evaluation runs and Milestone 2 each need a separate approval.

The private evidence (it contains corpus text) is in `../bgw-phase2-pilot-20261206/`:
- `corpus-pilot/PILOT-REPORT.md` and its review package;
- `PROBE-RUNS.md` for the synthetic probes;
- `final/` for the frozen extraction gold set.

Public metadata snapshots are in `../bgw-phase2-model-research-20261206/`.

## 1. Authorized scope

| Item | Value |
|---|---|
| Models | `openai/text-embedding-3-small` (1536 dimensions); `openai/gpt-6-luna`, reasoning `none` for extraction and `low` for answers. No model fallback. |
| Routing (every request) | `provider.only: ["azure"]`, `allow_fallbacks: false`, `zdr: true`, `data_collection: "deny"`, `require_parameters: true`, `max_price` at the list price. A response from any other provider or model is rejected (`ai.SameModel`: the exact ID, the same without the vendor prefix, or a dated snapshot). |
| Account (owner-confirmed 2026-12-06) | ZDR enforced as "ZDR only" for all model groups; training, provisional providers and private logging off; automatic top-up off; dedicated key with a $1 limit, stored only in `.env.phase2` and passed only to the ai-worker. |
| Spending | $1 cumulative for both the application ledger and the key, including the synthetic probes; $0.10 indexing allowance. |
| Inputs | Embedding sample (`aictl index -limit 20 -sample`, configurations A and B). The 6 source documents of DEV01–DEV07, indexed as a separate addition. 8 development questions × A/B. The frozen 43-chunk extraction gold set. |

The persistent configuration stays in mock mode. Real-provider settings are set per command only:
- `AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD=1` on `compose.sh up ai-worker` and on `aictl … -execute`;
- `aictl` itself never receives the key.

## 2. Privacy and spending controls (implemented and tested)

- **Strict routing** as in §1.
- **Chat parameters:** each model sends only the parameters its endpoint accepts. GPT-6 Luna on Azure gets `max_completion_tokens` and no `temperature`; tests pin the exact request bodies.
- **Eligibility before every paid run:** `aiworker probe -execute`, `aictl index -execute` and `aictl extract-run -execute` first re-check OpenRouter's public ZDR list and fail closed. The check covers the Azure endpoint, `safety_retention: false`, status, price under the cap and accepted parameters.
- **Budget ledger:**
  - every call reserves its estimated cost first;
  - calls settle at the reported cost; an unpriced call settles at no less than its list-price cost;
  - a response that is billed and then rejected by the application keeps its usage, cost and routing evidence.
- **Input hygiene:** e-mail addresses are redacted from all model input, and only stored block text is sent.
- **Key and evaluation isolation:**
  - the key is required only where a model client is built (the ai-worker);
  - `.env.phase2` is mode 600 and Git-ignored;
  - the frozen evaluation set never reaches a prompt (`eval.TestOnlyTheQuestionTextReachesTheApplication`).
- **Endpoint status (re-checked 2026-12-06):** both Azure endpoints are strict ZDR at $0.02 and $0.10/$0.50 per million tokens. Microsoft ends Modified Abuse Monitoring only for models made available on or after 2026-11-01, with at least 30 days' notice; both of our models predate that. Gemini 3.1 Flash-Lite is no longer a strict-ZDR alternative (Google Safety Retention since 2026-10-18).

## 3. Synthetic endpoint verification ([synthetic-endpoint-check.md](synthetic-endpoint-check.md))

- **Run 1 (53c1ed9): FAIL**, stopped without retry. Two application bugs:
  - the embeddings response named the model without its vendor prefix;
  - the probe checked cost against OpenRouter's normalized token counts.

  Both GPT-6 Luna requests were served by Azure.
- **Run 2 (a8bbf0e, the single authorized re-run): PASS**, 25/25 checks. All three invented requests were served by Azure with one attempt each, as the generation records show. Each cost equals the list price on native tokens: $0.00000064, $0.0001446 and $0.0000729.

## 4. Pilot results (2026-12-06)

### Embeddings

| | Approved sample (60 documents, A and B) | Development sources (6 documents, A and B) | Total |
|---|---:|---:|---:|
| Chunks | 2,272 | 134 | 2,406 |
| Vectors (distinct texts) | 2,019 | 102 | 2,121 |
| Requests | 114 | 12 | 126 |
| Native input tokens | 884,971 | 42,850 | 927,821 |
| Cost (reported) | $0.017702 | $0.000859 | $0.018561 |

- **Vectors:** all chunks have a vector; all vectors have 1536 finite values; L2 norms 0.9994–1.0007.
- **Cache reuse:** 11% of the sample's chunks reused a vector shared by both configurations.
- **Calibration:** native / estimated tokens = 1.023.
- **Throughput and latency:** 120 sample jobs in 108 s (concurrency 2, about 63 requests per minute, no 429); request latency p50 1.45 s, p95 3.65 s.
- **Reliability:** no retry and no failure.

### Development questions (actual API, `evalrun`)

| | A | B |
|---|---|---|
| Recall@5 (7 answerable) | 6/7 | 7/7 |
| Correct answers (of 8) | 6 | 4 |
| Semantic errors | none | 1 incomplete answer, 1 misattribution of a forum quotation |
| False refusals | 2 (one retrieval miss, one over-refusal) | 2 (the same) |

**In both configurations:**
- no invented URLs or citations, unsupported claims or removed citations;
- correct refusal of the unanswerable question;
- 16 answers for $0.006684; average job time 2.5 s.

### Extraction (frozen 43 chunks, prompt `extract_v1`)

**Metrics on required edges:**
- schema-valid outputs: 42 of 43 (one output was truncated at the 800-token cap);
- precision 0.78 (36 of 46); recall 0.35 (36 of 102);
- TARGETS 12 found, 3 false (stages that were not stated); DISCUSSES 19 of 72; SPECIFIES 0 of 7.

**Other results:**
- **Optional edges:** 2 of 26 matched, reported separately.
- **Negatives:** all 13 negative chunks returned nothing.
- **Attribution:** no relationship came from quoted text.
- **Cost:** 43 billed calls, $0.007641, about 1,075 input and 109 output tokens per call.
- **Rate limit:** OpenRouter's new-account limit is 20 requests per minute for GPT-6 Luna. It caused 38 unbilled HTTP 429 attempts; 7 jobs were resubmitted after the `extract-run` fix (f01333a), and all 43 then succeeded.

**Total pilot spend:** about $0.0333 as reported by the provider, including the synthetic probes. The application ledger shows $0.0529 because it conservatively keeps estimates for the unbilled 429 attempts.

## 5. Acceptance criteria and assessment

| Area | Criterion | Result |
|---|---|---|
| Embeddings | 1536 finite values; usage and cost reported; served by Azure; token estimate calibrated; Recall@5 for both configurations | **Met.** Azure routing is enforced on every request and was shown per endpoint by the probe; per-request generation IDs are not yet stored for corpus calls. |
| Extraction | ≥ 99% schema-valid; ≥ 85% precision as raw counts; recall examined; 100% of supporting spans found; stages and attribution checked by hand | **Not met**: 97.7% schema-valid, 78% precision, 35% recall. Spans: 100% for accepted edges (1 of 50 proposed rejected). Stages: 3 errors. Attribution: no errors. |
| Answers | correctness, citation support, synthesis and refusals; no invented URLs or citations | **Partly met.** No invented citations and correct refusals, but 1 misattribution, 1 incomplete answer and 4 false refusals in 16 answers. |

The 30-question evaluation set was not used for the pilot, for prompts or for tuning.

## 6. Recommendations and readiness

1. **Full embedding indexing: ready**, pending approval. Estimated cost about $0.15; embeddings hit no rate limit.
2. **Before full indexing:**
   - store each call's generation ID and reported provider in the ledger, for per-request provider audits;
   - release reservations of HTTP 429 attempts (not billed);
   - pace requests per model.
3. **Graph extraction: not ready.** Before it:
   - revise the prompt: SUPERSEDES direction; DISCUSSES alongside TARGETS (or derive DISCUSSES deterministically, an architecture decision); non-stage examples (deferral, aim, intent); SPECIFIES and Concept guidance; DISCUSSES from quotations;
   - raise the output cap and handle `finish_reason: length`;
   - measure prompt v2 on a fresh held-out sample, not on the frozen gold set;
   - plan for the rate limit: at 20 requests per minute, configuration A (14,406 calls) would take about 12 hours and B (9,642) about 8, unless OpenRouter raises the account limit.
4. **Answers:**
   - mark forum quotations explicitly in the answer evidence;
   - allow supported partial answers;
   - improve chunk-level retrieval of transcript passages and of metadata for multi-source questions.

## 6a. Pilot fixes and authorized runs (2026-12-07, D-98)

The fixes recommended in §6 (except extraction, deferred to Milestone 2) were implemented, tested and CI-green (head 367e289) before any paid call. Then, as authorized by the owner:

- **Development questions** (8 × A/B, same pilot index): correct A 6/8 (was 6/8), B 6/8 (was 4/8); Recall@5 7/7 in both (A was 6/7). DEV04 B is now complete; the DEV06 B misattribution is gone (quoted text attributed to the quoted user); DEV07 is a supported partial answer naming the missing BIP 173 status (was an over-refusal); DEV08 still refused; DEV05 is still a retrieval miss. 0 unverified excerpts. Cost $0.010926 (18 calls).
- **Full embedding** (both configurations, pilot vectors reused): 1,604 of 1,608 jobs succeeded, $0.146258 (allowance $0.25), 7,223,006 native tokens (estimate ratio 1.065). Vectors: A 15,218 of 15,276 chunks, B 10,464 of 10,512. The 4 failures are two BitcoinTalk topics (5574940, 5572446) in each configuration whose chunk exceeds the model's 8,192-token input limit although its estimate is below it; neither is an evaluation source. No 429s.
- **Comparative evaluation** (frozen 30 questions × A/B): all 60 answered; Recall@5 73% in both; refusal accuracy 75% in both; $0.055897 (100 calls). Correctness awaits the owner's manual grading; results are private and were not used for any change.
- **Ledger:** cumulative $0.266015, no open reservation; every served call since migration 12 records its generation ID and Azure as the serving provider.
- **M1 closure (D-99):** graded results, configuration B selection and failure cases are in [eval/RESULTS-M1.md](../../eval/RESULTS-M1.md). The two failed topics were repaired after the snapshot with bounded embedding inputs (4 jobs, 4 requests, $0.001217); all 25,788 current chunks have vectors. Cumulative ledger $0.267232.

## 7. Measurements without real calls (2026-12-05, mock provider)

**Full corpus, chunker version 2:**

| Config | Chunks | Chunk tokens | Of which metadata chunks |
|---|---:|---:|---:|
| A | 15,276 | 4,553,846 | 870 (72,162 tokens) |
| B | 10,512 | 4,460,680 | 870 (72,162 tokens) |

- **Distinct embedding texts:** 19,197 (7,315,597 tokens), because both configurations share identical texts.
- **Estimated full embedding cost:** $0.15 at $0.02 per million tokens; ×1.023 measured calibration.
- **Mock full indexing:** 1,740 jobs in 83 s with no failure; a rerun finds nothing to do.
- **Spans:** every span of every chunk was verified against the stored source.

## 8. Projected extraction budget (Milestone 2)

These projections use the pilot's measured averages: about 1,075 input and 109 output tokens per call on chunks of at most 450 tokens, at $0.10/$0.50 per million tokens. Longer chunks raise the input cost.

| | Config A | Config B |
|---|---:|---:|
| Content chunks (LLM calls) | 14,406 | 9,642 |
| Estimated cost at the pilot's averages | ≈ $2.3 | ≈ $1.6 |
| With the full chunk length (average 311 / 455 tokens plus about 640 of instructions) | ≈ $2.2 | ≈ $1.6 |
| Time at 20 requests per minute | ≈ 12 h | ≈ 8 h |

**Deterministic, with no model call:**
- BIP preamble fields;
- Forkcast call metadata and speakers;
- BitcoinTalk topics, starters, posters and dates.

**Whole Phase 2 within the $10 budget:**
- embeddings ≈ $0.15;
- extraction ≈ $1.6–2.3;
- evaluation answers ≈ $0.15.

## 9. M2 Batch A: extract_v2 regression and revised projection (2026-12-07, D-100)

Authorized by the owner: one `extract_v2` run on the frozen 43-chunk gold set (at most $0.10 more, within the cumulative $1). It is a **regression test**, not validation: the prompt was revised after reading the pilot's failures on these chunks. Gold set and `extract_v1` results unchanged.

| Run | Precision | Recall | Schema-valid |
|---|---:|---:|---:|
| `extract_v1` (pilot, rescored with this build: identical) | 0.78 (36/46) | 0.35 (36/102) | 42/43 |
| deterministic numbered mentions only | 1.00 (32/32) | 0.31 (32/102) | — |
| `extract_v2` model only | 0.62 (82/133) | 0.80 (82/102) | 42/43 |
| `extract_v2` + mentions (combined, as in production) | 0.62 (83/134) | 0.81 (83/102) | 42/43 |

- **Improved:** SUPERSEDES 3/3 with correct direction; SPECIFIES 4/7 (was 0); TARGETS 11/12, 1 false stage (was 3); DISCUSSES 61/72 (was 19); optional edges 9/26 matched.
- **New failure:** concept over-generation. 33 of the 51 false positives are DISCUSSES → Concept (5 more are SPECIFIES); 7 are devnet or testnet names returned as Upgrades.
- **Truncation:** one genuine-negative BIP chunk ran away to the 2,000-token cap; it was recorded as truncated and gave no edges. 5 of 43 responses exceeded the old 800-token cap.
- **Cost:** $0.008433, 43 calls, 70,715 input and 11,963 output tokens, all served by Azure with generation IDs; no 429s. Ledger $0.275665.

**Revised production projection (dry run, configuration B, `extract_v2`):** 870 versions, 9,638 content chunks, ≈ 16.4 M estimated input tokens (× 1.08 measured native ratio) and 278 output tokens per call: **≈ $3.1** and **≈ 8.9 h** at 18 requests per minute. This is about twice the M1 projection (longer prompt and more edges per chunk) and exceeds the OpenRouter key's $1 limit.

Quality is to be measured on the fresh validation sample (44 configuration-B chunks, disjoint from the pilot pool, the samples, the development and the evaluation sources), after the owner's review and annotation.

## 10. M2 Batch B: extract_v3 regression and validation (2026-12-07, D-101)

Authorized by the owner after green local tests and CI on the frozen extract_v3 (commit 4333c25, prompt SHA-256 d50bb974…): one regression run on the frozen 43-chunk sample and one validation run on the fresh 44-chunk sample (owner-corrected gold, frozen beforehand, SHA-256 7d074d18…9ab6: 109 required and 47 optional edges, 18 chunks without required edges). Strict ZDR, Azure only, 18 requests per minute; at most $0.10 more, enforced by the ledger. extract_v3 was designed from the regression failures only and was not changed after either run.

| Run | Precision | Recall | Schema-valid | Truncated | Evidence verbatim |
|---|---:|---:|---:|---:|---:|
| Regression, `extract_v2` + mentions (§9) | 0.62 (83/134) | 0.81 (83/102) | 42/43 | 1 | — |
| Regression, `extract_v3` model only | 0.83 (76/92) | 0.75 (76/102) | 43/43 | 0 | 98/98 |
| Regression, `extract_v3` + mentions | 0.83 (78/94) | 0.76 (78/102) | 43/43 | 0 | 100/100 |
| **Validation, `extract_v3` + mentions** | **0.70 (64/92)** | **0.59 (64/109)** | **44/44** | **0** | **102/102** |

Validation per edge type (TP/FP/FN): DISCUSSES 51/18/27, SPECIFIES 10/4/3, REFERENCES 2/0/11, DEPENDS_ON 1/6/1, TARGETS 0/0/3, SUPERSEDES none expected. Optional edges matched 10 of 47 (DISCUSSES 9/43, SPECIFIES 1/4). Mentions added nothing on this sample (the model returned every numbered mention). Rejected by the validator: 4 of 106 proposed edges (one TARGETS without the upgrade in its evidence, one self-edge, one parenthetical concept, one numberless proposal).

**The targets (precision ≥ 0.85, schema validity ≥ 99%, valid evidence 100%) are met for schema validity and evidence, not for precision; recall fell.** Failure classes on the validation sample (recorded, not tuned):
- *DEPENDS_ON vs REFERENCES* (6 FP + 6 FN, VB09, VB16): the model types "deploys BIP 141/143/147" and "as required by BIP65" as dependencies; the owner's annotation is REFERENCES. Without this one disagreement precision would be 0.74.
- *Under-emitted citations* in specification text: REFERENCES 2 of 13 (VB06, VB07, VB16).
- *TARGETS 0 of 3*: VB02's summary line "DFI FOCIL (EIP-7805) for Glamsterdam; CFI for Hegota" became DISCUSSES only; v3's stricter stage wording made the model more conservative.
- *Concepts*: 16 FP (proposal nicknames such as ePBS, BPO, quick slots taken as concepts; descriptive names) and 17 FN; upgrades missed 8 times (Heze, I-Star, Jstar, Amsterdam, Hegota).
- VB17 "gas repricing" (required) is reachable only with longer evidence than its 3-word heading (v3's 6-word rule).

What v3 fixed on both samples: no devnet or testnet Upgrade and no malformed proposal identity among the 200 accepted edges (the timestamp-joined `EIP-80451:12:44` in VB02 gave no proposal; `EIP-8045` came from its correctly written mention); no truncation (largest response 1,477 output tokens).

**Cost:** regression $0.006423 (93,290 input, 7,363 output tokens), validation $0.008320 (108,060 / 8,314); 87 calls, all served by Azure, no 429s. Ledger $0.275665 → **$0.290415**; remaining under the $1 key limit ≈ $0.71.

**Production projection (dry run, configuration B, `extract_v3`):** 870 versions, 9,638 calls, ≈ 21.6 M estimated input tokens (the prompt is longer), 180 output tokens per call (v3's measured mean): **≈ $3.0** (≈ $3.2 with the measured native-token ratio), **≈ 8.9 h** at 18 requests per minute; ledger reservations up to $12.34. Still above the key's remaining budget: an owner decision.

## 11. M2 production graph population (2026-12-07, D-102)

The owner accepted extract_v3 **with documented limitations**: the independent precision target was not met. Production uses the conservative policy `graph_policy_v1` ([production-graph-policy.md](production-graph-policy.md)), and the quality gate is **not** claimed to have passed. The budget is $4.50 cumulative (application ledger) under a $5 key limit, with strict-ZDR Azure, 18 RPM and unchanged reservations.

**Retrospective effect of the policy on the existing outputs (not validation; the validation results were already seen):**

| Sample (extract_v3 + mentions) | Before policy | With graph_policy_v1 | Dropped |
|---|---|---|---|
| Regression, 43 chunks | P 0.83 (78/94), R 0.76 | P 0.84 (76/90), R 0.75 | 3 model DEPENDS_ON, 1 nickname concept |
| Validation, 44 chunks | P 0.70 (64/92), R 0.59 | P 0.77 (63/82), R 0.58 | 7 model DEPENDS_ON, 3 nickname concepts |

Production adds the BIP `Requires` dependencies deterministically. The samples score model and mention edges only, so their DEPENDS_ON recall shows 0/2.

**Steps and checks:**
1. Backup `../bgw-phase2-backups/phase2-db-20261207c/bgw_p2-before-production-graph.dump` (185 MB, SHA-256 d7c824fa…). Restored into a disposable `bgw_p2_restore_test`: identical corpus fingerprint; database dropped afterwards.
2. Deterministic pass over all 870 current versions, no calls: 6,172 structured and 1,562 mention edges, 7,734 evidence rows; 2,278 nodes and 6,668 edges. The verification gate stopped two earlier attempts before any paid call, on two integrity defects that are now fixed: mention evidence split a no-break space, and 5-digit mistranscribed proposal numbers produced identities.
3. Key limit $5 with $4.73 remaining; account credits sufficient.
4. Initial bounded batch: 33 BIP versions and 152 calls, $0.021334. It was interrupted mid-batch by TERM and resumed: the interrupted jobs requeued, 2 responses were reused from the cache, and the one call caught before sending was released as `not_sent`. Verification passed: 152/152 served by Azure with generation IDs, 0 inputs paid twice, 0 truncated, 0 schema-invalid, 0 failed jobs, no obsolete evidence, every span equal to its supporting text. All 7,734 deterministic evidence rows were kept after enrichment, and the corpus fingerprint is unchanged. Policy drops: 18 model DEPENDS_ON.
5. Continuous unattended run from batch 2 ($0.60 worst-case bound per batch; `../bgw-phase2-production-20261207/`: `run.log`, `STATUS`, `checkpoint`, `batches/NNN-{key,plan,submit,verify}.txt`, `failures.log`).

**Projection from measured cost:** $0.00014 per call, so ≈ $1.35 for the 9,638 calls (the dry-run estimate of ≈ $3.0 overstates input tokens), ≈ 8.9 h at 18 RPM.

**Stop after batch 2 and resolution (2026-12-07 13:02 UTC).** The runner stopped itself because 2 of 615 settled calls had no provider and no generation ID. Both were requests sent at 12:38 that failed together with a retryable error and no response: 0 tokens, no `served_by`. The ledger kept their estimates ($0.0027 in total, D-98), and both jobs succeeded on retry. Requests carry the Azure-only, no-fallback, ZDR routing, and no call was served by any other provider. The check conflated unanswered calls with non-Azure service, so it was split (08c9ef2, CI green): any non-Azure provider, or an answered call without a generation ID, still stops the run; unanswered calls stop it only above 2% (at least 3). Re-verified: 613/613 answered calls served by Azure with generation IDs, 2 unanswered (0.3%), all other checks passed. The worker log of that failure was lost when the container was removed; the runner now saves worker logs first. Resumed from batch 3.

**Stop after batch 3 and resolution (13:47 UTC).** A local network outage between 13:34 and 13:38 UTC left 17 calls without a response: 11 DNS failures (never sent), 4 unexpected EOFs and 1 timeout. All jobs succeeded on retry. Unanswered calls stood at 19 of 1,091 (1.7%, below the 2% stop), but the double-payment check also counted them as paid and uncached. It now compares only answered calls with cached responses (11a1139, CI green). Re-verified: 1,072 answered calls, all Azure with generation IDs, all cached. The ledger keeps the 19 unanswered calls at their estimates, about $0.02 overstated since the DNS failures were never sent. Resumed from batch 4. Ledger after batch 3: $0.493786; 180 of 870 versions enriched.

**Finished (2026-12-07 22:29 UTC).** Batches 4–22 ran without a stop; batch 23's plan was empty, so the runner wrote `FINISHED` and removed the real-provider worker. 870/870 versions enriched, ledger $1.648485 (production $1.358070, close to the $1.35 projection), ≈ 9 h 41 min of running. Independent closure checks, final statistics, the restore-verified backup and the real-data GraphRAG smoke test: [production-results.md](production-results.md).
