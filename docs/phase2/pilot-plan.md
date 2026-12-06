# Controlled model pilot — plan and authorization request

Status: **PREPARED, NOT AUTHORIZED.** No real model call has been made and no corpus content has been sent anywhere. Nothing below runs until the project owner authorizes it explicitly (D-92).

## 0. Batch C readiness (2026-12-05)

Ready, all tested with the mock provider (CI green on `feat/phase2-m1-rag`): strict-routing client, budget ledger, AI jobs, chunking (version 2), indexing with exactly-once embedding claims, hybrid retrieval, cited answers, API with SSE, Ask page, evaluation runner.

**Authorization requested for the pilot (no call before it):**

| Item | Proposal |
|---|---|
| Models | `openai/text-embedding-3-small` (1536 dimensions); `openai/gpt-6-luna` (extraction: reasoning `none`; answers: reasoning `low`) |
| Routing | every request: `provider.only: ["azure"]`, `allow_fallbacks: false`, `zdr: true`, `data_collection: "deny"`, `require_parameters: true`, `max_price` = list price; no model fallback list; any other provider or model in a response is rejected |
| Account (owner) | §2 checklist: ZDR enforced for OpenAI and other models with "ZDR only"; no training (paid and free); input/output logging off; OpenRouter use of inputs off; dedicated key with a **$1 credit limit**; key only in `.env.phase2` |
| Application limit | `AI_BUDGET_USD=1` for the pilot; `aictl index -execute -max-usd 0.10` for the embedding sample |
| Inputs | (1) synthetic endpoint verification, no corpus ([synthetic-endpoint-check.md](synthetic-endpoint-check.md): `aiworker probe`, 3 invented requests, ≤ $0.01); (2) embedding sample `aictl index -limit 20 -sample` on both configurations: 120 document×configuration pairs, 2,272 chunks, 0.91M estimated tokens, at most ≈ $0.02; (3) 8 development questions (`dev-questions.draft.json`; owner-verified 2026-12-06 without revisions; independent of the frozen evaluation set's 69 document versions, rechecked 2026-12-06) in both configurations: 16 answers; (4) extraction pilot: 40 chunks per configuration from the embedded sample, stratified by provenance, with hand-prepared expected entities and edges |
| Persistent database | the pilot runs on the isolated Phase 2 database, which needs migrations 8 to 11 applied: **approval needed** (rehearsed on the restored backup; dumps stay restorable) |
| Expected spend | ≈ $0.15; hard limits $1 (key) and $1 (application) |

**Extraction pilot harness: built (mock-tested).** `aictl extract-sample` / `extract-run` / `extract-score`; prompt `internal/extract/prompts/extract_v1.md`; strict schema; per-edge validation against the ontology and the stored chunk; scoring with raw counts. **Gold set: FROZEN 2026-12-06.** The project owner, with the senior reviewer, approved all five annotation groups (specification, replacement, governance decisions, entity resolution, forum attribution); final corrections applied. `extraction-sample.final.json` (private, outside Git: `../bgw-phase2-pilot-20261206/final/`), SHA-256 `5298d4c9fc7979d7c42acfd094dea353045ce48dae7292c004df5bf3f9ae4903`, scored against prompt `extract_v1`, annotation rules v2.1 ([extraction-annotation-rules.md](extraction-annotation-rules.md)): 43 chunks (22 configuration A, 21 B; BIP text 15, Forkcast summaries 8 and transcripts 8, forum 12 of which 7 positive; 13 genuine negatives); 102 required expected edges (DISCUSSES 72, TARGETS 12, SPECIFIES 7, REFERENCES 6, SUPERSEDES 3, DEPENDS_ON 2) and 26 optional ones, excluded from precision and recall and reported separately. `aictl extract-check -exclude eval/questions.json,docs/phase2/dev-questions.draft.json`: no problems on the scratch copy and on bgw_p2; no overlap with evaluation or development sources. **Limitation:** governance-stage coverage is thin: the 12 TARGETS come from 3 chunks (8 `proposed` from one summary, 3 `declined`, 1 `considered`; no `scheduled`, `activated` or headliner), so the pilot detects gross stage errors but cannot estimate stage accuracy. The draft (2026-12-05, 40 chunks, 77 edges) and r2 (2026-12-06) are kept unchanged. Mock run: 40 of 40 jobs, 40 schema-valid, recall 0 of 77 for an all-empty answer (empty output cannot pass). Measured input: about 895 tokens per call (about 640 of instructions and schema), so the 40 calls cost at most $0.02.

**Free models for a connectivity test (checked 2026-12-05):** the only free strict-ZDR endpoints are rerankers, image models, a tool-call router and Perplexity "decider" models; none offers chat with structured outputs or embeddings, and none is on Azure. They could show only that the key works, not that our routes are strict ZDR, so they are not proposed. The intended endpoints are unchanged: Azure, `safety_retention: false`, for both models. A synthetic test of the intended models costs under $0.001 but needs a small credit purchase.

## 1. Models and endpoints (verified on OpenRouter's public API, 2026-12-05; re-verify immediately before the pilot)

| Operation | Model ID | Strict-ZDR endpoint | Price (USD per 1M tokens) | Notes |
|---|---|---|---|---|
| Embeddings | `openai/text-embedding-3-small` | Azure (`safety_retention: false`) | 0.02 input | 1536 dimensions; no retirement date listed |
| Extraction | `openai/gpt-6-luna` | Azure (`safety_retention: false`) | 0.10 / 0.50 | reasoning `none` supported; structured outputs on the Azure endpoint |
| Answers | `openai/gpt-6-luna` | Azure | 0.10 / 0.50 | reasoning `low` |
| Embedding alternative | `openai/text-embedding-3-large` | Azure (`safety_retention: false`) | 0.13 input | needs `dimensions` (reduced); `OPENROUTER` client sends it only with `RequestDimensions` |

The OpenAI first-party endpoints (including flex) are Safety Retention and are excluded. Evidence: `../bgw-phase2-model-research-20261205/openrouter-snapshot/` (models, ZDR list, endpoints, docs).

## 2. Privacy and spending controls

Application (implemented, tested locally): every request sends `provider.only: ["azure"]`, `allow_fallbacks: false`, `zdr: true`, `data_collection: "deny"`, `require_parameters: true` and `max_price`; no model fallback list; a response from another provider or model is rejected (`policy` error, never retried); e-mail addresses are redacted from all model input; only stored block text is sent, never raw HTML; the budget ledger reserves every call's estimated cost before it runs; `AI_PROVIDER=openrouter` needs `AI_EXTERNAL_CALLS=authorized`; `aictl index -execute` with a real provider needs `-max-usd`.

**Endpoint re-check 2026-12-06 (public metadata only; private snapshot `../bgw-phase2-model-research-20261206/`).** Both Azure endpoints (text-embedding-3-small, GPT-6 Luna) are still strict ZDR (`safety_retention: false`), with unchanged prices ($0.02; $0.10/$0.50). Microsoft ends Modified Abuse Monitoring only for models made available on or after 2026-11-01, from an unannounced date with at least 30 days' notice; both models predate it. Gemini 3.1 Flash-Lite is no longer a strict-ZDR alternative (Google Safety Retention since 2026-10-18). Before the pilot: the Azure GPT-6 Luna endpoint lists neither `temperature` nor `max_tokens` (it lists `max_completion_tokens`), so requests that send them with `require_parameters: true` may find no endpoint; the synthetic routing check must cover the exact request shapes, and the ZDR list is re-fetched before every paid run. OpenRouter documents that provider routing applies to embeddings as to chat. **Since then:** chat requests send only the parameters the model accepts (GPT-6 Luna: `max_completion_tokens`, no `temperature`; other models must state theirs: `AI_*_TOKEN_PARAM`, `AI_*_TEMPERATURE`), with tests pinning the exact request bodies; every paid run (`aiworker probe -execute`, `aictl index -execute`, `aictl extract-run -execute`) first re-checks the public ZDR list (strict ZDR, up, price under the cap, parameters accepted) and fails closed.

**Synthetic probe, run 1 (2026-12-06 18:18 UTC, authorized, $0.000164): FAIL, stopped without retry.** Both GPT-6 Luna requests were served by Azure (one attempt each), with strict routing accepted, valid structured output and costs equal to the list price on native tokens: extraction 831/12 tokens, $0.0000891; answer 529/40 tokens, $0.0000729. The embedding request was accepted by the routing, but the application rejected the response, whose model field was `text-embedding-3-small` without a prefix. The probe's own cost check compared against OpenRouter's normalized token counts. Both are fixed (strict `ai.SameModel`; native-token checks; billed-but-rejected responses keep usage and evidence; evidence JSON), with regression tests replaying that run. Evidence (private): `../bgw-phase2-pilot-20261206/probe-run-20261206/RESULT.md`. The owner authorized one further run after CI.

**Synthetic probe, run 2 (2026-12-06 18:52 UTC, a8bbf0e, the single authorized re-run): PASS, 25/25 checks.** All three requests were served by Azure with one attempt each (generation records), strict ZDR routing was accepted, and the outputs were valid. Embedding: 2 × 1536 dimensions, 32 native tokens, $0.00000064. Extraction: 831/123 native tokens, $0.0001446. Answer: 529/40, $0.0000729. Each cost equals the list price on native tokens and the reported cost. Run 2 cost $0.00021814; the ledger total after both runs is $0.000383. Evidence (private): `../bgw-phase2-pilot-20261206/PROBE-RUNS.md`.

Account (to be done by the project owner in the OpenRouter settings, then confirmed):

- [ ] Privacy: enforce ZDR for **OpenAI** and **All other models**, with **ZDR only** (Safety Retention excluded).
- [ ] Privacy: no training on paid or free models; "OpenRouter use of inputs/outputs" off.
- [ ] Observability: private input/output logging **off**.
- [ ] A dedicated API key with a **credit limit of $1** for the pilot (later raised for full indexing within $10), and a workspace budget if available.
- [ ] The key stored only in `.env.phase2` (Git-ignored, mode 600), passed only to `ai-worker`.

**Strict-ZDR verification before any corpus content (all three are required; a synthetic request alone is not evidence):**

1. *Endpoint policy:* re-read OpenRouter's ZDR endpoint list and model endpoints on the day of the pilot: the exact model IDs, the Azure endpoints with `safety_retention: false`, prices, retirement dates and supported parameters (structured outputs and reasoning for GPT-6 Luna; `dimensions` only if text-embedding-3-large is used). Save the responses with the pilot evidence.
2. *Account enforcement:* the project owner confirms the account and key settings above (ZDR enforced, "ZDR only", no training, no logging, key limit), with screenshots kept privately.
3. *Observed routing:* synthetic, non-corpus requests to each endpoint (one embedding, one structured chat) whose responses report the Azure provider and the requested model, and whose generation records in the OpenRouter activity log show the same provider. OpenRouter documents the `provider` object for chat, responses and messages but not explicitly for `/embeddings`: if routing cannot be shown for embeddings by the request itself **and** by the account-level enforcement, stop and report; no corpus text is sent.

## 3. Input data and sample sizes

| Part | Input | Size | Estimated cost |
|---|---|---|---|
| Endpoint check | 2 synthetic sentences (no corpus) | 2 requests | < $0.0001 |
| Embeddings | `aictl index -limit 20 -sample` (20 latest documents per site, URL-hash spread, both configurations) | 120 document×config pairs, 2,176 chunks, ≈ 0.86M estimated tokens (fewer after cache sharing) | ≤ $0.02 |
| Extraction | 30–60 chunks per configuration chosen from the embedded sample: BIP metadata and specification text, Forkcast decisions and transcript, BitcoinTalk quotations, and chunks with no relations; expected entities and edges prepared by hand first | ≤ 120 calls, ≈ 2,500 input and ≤ 600 output tokens each | ≈ $0.07 |
| Answers | 6–10 development questions written separately from the 30 evaluation questions (no paraphrases, mostly different documents) | ≤ 20 calls, ≈ 8k input tokens each | ≈ $0.03 |

**Maximum pilot expenditure: $1.00** (key limit $1, `AI_BUDGET_USD=1`); expected total about $0.15.

## 4. Throughput

Mock run on the full corpus (local, no network): see §6. Real throughput depends on Azure's limits through OpenRouter; the pilot starts with `AI_INDEX_CONCURRENCY=2`, batches of 64 inputs, and records latency and any 429 responses (honouring `Retry-After`).

## 5. Acceptance criteria

- **Embeddings:** every vector has 1536 finite values; usage and cost reported; responses served by Azure; token estimate calibrated against reported tokens (safeguard 6); Recall@5 on the development questions reported for both configurations.
- **Extraction:** ≥ 99% schema-valid outputs and ≥ 85% edge precision, reported as raw counts; recall and omissions examined so empty outputs cannot pass; 100% of supporting spans found in the stored source; governance stages and attribution checked by hand.
- **Answers:** correctness, citation support, multi-source and multi-hop synthesis and refusals on the development questions; no invented URLs or citations.

The 30-question evaluation set is never used for model selection or prompt tuning.

## 6. Measurements without real calls (2026-12-05)

Restored Phase 1 backup (schema migrated to version 10) in a disposable `_test` database; mock provider; no network.

Dry run, `aictl index` (both configurations; token counts are estimates):

| Config | Site | Documents | Chunks | Chunk tokens | Largest chunk |
|---|---|---:|---:|---:|---:|
| A | bips | 217 | 2,617 | 831,038 | 3,644 |
| A | bitcointalk | 535 | 7,951 | 2,078,661 | 5,582 |
| A | forkcast | 118 | 4,337 | 1,484,954 | 614 |
| B | bips | 217 | 1,519 | 810,407 | 3,644 |
| B | bitcointalk | 535 | 6,604 | 2,039,285 | 5,582 |
| B | forkcast | 118 | 2,186 | 1,449,900 | 1,211 |
| **Total** | | **1,740 pairs (870 documents)** | **25,214** | **8,694,245** | |

Distinct embedding inputs: 19,197 (7,315,597 tokens), because identical texts (metadata chunks, short forum posts) are shared by both configurations. Estimated full embedding cost: **$0.15** at $0.02 per million tokens (≈ $0.18 with the 25% reservation headroom). Flags: forced_split 289, oversized_atomic 126, header_repeated 12, prefix_repeated 586, unembeddable 0. Provenance: transcript_machine 5,923, forum_post 12,977, forum_quote 508, spec_text 3,702, editorial_ai 364, structured_metadata 1,740. Every span of every chunk verified against the stored source (`internal/chunk` corpus check).

Mock indexing run (`aictl index -execute`, one local ai-worker, index concurrency 4): 1,740 jobs succeeded in 83 s, 0 failures, 25,214 chunks and 19,197 vectors stored, 1,550 embedding batches, 7,315,597 input tokens recorded (exactly the distinct-text estimate after the duplicate-embedding fix; the first run recorded 8,565,296). Rerunning the plan afterwards finds nothing to do.

Pilot sample, `aictl index -limit 20 -sample`: 120 document×config pairs, 2,176 chunks, 863,448 estimated chunk tokens (upper bound ≈ $0.017).

Update (chunker version 2, overlap within a source boundary, 2026-12-05): config A 15,276 chunks (4,553,846 tokens), config B 10,512 chunks (4,460,680 tokens); 870 metadata chunks per configuration (72,162 tokens). Every span verified again.

## 7. Projected budget for graph extraction (Milestone 2), from the measured chunks

**Deterministic, no model call:** the 870 metadata chunks per configuration (BIP authors, requires, replaces and proposed replacements, status; Forkcast call series, number and date; BitcoinTalk topics, starters and post dates), transcript speakers (PARTICIPATED_IN from `[time] Speaker:` prefixes) and forum posters (from `Post N by X` headings).

**LLM extraction:** one call per content chunk of the chosen configuration (GPT-6 Luna on Azure, $0.10 / $0.50 per million tokens, reasoning off). Assumptions to verify in the extraction pilot: about 1,500 tokens of instructions and schema per call, about 250 output tokens on average (many chunks have few or no relations). Update: the built prompt measures about 640 tokens of instructions and schema, which lowers the estimates below to about $3.17 (A) and $2.27 (B); output size is still to be measured.

| | Config A | Config B |
|---|---:|---:|
| Content chunks (LLM calls) | 14,406 | 9,642 |
| Chunk tokens (average) | 4,481,684 (311) | 4,388,518 (455) |
| Input tokens with instructions | 26.1M | 18.9M |
| Output tokens | 3.6M | 2.4M |
| **Estimated cost** | **$4.41** | **$3.09** |
| With 25% headroom | $5.51 | $3.86 |
| If output averages 400 tokens | +$1.08 | +$0.72 |

Whole Phase 2 at these rates: embeddings ≈ $0.15, pilot ≤ $1 (expected ≈ $0.15), 60 RAG and 30 GraphRAG evaluation answers ≈ $0.15, extraction as above: **≈ $4.5–5.2 with config B, ≈ $5.8–6.9 with config A**, within the $10 budget. Prompt caching of the fixed instructions could lower the input cost further but is not counted. The extraction pilot measures the real instruction and output sizes before full extraction is authorized; skipping chunks without extractable content (for example short quote-only forum posts) is a Milestone 2 option, not assumed here.
