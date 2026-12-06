# Manual verification and revision log

All 30 questions were personally approved by the project owner across four chat review rounds. Revisions were applied after approval; original draft retained separately. No model calls or new crawling.

| Question | Owner decision | Revision |
|---|---|---|
| Q01 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q02 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q03 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q04 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q05 | Approved revision | Qualify the reported SFI stage; retain uncertainty and conflicting CFI action item. |
| Q06 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q07 | Approved revision | Extend transcript evidence to include both signature schemes. |
| Q08 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q09 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q10 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q11 | Approved revision | Clarify original forum text versus later edit. |
| Q12 | Approved revision | Add quoted question, preserve caveat and explicit attribution. |
| Q13 | Approved revision | Make additional participant opinion optional; include complete BIP changes. |
| Q14 | Approved revision | Attribute CFI to AI summary; extend BIP evidence; make transcript rationale optional. |
| Q15 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q16 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q17 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q18 | Approved revision | Make BIP 340 title/authors optional; add complete authorship evidence. |
| Q19 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q20 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q21 | Approved revision | Limit scope to five numbered opening-post entries; check explicit direct Requires fields. |
| Q22 | Approved revision | Specify numbered mention rule and add evidence for every matching topic. |
| Q23 | Approved revision | Limit inclusion stage to explicit stored summary decisions; earlier Proposed stage optional. |
| Q24 | Approved revision | Use explicitly approved Marius alias only; attach evidence from both transcripts for every shared speaker. |
| Q25 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q26 | Approved revision | Add explicit Proposed decision; withdrawal reason optional. |
| Q27 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |
| Q28 | Approved revision | Correct absence-check notes to include both champion passages. |
| Q29 | Approved revision | Clarify full thread rather than last stored reply. |
| Q30 | Accepted unchanged | Question, expected answer and mandatory facts unchanged. |

## Consolidation notes

- Optional facts remain in `optional_facts`; references to these are allowed but not mandatory. Expected sources exclude optional-only evidence for revised questions. Q18 BIP 340 metadata remains relevant for checking shared-author uniqueness; it is optional answer context.
- Q21 missing Requires field is represented as a metadata absence check, not an invented text passage.
- Q22 uses an explicit case-insensitive numbered-mention regex; Q24 uses only the owner-approved full-name alias.
- Q27–Q30 retain empty expected_sources and have separate contextual evidence for refusal explanations. Their original questions/answers are unchanged except Q28 and Q29 approved revisions.
- No application tests or live database checks were performed here; Claude must validate the Go runner contract, current snapshot and local integration before running evaluation.
- No evaluation outputs were generated. Do not tune models or prompts against this gold dataset.
