# M2 production graph: results and closure (2026-12-08)

Closure report of Milestone 2 (Track 1 GraphRAG) on `feat/phase2-m2-graphrag`, for the senior reviewer. It covers the production graph population under D-102 ([production-graph-policy.md](production-graph-policy.md)), its independent verification, a restore-verified backup, real-data GraphRAG smoke tests and the entity-resolution review. Private evidence (corpus text, logs, dumps) is outside Git: `../bgw-phase2-production-20261207/` (run), `../bgw-phase2-m2-closure-20261208/` (closure checks, smoke tests, ER files) and `../bgw-phase2-backups/phase2-db-20261208-post-production/` (backup).

## 1. Disclosures first

- **The extraction quality gate was not met.** extract_v3 measured precision **0.70** (recall 0.59) on the independent, frozen validation sample, below the **0.85** target (pilot-plan §10). The owner accepted extract_v3 **with documented limitations** (D-102); it was not tuned further.
- **The production policy's effect was measured only retrospectively.** `graph_policy_v1` was chosen after the validation results were seen. Applied to the stored outputs it gives P 0.77 / R 0.58 on the validation sample and P 0.84 / R 0.75 on the regression sample (pilot-plan §11). These numbers are **not** an independent validation, and the production graph's model edges have no independently measured precision.
- The sample precisions describe those samples only. They are **not** a measured error rate of the production graph, and none is claimed: the production graph's model edges have no independently measured precision. Structured edges (BIP preambles, call speakers, forum posters) and numbered mentions are deterministic and were not filtered.

## 2. Completion and independent verification

The unattended runner (`scripts/phase2/graph-production.sh`) finished with `STATUS FINISHED` at 2026-12-07T22:29:24Z after 22 verified batches; batch 23's plan held 0 versions, and the real-provider ai-worker was removed. On 2026-12-08 the result was re-checked independently of the runner:

| Check | Result |
|---|---|
| `aictl graph-verify` re-run (since the run start, budget $4.50) | all 24 checks passed |
| Independent SQL ([scripts/phase2/graph-stats.sql](../../scripts/phase2/graph-stats.sql), written separately from graph-verify) | 0 nodes without edges, 0 edges without evidence, 0 evidence of a non-current version or of another page, 0 evidence URLs differing from the page, 0 supporting texts outside their chunk, 0 model evidence from a truncated or filtered response or with a mismatched cache row, 0 structured evidence without a field path |
| Coverage | 870 current versions (configuration B), 870 succeeded `graph_extract` jobs, 0 current versions without a job or without evidence, 0 jobs for non-current versions, 0 duplicate jobs |
| Outstanding work | 0 unfinished AI jobs of any kind, 0 failed or canceled graph jobs, 0 open ledger reservations, 0 live embedding claims |
| Provider audit | 9,638 of 9,638 answered calls served by Azure with a generation ID; 0 calls served by any other provider |
| Extraction cache | 9,638 extract_v3 responses = 9,638 answered calls; 0 duplicate inputs, 0 empty responses, 0 rows with an unknown job |
| Corpus fingerprint ([corpus-fingerprint.sql](../../scripts/phase2/corpus-fingerprint.sql)) | identical to the pre-production fingerprint: schema 13, 1,026 pages, 883 versions, 25,788 chunks, 19,893 embeddings, 47,485 links, 2,005 non-graph AI jobs |

## 3. Graph statistics as produced by the run

After the identity corrections of §9 the graph has 5,339 nodes and 12,650 edges (Upgrade 178, Contributor 1,213, DISCUSSES 5,519); evidence is unchanged. As produced: **5,380 nodes, 12,707 edges, 16,743 evidence rows** (9,009 model, 6,172 structured, 1,562 mention).

| Node type | Nodes | | Edge type | Edges | Structured | Mention | Model | Model only |
|---|---|---|---|---|---|---|---|---|
| Concept | 2,808 | | AUTHORED | 353 | 353 | 0 | 0 | 0 |
| Contributor | 1,212 | | DEPENDS_ON | 86 | 86 | 0 | 0 | 0 |
| ForumThread | 535 | | DISCUSSES | 5,576 | 0 | 873 | 4,952 | 4,703 |
| Proposal | 487 | | PARTICIPATED_IN | 5,343 | 5,343 | 0 | 0 | 0 |
| Upgrade | 220 | | REFERENCES | 476 | 0 | 0 | 476 | 476 |
| DeveloperCall | 118 | | SPECIFIES | 782 | 0 | 0 | 782 | 782 |
| | | | SUPERSEDES | 23 | 13 | 0 | 17 | 10 |
| | | | TARGETS | 68 | 0 | 0 | 68 | 68 |

An edge counts once per method that supports it. Contributors by namespace: 774 BitcoinTalk, 271 Forkcast speakers, 167 BIP authors. TARGETS stages (current): 43 proposed, 10 considered, 9 scheduled, 6 declined.

| Source site | Edges with evidence there | Evidence rows | Model evidence |
|---|---|---|---|
| bips | 1,717 | 2,113 | 1,653 |
| bitcointalk | 6,249 | 8,019 | 3,925 |
| forkcast | 4,742 | 6,611 | 3,431 |

Evidence by source kind: structured_metadata 6,172; forum_post 3,824 (448 mention, 3,376 model); transcript_machine 3,336 (397, 2,939); spec_text 1,653 (model); editorial_ai 1,102 (610, 492); forum_quote 656 (107, 549; flagged `quoted`).

## 4. Cost, duration and failures

| Item | Value |
|---|---|
| Ledger before / after production | $0.290415 → **$1.648485**; production **$1.358070** (answered calls $1.299776; estimates kept for unanswered calls $0.058294) |
| Projection (measured on batch 1) | ≈ $1.35 and ≈ 8.9 h; dry-run upper estimate ≈ $3.0–3.2 (input overstated) |
| Duration | first job 12:24:31, last 22:28:45 UTC: 10 h 04 min wall clock, including two verification stops (13:02–13:14, 13:47–13:58) ≈ 9 h 41 min of running |
| Content chunks / answered calls | 9,642 / 9,638; 201 responses reused from the cache after interruptions (0 paid twice) |
| Unanswered requests | 45 of 9,683 settled (0.5%): no response, estimate kept (including 11 DNS failures never sent and 4 EOFs, 1 timeout in a local network outage); 2 more released as `not_sent` |
| Retries | 47 retries on 41 of 870 jobs (35 jobs retried once, 6 twice); 0 failed jobs |
| Truncated responses | 19 (0.2%; `finish_reason: length`, no model edges used) |
| Schema-invalid responses | 22 (0.2%), including 2 `content_filter` responses (cost $0, no edges) |
| Rejected model edges (validation) | 1,136 (ontology, evidence quote not found, attribution or v3 evidence rules) |
| Dropped by `graph_policy_v1` | 183 model DEPENDS_ON, 130 nickname or title concepts, 0 TARGETS (validated TARGETS already met the explicit rule) |
| Tokens (final job attempts) | 22.39 M input, 0.95 M output |
| Provider-side key usage (all Phase 2 work to date) | $1.5701 of the $5 key limit; the ledger is higher because it keeps estimates of unanswered and historic 429 calls |

Both stops were safety stops by the verification gate, not data problems; their resolutions are in pilot-plan §11 (08c9ef2, 11a1139).

## 5. Backup

`../bgw-phase2-backups/phase2-db-20261208-post-production/bgw_p2-after-production-graph.dump` (188 MB, SHA-256 d18c86a4…ad59), taken after the run and before the smoke tests, with corpus and graph fingerprints ([graph-fingerprint.sql](../../scripts/phase2/graph-fingerprint.sql): nodes, aliases, edges, evidence, cache, ledger, graph jobs). A plain `pg_restore --exit-on-error` into a disposable `bgw_p2_restore_test` (same image, builtin C.UTF-8) reproduced both fingerprints exactly, 12,707 rows in `graph_edge_view`, no NULL search vectors and all integrity checks at 0; the disposable database was dropped. The production graph and cache in bgw_p2 are unchanged (the smoke tests only added 11 ask jobs and their ledger rows).

## 6. Real-data GraphRAG smoke tests

Not an evaluation: 8 owner-approved development questions plus 3 fresh questions written from the graph ([graph-smoke-questions.json](graph-smoke-questions.json); no overlap with the frozen 30 by topic, checked by counts only). The frozen evaluation questions were not run, read for tuning, or used. Mode `graph`, configuration B, depth 2, `evalrun` against the rebuilt api image.

- **Eligibility first:** OpenRouter's public ZDR list re-checked (no key sent): embedding, extraction and answer models all served by Azure, strict ZDR, up, parameters accepted. Key: $3.43 remaining. The real-provider ai-worker ran with `AI_BUDGET_USD=1.748` (≤ $0.10 above the ledger), then was removed.
- **Spend:** 11 answers + 3 question embeddings, **$0.011441**, all Azure with generation IDs, 0 unanswered, 0 open reservations. Ledger **$1.659926** (of $4.50).

| Question | Result (assessed by Claude for the owner) | Graph facts cited |
|---|---|---|
| FR01 multi-hop: common authors of BIP 157/158 | correct, from graph facts although chunk retrieval missed both BIPs (Recall@5 false) | 5 AUTHORED edges |
| FR02 listing: threads discussing BIP 125 and their starters | partial: 3 of 5 threads, 1 starter; missing items stated | 4 edges |
| FR03 multi-hop: EIPs raised for Fusaka on ACDE calls | partial: EIP-7907 on ACDE #227; misses #222 and EIP-7903 | 1 TARGETS edge |
| DEV01, DEV03 | correct (chunk citations) | — |
| DEV02 | correct (authors, supersedes BIP 142) | 3 edges |
| DEV04 multi-hop: authors of both BIP 68 and 112 | correct | 4 AUTHORED edges |
| DEV05 | false refusal (known transcript retrieval miss, as in M1) | — |
| DEV06 | correct (forum speaker attributed) | — |
| DEV07 multi-source | partial: curve correct; BIP 173 status not given (node properties are not passed as facts) | 1 edge |
| DEV08 unanswerable | correctly refused | — |

**Checks:** 0 unverified excerpts in 11 answers; every cited edge lies in the returned supporting subgraph (17–24 nodes, 20 edges each), no dangling edge, every edge with evidence. Matched entities include numbered proposals, upgrades, concepts and forum users.

**API and authorization:** no credentials or a wrong password → 401 on `/graph/nodes`, `/graph/nodes/{id}/neighbors` and `POST /ask`; viewer → 200 on graph endpoints, 403 on the admin-only `/dlq`; depth 4 → 400 (API and web). Web: unauthenticated `/graph` redirects to the login page. `GET /graph/nodes/361/neighbors?depth=2` (BIP 157): 126 nodes, 140 edges with provenance, not truncated.

**Graph visualization:** the web `/graph` page for BIP 157 (depth 1) rendered 17 nodes and 18 edges as server-side SVG, with each edge's evidence (URL, source kind, method, date, stored version, supporting text); screenshot in the closure directory. Minor display findings: overlapping labels for two edges between the same nodes (REFERENCES and DEPENDS_ON BIP 158), and the same supporting text listed twice when it appears in two chunks of one thread.

## 7. Entity resolution (P2-GR-3)

**Method (AI-assisted, owner-reviewed).** Claude generated the cases from the stored data (`aictl graph-entities` and the production graph), collected the source evidence for every spelling, applied the written identity rules and drafted each decision. The owner reviewed and decided every case; the senior reviewer verified the review packages (checksums) and, for the upgrade aliases, all 96 decisions. No model judged an identity, and no rule uses fuzzy similarity.

**Result: 31 hand-checked cases (23 merges, 8 kept separate) → 20 accepted merges, 2 rejected (ER01, ER26), 1 partly rejected (ER11); 8 of 8 negative cases accepted.** All three rejections changed a rule, and the graph now follows them.

| Cases | Merges accepted | Merges rejected | Negatives accepted |
|---|---|---|---|
| ER01–ER20 (2026-12-07) | 10 of 12 | ER01 (`alex` / `alex (ultra sound)`); ER11 partly (`Emma`/`emma` accepted, merge with `emma (reth)` rejected) | 8 of 8 |
| ER21–ER30 (2026-12-08) | 9 of 10 | ER26 (`Karim T.` / `Karim T. (matkt)`) | — |
| ER31 (2026-12-08) | 1 of 1 (`Schnorr Signature`/`signature`/`signatures`) | — | — |
| **Total** | **20** | **2 + 1 partly** | **8 of 8** |

**Upgrade aliases (owner decision 2026-12-08):** all 96 decisions approved: 42 aliases applied, 54 variants kept separate. The one clarification asked for, `Hogota` → Hegota (its quote also names H-star), was settled from the stored source of the same call (ACDE 226): a speaker corrects the name ("Hagota. Not Hogota, Hegota."), and Forkcast's summary records "FOCIL CFI'd for Hegotá (H-star)" and "Fork name finalized: Heze (CL) + Bogotá (EL) = Hegotá". H-star is the call's placeholder for Hegotá, so the alias stays and no rebuild was needed. Verdict files: `../bgw-phase2-m2-closure-20261208/owner-verdicts-20261208/`.

- **ER01–ER20 (recorded 2026-12-07):** 10 of 12 merges and all 8 negative cases accepted; ER01 and ER11 affiliation merges rejected, which changed the rule (an affiliation is removed only when ≥ 2 name words remain).
- **ER21–ER30 (owner verdicts recorded 2026-12-08):** ER21–ER25 and ER27–ER30 accepted; **ER26 rejected** (`Karim T.` / `Karim T. (matkt)`): an ambiguous affiliation merge, because an initial does not establish two name words.
- **ER31 (accepted 2026-12-08):** `concept:schnorr-signature` merges `Schnorr Signature`, `Schnorr signature`, `Schnorr signatures` (case and plural only; 3, 12 and 19 chunks; related concepts such as `Schnorr`, `Schnorr signing` and `Schnorr signature verification` stay separate).
- The rejected cases are preserved in the review files. **ER26 is corrected** (§9, authorized 2026-12-08): an initial no longer counts as a name word, so `Karim T. (matkt)` is its own speaker node. It was the only label in the corpus the rule changes (`Greg K` has no affiliation variant).

### Unresolved identity limitations

1. **ER26:** corrected (§9).
2. **Upgrade names from machine transcripts, partly corrected (§9).** Before: 220 Upgrade nodes, 165 supported only by machine transcripts, at least 56 recognisable mistranscriptions of Glamsterdam, Fusaka and Hegota. 42 reviewed aliases were applied. **Still separate: 54 variants** with 76 edges, left so because they are ambiguous (`Lamsterdam` could be Amsterdam, `Husaka` could be Osaka, `HECA`/`Heka` is the separate star name of the consensus fork), truncations (`Glam`, `Glamster`), devnet or testnet names, or outside the sound rule (`Glamstrom`, `Glam Slam`); all are listed with evidence, and the owner approved keeping them separate. 124 of the 178 Upgrade nodes are still supported only by machine transcripts, and some are not upgrades at all (client versions, `mainnet`); 2 look like misspelled devnets (`Bald Devna 3`, `DefNet 6`) that the devnet check misses.
3. **Concept fragmentation:** concepts are the noisiest model output (2,808 nodes; e.g. 16 Schnorr-related nodes). Case and plural variants merge; near-synonyms do not.
4. Speaker-label limitations in [graph/ontology.md](../../graph/ontology.md) (no cross-namespace linking, first-name case merges, handles vs. names) are unchanged.

## 8. Outstanding before M2 can be merged

- Senior review of the M2 PR (opened 2026-12-08 after the owner's verdicts; not merged).
- M3 (formal RAG vs GraphRAG comparison on the frozen 30, P2-GR-7) not started.

## 9. Identity correction batch (2026-12-08)

Authorized after the senior review: fix ER26, add conservative upgrade aliases, apply them only from the extraction cache and deterministic processing. No model call, no extraction, no prompt change, no evaluation question used.

**Rules (code, with tests):**
- *ER26:* `ContributorName` removes a parenthetical affiliation only when at least two **full** name words remain; an initial (`T.`, `K`) is not one. Corpus audit: `Karim T. (matkt)` is the only label this changes.
- *Upgrade aliases (`upgrade_aliases_v1`, `internal/extract/upgrade_aliases.go`):* 42 explicit entries (Glamsterdam 21, Fusaka 5, Hegota 12, and HSTAR, ISTAR, Pektra, BP01). Every entry passed four tests: it is used as a fork name; every call in which it occurs also writes the canonical name correctly; it keeps the canonical name's whole sound pattern (or differs only by separators, c/k or 0/O); it is not another upgrade or component, a devnet or a truncation. No similarity score. Distinct names stay apart: Amsterdam, Gloas, Osaka, Fulu, Bogota, Heze and the star name Heka (the H-star consensus fork, per Forkcast's ACDC 168 summary). The written spelling stays the node's alias.
- *Evidence kept:* a chunk naming both a variant and the canonical name gave two edges before the alias and one after. Validation still merges them (edge counts and scoring unchanged), and the merged edge keeps both evidence rows. Without this, the first rehearsal lost 19 evidence rows; the fix restored them.

**Process:** `aictl graph-rebuild` lists the nodes and labels not under the current rules and the current versions holding them; `-execute` rewrites those versions through the normal extraction path with a cache-only extractor (a cache miss fails the version and writes nothing; it runs only in mock configuration, no key loaded), then moves stale contributor labels to their new node. `graph-verify` now fails when any node is not under the current rules.

**Rehearsal** on a disposable database restored from the restore-verified production backup (which stays unchanged), then **production**, with identical results:

| Check | Result |
|---|---|
| Versions rebuilt | 43 of 43 (all developer calls), 0 failed |
| Model calls | 0; 960 cached responses reused; `graph_extractions`, `ai_usage` and `ai_jobs` unchanged (9,638 / ledger $1.659926) |
| Evidence | 16,743 rows before and after; identical (chunk, span, text hash, method, source kind, provenance, extraction ID, stage, role, date) after mapping the 81 re-keyed rows to their new keys |
| Aliases | 5,732 spellings before and after; none lost; `Karim T. (matkt)` moved to its own node |
| Graph | nodes 5,380 → 5,339 (Upgrade 220 → 178, Contributor 1,212 → 1,213); edges 12,707 → 12,650 (variant edges merged into existing call→upgrade edges) |
| graph-verify | all checks passed, including 0 nodes not under the current identity rules |
| Corpus fingerprint | unchanged |

**Backups:** `../bgw-phase2-backups/phase2-db-20261208b-identity-corrections/`: dump before (9d0a6e5a…) and after (3fb7628e…) the correction, with corpus and graph fingerprints. The after-dump restored into a disposable database with identical fingerprints; that database was dropped. The production backup of §5 still verifies against its checksum.

**Owner review (verdicts in §7):** `../bgw-phase2-m2-closure-20261208/owner-review.zip` (sha b4c1d03f…): ER31 with evidence, and `upgrade-aliases-v1.csv` with all 96 decisions (42 applied, 54 left separate), the support counts and an example quote each.
