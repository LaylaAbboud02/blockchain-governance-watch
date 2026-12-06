# Verified evaluation dataset

Read-only human reference. Required facts are distinguished from optional context.

## Q01 — single_fact
**Question:** According to the Deployment section of BIP 110, what miner signalling threshold does activation require, and for how long do the new rules stay active after activation?
**Expected answer:** BIP 110 requires 1109 of 2016 blocks (55%) to signal, and its rules stay active for 52416 blocks (about one year) after activation.

Required facts:
- F1: Signalling threshold is 1109/2016 blocks (55%).
- F2: active_duration is 52416 blocks (~1 year after activation).

**Answer evidence**
- https://bips.dev/110/ | version ID 86 | block 122 | spec_text | …2025) | timeout: NO_TIMEOUT | min_activation_height: 0 | max_activation_height: 965664 (~September 1, 2026) | active_duration: 52416 blocks (~1 year after activation) | threshold: 1109/2016 (55%)

## Q02 — single_fact
**Question:** In BIP 350 (Bech32m), what constant replaces the constant 1 that Bech32 XORs into its checksum?
**Expected answer:** 0x2bc830a3.

Required facts:
- F1: Bech32m replaces the constant 1 with 0x2bc830a3.

**Answer evidence**
- https://bips.dev/350/ | version ID 176 | block 12 | spec_text | Bech32m modifies the checksum of the Bech32 specification, replacing the constant 1 that is xored into the checksum at the end with 0x2bc830a3. The resulting checksum verification and creation algorithm (in Python, cf. the code in Bech32 section):

## Q03 — single_fact
**Question:** What Status, Type and Layer does the bips.dev preamble give for BIP 54 (Consensus Cleanup)?
**Expected answer:** Status Complete, Type Specification, Layer Consensus (soft fork).

Required facts:
- F1: Status: Complete.
- F2: Type: Specification.
- F3: Layer: Consensus (soft fork).

**Answer evidence**
- https://bips.dev/54/ | version ID 43 | fields.status | structured_metadata | Complete
- https://bips.dev/54/ | version ID 43 | fields.type | structured_metadata | Specification
- https://bips.dev/54/ | version ID 43 | fields.layer | structured_metadata | Consensus (soft fork)

## Q04 — single_fact
**Question:** According to BIP 95, what proof-of-work limit does Testnet 5 use, and what approximate minimum difficulty does it correspond to?
**Expected answer:** The proof-of-work limit (maximum target) is 0x1a0fffff in compact nBits encoding, corresponding to a minimum difficulty of approximately 1,000,000.

Required facts:
- F1: Proof-of-work limit is 0x1a0fffff (compact encoding, nBits).
- F2: Minimum difficulty is approximately 1,000,000.

**Answer evidence**
- https://bips.dev/95/ | version ID 74 | block 15 | spec_text | The proof-of-work limit (the maximum target) is 0x1a0fffff in compact encoding (nBits), corresponding to a minimum difficulty of approximately 1,000,000.

## Q05 — single_fact
**Question:** Which EIP was selected as the Hegota consensus-layer headliner during ACDC #175, and what inclusion stage did Forkcast’s AI-generated Decisions summary report?
**Expected answer:** EIP-7805 (FOCIL) was selected as the headliner. Forkcast’s Decisions summary reports SFI. The transcript expresses uncertainty about that stage, and the Action Items section mentions creating a CFI pull request. The precise inclusion stage is not independently confirmed.

Required facts:
- F2: EIP-7805 (FOCIL) was selected as Hegota headliner.
- F3: AI-generated Decisions summary reports SFI; transcript is tentative and the Action Items section mentions a CFI PR. Do not claim independently confirmed SFI.

Optional context:
- F1: The 2026-02-19 ACDC call is ACDC #175.

**Answer evidence**
- https://forkcast.org/calls/acdc/175/ | version ID 835 | fields.call_date | structured_metadata | 2026-02-19
- https://forkcast.org/calls/acdc/175/ | version ID 835 | block 8 | editorial_ai | EIP-7805 selected as Headliner; moved to SFI for Hegotá00:13:24 | 2D PeerDAS partial reconstruction proposal DFI'd for Hegotá00:14:04
- https://forkcast.org/calls/acdc/175/ | version ID 835 | block 29 | transcript | FOCIL will be the headliner on the CL side for Hegota. I will triple check the process, just to make sure I don't do anything, incorrect here, but I believe that means we SFI FOCIL for Hegota. And then we would DFI, this 2D PeerDAS proposal for now. Yeah
- https://forkcast.org/calls/acdc/175/ | version ID 835 | block 10 | editorial_ai | Justin Traglia: Rename EIP-7805 to Heze after consensus-specs PR merge00:14:13 | stokes: Create CFI PR for FOCIL as Hegotá headliner00:15:28

## Q06 — single_fact
**Question:** According to the Decisions summary of ACDC #192, at what epoch and time is the Hoodi Glamsterdam upgrade set?
**Expected answer:** Epoch 143616, December 15, 2026 at 19:12 UTC (AI-generated Forkcast summary of ACDC #192, held 2026-11-26).

Required facts:
- F1: Hoodi Glamsterdam upgrade epoch 143616.
- F2: December 15, 2026 at 19:12 UTC.

**Answer evidence**
- https://forkcast.org/calls/acdc/192/ | version ID 767 | block 8 | editorial_ai | …yload block-hash verification) for Glamsterdam over PR 5820; a cleaner fix may be revisited in Heze00:38:36 | Hoodi Glamsterdam upgrade set for Epoch 143616, December 15, 2026 at 19:12 UTC00:43:13 | No decision on FOCIL today; status quo (SFI headliner) holds until…

## Q07 — single_fact
**Question:** In the ACDC #192 transcript, which hash function did Kevaundray Wedderburn say had been proposed for Ethereum's hash-based cryptography, and which signature schemes did he name for the consensus layer and the execution layer?
**Expected answer:** Keccak256. He named leanXMSS as the CL signature scheme and leanSPHINCS as the EL signature scheme (leanVM is also covered).

Required facts:
- F1: Proposed hash function: Keccak256.
- F2: CL signature scheme: leanXMSS.
- F3: EL signature scheme: leanSPHINCS.

**Answer evidence**
- https://forkcast.org/calls/acdc/192/ | version ID 767 | block 134 | transcript | [01:37:41] Kevaundray Wedderburn: Okay, so we put out a post recently that is proposing to use Keccak256 as the hash function for our hash-based cryptography. So this will include leanVM, but also leanXMSS, which is the signature scheme on the CL, and leanSPHINCS, which is the signature scheme on the EL.

## Q08 — single_fact
**Question:** Who started the BitcoinTalk topic 'BIP 110: Reduced Data Temporary Softfork', when, and how much of the topic does the corpus contain?
**Expected answer:** ABCbits started it on October 28, 2025, 08:29:11 AM. The topic has 3 pages, and the corpus holds only the first page (20 posts), so the stored thread is incomplete.

Required facts:
- F1: Topic starter: ABCbits.
- F2: First post: October 28, 2025, 08:29:11 AM.
- F3: Topic has 3 pages; only page 1 (20 posts) is stored; thread_complete = false.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.author | structured_metadata | ABCbits
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.posted | structured_metadata | October 28, 2025, 08:29:11 AM
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.topic_pages | structured_metadata | 3
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.posts | structured_metadata | 20
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.thread_complete | structured_metadata | false

## Q09 — single_fact
**Question:** In the BitcoinTalk topic 'Where can I see nodes that signal for BIP 110', which user first posted links for BIP 110 signalling statistics and possible outcomes, and what were the two links?
**Expected answer:** ertil (Post 2) posted https://wickedsmartbitcoin.com/bip110_signaling for statistics and https://forkalicious.supertestnet.org/ for possible outcomes. Karl_3000 and ABCbits later quoted these links, but they are ertil's.

Required facts:
- F1: The links were first posted by ertil (Post 2).
- F2: Statistics: wickedsmartbitcoin.com/bip110_signaling.
- F3: Possible outcomes: forkalicious.supertestnet.org.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5583901.0 | version ID 312 | block 3 | forum_post | Some statistics: https://wickedsmartbitcoin.com/bip110_signaling Possible outcomes: https://forkalicious.supertestnet.org/

## Q10 — single_fact
**Question:** In the BitcoinTalk topic 'BIP352 (Silent Payments) scaling bottleneck for automated nodes', what problem did the opening post report, and where did BattleDog suggest running the scanner?
**Expected answer:** CryptoVoyager24 reported that Silent Payments scanning maxed the server CPU at 100% on curve calculations and froze the node when 3 or 4 blocks arrived at once, so regular zero-conf payments were missed. BattleDog suggested running the scanner as a separate process, preferably in Rust or C++ with libsecp256k1, consuming transaction and block data as a stream instead of repeatedly polling RPC. These are forum statements, not established facts.

Required facts:
- F1: Opening post: CPU stuck at 100% on curve calculations; node freezes when 3-4 blocks arrive; zero-conf payments missed.
- F2: BattleDog: separate scanner process, preferably Rust or C++ with libsecp256k1, consuming data as a stream rather than polling RPC.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5577991.0 | version ID 428 | block 1 | forum_post | …e tweak. the math just nukes the python script. When 3 or 4 blocks drop at once the node straight up freezes. cpu is stuck at 100 percent doing curve calculations so we miss regular zero-conf payments. Is there a better way to scale the view key s…
- https://bitcointalk.org/index.php?topic=5577991.0 | version ID 428 | block 3 | forum_post | …eceiver logic goes to die. If you are handling real traffic, the scanner wants to live in a separate process, preferably Rust or C++ with libsecp256k1 doing the ugly lifting, and it should consume tx/block data as a stream, not by repeatedly poking RPC. What u…

## Q11 — multi_source
**Question:** BIP 360 is titled “Pay-to-Merkle-Root (P2MR)” in the corpus. What output-type name did the original June 2025 text of the opening post of the BitcoinTalk topic “Is the proposed BIP 360 the correct way to achieve quantum attack resistance?” use, and what does the stored BIP 360 say P2MR removes compared with P2TR?
**Expected answer:** The original June 2025 forum text described Pay to Quantum Resistant Hash (P2QRH); a later edit acknowledges the change to P2MR. The stored BIP 360 proposes P2MR via a soft fork and removes the P2TR key path spend by omitting the internal key and tap tweak step.

Required facts:
- F1: Original text of the forum opening post names Pay to Quantum Resistant Hash (P2QRH), distinct from its later edit.
- F2: BIP 360 (current title P2MR) proposes a new output type via soft fork.
- F3: P2MR removes the P2TR key path spend (no internal key, no tap tweak) for quantum resistance.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5546090.0 | version ID 261 | block 1 | forum_post | …project called QuBit, which will propose more related BIPs in the future. The BIP proposes a new output type, Pay to Quantum Resistant Hash (P2QRH). Basically, you could create a new set of quantum resistant addresses starting with bc1r. Initially…
- https://bips.dev/360/ | version ID 180 | block 2 | spec_text | This document proposes a new output type: Pay-to-Merkle-Root (P2MR), via a soft fork. P2MR outputs operate with nearly the same functionality as P2TR (Pay-to-Taproot) out…
- https://bips.dev/360/ | version ID 180 | block 60 | spec_text | A P2MR output is similar to a P2TR output (as defined in BIP 341); however, unlike P2TR outputs, we disable the key path spend for the benefit of quantum resistance by omitting the internal key and the tap tweak step. A P2MR output is then a SegWit version 2 byte followed b…
- https://bitcointalk.org/index.php?topic=5546090.0 | version ID 261 | block 1 | forum_post | BIP-360 has now been accepted as a draft but it has been changed substantially. It now does not provide complete quantum attack resistance, but instead a mechanism called P2MR to create Taproot scripts easily without exposing the key path, which is quantum vulnerable.

## Q12 — multi_source
**Question:** According to its changelog, when and why was BIP 110 marked Closed? And according to athanred in the BitcoinTalk topic 'A question on the BIP110 chain and lack of replay protection', how can a user keep transactions from being replayed on the BIP 110 chain?
**Expected answer:** BIP 110 v1.0.1 marked it Closed on August 9, 2026, following a chain split with stalled mining. In response to a quoted question, athanred said that a transaction valid on Bitcoin but invalid on BIP 110 would not be replayed there. The participant also said one correctly split coin as an input makes all outputs split, subject to their caveat that a miner might create identical coinbase transactions on both chains and reunite them. These are attributed forum claims, not independently verified advice.

Required facts:
- F1: BIP 110 v1.0.1 (2026-08-09): marked Closed following a chain split with stalled mining.
- F2: athanred: a transaction valid on Bitcoin but invalid on BIP 110 would not be replayed there.
- F3: athanred: one correctly split coin as input splits outputs, with the caveat about identical coinbase transactions reuniting them.

**Answer evidence**
- https://bips.dev/110/ | version ID 86 | block 135 | spec_text | 1.0.1 (2026-08-09): Mark as Closed, following a chain split with stalled mining | 1.0.0 (2026-06-25): Advance to Complete | 0.0.4 (2026-02-04):…
- https://bitcointalk.org/index.php?topic=5592864.0 | version ID 301 | block 13 | forum_post | Then, your transaction won't be replayed. It is as simple as that, and I already splitted my coins on August 8th, to demonstrate publicly, that it can…
- https://bitcointalk.org/index.php?topic=5592864.0 | version ID 301 | block 12 | forum_quote | what happens if I create a valid transaction on the Bitcoin chain but invalid on BIP110
- https://bitcointalk.org/index.php?topic=5592864.0 | version ID 301 | block 16 | forum_post | If you have correctly splitted coins, then they will remain splitted. Unless some miner will take an effort, to make identical coinbase transaction on both chains, and re-unite them, which is hard to do, and probably nobody would try it. Which means, that once your splitted coin touches any other unsplitted ones, everything within a given transaction will be splitted correctly. If you have a transaction, making 100 new outputs, and you include just a single splitted coin as your input, then all 100 outputs are splitted correctly, and won't be replayed on their chain.

## Q13 — multi_source
**Question:** What problem did NotATether report in the BitcoinTalk topic 'Testnet4 is unreliable', and what does BIP 95 change in Testnet 5 to address exploitation of Testnet 4's rules?
**Expected answer:** NotATether reported unconfirmed faucet transactions and apparent empty-block mining. BIP 95 removes the Testnet 4 difficulty exception, raises the minimum difficulty and enforces BIP 54 consensus rules from block 1.

Required facts:
- F1: Forum: faucet transactions unconfirmed; miners mining empty blocks (NotATether).
- F3: BIP 95: Testnet 5 removes the Testnet 4 difficulty exception.
- F4: BIP 95 raises minimum difficulty and enforces BIP 54 consensus rules from block 1.

Optional context:
- F2: Forum opinion: the 20-minute minimum-difficulty rule incentivises empty difficulty-1 blocks (Antidote47k).

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5589384.0 | version ID 365 | block 1 | forum_post | …for something serious. Faucets and acquiring bitcoins are not the issue. The issue is, strangely enough, that my faucet transactions never get confirmed, because nobody is mining them. Everybody just seems to be mining empty blocks and there's a small chance tha…
- https://bitcointalk.org/index.php?topic=5589384.0 | version ID 365 | block 3 | forum_post | That sounds frustrating, from what I’ve been reading I think aside from the lack of miners, the 20mins minimum difficulty rule on testnet4 may have unintentionally created an incentive for miners to race for difficulty 1 blocks. Since a…
- https://bips.dev/95/ | version ID 74 | fields.requires | structured_metadata | ["54"]
- https://bips.dev/95/ | version ID 74 | block 1 | spec_text | Testnet 5 is a new test network intended to replace Testnet 4. Testnet 5 removes the difficulty exception defined in Testnet 4. Sustained exploitation of this exception has made the network difficult to use for testing. Additionally, Testnet 5 raises the minimum difficulty and enforces the consensus rules specified in BIP 54 from block 1.

## Q14 — multi_source
**Question:** Compare the post-quantum proposals in the corpus: what does Bitcoin’s BIP 360 propose and what is its status, and which EIPs does the AI-generated Decisions summary of ACDE #247 report were moved to CFI for Hegota as a post-quantum EOA migration path?
**Expected answer:** BIP 360 is Draft and proposes P2MR via a soft fork, removing the key path spend for quantum resistance. The AI-generated Forkcast Decisions summary reports EIP-8151 and EIP-8298 (SETCODEFROM) moved to CFI for Hegota as a paired post-quantum EOA migration path.

Required facts:
- F1: BIP 360 status Draft; proposes P2MR via soft fork, removing the key path spend.
- F2: Forkcast AI-generated Decisions summary reports EIP-8151 and EIP-8298 moved to CFI for Hegota as a paired PQ EOA migration path.

Optional context:
- F3: Transcript: the pairing allows transition to post-quantum without relying on ECDSA (CPerezz).

**Answer evidence**
- https://bips.dev/360/ | version ID 180 | fields.status | structured_metadata | Draft
- https://forkcast.org/calls/acde/247/ | version ID 778 | block 8 | editorial_ai | …d to Proposed for Hegota; decision deferred to next call00:44:51 | EIP-5920 moved to CFI for Hegota00:48:24 | EIP-8151, EIP-8298 moved to CFI for Hegota; paired as PQ EOA migration path00:48:24 | EIP-8360, EIP-4758 moved to CFI for Hegota; paired; fix for issue…
- https://forkcast.org/calls/acde/247/ | version ID 778 | block 87 | transcript | …is should be paired directly with SETCODEFROM both together, as the combination of both is what allows you to transition into post-quantum, without no longer relying on your ECDSA and taking all the funds and positions and whatever you have with yo…
- https://bips.dev/360/ | version ID 180 | block 2 | spec_text | This document proposes a new output type: Pay-to-Merkle-Root (P2MR), via a soft fork. P2MR outputs operate with nearly the same functionality as P2TR (Pay-to-Taproot) outputs, but with the key path spend removed.

## Q15 — multi_source
**Question:** Which values does BIP 3 allow in a BIP's Status header? And according to the ACDC #171 transcript, what does CFI mean for an EIP and when does it become SFI?
**Expected answer:** BIP 3 allows Draft, Complete, Deployed or Closed. In the ACDC #171 transcript (2025-12-11), CFI means the EIP is 'considered for inclusion'. Once it is ready to put on devnets and into the R&D process, it becomes SFI.

Required facts:
- F1: BIP 3 Status values: Draft, Complete, Deployed, Closed.
- F2: ACDC #171: CFI = considered for inclusion.
- F3: ACDC #171: becomes SFI once ready for devnets / the R&D process.

**Answer evidence**
- https://bips.dev/3/ | version ID 4 | block 27 | spec_text | …racters)>
  Authors: <Authors’ names and email addresses>
* Deputies: <Deputies’ names and email addresses>
  Status: <Draft | Complete | Deployed | Closed>
  Type: <Specification | Informational | Process>
  Assigned: <Date of number assignment (yyyy-mm-dd), or "?"…
- https://forkcast.org/calls/acdc/171/ | version ID 851 | block 68 | transcript | …heduled. And then we move forward to the usual process where, okay, you know, we CFI something to say, again, it's being considered for inclusion. As soon as we are ready to put it onto DevNets and the R&D process, it becomes SFI. And, you know, I think sort of the only shortcut there with the headline…

## Q16 — multi_source
**Question:** The BitcoinTalk topic 'Silent Payments: current states.' lists the authors of BIP 375. Who does that post name, and who does the BIP 375 preamble in the corpus list?
**Expected answer:** The forum post (satscraper, June 14, 2026) names Andrew Toth, Ruben Somsen and Sebastian Falbesoner. The bips.dev preamble lists Andrew Toth, Ava Chow and josibake. The two disagree, and the BIP preamble is the authoritative source for authorship.

Required facts:
- F1: Forum post attributes BIP 375 to Andrew Toth, Ruben Somsen, Sebastian Falbesoner.
- F2: BIP 375 preamble authors: Andrew Toth, Ava Chow, josibake.
- F3: The sources conflict; authorship comes from the preamble.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 5 | forum_post | 3) BIP375, sending Silent Payments with PSBTs, Authors: Andrew Toth, Ruben Somsen, Sebastian Falbesoner, BIP's status: Draft, last commits: Apr 28, 2026 Some major…
- https://bips.dev/375/ | version ID 187 | fields.authors | structured_metadata | ["Andrew Toth", "Ava Chow", "josibake"]

## Q17 — multi_hop
**Question:** BIP 1 names a proposed replacement, and that replacement names its own proposed replacement. Which BIP is at the end of this chain, what is its status, and who wrote it?
**Expected answer:** BIP 1 (Closed) → BIP 2 (Closed) → BIP 3 'Updated BIP Process', status Deployed, authored by Murch.

Required facts:
- F1: BIP 1 Proposed-Replacement: BIP 2.
- F2: BIP 2 replaces BIP 1 and has Proposed-Replacement: BIP 3.
- F3: BIP 3 replaces BIP 2; status Deployed.
- F4: BIP 3 author: Murch.

**Answer evidence**
- https://bips.dev/1/ | version ID 5 | fields.proposed_replacement | structured_metadata | ["2"]
- https://bips.dev/2/ | version ID 7 | fields.replaces | structured_metadata | ["1"]
- https://bips.dev/2/ | version ID 7 | fields.proposed_replacement | structured_metadata | ["3"]
- https://bips.dev/3/ | version ID 4 | fields.replaces | structured_metadata | ["2"]
- https://bips.dev/3/ | version ID 4 | fields.status | structured_metadata | Deployed
- https://bips.dev/3/ | version ID 4 | fields.authors | structured_metadata | ["Murch"]

## Q18 — multi_hop
**Question:** BIP 460 requires several other BIPs. Which author of those required BIPs also wrote BIP 460, and which BIP does BIP 460 require directly that each of its other required BIPs also requires?
**Expected answer:** Fabian Jahr authored BIP 460, co-authored BIP 458 and authored BIP 459. The shared dependency is BIP 340: BIP 460 directly requires 340, 341, 458 and 459, and each of 341, 458 and 459 also requires 340.

Required facts:
- F1: BIP 460 requires 340, 341, 458, 459; author Fabian Jahr.
- F2: BIP 458 authors include Fabian Jahr; requires 340.
- F3: BIP 459 author Fabian Jahr; requires 340.
- F4: BIP 341 requires 340.

Optional context:
- F5: BIP 340 is Schnorr Signatures for secp256k1.
- F6: BIP 340 authors: Pieter Wuille, Jonas Nick and Tim Ruffing.

**Answer evidence**
- https://bips.dev/460/ | version ID 219 | fields.requires | structured_metadata | ["340", "341", "458", "459"]
- https://bips.dev/460/ | version ID 219 | fields.authors | structured_metadata | ["Fabian Jahr"]
- https://bips.dev/458/ | version ID 217 | fields.authors | structured_metadata | ["Tim Ruffing", "Jonas Nick", "Fabian Jahr"]
- https://bips.dev/458/ | version ID 217 | fields.requires | structured_metadata | ["340"]
- https://bips.dev/459/ | version ID 218 | fields.authors | structured_metadata | ["Fabian Jahr"]
- https://bips.dev/459/ | version ID 218 | fields.requires | structured_metadata | ["340"]
- https://bips.dev/341/ | version ID 168 | fields.requires | structured_metadata | ["340"]
- https://bips.dev/340/ | version ID 167 | title | structured_metadata | BIP 340: Schnorr Signatures for secp256k1
- https://bips.dev/340/ | version ID 167 | fields.authors | structured_metadata | ["Pieter Wuille", "Jonas Nick", "Tim Ruffing"]
- https://bips.dev/341/ | version ID 168 | fields.authors | structured_metadata | ["Pieter Wuille", "Jonas Nick", "Anthony Towns"]

## Q19 — multi_hop
**Question:** Testnet 5's BIP lists a required BIP. What is that required BIP's title and status, and who wrote it?
**Expected answer:** BIP 95 (Testnet 5) requires BIP 54 'Consensus Cleanup', status Complete, by Antoine Poinsot and Matt Corallo.

Required facts:
- F1: BIP 95 requires BIP 54.
- F2: BIP 54 title: Consensus Cleanup; status Complete.
- F3: BIP 54 authors: Antoine Poinsot, Matt Corallo.

**Answer evidence**
- https://bips.dev/95/ | version ID 74 | fields.requires | structured_metadata | ["54"]
- https://bips.dev/54/ | version ID 43 | title | structured_metadata | BIP 54: Consensus Cleanup
- https://bips.dev/54/ | version ID 43 | fields.status | structured_metadata | Complete
- https://bips.dev/54/ | version ID 43 | fields.authors | structured_metadata | ["Antoine Poinsot", "Matt Corallo"]

## Q20 — multi_hop
**Question:** The opening post of the BitcoinTalk topic 'How do developers decide whether a Bitcoin upgrade will be a soft or hard fork?' calls BIP 110 a hard fork. What layer does BIP 110's own preamble give, which earlier BIP's deployment mechanism does BIP 110 say it uses a modified version of, and who wrote that earlier BIP?
**Expected answer:** BIP 110's preamble gives Layer 'Consensus (soft fork)', which contradicts the forum claim. BIP 110 says it 'uses a modified version of BIP9'. BIP 9 (Version bits with timeout and delay) was written by Pieter Wuille, Peter Todd, Greg Maxwell and Rusty Russell.

Required facts:
- F1: Forum opening post (standardnepo) claims BIP110 is a hard fork.
- F2: BIP 110 layer: Consensus (soft fork).
- F3: BIP 110 deployment uses a modified version of BIP9.
- F4: BIP 9 authors: Pieter Wuille, Peter Todd, Greg Maxwell, Rusty Russell.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5596302.0 | version ID 260 | block 1 | forum_post | …ing about Bitcoin vaults today, and I saw that they would be introduced through a soft fork. I also know that BIP110 is a hard fork because I’ve read quite a bit about it on the forum. This might be a silly question for developers, but I’m n…
- https://bips.dev/110/ | version ID 86 | fields.layer | structured_metadata | Consensus (soft fork)
- https://bips.dev/110/ | version ID 86 | block 121 | spec_text | This deployment uses a modified version of BIP9 with the following parameters:
- https://bips.dev/9/ | version ID 8 | fields.authors | structured_metadata | ["Pieter Wuille", "Peter Todd", "Greg Maxwell", "Rusty Russell"]

## Q21 — multi_hop
**Question:** Of the five BIPs enumerated in the opening post of the BitcoinTalk topic “Silent Payments: current states.”, which explicitly list BIP 341 (Taproot) in their Requires field?
**Expected answer:** BIP 352 and BIP 392. BIP 374 has no Requires field; BIPs 375 and 376 do not directly list BIP 341. Indirect dependencies are not counted.

Required facts:
- F1: The five numbered entries in the opening post are BIPs 352, 374, 375, 376 and 392.
- F2: BIP 352 requires 341.
- F3: BIP 392 requires 341.
- F4: BIP 374 has no Requires field; BIP 375 requires 352, 370, 374; BIP 376 requires 352, 370, 371. No indirect dependencies counted.

**Answer evidence**
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 1 | forum_post | …ellman algorithm. The aim of this post is to ennumarate the full stack of silent payments as it stands today. 1) BIP352, the core protocol (ECDH, addresses, scanning, etc..) Authors: Josiah Baker, Ruben Somsen, Sebastian Falbesoner. BIP's status: v…
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 9 | forum_post | 5) BIP392, Silent Payment Output Script Descriptors. Authors:Craig Raw , BIP's status: Draft, last commits: Mar 5, 2026 Some major points BIP392 specifies:
- https://bips.dev/352/ | version ID 178 | fields.requires | structured_metadata | ["340", "341", "350"]
- https://bips.dev/392/ | version ID 202 | fields.requires | structured_metadata | ["341", "350", "352", "380"]
- https://bips.dev/375/ | version ID 187 | fields.requires | structured_metadata | ["352", "370", "374"]
- https://bips.dev/376/ | version ID 188 | fields.requires | structured_metadata | ["352", "370", "371"]
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 3 | forum_post | 2) BIP374, Discrete Log Equality Proofs (DLEQ). Authors: Andrew Toth, Ruben Somsen, Sebastian Falbesoner, BIP's status: Draft, last commits: Apr 28, 2026 Some major points BIP352 specifies:
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 5 | forum_post | 3) BIP375, sending Silent Payments with PSBTs, Authors: Andrew Toth, Ruben Somsen, Sebastian Falbesoner, BIP's status: Draft, last commits: Apr 28, 2026 Some major points BIP375 specifies:
- https://bitcointalk.org/index.php?topic=5585725.0 | version ID 333 | block 7 | forum_post | 4) BIP376 , spending Silent Payment Outputs with PSBTs. Authors: nymius (BDK contributor, pseudonymous), BIP's status: Draft, last commits: Apr 11, 2026 Some major points BIP376 specifies:
- https://bips.dev/374/ | version ID 186 | fields.bip | structured_metadata | 374

## Q22 — multi_hop
**Question:** Ethan Heilman co-authored two BIPs in the stored corpus. For each one, give its status and the number of distinct stored BitcoinTalk topics containing its BIP number, including quoted mentions and numbered BIP links but excluding alias-only mentions.
**Expected answer:** BIP 347 (OP_CAT in Tapscript), Complete: 3 distinct topics. BIP 360 (Pay-to-Merkle-Root), Draft: 10 distinct topics.

Required facts:
- F1: Ethan Heilman authored BIP 347 and BIP 360.
- F2: BIP 347 status Complete; mentioned in 3 topics (5558966, 5568016, 5568335).
- F3: BIP 360 status Draft; mentioned in 10 topics (5546090, 5546745, 5550298, 5551129, 5575787, 5578537, 5581303, 5583555, 5584912, 5588326).

**Answer evidence**
- https://bips.dev/347/ | version ID 173 | fields.authors | structured_metadata | ["Ethan Heilman", "Armin Sabouri"]
- https://bips.dev/360/ | version ID 180 | fields.authors | structured_metadata | ["Hunter Beast", "Ethan Heilman", "Isabel Foxen Duke"]
- https://bips.dev/347/ | version ID 173 | fields.status | structured_metadata | Complete
- https://bips.dev/360/ | version ID 180 | fields.status | structured_metadata | Draft
- https://bitcointalk.org/index.php?topic=5568016.0 | version ID 519 | block 5 | forum_post | …because it can be easily confused with existing OP_CAT proposal: https://github.com/bitcoin/bips/blob/master/bip-0347.mediawiki
- https://bitcointalk.org/index.php?topic=5558966.0 | version ID 529 | block 5 | forum_quote | …tions set by you Including the wait period which you can measure in block time. There's a current BIP in 2025 BIP 347 OP_CAT that would make such vault action easier
- https://bitcointalk.org/index.php?topic=5568335.0 | version ID 513 | block 34 | forum_quote | …because it can be easily confused with existing OP_CAT proposal: https://github.com/bitcoin/bips/blob/master/bip-0347.mediawiki
- https://bitcointalk.org/index.php?topic=5546090.0 | version ID 261 | block 1 | forum_post | Just today I stumbled upon the proposed BIP 360. It is still not an "official" BIP and was published as a draft by a developer Hunter Beast in December 2024.…
- https://bitcointalk.org/index.php?topic=5551129.0 | version ID 631 | block 1 | forum_post | If BIP360 is accepted, will people with no seed phrase wallet be able to recover their assets after the deadline? I was…
- https://bitcointalk.org/index.php?topic=5546745.0 | version ID 614 | block 39 | forum_post | ch post-quantum algorithm is really secure and future-proof enough. The guy who proposed "BIP 360" suggested to integrate more than one possible algorithm, so people can choose freely. But there's 
- https://bitcointalk.org/index.php?topic=5550298.0 | version ID 409 | block 1 | forum_post | ver their coins. The BIP requires a change to Bitcoin's consensus and prior activation of BIP-360, introducing P2QRH (quantum-resistant) outputs. The authors encourage an earlier adoption of quantu
- https://bitcointalk.org/index.php?topic=5575787.0 | version ID 440 | block 30 | forum_post |  size for the migration purpose (while estimate average "old" UTXO). I also recall one of BIP 360 author make speculation that 90% people/UTXO will migrate within 5 years, although it seems he don'
- https://bitcointalk.org/index.php?topic=5578537.0 | version ID 418 | block 5 | forum_post | ddress will also be exposed and be susceptible to quantum threat. The proposal for now is BIP360 which I do not think it makes bitcoin addresses that their public keys have been exposed to be prot
- https://bitcointalk.org/index.php?topic=5581303.0 | version ID 406 | block 1 | forum_post | ut (same as existing P2PKH stored on chain), -PQ sig schemes resolve unresolved issues in BIP360 "short exposure attacks" I understand there's still the unresolved issue of signing and key storage
- https://bitcointalk.org/index.php?topic=5583555.0 | version ID 395 | block 1 | forum_post | sed at the protocol level. One of the first practical approaches is already on the table: BIP360 / P2QR, where the public key is not placed in the output in advance, but is only revealed during th
- https://bitcointalk.org/index.php?topic=5584912.0 | version ID 377 | block 5 | forum_post |  fact, there are clear proposals for this, namely P2MR or pay-to-merk root addresses from BIP-360. These addresses (bc1z) are expected to be Bitcoin's first step as a measure to protect against qua
- https://bitcointalk.org/index.php?topic=5588326.0 | version ID 376 | block 22 | forum_post | ement it. That is the proceedings that even Pay-to-Merkle-Root (P2MR) is undergoing under BIP-360 proposal

## Q23 — multi_hop
**Question:** According to the stored Forkcast summaries, which EIP superseded EIP-7610 when it was moved to DFI for Glamsterdam? What is the most advanced explicitly recorded Hegota inclusion stage for that replacement, and at which call was it reported?
**Expected answer:** EIP-8253. The stored Forkcast summaries record CFI for Hegota at ACDE #246 on September 24, 2026. The SFI request was deferred at ACDE #245. The earlier Proposed stage at ACDE #236 is optional context.

Required facts:
- F1: ACDC #185: EIP-7610 moved to DFI for Glamsterdam; superseded by EIP-8253 targeting Hegota.
- F3: Forkcast summary: ACDE #246 (2026-09-24) records CFI for Hegota; highest explicitly recorded stage in the snapshot.
- F4: ACDE #245: Hegota SFI request for EIP-8253 deferred.

Optional context:
- F2: ACDE #236: EIP-8253 moved to Proposed for Hegota.

**Answer evidence**
- https://forkcast.org/calls/acdc/185/ | version ID 792 | block 12 | editorial_ai | EIP-7610 moved to DFI for Glamsterdam; not postponed — superseded by EIP-8253 targeting Hegota00:27:42 | Non-finality DevNet targeted for the week…
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 10 | editorial_ai | …rdam; full SELFDESTRUCT removal can't fit Glamsterdam1:11:59 | EIP-7709 moved to Proposed for Hegota1:12:59 | EIP-8253 moved to Proposed for Hegota1:21:19
- https://forkcast.org/calls/acde/246/ | version ID 782 | block 10 | editorial_ai | …ain PFI pending mainnet Glamsterdam data (≥30 days post-fork)1:7:44 | EIP-7906, EIP-8250, EIP-8272, EIP-7668, EIP-8253, EIP-3298, EIP-8131, EIP-8279 moved to CFI for Hegota; EIP-8131 and BAL byte floor EIP CFI'd as a bundle1:8:51 | EIP-8360 (TCREATE opcode): deferred — Glamsterdam…
- https://forkcast.org/calls/acde/245/ | version ID 786 | block 2 | editorial_ai | EIP-8253 (nonce bump for non-zero storage accounts, replacement for DFI'd EIP-7610) not added to Glamsterdam; Hegota SFI request deferred00:3:45
- https://forkcast.org/calls/acde/246/ | version ID 782 | fields.call_date | structured_metadata | 2026-09-24

## Q24 — multi_hop
**Question:** Which speakers appear in both transcripts of the Forkcast calls whose Decisions summaries report EIP-8037 moved to CFI and later to SFI for Glamsterdam? Treat the labels “Marius van der Wijden” and “Marius Van Der Wijden (M)” as the same speaker.
**Expected answer:** The calls are ACDT #066 (2026-01-19, CFI) and ACDE #236 (2026-05-07, SFI for Glamsterdam). Speakers in both: Andrew Ashikhmin, Barnabas, Ben Adams, jochem-brouwer, Maria Silva, Mario Vega, Marius van der Wijden (labelled 'Marius Van Der Wijden (M)' at ACDE #236), Potuz, Stefan Starflinger, Toni Wahrstätter and Łukasz Rozmej. That is 11 speakers.

Required facts:
- F1: ACDT #066 Decisions: EIP-8037 moved to CFI.
- F2: ACDE #236 Decisions: EIP-8037 (with others) moved to SFI for Glamsterdam.
- F3: Exact speaker intersection (11), after only the explicitly approved Marius alias: Andrew Ashikhmin, Barnabas, Ben Adams, Maria Silva, Mario Vega, Marius van der Wijden, Potuz, Stefan Starflinger, Toni Wahrstätter, jochem-brouwer, Łukasz Rozmej.

**Answer evidence**
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 10 | editorial_ai | …ntation details00:17:49 | ePBS devnet-0 excludes external builders and P2P bid broadcast (EIP-7732)00:29:01 | EIP-8037 moved to CFI; async iteration on dynamic pricing concerns00:53:08
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 10 | editorial_ai | EIP-7708, EIP-7778, EIP-7843, EIP-7954, EIP-7976, EIP-7981, EIP-8024, EIP-8037 moved to SFI for Glamsterdam00:13:24 | Target 200M gas floor for Glamsterdam (pending deposit limit fix)00:54:32 | EIP-8254 moved to Propo…
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 111 | transcript | [00:53:22] Andrew Ashikhmin:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 80 | transcript | [00:37:04] Andrew Ashikhmin:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 21 | transcript | [00:10:23] Barnabas:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 17 | transcript | [00:08:05] Barnabas:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 29 | transcript | [00:14:46] Ben Adams:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 23 | transcript | [00:13:21] Ben Adams:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 119 | transcript | [00:55:31] Maria Silva:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 28 | transcript | [00:14:23] Maria Silva:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 98 | transcript | [00:41:20] Mario Vega:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 154 | transcript | [01:14:31] Mario Vega:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 100 | transcript | [00:42:01] Marius van der Wijden:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 36 | transcript | [00:21:44] Marius Van Der Wijden (M):
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 67 | transcript | [00:27:27] Potuz:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 54 | transcript | [00:27:11] Potuz:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 17 | transcript | [00:07:59] Stefan Starflinger:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 21 | transcript | [00:11:04] Stefan Starflinger:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 27 | transcript | [00:12:54] Toni Wahrstätter:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 30 | transcript | [00:17:09] Toni Wahrstätter:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 146 | transcript | [01:08:50] jochem-brouwer:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 92 | transcript | [00:41:01] jochem-brouwer:
- https://forkcast.org/calls/acdt/066/ | version ID 844 | block 25 | transcript | [00:12:04] Łukasz Rozmej:
- https://forkcast.org/calls/acde/236/ | version ID 820 | block 78 | transcript | [00:35:50] Łukasz Rozmej:

## Q25 — listing
**Question:** List every BIP in the corpus whose preamble Requires field includes BIP 380.
**Expected answer:** 15 BIPs: 129, 138, 379, 381, 382, 383, 384, 385, 386, 387, 389, 390, 392, 393, 394.

Required facts:
- F1: Exactly these 15 BIPs list 380 in Requires: 129, 138, 379, 381, 382, 383, 384, 385, 386, 387, 389, 390, 392, 393, 394.

**Answer evidence**
- https://bips.dev/129/ | version ID 105 | fields.requires | structured_metadata | ["32", "174", "322", "380", "381", "382", "383"]
- https://bips.dev/138/ | version ID 114 | fields.requires | structured_metadata | ["32", "340", "380", "388", "389", "390"]
- https://bips.dev/379/ | version ID 189 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/381/ | version ID 190 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/382/ | version ID 191 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/383/ | version ID 193 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/384/ | version ID 194 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/385/ | version ID 195 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/386/ | version ID 196 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/387/ | version ID 197 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/389/ | version ID 199 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/390/ | version ID 200 | fields.requires | structured_metadata | ["380", "328"]
- https://bips.dev/392/ | version ID 202 | fields.requires | structured_metadata | ["341", "350", "352", "380"]
- https://bips.dev/393/ | version ID 203 | fields.requires | structured_metadata | ["380"]
- https://bips.dev/394/ | version ID 204 | fields.requires | structured_metadata | ["341", "380"]

## Q26 — listing
**Question:** List every inclusion-stage change for EIP-8198 (Quick Slots) recorded in the corpus's Forkcast summaries, with the call and date of each.
**Expected answer:** August 6, 2026 — ACDC #184: PFI (Proposed) for Hegota. October 1, 2026 — ACDC #188: CFI for Hegota. November 12, 2026 — ACDC #191: DFI. The Forkcast summaries record these three changes.

Required facts:
- F1: ACDC #184 (2026-08-06): EIP-8198 PFI'd (Hegota proposals).
- F2: ACDC #188 (2026-10-01): moved to CFI for Hegota.
- F3: ACDC #191 (2026-11-12): moved to DFI.

Optional context:
- F4: AI-generated summary reports champion withdrawing to prioritize PQ.

**Answer evidence**
- https://forkcast.org/calls/acdc/184/ | version ID 796 | block 4 | editorial_ai | …d00:14:57 | EIP-8198 (Quick Slots): reduce slot time 12s→10s anchor target; removes hardcoded 12s assumption; Lido and Arbitrum have upgrade paths; PFI'd00:19:47 | EIP-8369 (VOPS Profiles for FOCIL Eligibility): informational EIP defining which transaction types…
- https://forkcast.org/calls/acdc/184/ | version ID 796 | fields.call_date | structured_metadata | 2026-08-06
- https://forkcast.org/calls/acdc/188/ | version ID 780 | block 8 | editorial_ai | EIP-8365 moved to CFI for Hegota; deposit guard only; forced-exit split into separate future EIP00:18:25 | EIP-8198 moved to CFI for Hegota; 12→10s reduction requires further validation before SFI00:57:46 | EIP-8379 moved to DFI; engine API experime…
- https://forkcast.org/calls/acdc/188/ | version ID 780 | fields.call_date | structured_metadata | 2026-10-01
- https://forkcast.org/calls/acdc/191/ | version ID 771 | block 10 | editorial_ai | …Consensus is dead; DC work must proceed as PQ-DC only1:4:41 | EIP-8483 moved to Proposed for Hegota1:15:44 | EIP-8198 moved to DFI; champion withdrawing to prioritize PQ1:18:35 | ACDC #192 to proceed on November 26 (Thanksgiving) as schedul…
- https://forkcast.org/calls/acdc/191/ | version ID 771 | fields.call_date | structured_metadata | 2026-11-12
- https://forkcast.org/calls/acdc/191/ | version ID 771 | block 129 | transcript | …ue. That would be great. Couple more small, bits of business. Caspar, as champion of QuickSlot's EIP8198, has proposed to DFI it. It is currently CFI for Hegota. any objection to changing, the status of quick slots from CFI to DFI, or are we, we're all Accepting of that…
- https://forkcast.org/calls/acdc/184/ | version ID 796 | block 8 | editorial_ai | EIP-8198 moved to Proposed for Hegota1:39:29

## Q27 — unanswerable
**Question:** On what date or epoch is the Glamsterdam upgrade scheduled to activate on Ethereum mainnet?
**Expected answer:** Insufficient evidence. The corpus gives Glamsterdam dates and epochs for the Sepolia and Hoodi testnets only. For mainnet it records only tentative targets ('mid-Jan earliest … late-Jan/early-Feb more realistic') and no scheduled date or epoch.

Required facts:
- F1: No mainnet activation date or epoch for Glamsterdam exists in the corpus.

**Refusal context (not gold retrieval sources)**
- https://forkcast.org/calls/acdc/192/ | version ID 767 | block 8 | editorial_ai | Hoodi Glamsterdam upgrade set for Epoch 143616, December 15, 2026 at 19:12 UTC00:43:13 | No decision 
- https://forkcast.org/calls/acde/248/ | version ID 774 | block 10 | editorial_ai | Mainnet Glamsterdam fork date decision deferred until full impact analysis complete
- https://forkcast.org/calls/acde/249/ | version ID 769 | block 2 | editorial_ai | Glamsterdam mainnet target: mid-Jan earliest (no spec changes); late-Jan/early-Feb more realistic

Absence checks:
- Every Forkcast block with 'epoch' followed by 4+ digits: only Sepolia (epochs 351232, 353024) and Hoodi (epochs 132352, 143616) Glamsterdam epochs found.
- Forkcast blocks matching (glamsterdam|amsterdam) within 80 chars of 'mainnet': only tentative targets and 'no decision on mainnet dates' statements.
- Related evidence a system may cite as context: ACDC #192 Hoodi epoch 143616; a summary item 'Glamsterdam mainnet target: mid-Jan earliest (no spec changes); late-Jan/early-Feb more realistic'.

## Q28 — unanswerable
**Question:** Who are the authors listed in the EIP-7805 (FOCIL) specification?
**Expected answer:** Insufficient evidence. The corpus contains no EIP-7805 specification or author list. Forkcast mentions FOCIL champions, but being a champion does not establish specification authorship.

Required facts:
- F1: No EIP-7805 author list exists in the corpus; champion != author.

**Refusal context (not gold retrieval sources)**
- https://forkcast.org/calls/acdc/192/ | version ID 767 | block 4 | editorial_ai | FOCIL champion soispoke: without EIP-8288 aggregation, PQ FOCIL works out-of-box with ~16 PQ txs/slot; preferred path is minimal FOCI
- https://forkcast.org/calls/acdc/192/ | version ID 767 | block 93 | transcript | I've invited FOCIL champions Thomas and Jihoon to make a presentation and talk us through the options as, as they see the

Absence checks:
- ACDC #192 summary block 4 names FOCIL champion soispoke; transcript block 93 names FOCIL champions Thomas and Jihoon. Neither passage supplies a specification author list.
- Corpus scope check: no eips.ethereum.org documents are stored (sites are bips, forkcast, bitcointalk only).

## Q29 — unanswerable
**Question:** What did the final reply in the full BitcoinTalk topic “BIP 110: Reduced Data Temporary Softfork” say?
**Expected answer:** Insufficient evidence. The topic has 3 pages, but the corpus stores only the first page (20 posts, the last dated November 5, 2025). The thread's final reply is not in the corpus.

Required facts:
- F1: Only page 1 of 3 is stored (thread_complete = false); the last reply is unavailable.

**Refusal context (not gold retrieval sources)**
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.topic_pages | structured_metadata | 3
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.posts | structured_metadata | 20
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.thread_complete | structured_metadata | false
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.page_offset | structured_metadata | 0
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.post_dates.19 | structured_metadata | November 05, 2025, 06:14:07 PM
- https://bitcointalk.org/index.php?topic=5563694.0 | version ID 434 | fields.post_authors.19 | structured_metadata | NotATether

Absence checks:
- Fields of bitcointalk:5563694 (document version 434): topic_pages = 3, posts = 20, thread_complete = false, last stored post date November 05, 2025, 06:14:07 PM (NotATether).
- Phase 1 design: only the first page of each topic is crawled (page_offset = 0).

## Q30 — unanswerable
**Question:** Which Bitcoin Core release version was the first to ship with Testnet 5 support?
**Expected answer:** Insufficient evidence. No release that ships Testnet 5 is named in the corpus. The latest related evidence, a BitcoinTalk guide from November 25, 2026, says the latest release (v32.1.0) only offers testnet3 and testnet4, and it builds Testnet 5 support from a pull request instead.

Required facts:
- F1: No Bitcoin Core release with Testnet 5 support is named in the corpus.

**Refusal context (not gold retrieval sources)**
- https://bips.dev/95/ | version ID 74 | block 37 | spec_text | Pull request at Bitcoin Core #35861
- https://bitcointalk.org/index.php?topic=5600889.0 | version ID 241 | block 1 | forum_post | d on 2026-11-14 05:03 UTC), but if you try to connect to it with the latest release of Bitcoin Core (v32.1.0) you won't find a way to do it. The application only shows testnet3 and testnet4:

Absence checks:
- All documents matching (testnet ?5|testnet5|BIP ?95) together with (Core|vNN.N): BIP 95 references only a Core PR discussion; forum posts say testnet5 is not merged/released (5600116, Nov 17-18 2026) and v32.1.0 lacks it (5600889, Nov 25 2026).
- BIP 95 Reference implementation and References sections: no release version.
