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
