# M3 paired evaluation: hybrid RAG versus GraphRAG (results)

Record of the one authorized paired run of the frozen evaluation set in both answer modes (P2-GR-7, P2-EV-2..4 for GraphRAG). Plan, guards and execution record: [docs/phase2/m3-evaluation-plan.md](../docs/phase2/m3-evaluation-plan.md) (§13 steps A–F, §14 steps G–H). The run and its grades are a fixed snapshot; nothing here was used to tune retrieval, extraction, prompts or the graph.

## 1. Snapshot

| Item | Value |
|---|---|
| Dataset | `eval/questions.json`, SHA-256 `b6c18ae7b4cb72571acdb5109efe780398fcc934aa2693c816478f37a3546152` (frozen; 10 single fact, 6 multi-source, 8 multi-hop, 2 listing, 4 unanswerable) |
| Arms | **R** hybrid RAG, mode `rag`, prompt `answer_v2`; **G** GraphRAG, mode `graph`, depth 2, prompt `answer_graph_v1`. Both configuration B (D-99), 6,000-token context (G: facts ≤ 1,500 tokens and ≤ 20 facts, chunks the rest), citation validation v2 |
| Historical column | **M1 B** (2026-12-07, mode `rag`, validation v1; [RESULTS-M1.md](RESULTS-M1.md)), shown for reference only, never re-graded |
| Run | 2026-12-08 01:10:52–01:16:23Z, `scripts/phase2/eval-run.sh`, one question at a time, R then G; 60/60 succeeded, fresh ask jobs 2934–2993 |
| Code and images | `c51c8a3` (CI green); api and ai-worker images rebuilt from it; prompt files `answer_v2.md` `c80baea4…8b64`, `answer_graph_v1.md` `c809016e…e7f1` (unchanged since `249f021`) |
| Models | `openai/gpt-6-luna` (reasoning low) and `openai/text-embedding-3-small`, Azure only, strict ZDR (eligibility checked before the run) |
| Corpus, index, graph | 870 documents; configuration B 10,512 chunks with vectors; graph 5,339 nodes, 12,650 edges (after the 2026-12-08 identity corrections). Immutable fingerprint (`eval-fingerprint.sql`) identical before the run, after it and after the read-only analysis of §6 |
| Cost | +$0.061453 on the ledger (R $0.027660, G $0.033793; cap $0.20), 70 answer calls (10 citation-validation regenerations), all Azure with generation IDs, 0 unanswered or released; 0 embedding calls (all question embeddings cached); ledger $1.659926 → $1.721379 |
| Private files | `../bgw-phase2-m3-eval-20261208/` (results, journals, guard log, pre-flight and post-run evidence, grading packages, key, `graded/`, `analysis/`; checksums in `SHA256SUMS`, `grading/SHA256SUMS.packages`, `grading-key/SHA256SUMS`, `SHA256SUMS.closure`) |

## 2. Grading and agreement

**Procedure (plan §7).** `evalrun blind` (seed recorded) wrote the 60 answers under random per-question labels `<ID>-X`/`<ID>-Y` with mode, configuration, prompt, graph fields and job IDs removed, plus two separate blank sheets; the label key was kept in a separate directory and given to neither grader.

- **AI-proposed grades (all 60):** an independent AI reviewer, given the AI package (no key, no system identities), proposed a grade and a rationale for each label against the frozen gold (mandatory facts, optional facts, sources).
- **Owner hand-check (12, pre-registered before any answer existed):** Q01, Q11, Q18, Q24, Q25, Q27 in both arms, graded by the owner blind. **Disclosure:** before finalizing the 12 grades, the owner used an AI-assisted consistency check of their own grades; that check had no access to the independent AI-proposed grades and no system identities (only the X/Y labels).
- **Owner approval:** the owner then approved all 60 AI-proposed grades without changes. For the 12 hand-checked answers the owner's grade is final; it equals the AI-proposed grade in every case.
- **Scale** unchanged ([README.md](README.md)): 1 every mandatory fact supported and no material contradiction; 0.5 a useful supported subset; 0 no useful answer or a central misleading statement. Unanswerable questions are graded on semantic refusal.

**Integrity checks (independent of `evalrun`, before unblinding).** Both completed sheets equal their original templates (verified by the packages' `SHA256SUMS`) in every non-grade field, header and row order: 60/60 and 12/12 rows, no added, missing or altered label, no BOM or line-ending change; grades only 0, 0.5 or 1, none blank; the hand-check labels are exactly the pre-registered 12. Unblinding with the key gave 60 rows, one per question and mode, matching the key's question, mode and configuration for every label.

**Agreement (12 answers, AI-proposed vs owner).** Recomputed independently and with `evalrun agreement`; it matches the senior reviewer's figures.

| AI \ owner | 0 | 0.5 | 1 |
|---|---:|---:|---:|
| 0 | 5 | 0 | 0 |
| 0.5 | 0 | 3 | 0 |
| 1 | 0 | 0 | 4 |

Exact agreement **12/12**, 0-versus-1 disagreements 0, linearly weighted Cohen's kappa **1.00** (p_o 1.000, p_e 0.535). **Gate (≥ 10/12 and no 0-versus-1) passed.**

Caveat: both grading processes were AI-assisted (the owner's only as a consistency check, without the other grades), so perfect agreement on 12 answers shows consistency with the rubric, not fully independent human judgement; 12 answers also bound the precision of the estimate.

## 3. Results per category

R / G / M1 B (historical). Strict counts grade 1; partial credit sums grades. Chunk retrieval metrics are the M1 definitions; ranked chunk hits are **identical in R, G and M1 B for all 30 questions**, so Recall@5 and "expected URLs retrieved" are one value per category.

| Category | n | Strict correct | Partial credit | Recall@5 (chunks) | Expected URLs retrieved | Expected URLs in chunk context | False refusals | Partial answers |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| single_fact | 10 | 7 / 6 / 7 | 8.5 / 7.5 / 8.5 | 80% | 100% | 100% / 90% / 100% | 0 / 1 / 0 | 0 / 0 / 0 |
| multi_source | 6 | 0 / 0 / 0 | 2.5 / 2.5 / 3.0 | 83% | 83% | 67% / 67% / 67% | 0 / 0 / 0 | 4 / 4 / 4 |
| multi_hop | 8 | 0 / 0 / 0 | 1.5 / 1.5 / 1.5 | 75% | 66% | 46% / 42% / 46% | 5 / 3 / 4 | 2 / 4 / 3 |
| listing | 2 | 0 / 0 / 0 | 0.0 / 1.0 / 0.5 | 0% | 37% | 17% / 17% / 17% | 1 / 0 / 1 | 0 / 1 / 1 |
| unanswerable | 4 | 4 / 4 / 4 | 4.0 / 4.0 / 4.0 | n/a | n/a | n/a | 0 / 0 / 0 | 1 / 1 / 1 |
| **all** | 30 | **11 / 10 / 11** | **16.5 / 16.5 / 17.5** | **73%** (19/26) | **81%** | 69% / 64% / 69% | **6 / 4 / 5** | 7 / 10 / 9 |

As shares: strict R 37%, G 33%, M1 B 37%; partial credit R 55%, G 55%, M1 B 58%.

**M1 B versus M3 R** (descriptive only): identical ranked chunks; two grades lower in M3 R (Q14 0.5 → 0, Q26 0.5 → 0). The difference combines citation validation v2 and model non-determinism and is not attributed to either.

### Refusals

- **Automatic refusal accuracy** (the API's `answerable` flag): 3/4 in R, G and M1 B. Q27 (a non-existent scheduled date) is again flagged answerable in both arms.
- **Semantic refusal accuracy** (graded): 4/4 in R, G and M1 B; no answer gives the non-existent fact.
- **False refusals:** R 6 (Q18, Q20, Q21, Q22, Q24, Q25), G 4 (Q03, Q18, Q20, Q21), M1 B 5. G removes three of R's (Q22, Q24, Q25) and adds one (Q03). Partial answers with stated missing parts: R 7, G 10.

### Latency and cost

| | R | G | M1 B |
|---|---:|---:|---:|
| p50 / p90 end-to-end latency (s) | 4.1 / 6.6 | 4.1 / 8.4 | 3.8 / 8.2 |
| Retrieval p50 / generation p50 (ms, server) | 733 / 2,469 | 1,031 / 2,294 | not recorded (M1 harness) |
| Cost of 30 answers (USD) | 0.0277 | 0.0338 (+22%) | 0.0280 |

## 4. Paired comparison (G against R, per question)

| Category | G better | G worse | Equal |
|---|---:|---:|---:|
| single_fact | 0 | 1 (Q03) | 9 |
| multi_source | 1 (Q14) | 1 (Q12) | 4 |
| multi_hop | 1 (Q22) | 1 (Q23) | 6 |
| listing | 2 (Q25, Q26) | 0 | 0 |
| unanswerable | 0 | 0 | 4 |
| **all** | **4** | **3** | **23** |

Exact two-sided sign test on the 7 non-tied pairs: p = 1.00 (descriptive; n = 30, one run per arm). **There is no measurable overall difference between the arms.**

Where G changed the outcome:

- **Gains with cited graph facts:** Q25 (listing, 0 → 0.5: 14 of 15 BIPs, 14 cited edges; R refused), Q22 (multi-hop, 0 → 0.5: the two co-authored BIPs from two cited AUTHORED edges; R refused), Q26 (listing, 0 → 0.5: one cited TARGETS edge, two stage changes). These are the cases graph facts are designed for: enumerating typed relations of one entity.
- **Gain without a cited fact:** Q14 (0 → 0.5) cites no edge and its chunk context differs from R's by one non-expected chunk; it is not attributed to the graph (it may be run-to-run variance).
- **Losses:** Q03 and Q23 lost an expected chunk from the context to the fact budget (§7, failures 3 and 2); Q12 (0.5 → 0) lost only a non-expected chunk and cites no fact, so it is not explained beyond answer variance or distraction by the facts.

## 5. Graph-assisted evidence retrieval (G only; not Recall@5)

An entity matched for 30/30 questions (mean 3.3 entities, 2.0 of them via aliases); every question filled the 20-fact limit (mean 944 fact tokens); the bounded neighbourhood reached 200 edges in 27/30. Graph evidence hit 88% of answerable questions, graph evidence URL share 74%, combined context coverage 86% against 64% for chunk context alone, graph-only coverage 22%. Only **4/30 answers cite a graph fact** (18 cited edges, 15 in the two listing questions); every cited edge was among the facts given to the model.

The coverage figures show that graph facts often point at the right documents; the correctness figures show that this rarely turned into a better answer. §6 explains why.

## 6. Multi-hop: why GraphRAG did not win (P2-GR-7)

GraphRAG ties RAG on multi-hop: 0/8 strict and 1.5/8 partial credit in both arms (and in M1 B), one gain (Q22) and one loss (Q23). The per-question evidence below comes from the recorded facts of each G result (`results-G.jsonl`) and from read-only queries on `bgw_p2` that rank edges with the same ordering as `graph.Reader.Traverse` (`analysis/traversal-ranks.txt` in the private run directory; the immutable fingerprint was unchanged afterwards).

| ID | R / G / M1 B | What G's 20 facts contained | Main cause |
|---|---|---|---|
| Q17 | 0.5 / 0.5 / 0.5 | the BIP 1 → 2 → 3 chain **and** "Murch authored BIP 3" (30-edge neighbourhood, not truncated) | the answer still listed BIP 3's author as not found (fact ignored by the model); status is a node property, never stated in a fact |
| Q18 | 0 / 0 / 0 | 18/20 facts touch BIP 460 (its SPECIFIES, REFERENCES and DEPENDS_ON edges, Fabian Jahr → BIP 460) | the second hop (BIPs 341/458/459 → BIP 340, Fabian Jahr → BIPs 458/459) exists in the graph but ranks 107–128 of 273, far beyond the 20-fact cap; both arms refused |
| Q19 | 0.5 / 0.5 / 0.5 | 20 DISCUSSES edges of the generic concept "Testnet" (forum threads, Ethereum calls) | "Testnet 5" matched only the alias "Testnet", never BIP 95; no relevant fact |
| Q20 | 0 / 0 / 0 | 7 matched entities incl. generic ones ("hard fork", "fork", "Bitcoin", "110"); 12 PARTICIPATED_IN + 7 DISCUSSES of forum threads | noisy seeds; BIP 110's layer is a node property; BIP 9 authorship never reached |
| Q21 | 0 / 0 / 0 | BIP 352 → BIP 341 (DEPENDS_ON) and BIP 375 → BIP 352, but not BIP 392 | partly right facts, yet the model refused instead of giving a partial answer |
| Q22 | 0 / **0.5** / 0 | Ethan Heilman → BIPs 347 and 360 (cited), DISCUSSES of BIP 360 threads | gain from cited AUTHORED facts; statuses (node properties) and topic counts (an aggregation) not available |
| Q23 | 0.5 / **0** / 0.5 | 20/20 DISCUSSES edges of the hubs Glamsterdam/Hegota and EIP-7610 | the graph's EIP-8253 → Hegota TARGETS edge carries only stage `proposed` (the CFI at ACDE #246 was never extracted); fact tokens pushed the ACDE #246 chunk out of context; G answered "Proposed" (failure 2) |
| Q24 | 0 / 0 / 0 | 17 DISCUSSES of the hub Glamsterdam + 3 TARGETS of other EIPs; spurious alias seeds ("labels", "DER", "Marius") | EIP-8037 has 53 DISCUSSES edges and **no TARGETS edge**, so the CFI/SFI calls cannot be found; a speaker intersection needs a set operation (failure 4) |

The causes, in order of how many multi-hop questions they affect:

1. **Fact selection is structural, not question-aware.** The traversal orders edges by how many matched entities they connect, then by nearness, then by support; the 20-fact cap therefore fills with the seed's own (hop-1) edges or with hub edges. On multi-hop questions 10.8 of 20 facts touch a seed on average, 11.2 are DISCUSSES or PARTICIPATED_IN, and hop-2 edges reach the model only when the seed has few edges (Q17: 30-edge neighbourhood; Q22: 48). Raising depth would not help while the cap is filled first by nearer edges.
2. **Entity matching is too permissive.** Matches on common words (Testnet, consensus, fork, Bitcoin, labels, DER) seed generic concepts or hubs (Glamsterdam 122 edges, Hegota 107), and named things like "Testnet 5's BIP" are not resolved to the proposal.
3. **The graph lacks the needed relations.** Stage-bearing TARGETS edges are sparse (EIP-8037 has none; EIP-8253 only `proposed`), consistent with extract_v3's TARGETS recall of 0/3 on the validation sample (D-101, R-13). Node properties such as status, title, layer are stored but are not stated in facts, so "what is its status" always depends on a metadata chunk.
4. **The answer model under-uses graph facts.** Only 4/30 answers cite a fact; Q17 ignored a fact that answered its missing part, and Q18/Q21 refused although some relevant facts were present.
5. **Several "multi-hop" questions are aggregations** (counts of topics, the intersection of two speaker lists, a filter over five BIPs). Retrieve-then-generate over 20 facts does not perform set operations; Q24's PARTICIPATED_IN edges for both calls exist (24 and 23 speakers), so a structured graph query could answer it once the calls are identified.
6. **Facts cost chunk context.** Facts use about 944 tokens; G gave the model 8.9 chunks on average against 9.7 in R, and the share of expected URLs in chunk context fell from 69% to 64% (multi-hop 46% → 42%).

Candidate improvements (not implemented, not tested; any change needs owner approval and a fresh, unseen evaluation): question-aware fact ranking (edges on paths between matched entities, then by type relevance), stating key node properties in facts, stricter alias matching for common words, and typed graph queries for listing and aggregation questions.

## 7. Examined failures (P2-REP-1)

1. **Q18 (multi-hop, both arms 0): retrieval reached the right subgraph but not the right facts.** The graph holds every edge of the answer: Fabian Jahr authored BIPs 458, 459 and 460; BIP 460 and BIPs 341, 458, 459 each depend on BIP 340. G matched BIP 460 and was given its own edges (positions 1–20 include BIP 460 → BIP 340 at 9 and Fabian Jahr → BIP 460 at 8), while the second-hop edges ranked 107–128 of 273. Without them the shared dependency and the shared author cannot be verified, and both arms refused. Chunk retrieval also missed: no expected URL in the first five chunks.
2. **Q23 (multi-hop, R 0.5, G 0): a graph gap plus a context trade-off produced a wrong answer.** Both arms identified EIP-8253 as the replacement. R had the ACDE #246 summary in context and answered CFI at #246 (missing the #245 deferral). In G, all 20 facts were DISCUSSES edges of Glamsterdam, Hegota and EIP-7610; the graph's only EIP-8253 → Hegota TARGETS edge says `proposed`, because extraction never recorded the later CFI; and the fact tokens displaced the #246 chunk (rank 11) from context. G answered with the older stage "Proposed" — a central misstatement graded 0.
3. **Q03 (single fact, R 1, G 0): GraphRAG lost an easy question.** The question asks for BIP 54's status, type and layer, which are preamble fields in BIP 54's own chunk. The common word "consensus" matched a concept alias, and 18 of 20 facts described an unrelated forum thread; BIP 54's properties are not stated in any fact. The 1,249 fact tokens (the largest of the run) pushed three chunks, including BIP 54's (rank 9), out of the context, and G refused where R answered all three fields correctly.
4. **Q24 (multi-hop, both 0): hub flooding and an aggregation.** The question needs the two calls whose decisions moved EIP-8037 to CFI and to SFI, then the speakers present in both. EIP-8037 has no TARGETS edge, so the graph cannot identify the calls; the 20 facts were the hub Glamsterdam's DISCUSSES edges. G answered from the wrong pair of calls (ACDE #228 instead of #236) and named two speakers, one not in the gold intersection and one in it but not supported for the right calls; R refused. Owner note on G: uses the wrong pair of calls and supports only one of the 11 expected speakers.

## 8. Conclusion

- **Overall:** GraphRAG ties hybrid RAG on this set (strict 10 vs 11, partial credit 16.5 vs 16.5, 4 better / 3 worse / 23 equal, sign test p = 1.00) at about 22% higher answer cost and a longer p90 latency.
- **Per category:** GraphRAG is better on **listing** (partial credit 1.0 vs 0.0, both gains from cited graph facts), equal on multi-source, multi-hop and unanswerable, and slightly worse on single fact (one loss, Q03).
- **Multi-hop:** no win. The graph often holds the needed relations (Q17, Q18, Q22, Q24's participation edges), but fact selection, entity matching, missing stage edges, unstated node properties and the model's reluctance to use facts keep them out of the answers (§6).
- **Not a held-out test:** configuration B was selected on these 30 questions (D-99), and the sample is small; the results describe this system on this set.

## 9. Limitations

- n = 30 (8 multi-hop, 2 listing); one run per arm; run-to-run variance not measured; the sign test is descriptive.
- Graph quality: extract_v3 validation precision 0.70 (target 0.85), TARGETS recall 0/3 on the validation sample, 54 unmerged upgrade variants and concept fragmentation (R-13).
- Prompt asymmetry: `answer_graph_v1` adds one rule on citing graph facts (D-101).
- Partial blinding: graph-fact citations can reveal arm G to a grader.
- Grading: AI-proposed and owner-approved; agreement measured on 12 answers, with an AI-assisted consistency check in the owner's hand-check (§2).
- The read-only diagnostic queries of §6 reproduce the traversal's ordering in SQL outside the application; they ran in read-only transactions on the unchanged database (fingerprint identical before and after) and are evidence for the explanation, not part of the evaluation.

## 10. Reproducing the numbers

From the repository root, with the private run directory `RUN=../bgw-phase2-m3-eval-20261208` and the unchanged M1 files `M1=../bgw-phase2-eval-20261207`:

```bash
(cd "$RUN" && shasum -a 256 -c SHA256SUMS && shasum -a 256 -c SHA256SUMS.closure)
```

```bash
python3 -I "$RUN/analysis/verify_sheets.py" "$RUN/grading"
```

```bash
go run ./cmd/evalrun agreement -a "$RUN/grading/ai-proposed-grades.csv" -b "$RUN/grading/owner-handcheck.completed.csv"
```

```bash
go run ./cmd/evalrun compare -r "$RUN/results-R.jsonl" -g "$RUN/results-G.jsonl" -min-job-id 2933 -m1 "$M1/results-B.jsonl" -grades-r "$RUN/graded/grades-M3.approved.csv" -grades-g "$RUN/graded/grades-M3.approved.csv" -grades-m1 "$M1/grades-B.approved.csv"
```

`graded/grades-M3.approved.csv` was produced once by `evalrun unblind -key "$RUN/grading-key/key.csv" -grades "$RUN/grading/ai-proposed-grades.csv"` (it refuses to overwrite an existing file); `graded/compare-graded.txt`, `summary-graded-R.txt` and `summary-graded-G.txt` hold the outputs. Re-running a question is not possible without a new paid job; the recorded results are the snapshot.
