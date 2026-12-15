#!/usr/bin/env bash
# Builds the sanitized evaluation results for Git (D-106) from the private
# run directories, read-only, and checks that summarize, compare and
# agreement give byte-identical output on the originals and on the
# sanitized files. Nothing in the private directories is changed.
#
#   scripts/phase2/eval-export.sh M1_DIR M3_DIR OUT_DIR
#     M1_DIR  ../bgw-phase2-eval-20261207   (results-A/B.jsonl, grades-A/B.approved.csv)
#     M3_DIR  ../bgw-phase2-m3-eval-20261208 (results-R/G.jsonl, graded/, grading/, grading-key/)
#     OUT_DIR a new directory (eval/results)
set -euo pipefail

[ $# = 3 ] || { echo "usage: $0 M1_DIR M3_DIR OUT_DIR" >&2; exit 64; }
M1=$1 M3=$2 OUT=$3
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
[ ! -e "$OUT" ] || { echo "ERROR: $OUT exists (never overwritten)" >&2; exit 1; }
TMP=$(mktemp -d)
trap 'rm -rf -- "${TMP:?}"' EXIT
EV=$TMP/evalrun
(cd "$REPO" && go build -o "$EV" ./cmd/evalrun)
MIN_JOB=2933 # highest ask job before the M3 run (RESULTS-M3.md)

mkdir -p "$OUT/m1" "$OUT/m3"
for a in A B; do
	"$EV" sanitize -in "$M1/results-$a.jsonl" -out "$OUT/m1/results-$a.sanitized.jsonl" >/dev/null
	"$EV" columns -in "$M1/grades-$a.approved.csv" -out "$OUT/m1/grades-$a.csv" -keep id,mode,config,grade >/dev/null
done
for a in R G; do
	"$EV" sanitize -in "$M3/results-$a.jsonl" -out "$OUT/m3/results-$a.sanitized.jsonl" >/dev/null
done
"$EV" columns -in "$M3/graded/grades-M3.approved.csv" -out "$OUT/m3/grades.csv" -keep id,mode,config,label,grade >/dev/null
"$EV" columns -in "$M3/grading-key/key.csv" -out "$OUT/m3/key.csv" -keep label,id,mode,config,job_id >/dev/null
"$EV" columns -in "$M3/grading/ai-proposed-grades.csv" -out "$OUT/m3/ai-proposed-grades.labels.csv" -keep label,grade >/dev/null
"$EV" columns -in "$M3/grading/owner-handcheck.completed.csv" -out "$OUT/m3/owner-handcheck.labels.csv" -keep label,grade >/dev/null

# same NAME CMD_ORIGINAL -- CMD_SANITIZED: byte-identical output, saved as NAME.
fails=0
same() {
	local name=$1 o s
	shift
	local args=() a
	for a in "$@"; do [ "$a" = -- ] && break; args+=("$a"); shift; done
	shift
	o=$("$EV" "${args[@]}" 2>&1) || true
	s=$("$EV" "$@" 2>&1) || true
	if [ "$o" = "$s" ]; then
		printf '%s\n' "$s" >"$OUT/expected/$name.txt"
		echo "ok   $name: byte-identical"
	else
		echo "FAIL $name differs"
		diff <(printf '%s\n' "$o") <(printf '%s\n' "$s") | head -20
		fails=$((fails + 1))
	fi
}
mkdir -p "$OUT/expected"
R=$OUT/m1 S=$OUT/m3
for a in A B; do
	same "m1-summary-$a" summarize -results "$M1/results-$a.jsonl" -grades "$M1/grades-$a.approved.csv" -- \
		summarize -results "$R/results-$a.sanitized.jsonl" -grades "$R/grades-$a.csv"
done
for a in R G; do
	same "m3-summary-$a" summarize -results "$M3/results-$a.jsonl" -grades "$M3/graded/grades-M3.approved.csv" -- \
		summarize -results "$S/results-$a.sanitized.jsonl" -grades "$S/grades.csv"
done
same m3-compare compare -r "$M3/results-R.jsonl" -g "$M3/results-G.jsonl" -min-job-id $MIN_JOB -m1 "$M1/results-B.jsonl" \
	-grades-r "$M3/graded/grades-M3.approved.csv" -grades-g "$M3/graded/grades-M3.approved.csv" -grades-m1 "$M1/grades-B.approved.csv" -- \
	compare -r "$S/results-R.sanitized.jsonl" -g "$S/results-G.sanitized.jsonl" -min-job-id $MIN_JOB -m1 "$R/results-B.sanitized.jsonl" \
	-grades-r "$S/grades.csv" -grades-g "$S/grades.csv" -grades-m1 "$R/grades-B.csv"
same m3-agreement agreement -a "$M3/grading/ai-proposed-grades.csv" -b "$M3/grading/owner-handcheck.completed.csv" -- \
	agreement -a "$S/ai-proposed-grades.labels.csv" -b "$S/owner-handcheck.labels.csv"
# The recorded closure outputs, where they exist, match too.
for pair in "m3-compare:$M3/graded/compare-graded.txt" "m3-agreement:$M3/graded/agreement.txt" \
	"m3-summary-R:$M3/graded/summary-graded-R.txt" "m3-summary-G:$M3/graded/summary-graded-G.txt"; do
	n=${pair%%:*} f=${pair#*:}
	if cmp -s <(cat "$f") "$OUT/expected/$n.txt"; then echo "ok   $n equals the recorded $(basename "$f")"; else
		echo "NOTE $n differs from the recorded $(basename "$f") (see diff)"
		diff "$f" "$OUT/expected/$n.txt" | head -10
	fi
done

# No free text from answers in the sanitized files.
if grep -lE '"(answer|reason|snippet|fact|question|expected_answer|name|text)":"[^"]|"(claims|graph_raw|missing)":|"(expected_facts|optional_facts)":\[' "$R"/*.jsonl "$S"/*.jsonl; then
	echo "FAIL answer text left in the files above"
	fails=$((fails + 1))
else
	echo "ok   no answer text, snippets, claims, reasons or raw graph"
fi

{
	echo "# Private originals (SHA-256), never in Git"
	(cd "$M1" && shasum -a 256 results-A.jsonl results-B.jsonl grades-A.approved.csv grades-B.approved.csv) | sed 's|  |  M1/|'
	(cd "$M3" && shasum -a 256 results-R.jsonl results-G.jsonl graded/grades-M3.approved.csv grading-key/key.csv \
		grading/ai-proposed-grades.csv grading/owner-handcheck.completed.csv) | sed 's|  |  M3/|'
} >"$OUT/SOURCES.sha256"
(cd "$OUT" && find . -type f ! -name SHA256SUMS | sort | sed 's|^\./||' | xargs shasum -a 256 >SHA256SUMS)
chmod -R a+rX,go-w "$OUT"
[ "$fails" = 0 ] || { echo "$fails failure(s)"; exit 1; }
echo PASS
