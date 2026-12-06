# M1 comparative RAG evaluation: results (configurations A and B)

This is the record of the one authorized comparative run of the frozen evaluation set. The run, its prompt and its results are a fixed snapshot. Corrections made afterwards are listed separately in §6 and never change the snapshot.

## 1. Snapshot

| Item | Value |
|---|---|
| Dataset | `eval/questions.json`, SHA-256 `b6c18ae7b4cb72571acdb5109efe780398fcc934aa2693c816478f37a3546152` (frozen; 10 single fact, 6 multi-source, 8 multi-hop, 2 listing, 4 unanswerable) |
| Run | 2026-12-07, 30 questions × configurations A and B, mode `rag`, through the API with `evalrun run`; 60 of 60 answered, no errors |
| Code | `feat/phase2-m1-rag` at `367e289` (CI green); answer prompt `answer_v2`; citation validation v1 (results carry no `validation_version`) |
| Models | `openai/text-embedding-3-small` (1536 dimensions) and `openai/gpt-6-luna` (reasoning low), Azure only, strict ZDR (D-92) |
| Index | full corpus, both configurations (D-94); 4 indexing jobs of 2 BitcoinTalk topics had failed (no evaluation source; repaired later, §6) |
| Results | private, outside Git: `../bgw-phase2-eval-20261207/` (`results-A.jsonl`, `results-B.jsonl`, checksums in `SHA256SUMS`, unchanged since the run) |
| Cost | A $0.027857, B $0.028038 (answers and query embeddings, provider-reported) |

## 2. Grading methodology

- **AI-assisted, owner-reviewed and approved.** An AI reviewer proposed a grade and rationale for each of the 60 answers against the frozen gold answers, mandatory facts and sources (`M1-provisional-grading.zip`, SHA-256 checksums verified). The project owner reviewed the proposals, with priority on 11 flagged cases (Q05, Q08–Q10, Q12, Q14, Q16, Q23, Q24, Q26, Q27), and approved them on 2026-12-07 without changes. No LLM judge is part of the system; this was a one-time human-approved grading aid.
- **Scale** (eval/README.md): 1 = every mandatory fact supported and no material contradiction; 0.5 = a useful supported subset, incomplete or imprecise; 0 = no useful answer, or a central misleading statement. Optional facts are never required.
- **Integrity checks before integration:** the graded sheets match the blank sheets generated from the results in every non-grade field (60 of 60 rows); grades are only 0, 0.5 or 1; totals were then computed by `evalrun summarize` from the unchanged results.
- **Limitation:** the reviewer checked answer texts and their stored excerpts against the gold; an exact excerpt does not by itself prove that it entails the claim.

## 3. Results

Recall@5 counts a question when any expected URL is among the first five ranked results. "Expected URLs retrieved" is the share of expected URLs anywhere in the ranked results. Strict counts grade 1 only; partial credit adds 0.5 grades.

| Category | n | Recall@5 A / B | Expected URLs retrieved A / B | Strict A / B | Partial credit A / B | False refusals A / B |
|---|---:|---:|---:|---:|---:|---:|
| single_fact | 10 | 80% / 80% | 100% / 100% | 6 / 7 | 7.5 / 8.5 | 1 / 0 |
| multi_source | 6 | 83% / 83% | 75% / 83% | 0 / 0 | 2.5 / 3 | 0 / 0 |
| multi_hop | 8 | 75% / 75% | 56% / 66% | 0 / 0 | 1.5 / 1.5 | 5 / 4 |
| listing | 2 | 0% / 0% | 50% / 37% | 0 / 0 | 0.5 / 0.5 | 1 / 1 |
| unanswerable | 4 | n/a | n/a | 4 / 4 | 4 / 4 | 0 / 0 |
| **all** | 30 | **73% / 73%** (19/26) | **77% / 81%** | **10 / 11** (33% / 37%) | **16 / 17.5** (53% / 58%) | **7 / 5** |

Median latency: A 4.6 s, B 3.8 s per question.

### Automatic and semantic refusal accuracy

- **Automatic refusal accuracy** (the system's `answerable` flag) is 3 of 4 in both configurations. Q27 asks for a scheduled mainnet date that does not exist; both answers state explicitly that no date or epoch is scheduled and qualify the tentative context, but return `answerable: true` with cited context, so the automatic metric counts them as non-refusals.
- **Semantic refusal accuracy** (graded: does the answer refuse to give the non-existent fact?) is 4 of 4 in both configurations.
- The two are reported separately: the automatic figure measures the refusal flag that the API and UI expose; the semantic figure measures whether the user was misinformed. The Q27 gap is a refusal-classification weakness, not a hallucination.

## 4. Configuration selection: B for GraphRAG (owner decision, 2026-12-07)

The owner selected configuration B (800/1200/100 tokens) for Milestone 2, based on:

- **correctness:** strict 11 vs 10, partial credit 17.5 vs 16; fewer false refusals (5 vs 7);
- **retrieval coverage:** expected URLs retrieved 81% vs 77% (Recall@5 equal at 73%);
- **latency:** median 3.8 s vs 4.6 s, at nearly identical cost;
- **extraction workload:** 9,642 content chunks vs 14,406 (about one third fewer extraction calls in Milestone 2).

The margins are small on 30 questions. Because B was selected with this evaluation, the later RAG-versus-GraphRAG comparison on the same 30 questions is not an independent held-out test; B is frozen and these questions are never used for tuning.

## 5. Failure cases (baseline, preserved)

- **Multi-hop and listing are the weak categories** (no strict-correct answer in either configuration). Most failures are false refusals or incomplete answers when the needed facts are spread over several chunks or documents; this is the gap GraphRAG is meant to address.
- **Q05 (A):** false refusal; B gives a partial answer without the mandatory tentative-transcript caveat.
- **Q14 (A, grade 0):** describes BIP 360 by its obsolete earlier proposal (stale forum evidence contradicting the current specification). B distinguishes the original and later proposals but misses other mandatory facts.
- **Q24:** A falsely refuses; B compares the wrong pair of calls (grade 0).
- **Q26 (A):** one correct stage change; also an unsupported absence claim kept with an excerpt that was not in the cited chunk (`verified: false`). Fixed for future answers by validation v2 (§6); the snapshot is unchanged.
- **Q08, Q10, Q12, Q16, Q23:** partial answers (missing mandatory facts or imprecise wording).
- **Q27:** see automatic versus semantic refusal (§3).

## 6. Corrections after the snapshot (not applied to the results above)

| Commit | Correction | Effect on the snapshot |
|---|---|---|
| `b968b9c` | Citation validation v2: a claim needs at least one excerpt found in the evidence it cites; otherwise it is regenerated or dropped (the Q26 A defect). Answers now record `validation_version: 2`. Prompt `answer_v2` unchanged. | None: no answer was regenerated or edited. |
| `783910f` | Embedding inputs are bounded at 2 bytes per token of the input budget, so dense code and table chunks no longer exceed the model's limit. Only the 4 failed indexing jobs were re-run; existing vectors were kept. | None: the 2 topics are not evaluation sources. |

The private review package also contains `grades-A.approved.csv`, `grades-B.approved.csv`, `summary-graded-A.txt` and `summary-graded-B.txt` (the tables above), next to the unchanged blank sheets and automatic summaries.
