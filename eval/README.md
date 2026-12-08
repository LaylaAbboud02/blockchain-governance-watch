# Evaluation dataset (Phase 2, Part B)

`questions.json` holds the 30 evaluation questions, **frozen** for the comparative runs (RAG configurations A and B, then RAG versus GraphRAG):

- SHA-256: `b6c18ae7b4cb72571acdb5109efe780398fcc934aa2693c816478f37a3546152` (byte-identical to the owner-verified handoff package, which had SHA-256 `2d773734…af8ee3` as a ZIP).
- Distribution: 10 single fact, 6 multi-source, 8 multi-hop, 2 listing, 4 unanswerable.
- Verified by the project owner and the senior reviewer in four rounds: 16 accepted unchanged, 14 revised ([verification/VERIFICATION_LOG.md](verification/VERIFICATION_LOG.md); human-readable gold answers and evidence in [verification/VERIFIED_QUESTIONS.md](verification/VERIFIED_QUESTIONS.md); offline checks in [verification/VALIDATION.json](verification/VALIDATION.json)).
- Corpus snapshot: the latest non-removed versions of bips, forkcast and bitcointalk (870 documents; maximum version IDs 220, 763 and 883). Checked on 2026-12-06 against the persistent Phase 2 database: all 156 evidence records (69 document versions) match in URL, version number and content hash, are the latest versions and their passages or field values are present ([verification/corpus-consistency-2026-12-06.txt](verification/corpus-consistency-2026-12-06.txt)).

Grading semantics (do not change without the owner):

- `expected_facts` are mandatory for a correct answer; `optional_facts` are allowed context, never required.
- `expected_sources` are the retrieval targets for Recall@5 (an expected URL among the first five ranked results) and the share of expected URLs retrieved; they exclude optional-only evidence.
- Unanswerable questions have empty `expected_sources` (retrieval recall not applicable) and keep `contextual_evidence` and `absence_check` only to explain the refusal.
- Manual grades: 1 correct, 0.5 partial, 0 incorrect; strict and partial-credit scores are reported separately.

Only `id`, `category` and `question` reach the application: gold answers, facts, sources, evidence locators and notes never enter an answering prompt (`internal/eval` sends the question text alone through the API). The set was not used for model selection or prompt tuning; the pilot uses separate development questions (`docs/phase2/dev-questions.draft.json`).

## Paired RAG versus GraphRAG run (M3)

Plan: [docs/phase2/m3-evaluation-plan.md](../docs/phase2/m3-evaluation-plan.md); results: [RESULTS-M3.md](RESULTS-M3.md). `scripts/phase2/eval-run.sh` runs both modes (configuration B) one question at a time with spending and provider guards; fresh ask jobs only (the API has no answer cache), resumable from the run's own results and journals.

Additional recorded fields and metrics (`evalrun summarize`, `evalrun compare`):

- Every result records the answer's mode, prompt and citation validation version, server-side timings and whether the query embedding was cached.
- **Chunk retrieval** keeps the M1 definitions (Recall@5, expected URLs retrieved) and adds *expected URLs in chunk context*. Ranking does not depend on the context budget, so ranked hits are expected to be identical in both modes (`compare` checks it).
- **Graph-assisted evidence retrieval** (mode graph; never called Recall@5): *graph evidence hit* (an expected URL is the evidence of a fact given to the model), *graph evidence URL share*, *combined context coverage* (chunk context or fact evidence) and *graph-only coverage*. A fact's evidence is its edge's first evidence row, exactly what the prompt shows; a result whose supporting subgraph does not match `facts_in_context` is flagged and not scored.
- *Neighbourhood edges* is the API's `reachable_edges`: the number of edges the bounded traversal returned (at most 200), not the number reachable in the whole graph.
- `compare` also checks one succeeded result per question and mode, prompts, validation version 2, consistent graph context, and fresh job IDs above the run's baseline (`-min-job-id`), and prints the paired per-question table and, once graded, the exact sign test (descriptive).

Blinded grading: `evalrun blind` writes `answers.jsonl`, `ai-proposed-grades.csv` (all answers) and `owner-handcheck.csv` (the pre-registered hand-check questions only) under seeded random labels without mode, prompt or graph fields, and the label key into a separate directory. `evalrun agreement` reports exact agreement, the confusion table and linearly weighted Cohen's kappa; `evalrun unblind` maps blinded grades back for `summarize` and `compare`.
