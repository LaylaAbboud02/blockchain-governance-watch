# Controlled model pilot — plan and authorization request

Status: **PREPARED, NOT AUTHORIZED.** No real model call has been made and no corpus content has been sent anywhere. Nothing below runs until the project owner authorizes it explicitly (D-92).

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

Account (to be done by the project owner in the OpenRouter settings, then confirmed):

- [ ] Privacy: enforce ZDR for **OpenAI** and **All other models**, with **ZDR only** (Safety Retention excluded).
- [ ] Privacy: no training on paid or free models; "OpenRouter use of inputs/outputs" off.
- [ ] Observability: private input/output logging **off**.
- [ ] A dedicated API key with a **credit limit of $1** for the pilot (later raised for full indexing within $10), and a workspace budget if available.
- [ ] The key stored only in `.env.phase2` (Git-ignored, mode 600), passed only to `ai-worker`.

**Open verification (blocker if it fails):** OpenRouter documents the `provider` routing object for chat, responses and messages, not explicitly for `/embeddings`. Before any corpus text: one embedding request with a synthetic sentence, checking that the response names Azure and that the account-level ZDR enforcement applies. If strict ZDR cannot be shown for embeddings, stop and report.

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
