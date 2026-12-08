#!/usr/bin/env bash
# Paired RAG versus GraphRAG evaluation run with in-run guards (M3,
# docs/phase2/m3-evaluation-plan.md §5.1 and §8 E).
#
#   RUN_DIR=../bgw-phase2-m3-eval-YYYYMMDD scripts/phase2/eval-run.sh
#
# Expects the Phase 2 stores and API running (pre-flight, §8 C). It:
#   1. takes a baseline once per RUN_DIR (ledger, highest ai_jobs and
#      ai_usage IDs, query-embedding count) and checks that nothing is open;
#   2. starts the real-provider ai-worker with the hard cap
#      AI_BUDGET_USD = baseline ledger + CAP_USD (the ledger refuses any
#      reservation beyond it, before the call is sent);
#   3. runs the frozen questions one at a time, mode rag (arm R) then mode
#      graph (arm G), configuration B, each through `evalrun run -ids`
#      (fresh ask jobs; resumable from this run's own results and journals);
#   4. before each question: the run's spending plus PER_Q_USD must stay
#      within CAP_USD in total and ARM_CAP_USD for the arm;
#   5. after each question, on the ai_usage rows since the baseline (as in
#      aictl graph-verify): an answered call served by any provider but
#      Azure, or answered without a generation ID, stops at once; more than
#      MAX_UNANSWERED sent-but-unanswered calls, more than MAX_RELEASED
#      released (429 or not sent) reservations, any row outside this run's
#      ask jobs, an open reservation, or a question that did not succeed
#      stops the run;
#   6. removes the real-provider worker on every exit.
# A stop never resumes by itself: report to the owner first. Running the
# script again resumes the same RUN_DIR (same baseline, recorded questions
# skipped, submitted jobs followed instead of asked again).
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
: "${RUN_DIR:?set RUN_DIR to a directory outside the repository}"
COMPOSE=${COMPOSE:-$REPO/scripts/phase2/compose.sh}
ENV_FILE=${ENV_FILE:-$REPO/.env.phase2}
QUESTIONS=${QUESTIONS:-$REPO/eval/questions.json}
CONFIG=${CONFIG:-B}
ARMS=${ARMS:-rag graph}
CAP_USD=${CAP_USD:-0.20}
ARM_CAP_USD=${ARM_CAP_USD:-0.10}
PER_Q_USD=${PER_Q_USD:-0.010}
MAX_UNANSWERED=${MAX_UNANSWERED:-2}
MAX_RELEASED=${MAX_RELEASED:-5}
PG_CONTAINER=${PG_CONTAINER:-bgw-p2-postgres-1}

mkdir -p "$RUN_DIR"
LOG="$RUN_DIR/run.log"
log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" | tee -a "$LOG"; }
status() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" > "$RUN_DIR/STATUS"; log "STATUS: $*"; }

LOCK="$RUN_DIR/lock"
if ! mkdir "$LOCK" 2>/dev/null; then
	pid=$(cat "$LOCK/pid" 2>/dev/null || true)
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		echo "another runner (pid $pid) holds $LOCK" >&2
		exit 1
	fi
	log "taking over the stale lock of pid ${pid:-unknown}"
fi
echo $$ > "$LOCK/pid"

# psql against the Phase 2 database; BASE_JOB and BASE_USAGE become psql
# variables. Overridable for the stub test.
psql_q() {
	if [ -n "${PSQL_CMD:-}" ]; then
		$PSQL_CMD
		return
	fi
	docker exec -i -e BASE_JOB="${BASE_JOB:-0}" -e BASE_USAGE="${BASE_USAGE:-0}" "$PG_CONTAINER" \
		sh -c 'psql -X -q -A -t -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v base_job="$BASE_JOB" -v base_usage="$BASE_USAGE"'
}

stop_worker() {
	if [ -z "${STUB:-}" ] && docker ps -a --format '{{.Names}}' | grep -qx bgw-p2-ai-worker-1; then
		docker logs bgw-p2-ai-worker-1 > "$RUN_DIR/worker-$(date -u +%Y%m%dT%H%M%SZ).log" 2>&1 || true
	fi
	"$COMPOSE" stop ai-worker >>"$LOG" 2>&1 || true
	"$COMPOSE" rm -f ai-worker >>"$LOG" 2>&1 || true
	log "real-provider ai-worker stopped and removed"
}
on_exit() {
	code=$?
	stop_worker
	rm -rf "$LOCK"
	[ $code -eq 0 ] || log "runner exited with code $code"
}
trap on_exit EXIT
trap 'status "INTERRUPTED (resume by running the script again)"; exit 130' INT TERM HUP

fail() { status "STOPPED: $*"; printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> "$RUN_DIR/failures.log"; exit 2; }
# A stop recorded earlier blocks a resume until it is cleared by hand.
[ ! -s "$RUN_DIR/failures.log" ] || { echo "earlier stop recorded in $RUN_DIR/failures.log: report it before resuming" >&2; trap - EXIT; rm -rf "$LOCK"; exit 2; }

env_value() { grep -E "^$1=" "$ENV_FILE" | tail -1 | cut -d= -f2-; }

# Baseline (once per run directory).
if [ ! -f "$RUN_DIR/baseline.env" ]; then
	b=$(printf '%s\n' "-- q:baseline" \
		"SELECT coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0) || '|' ||" \
		"(SELECT coalesce(max(id), 0) FROM ai_jobs) || '|' || coalesce(max(id), 0) || '|' || count(*) FILTER (WHERE state = 'reserved') || '|' ||" \
		"(SELECT count(*) FROM ai_jobs WHERE state NOT IN ('succeeded', 'failed', 'canceled')) || '|' ||" \
		"(SELECT count(*) FROM embeddings e WHERE NOT EXISTS (SELECT 1 FROM chunks c WHERE c.embedding_hash = e.text_hash)) FROM ai_usage;" | psql_q)
	IFS='|' read -r ledger0 base_job base_usage open0 unfinished0 qemb0 <<<"$b"
	[ "$open0" = "0" ] || fail "baseline: $open0 open reservations"
	[ "$unfinished0" = "0" ] || fail "baseline: $unfinished0 unfinished AI jobs"
	cap=$(awk -v l="$ledger0" -v c="$CAP_USD" 'BEGIN { printf "%.6f", l + c }')
	cat > "$RUN_DIR/baseline.env" <<-EOF
		RUN_START=$(date -u +%Y-%m-%dT%H:%M:%SZ)
		BASE_LEDGER=$ledger0
		BASE_JOB=$base_job
		BASE_USAGE=$base_usage
		BASE_QUERY_EMBEDDINGS=$qemb0
		WORKER_BUDGET_USD=$cap
		CAP_USD=$CAP_USD
		ARM_CAP_USD=$ARM_CAP_USD
	EOF
	log "baseline: ledger \$$ledger0, ai_jobs <= $base_job, ai_usage <= $base_usage, query embeddings $qemb0, worker cap \$$cap"
fi
# shellcheck disable=SC1091
. "$RUN_DIR/baseline.env"
export BASE_JOB BASE_USAGE

# guard prints: answered_non_azure|answered_no_generation|unanswered|released|outside|open|run_spent|spent_rag|spent_graph
guard() {
	printf '%s\n' "-- q:guard" \
		"SELECT count(*) FILTER (WHERE answered AND lower(coalesce(served_by, '')) <> 'azure') || '|' ||" \
		"count(*) FILTER (WHERE answered AND generation_id IS NULL) || '|' ||" \
		"count(*) FILTER (WHERE state = 'settled' AND NOT answered) || '|' ||" \
		"count(*) FILTER (WHERE state = 'released') || '|' ||" \
		"count(*) FILTER (WHERE job_kind IS DISTINCT FROM 'ask' OR job_id <= :base_job OR operation = 'extract') || '|' ||" \
		"count(*) FILTER (WHERE state = 'reserved') || '|' ||" \
		"coalesce(sum(amount), 0) || '|' || coalesce(sum(amount) FILTER (WHERE mode = 'rag'), 0) || '|' || coalesce(sum(amount) FILTER (WHERE mode = 'graph'), 0)" \
		"FROM (SELECT u.*, j.kind AS job_kind, coalesce(j.payload->>'mode', 'rag') AS mode," \
		"  (u.state = 'settled' AND (u.input_tokens > 0 OR u.served_by IS NOT NULL OR u.generation_id IS NOT NULL)) AS answered," \
		"  CASE u.state WHEN 'settled' THEN u.cost_usd WHEN 'reserved' THEN u.reserved_usd ELSE 0 END AS amount" \
		"  FROM ai_usage u LEFT JOIN ai_jobs j ON j.id = u.job_id WHERE u.id > :base_usage) x;" | psql_q
}

# check_after QID ARM: the post-question rules.
check_after() {
	local g non_azure no_gen unanswered released outside open spent s_rag s_graph
	g=$(guard)
	IFS='|' read -r non_azure no_gen unanswered released outside open spent s_rag s_graph <<<"$g"
	printf '%s %s %s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$2" "$1" "$g" >> "$RUN_DIR/guard.log"
	[ "$non_azure" = "0" ] || fail "PRIVACY: $non_azure answered call(s) served by a provider other than Azure (after $2 $1)"
	[ "$no_gen" = "0" ] || fail "AUDIT: $no_gen answered call(s) without a generation ID (after $2 $1)"
	[ "$outside" = "0" ] || fail "$outside ai_usage row(s) outside this run's ask jobs (after $2 $1)"
	[ "$open" = "0" ] || fail "$open open reservation(s) after a finished question ($2 $1)"
	[ "$unanswered" -le "$MAX_UNANSWERED" ] || fail "$unanswered sent calls without a response (more than $MAX_UNANSWERED)"
	[ "$released" -le "$MAX_RELEASED" ] || fail "$released released reservations: rate limiting (more than $MAX_RELEASED)"
	awk -v s="$spent" -v c="$CAP_USD" 'BEGIN { exit !(s <= c + 1e-9) }' || fail "spending \$$spent above the cap \$$CAP_USD"
}

# check_before ARM: room for one more question.
check_before() {
	local g spent s_arm
	g=$(guard)
	IFS='|' read -r _ _ _ _ _ _ spent s_rag s_graph <<<"$g"
	s_arm=$s_rag
	[ "$1" = "graph" ] && s_arm=$s_graph
	awk -v s="$spent" -v q="$PER_Q_USD" -v c="$CAP_USD" 'BEGIN { exit !(s + q <= c + 1e-9) }' ||
		fail "budget: run spending \$$spent + \$$PER_Q_USD per question would exceed \$$CAP_USD"
	awk -v s="$s_arm" -v q="$PER_Q_USD" -v c="$ARM_CAP_USD" 'BEGIN { exit !(s + q <= c + 1e-9) }' ||
		fail "budget: arm $1 spending \$$s_arm + \$$PER_Q_USD per question would exceed \$$ARM_CAP_USD"
}

status "RUNNING (pid $$)"
"$COMPOSE" check >>"$LOG" 2>&1 || fail "compose.sh check failed (isolation or configuration)"
check_after start baseline

# The evaluation client: built once from the checked-out code.
if [ -z "${EVALRUN:-}" ]; then
	mkdir -p "$RUN_DIR/bin"
	(cd "$REPO" && go build -o "$RUN_DIR/bin/evalrun" ./cmd/evalrun) || fail "building evalrun"
	EVALRUN=$RUN_DIR/bin/evalrun
	shasum -a 256 "$EVALRUN" >> "$LOG"
fi
ids=$("$EVALRUN" validate -questions "$QUESTIONS") || fail "the frozen question set does not validate"
shasum -a 256 "$QUESTIONS" >> "$LOG"

API_PORT=$(env_value API_PORT)
API="http://127.0.0.1:${API_PORT:?API_PORT missing in $ENV_FILE}"
EVAL_API_USER=$(env_value API_VIEWER_USER)
EVAL_API_PASSWORD=$(env_value API_VIEWER_PASSWORD)
[ -n "$EVAL_API_USER" ] && [ -n "$EVAL_API_PASSWORD" ] || fail "API viewer credentials missing in $ENV_FILE"
export EVAL_API_USER EVAL_API_PASSWORD

export AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD="$WORKER_BUDGET_USD"
"$COMPOSE" up -d --no-deps ai-worker >>"$LOG" 2>&1 || fail "starting the real-provider ai-worker failed"
log "real-provider ai-worker started, AI_BUDGET_USD=$WORKER_BUDGET_USD (baseline \$$BASE_LEDGER + \$$CAP_USD)"

for arm in $ARMS; do
	tag=R
	[ "$arm" = "graph" ] && tag=G
	out="$RUN_DIR/results-$tag.jsonl"
	for q in $ids; do
		if [ -f "$out" ] && grep -q "\"id\":\"$q\"" "$out"; then
			continue
		fi
		check_before "$arm"
		"$EVALRUN" run -questions "$QUESTIONS" -api "$API" -config "$CONFIG" -mode "$arm" -ids "$q" -out "$out" >> "$RUN_DIR/run-$tag.txt" 2>&1 ||
			fail "evalrun failed on $arm $q (see run-$tag.txt)"
		line=$(grep "\"id\":\"$q\"" "$out" | tail -1)
		case "$line" in
		*'"status":"succeeded"'*) ;;
		*) check_after "$q" "$arm"; fail "$arm $q did not succeed (see $out)" ;;
		esac
		check_after "$q" "$arm"
		log "$arm $q ok"
	done
	log "arm $arm finished: $(grep -c . "$out") results"
done
status "FINISHED: $(cat "$RUN_DIR"/results-*.jsonl | grep -c .) results"
