# Evaluation results (sanitized, D-106)

Every metric reported in [RESULTS-M1.md](../RESULTS-M1.md) and [RESULTS-M3.md](../RESULTS-M3.md) can be recomputed from these files with the repository's own tool. They are text-free copies of the private run files, made by `scripts/phase2/eval-export.sh` (read-only on the originals).

| Path | Content |
|---|---|
| `m1/results-{A,B}.sanitized.jsonl` | M1: 30 questions in configurations A and B, mode rag |
| `m1/grades-{A,B}.csv` | owner-approved grades (`id, mode, config, grade`) |
| `m3/results-{R,G}.sanitized.jsonl` | M3 paired run: RAG and GraphRAG, configuration B |
| `m3/grades.csv` | owner-approved grades, unblinded (`id, mode, config, label, grade`) |
| `m3/key.csv` | blinding key (label → question, mode, configuration, job), published after unblinding |
| `m3/ai-proposed-grades.labels.csv`, `m3/owner-handcheck.labels.csv` | the two blinded grade sheets (`label, grade`) for the agreement check |
| `expected/*.txt` | the outputs of the commands below; identical on the originals and on these files |
| `SOURCES.sha256` | SHA-256 of each private original |
| `SHA256SUMS` | SHA-256 of every file here except this README |

**Removed** from the results: answer texts, refusal reasons, missing-fact notes, citation snippets and graph fact statements, verified claims (excerpts and forum speakers), matched entities' names and question text spans, and the raw graph context. Question texts, gold answers and facts are in [`../questions.json`](../questions.json), keyed by ID. **Kept:** IDs, category, mode, configuration, job IDs, status, ranked hits (URL, chunk, ranks, scores, in-context flag), answerability, partial flag, citation numbers, URLs and graph edge IDs, usage and cost, timings, prompt and validation versions, the graph record (entity keys and types, fact edges with their evidence URLs) and every computed fraction. Grade sheets keep only identifiers and grades (no answer text, no grader notes). Complete private results are kept outside Git with their checksum files.

Reproduce (from the repository root):

```bash
go run ./cmd/evalrun summarize -results eval/results/m1/results-A.sanitized.jsonl -grades eval/results/m1/grades-A.csv
go run ./cmd/evalrun summarize -results eval/results/m3/results-R.sanitized.jsonl -grades eval/results/m3/grades.csv
go run ./cmd/evalrun compare -r eval/results/m3/results-R.sanitized.jsonl -g eval/results/m3/results-G.sanitized.jsonl -min-job-id 2933 \
  -m1 eval/results/m1/results-B.sanitized.jsonl -grades-r eval/results/m3/grades.csv -grades-g eval/results/m3/grades.csv -grades-m1 eval/results/m1/grades-B.csv
go run ./cmd/evalrun agreement -a eval/results/m3/ai-proposed-grades.labels.csv -b eval/results/m3/owner-handcheck.labels.csv
```

Each output equals the matching file in `expected/` (B and G likewise). The M3 outputs also equal the private closure records (`compare-graded.txt`, `agreement.txt`, `summary-graded-{R,G}.txt`).
