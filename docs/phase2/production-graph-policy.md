# Production graph policy `graph_policy_v1` (D-102)

**Status:** owner decision, 2026-12-07. extract_v3 is accepted **with documented limitations**: its independent validation precision was 0.70, below the 0.85 target (pilot-plan §10). The quality gate did **not** pass. Because of the deadline, the production graph is populated under the conservative policy below instead of another prompt-tuning cycle. This document is versioned separately from the prompt; the extraction experiments (extract_v1 pilot, extract_v2 and extract_v3 regression and validation runs, their samples and results) are unchanged.

## What the production graph contains

| Source | Method | Filtered? |
|---|---|---|
| BIP preamble fields: authors, requires, replaces, proposed replacement; Forkcast speakers; BitcoinTalk posters and thread starter | `structured` | never |
| Explicitly numbered proposals in call and forum chunks (`BIP 341`, `EIP-7805`), excluding numbers glued to a timestamp | `mention` | never |
| extract_v3 model edges that passed validation (ontology, evidence quote found in the chunk, quotation attribution, v3 evidence rules) | `model` | by this policy |

## Policy rules (model edges only)

1. **No model DEPENDS_ON.** Dependencies come only from the BIP `Requires` field. On the validation sample, 6 of 28 false positives were deployment citations typed as dependencies.
2. **No nickname or title concepts.** A Concept whose key is a proposal nickname named in annotation rules v2.1 §2.3–2.4 (Taproot, FOCIL, ANYPREVOUT/SIGHASH_ANYPREVOUT, Pay to Anchor/P2A, Dandelion, ePBS, BAL, Lucid) or equals a stored BIP's own title is dropped: these names identify proposals.
3. **TARGETS only when explicit.** Only from developer-call chunks, and only when the evidence quote itself contains the proposal number, the upgrade name and a word or acronym of the stage (PFI/CFI/SFI/DFI or proposed, considered, scheduled, declined, activated). This re-check applies whatever validator produced the edge.

All other validated model edges (DISCUSSES, SPECIFIES, REFERENCES, SUPERSEDES) are kept. The policy version is part of each extraction job's payload and dedupe key; responses stay cached under `extract_v3`, so a later policy version can re-filter them without model calls.

## Retrospective effect on the existing samples (not validation)

Applying the policy to the stored extract_v3 outputs of the two samples is a retrospective check, **not** an independent validation: the validation sample's results were already seen when the policy was chosen. Numbers: `pilot-plan.md` §11.

## Population order and safety

1. **Deterministic pass first** (`aictl graph-populate`): structured and mention edges for every current version, with no model call.
2. **Model enrichment** (`graph_extract` jobs under this policy): each version's graph is rewritten once, in one transaction, with its deterministic edges **plus** the filtered model edges. A deterministic pass never overwrites a version that already holds model evidence. A failed or interrupted model job writes nothing, so the deterministic graph stays.
3. **Bounded batches** (`scripts/phase2/graph-production.sh`): each batch's worst-case ledger reservation is at most the batch bound, and the `-max-usd` gate gets the same bound. The cumulative application budget is $4.50 and the key limit $5. Strict-ZDR Azure routing, model settings and 18 RPM pacing are unchanged. After each batch, `aictl graph-verify` checks integrity, provenance, policy conformance, systematic failures, coverage, the provider audit and spending; any failure stops the run.

## Known limitations carried into the graph

- Model edges have measured precision of about 0.70 before this policy. The policy removes known error classes but has not been independently validated.
- Recall is incomplete. In the validation sample, the model returned 2 of 13 required REFERENCES citations and 0 of 3 required TARGETS decisions, and it missed some concepts and upgrades. Excluding model DEPENDS_ON lowers recall further where BIP text states a dependency that the `Requires` field lacks.
- Concepts remain the noisiest model output.
- Speaker-label identity limitations: graph/ontology.md.
