# Extraction pilot — annotation rules (v2.1, final, 2026-12-06)

Rules for writing the expected relationships of the extraction pilot sample (the gold set of `aictl extract-score`). They apply the approved ontology ([graph/ontology.md](../../graph/ontology.md)) and the extraction prompt (`internal/extract/prompts/extract_v1.md`) as written: the gold set expects what a model that follows the prompt exactly should return, no more and no less. Version 2 replaces the draft rules of 2026-12-05 after the senior review (changes at the end).

## 1. Every expected edge

1. **Stated in the chunk.** Only relationships the chunk itself states. Never fabricate a relationship to balance the type distribution.
2. **Exact evidence.** Each edge carries `evidence`: one contiguous quote from the chunk (at most 300 characters) that states the relationship on its own. If no single quote of that length supports the whole edge (for example the proposal and the upgrade are far apart in a transcript), the edge is *optional* and flagged (rule 6), not required.
3. **Same validator as the model.** `aictl extract-check` runs every expected edge through the validator applied to model output: allowed type and node types, stage and state values, a normalizable proposal number, the evidence found in the chunk, and nothing but DISCUSSES from a forum quotation. It also verifies that each chunk reference still resolves to the same stored text and that no chunk comes from a document of the frozen evaluation dataset.
4. **Names as written.** Upgrade names are kept as the text writes them (`Hegotá`, `Hegota`, `H-star`, `I-Star`); entity resolution merges them later, not the extractor. `target_aliases` lists other names a correct answer may use (a concept's synonyms or abbreviation, another spelling of the same upgrade); a model edge naming any of them matches, and a second edge to another alias of the same target counts as a false positive (a duplicate node).
5. **Required or optional.** Required edges count as hits or misses. *Optional* edges are ambiguous cases: if the model returns one it is not a false positive, and if it does not it is not a miss.
6. **Review flags.** `review` (on an edge or on a chunk) explains an ambiguity for the human reviewer: whether an edge should be required, optional or absent, or why a chunk has no edge although something looks tempting.

## 2. Proposals and numbers

1. A Proposal needs its number. Written forms `BIP 341`, `BIP-0341`, `BIP341`, `EIP-7805`, `EIP7805` all count.
2. **Bare numbers** (`7904`, `8205`) count as a proposal only when the chunk itself marks them as one:
   - a stage term applies to the number directly (`DFI 8205`);
   - it appears in the same list or sentence as prefixed proposals of the same scheme (`across 7928, 7778, 8037` next to `EIP-8037`);
   - the speaker introduces it as an EIP (`on to the various, EIPs. … we have, 7904`), with that introduction inside the evidence quote; or
   - the same number appears with its prefix elsewhere in the chunk.

   Otherwise a bare number that is plausibly a proposal is *optional* and flagged (`4788 impact`, `move to 8148`); numbers of pull requests, issues, blocks or devnets are never proposals.
3. **Nicknames.** A nickname naming exactly one proposal (Taproot = BIP 341, FOCIL = EIP-7805, ANYPREVOUT = BIP 118, Pay to Anchor/P2A = BIP 433, Dandelion = BIP 156, ePBS = EIP-7732, BAL = EIP-7928) is that proposal: it counts only when the chunk also gives the number, and it is never a Concept.
4. **Mangled transcriptions** (`EAP444`, `glamps in them`, `HECA`) are not resolved and create no edge, not even an optional one (owner decision, 2026-12-06). Nicknames without a number in the chunk (ePBS, BAL, Lucid) likewise create no Proposal; a correctly spelled placeholder upgrade name (`H-star`) is kept as written, without inferring its later name.

## 3. DISCUSSES (from a call or thread chunk)

1. **Proposal and Upgrade targets:** every proposal (rule 2) and named upgrade the chunk mentions, including future upgrades (`I-Star`, `H-star`) and upgrade components named as such (`Gloas`, `Amsterdam`, kept separate from `Glamsterdam`).
2. **Concept targets** are expected when the concept is:
   - an independent technical idea, in line with the ontology, such as a mechanism, protocol feature, data structure, cryptographic or consensus construct;
   - named in the chunk, not paraphrased;
   - substantively discussed: a decision, status, argument, explanation or question about it.

   A concept that meets the first two tests but is mentioned only in passing is *optional*.
3. **Not concepts:**
   - generic nouns (transactions, blocks, fees, nodes, wallets, testing, clients, security, open source);
   - products, software, clients, organizations and networks (Bitcoin Core, Knots, Geth, Prysm, Tor, Liquid);
   - devnet and testnet names;
   - process terms (headliner, CFI, agenda);
   - people;
   - a proposal's nickname or a parenthetical description of one proposal (`progressive containers` for EIP-7688).

   Borderline cases (for example a named network that is also a technology) are optional and flagged.

## 4. Forum chunks

1. The source of DISCUSSES is the thread ("this").
2. **Evidence-level attribution.** Evidence entirely inside a quotation (a quote header and its body count as one quotation) supports only DISCUSSES and is recorded as `forum_quote` (`quoted_only`). Evidence in the poster's own text is `forum_post`. Evidence that mixes both is rejected for every type except DISCUSSES, which is then not quoted only. The sample records `evidence_source` for every edge.
3. Authorship, participation and who said what are never extracted (deterministic edges only).
4. A forum statement about proposals ("BIP X includes that proposal") supports DISCUSSES; SPECIFIES, DEPENDS_ON, REFERENCES or SUPERSEDES need the poster to state that relationship explicitly in their own text.

## 5. Specification text (BIPs)

1. **SPECIFIES** (proposal → concept) when the chunk is the proposal's own text and either says the proposal defines, specifies or introduces the concept (`is specified below`, `this proposal specifies`), or gives the concept's normative definition (MUST/SHOULD rules or an algorithm the proposal defines).
   - Background, motivation, compatibility notes, acknowledgements and reference lists that merely use a concept are not SPECIFIES.
   - A proposal's own nickname is not a concept (rule 2.3).
2. **DEPENDS_ON** when the text says the proposal requires or builds on the other ("builds upon BIP 388").
3. **REFERENCES** when the text cites another proposal without a dependency (reference lists, "per BIP341").
4. **SUPERSEDES** (replacing → replaced):
   - `confirmed` when the text states the replacement as fact or status ("has been superseded and replaced with BIP 321", "This BIP replaces BIP 12"), even if history went otherwise; such cases are flagged;
   - `proposed` when a replacement is suggested;
   - a withdrawal "after BIP 393 proposed an alternative" or "a modification of an earlier BIP" is ambiguous and optional.

## 6. TARGETS and governance stages

1. **Stages:** PFI/"Proposed for" → `proposed`; CFI/"Considered for" → `considered`; SFI/"Scheduled for" → `scheduled`; DFI/"Declined for" → `declined`; live on mainnet → `activated`. `role: headliner` only when the text calls the proposal the headliner.
2. **Required** only when the chunk states a decision or status for a numbered proposal and a named upgrade, within one evidence quote. A section heading inside the quote can supply the upgrade (`Eip Proposals Glamsterdam` … `EIP-8080 … DFI'd`); such edges are flagged.
3. **Not a stage:**
   - intentions and proposals to decide ("intent to DFI", "you proposed SFI-ing this");
   - deferrals ("DFI deferred", "decision pushed");
   - aims ("target H-star headliner");
   - withdrawal (not a stage value);
   - devnet targets;
   - stage words without a proposal ("CFI EIPs proposed for devnets must…").

   These are genuine negatives and are flagged where tempting.
4. AI-generated summaries state stages only as the summary states them; machine transcripts need the decision in the quoted words.

## Final decisions (v2.1)

The project owner, with the senior reviewer, approved the five annotation groups on 2026-12-06:
- A, specification relationships;
- B, replacement relationships: SUPERSEDES records a replacement *claim* in the proposal text, not deployment status;
- C, governance decisions: no TARGETS for intended decisions or without sufficient evidence;
- D, entity resolution: no inferred identities from mangled text or nicknames; named products are not Concepts;
- E, forum attribution: quotation provenance kept, never speaker attribution.

The corrections that followed are rule 2.4 and the removal of the optional edges that depended on inference. The frozen sample and its verification log are kept privately outside Git; `docs/phase2/pilot-plan.md` records its counts and SHA-256.

## Changes from the draft rules (2026-12-05)

| Draft rule | v2 |
|---|---|
| DISCUSSES only for proposals and upgrades, "not concepts" | DISCUSSES → Concept expected for meaningful technical concepts (§3.2), as the ontology and prompt permit; generic nouns and names excluded (§3.3) |
| No evidence recorded | Exact evidence for every expected edge, checked by `aictl extract-check` with the model's validator (§1.2–1.3) |
| Bare numbers annotated case by case | Explicit contextualization rule (§2.2); uncontextualized numbers optional |
| All edges binary | Optional edges, aliases and review flags for ambiguity (§1.4–1.6) |
| Quotation attribution per chunk | Per evidence quote, recorded as `evidence_source`; mixed evidence rejected except for DISCUSSES (§4.2) |
| SPECIFIES on mention of a concept in a BIP | Only for definitional or normative text of the proposal (§5.1) |
