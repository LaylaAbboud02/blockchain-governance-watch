# Ontology — Blockchain Governance Watch (Phase 2, Track 1)

Approved before any extraction code (D-96). The extraction model may use **only** these node and edge types and properties; any other type, relation name or property is rejected and logged. Fields that Phase 1 already extracted with selectors (BIP preamble, Forkcast call metadata, BitcoinTalk post headers) are mapped deterministically and never asked of the model.

Ecosystems: `bitcoin` (bips.dev, bitcointalk.org) and `ethereum` (forkcast.org). The ecosystem is a property, not a node.

## Node types (6)

| Type | Key (identity) | Properties | Same entity when |
|---|---|---|---|
| **Proposal** | `BIP-<n>`, `EIP-<n>`, `ERC-<n>` (number without leading zeros) | `ecosystem`, `number`, `title`, `status`, `type`, `layer`, `has_document` (true only for a stored original specification, i.e. a BIP page) | Same scheme and number. `BIP 341`, `BIP-0341`, `bip-341`, `BIP341` normalize to `BIP-341`. EIPs and ERCs are mention-only entities (`has_document = false`): the corpus has no EIP specification pages. |
| **Contributor** | `<namespace>:<normalized name>` with namespace `bip-author`, `bitcointalk` or `forkcast-speaker` | `name`, `namespace` | Same namespace and normalized name (case-folded, diacritics transliterated, whitespace collapsed; a parenthetical affiliation such as "(Prysm)" is removed only when at least two name words remain, so "alex (ultra sound)" stays apart from "alex" (owner decision, M2 Batch B, D-101)). **Never merged across namespaces** and never by first name alone: a BitcoinTalk user, a BIP author and a call speaker with similar names stay separate nodes. Original spellings are kept as aliases. |
| **Concept** | `concept:<normalized name>` | `name`, `ecosystem` (optional) | Same normalized name (case-folded, hyphens and spaces unified, simple plural removed). A nickname that names exactly one proposal (for example "Taproot" for BIP 341, "FOCIL" for EIP-7805) is an **alias of that Proposal**, not a Concept; a Concept is an independent technical idea (for example "Schnorr signatures", "inclusion lists"). |
| **Upgrade** | `<ecosystem>:<name>` (e.g. `ethereum:glamsterdam`, `ethereum:fusaka`, `bitcoin:taproot-softfork`) | `name`, `ecosystem`, `components` | Same ecosystem and normalized name. Component (layer) names are recorded as `components` and aliases only when the source states they form the upgrade (e.g. Amsterdam (execution) + Gloas (consensus) → Glamsterdam); a component name alone is **not** assumed to mean the whole upgrade. |
| **DeveloperCall** | `forkcast:<series>/<number>` (e.g. `forkcast:acdc/166`) | `series`, `series_name`, `number`, `date`, `agenda_url` | Same series and number (deterministic, from Forkcast fields). |
| **ForumThread** | `bitcointalk:<topic_id>` | `topic_id`, `title`, `board`, `started`, `thread_complete` | Same topic ID (deterministic, from BitcoinTalk fields). |

## Edge types (8)

| Edge | Source → Target | Properties | Notes |
|---|---|---|---|
| **AUTHORED** | Contributor → Proposal | — | From the BIP `authors` field (deterministic, namespace `bip-author`). The model never infers authorship from forum or call text. |
| **DEPENDS_ON** | Proposal → Proposal | — | BIP `requires` field (deterministic) or an explicit dependency statement in specification text. |
| **SUPERSEDES** | Proposal → Proposal | `state`: `proposed` or `confirmed` | `confirmed` only from `replaces` / `proposed_replacement`-style status fields or explicit specification text; a suggestion in discussion is `proposed`. |
| **REFERENCES** | Proposal → Proposal | — | A specification cites another proposal without a dependency. |
| **DISCUSSES** | DeveloperCall or ForumThread → Proposal, Concept or Upgrade | `quoted_only` (true when every mention is inside a forum quotation), `mention_count` | One canonical edge per pair; `mention_count` is derived from active evidence, never stored as duplicate edges. |
| **SPECIFIES** | Proposal → Concept | — | The proposal defines or specifies the concept. |
| **TARGETS** | Proposal → Upgrade | `stage` (required): `proposed`, `considered`, `scheduled`, `declined` or `activated`; `role` (optional): `headliner` | Ethereum inclusion stages map PFI → proposed, CFI → considered, SFI → scheduled, DFI → declined; mainnet activation → activated. The **current** stage is the latest explicitly supported stage by call date, not the latest mention or a speculative remark; earlier stages are kept as history (one evidence row each). |
| **PARTICIPATED_IN** | Contributor → DeveloperCall or ForumThread | `role`: `speaker`, `poster` or `thread_starter` | Deterministic from transcript speaker prefixes and post headers. Nested or flattened forum quotations never create attribution. |

## Provenance (every node and edge)

Each piece of evidence records: chunk ID, document ID and version ID, source URL, supporting text, source span (byte offsets in the stored chunk evidence text, which the chunk's `source_spans` map to the block text) or structured field path (e.g. `fields.requires[0]`), `source_kind` (`structured_metadata`, `spec_text`, `forum_post`, `forum_quote`, `transcript_machine`, `editorial_ai`), modality, the relevant date (call date, post date, BIP assigned date) and, for model output, the extraction model and prompt version. Supporting text must match the stored source after deterministic whitespace normalization; generated prefixes, enrichment and redaction markers are never evidence.

## Extraction and validation rules

1. Deterministic first: BIP preamble fields, Forkcast call metadata and speakers, BitcoinTalk topics, posters and post dates become nodes and edges without the model.
2. The model receives one chunk with its heading context and returns JSON validated against a strict schema of these types; invalid JSON, unknown types, a source/target type not allowed for the edge, or a supporting span not found in the chunk are rejected and logged.
3. Forum opinions and AI-generated Forkcast summaries keep their `source_kind`; answers must present them as such, never as confirmed facts.
4. When a page gets a new version, the evidence of its old version is removed and edges left without evidence are deleted (assignment Part C.5).
5. Entity resolution is conservative (D-100): only the normalized keys above identify an entity; there is no fuzzy or model-based merging. Merges of differing spellings and near misses kept separate are listed for the 20-case hand check (`aictl graph-entities`).
6. Explicitly numbered proposal mentions (`BIP 341`, `EIP-7805`) in call and forum chunks become DISCUSSES edges deterministically (D-100), with quotation attribution; a mention never creates any other relationship. A number glued to a Forkcast summary timestamp (`EIP-80451:12:44`, `EIP00:18:25`) names no proposal: the intended number is never guessed (D-101).
7. Model edges pass extract_v3's deterministic evidence rules (D-101): devnets and testnets are never Upgrades; a Concept name has at most 4 words, is not only a numbered proposal's parenthetical description, and a discussed Concept has a statement (at least 6 words) as evidence; every Proposal other than the chunk's own document has its number in the evidence; TARGETS evidence names the upgrade and states the stage.

### Limitations of speaker-label normalization

Contributor identity comes from labels as the sources print them, without any directory of people:
- **Forkcast speaker labels are free text** chosen by participants in the video call: the same person appears as `Marius van der Wijden`, `Marius Van Der Wijden (M)`; as a bare first name (`gary`, `Gary`) or with a client (`gary (geth)`); or as a handle (`potuz`, `jochem-brouwer (bk)`, `jochem-brouwer (fairphone)`). Two-word names merge across affiliations and case; single-word labels merge only by case and keep any affiliation, so one person may be several nodes (under-merging, by design).
- **Case-only merges of single words** (`Spencer`/`spencer`, `Vitalik`/`vitalik`, `Emma`/`emma`, `Gary`/`gary`) are accepted by the owner but can join two different people who share a first name within one namespace.
- **Different people with the same full name** in one namespace would be merged; nothing in the sources distinguishes them.
- **Pipe affiliations** (`Ahmad Bitar | Nethermind`) are not stripped, and handles versus real names (`draganrakita` vs `Dragan Rakita`) are not linked: these stay separate nodes.
- Labels are never linked across namespaces (a BIP author, a BitcoinTalk user and a call speaker), and initials are kept as written (`Karim T.`).
- **Initials and affiliations (ER26, owner decision 2026-12-08):** an initial (`T.`, `K`) is not a full name word, so `Karim T. (matkt)` keeps its affiliation and stays apart from `Karim T.` (corrected in the production graph by a cache-only rebuild).
- **Upgrade names from machine transcripts** are taken as spoken and transcribed (`Glamstadom`, `Hagota`, `Fushaka`). Upgrade keys are never fuzzy-matched. A reviewed, explicit alias list (`upgrade_aliases_v1`, `internal/extract/upgrade_aliases.go`, 42 entries) maps unambiguous variants to Glamsterdam, Fusaka, Hegota, H-star, I-star, Pectra and BPO1, keeping the written spelling as an alias. Ambiguous forms stay separate nodes: `Lamsterdam` (Amsterdam?), `Husaka` (Osaka?), `HECA`/`Heka` (the separate star name of the consensus fork), truncations such as `Glam`; 54 such variants remain.
- Speaker attribution itself depends on the machine transcript's turn labels; a mislabelled turn gives a wrong PARTICIPATED_IN edge that no rule can detect.
