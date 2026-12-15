#!/usr/bin/env bash
# Tests of the guards in eval-run.sh with stubs for Compose, psql and
# evalrun: no container, database or API is used.
#
#   scripts/phase2/eval-run_test.sh
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
TMP=$(mktemp -d)
trap 'rm -rf -- "${TMP:?}"' EXIT
fails=0

# Stubs. compose logs its arguments and the worker budget it was given.
mkdir -p "$TMP/bin"
cat >"$TMP/bin/compose" <<'EOF'
#!/usr/bin/env bash
echo "compose $* AI_PROVIDER=${AI_PROVIDER:-} AI_BUDGET_USD=${AI_BUDGET_USD:-}" >>"$STUB_DIR/calls"
EOF
# psql answers the baseline query from $STUB_DIR/baseline and the guard
# query from $STUB_DIR/guard.seq, one line per call (the last line repeats).
cat >"$TMP/bin/psql" <<'EOF'
#!/usr/bin/env bash
q=$(cat)
case "$q" in
*"q:baseline"*) cat "$STUB_DIR/baseline" ;;
*"q:guard"*)
	n=$(cat "$STUB_DIR/guard.n" 2>/dev/null || echo 0)
	n=$((n + 1))
	echo "$n" >"$STUB_DIR/guard.n"
	total=$(grep -c . "$STUB_DIR/guard.seq")
	sed -n "$((n < total ? n : total))p" "$STUB_DIR/guard.seq"
	;;
*) echo "unexpected query" >&2; exit 1 ;;
esac
EOF
# evalrun validates two questions and records one result per run call.
cat >"$TMP/bin/evalrun" <<'EOF'
#!/usr/bin/env bash
cmd=$1; shift
case "$cmd" in
validate) echo "Q01 Q02" ;;
run)
	while [ $# -gt 0 ]; do
		case "$1" in -ids) id=$2 ;; -mode) mode=$2 ;; -out) out=$2 ;; esac
		shift
	done
	echo "run $mode $id user=${EVAL_API_USER:-} password_set=$([ -n "${EVAL_API_PASSWORD:-}" ] && echo yes)" >>"$STUB_DIR/calls"
	echo "{\"id\":\"$id\",\"mode\":\"$mode\",\"status\":\"${STUB_STATUS:-succeeded}\"}" >>"$out"
	;;
esac
EOF
chmod +x "$TMP/bin/"*
printf '%s\n' API_PORT=8090 API_VIEWER_USER=viewer API_VIEWER_PASSWORD=test-only >"$TMP/env"
: >"$TMP/questions.json"

OK="0|0|0|0|0|0|0.004|0.002|0.002"

# run NAME [guard lines...]: a fresh stub directory and run directory.
run() {
	local name=$1
	shift
	STUB_DIR="$TMP/$name"
	mkdir -p "$STUB_DIR"
	echo "1.659926|500|900|0|0|30" >"$STUB_DIR/baseline"
	printf '%s\n' "$@" >"$STUB_DIR/guard.seq"
	again
}
again() {
	status=0
	STUB_DIR=$STUB_DIR RUN_DIR="$STUB_DIR/run" STUB=1 COMPOSE="$TMP/bin/compose" PSQL_CMD="$TMP/bin/psql" EVALRUN="$TMP/bin/evalrun" \
		ENV_FILE="$TMP/env" QUESTIONS="$TMP/questions.json" "$HERE/eval-run.sh" >"$STUB_DIR/out" 2>&1 || status=$?
}
check() {
	local name=$1 cond=$2
	if ! eval "$cond"; then
		echo "FAIL $name: $cond (status $status)"
		sed 's/^/    /' "$STUB_DIR/out" "$STUB_DIR/run/STATUS" 2>/dev/null | tail -8
		fails=$((fails + 1))
	fi
}
runs() { grep -c '^run ' "$STUB_DIR/calls" || true; }

run happy "$OK"
check happy '[ $status = 0 ] && grep -q FINISHED "$STUB_DIR/run/STATUS"'
check happy '[ "$(runs)" = 4 ] && grep -q "^run rag Q01 user=viewer password_set=yes" "$STUB_DIR/calls" && grep -q "^run graph Q02" "$STUB_DIR/calls"'
check happy 'grep -q "WORKER_BUDGET_USD=1.859926" "$STUB_DIR/run/baseline.env" && grep -q "BASE_JOB=500" "$STUB_DIR/run/baseline.env"'
check happy 'grep -q "compose up -d --no-deps ai-worker AI_PROVIDER=openrouter AI_BUDGET_USD=1.859926" "$STUB_DIR/calls"'
check happy 'grep -q "compose rm -f ai-worker" "$STUB_DIR/calls" && ! grep -q test-only "$STUB_DIR/run/run.log"'
# Resuming a finished run asks nothing again.
again
check resume '[ $status = 0 ] && [ "$(runs)" = 4 ]'

# An answered call served by another provider after the first question.
run privacy "$OK" "$OK" "1|0|0|0|0|0|0.004|0.004|0"
check privacy '[ $status = 2 ] && grep -q "STOPPED: PRIVACY" "$STUB_DIR/run/STATUS" && [ "$(runs)" = 1 ]'
check privacy 'grep -q "compose rm -f ai-worker" "$STUB_DIR/calls"'
again
check privacy-no-resume '[ $status = 2 ] && [ "$(runs)" = 1 ] && grep -q "earlier stop" "$STUB_DIR/out"'

# Unanswered calls are not a privacy failure, unless systematic.
run unanswered "$OK" "$OK" "0|0|2|0|0|0|0.004|0.004|0" "0|0|3|0|0|0|0.004|0.004|0"
check unanswered '[ $status = 2 ] && grep -q "3 sent calls without a response" "$STUB_DIR/run/STATUS" && [ "$(runs)" = 2 ]'

# An answered call without a generation ID.
run audit "$OK" "$OK" "0|1|0|0|0|0|0.004|0.004|0"
check audit '[ $status = 2 ] && grep -q "STOPPED: AUDIT" "$STUB_DIR/run/STATUS"'

# Rate limiting and rows outside the run.
run released "$OK" "$OK" "0|0|0|6|0|0|0.004|0.004|0"
check released '[ $status = 2 ] && grep -q "rate limiting" "$STUB_DIR/run/STATUS"'
run outside "$OK" "$OK" "0|0|0|0|1|0|0.004|0.004|0"
check outside '[ $status = 2 ] && grep -q "outside this run" "$STUB_DIR/run/STATUS"'

# Budget: no question is submitted when the next one may exceed the cap,
# in total or for the arm.
run budget "0|0|0|0|0|0|0.195|0.1|0.095"
check budget '[ $status = 2 ] && grep -q "would exceed \$0.20" "$STUB_DIR/run/STATUS" && [ "$(runs)" = 0 ]'
run arm-budget "0|0|0|0|0|0|0.095|0.095|0"
check arm-budget '[ $status = 2 ] && grep -q "arm rag spending" "$STUB_DIR/run/STATUS" && [ "$(runs)" = 0 ]'

# A question that does not succeed stops the run.
STUB_STATUS=failed run failed "$OK"
check failed '[ $status = 2 ] && grep -q "rag Q01 did not succeed" "$STUB_DIR/run/STATUS" && [ "$(runs)" = 1 ]'

# An open reservation at the baseline refuses to start.
STUB_DIR="$TMP/open"
mkdir -p "$STUB_DIR"
echo "1.659926|500|900|1|0|30" >"$STUB_DIR/baseline"
echo "$OK" >"$STUB_DIR/guard.seq"
again
check open-baseline '[ $status = 2 ] && grep -q "baseline: 1 open reservations" "$STUB_DIR/run/STATUS" && ! grep -q "ai-worker AI_PROVIDER=openrouter" "$STUB_DIR/calls"'

if [ "$fails" -gt 0 ]; then
	echo "$fails failure(s)"
	exit 1
fi
echo "eval-run.sh guards: all cases passed"
