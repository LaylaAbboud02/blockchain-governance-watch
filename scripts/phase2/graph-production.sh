#!/usr/bin/env bash
# Production graph extraction in bounded, resumable batches (D-102).
#
#   RUN_DIR=../bgw-phase2-production-YYYYMMDD scripts/phase2/graph-production.sh [--max-batches N]
#
# Runs on the host, unattended (start it with nohup; it needs no operator).
# Each batch:
#   1. reads the ledger; stops when less than MIN_BATCH_USD of the
#      application budget (BUDGET_USD, cumulative) is left;
#   2. checks the OpenRouter key limit and account credits for the batch
#      (aiworker key-status, where the key lives; no model call);
#   3. plans the next batch: versions not yet done, in site order, while the
#      batch's worst-case ledger reservation stays within BATCH_USD (the
#      reservation gate is never bypassed: -max-usd equals that bound);
#   4. submits it (aictl re-checks strict-ZDR endpoint eligibility first) to
#      the real-provider ai-worker (Azure only, 18 requests per minute);
#   5. waits until every job of the policy is finished (stall timeout);
#   6. verifies integrity, provenance, policy conformance, systematic
#      failures, coverage, the provider audit and spending (aictl
#      graph-verify); any failure stops the run;
#   7. writes a checkpoint, then continues (or stops after --max-batches).
# Every step is idempotent: jobs are deduplicated per version, model and
# policy, responses are cached by exact input, done versions are skipped,
# so the script resumes safely after any interruption: run it again.
# On every exit the real-provider ai-worker is stopped and removed (mock
# configuration in .env.phase2 is never changed).
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
COMPOSE="$REPO/scripts/phase2/compose.sh"
: "${RUN_DIR:?set RUN_DIR to a directory outside the repository}"
BUDGET_USD=${BUDGET_USD:-4.50}
BATCH_USD=${BATCH_USD:-0.60}
MIN_BATCH_USD=${MIN_BATCH_USD:-0.05}
MARGIN_USD=${MARGIN_USD:-0.02}
POLL_SECONDS=${POLL_SECONDS:-60}
STALL_MINUTES=${STALL_MINUTES:-30}
MAX_BATCHES=0
[ "${1:-}" = "--max-batches" ] && MAX_BATCHES=${2:?}

mkdir -p "$RUN_DIR/batches"
LOG="$RUN_DIR/run.log"
log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" | tee -a "$LOG"; }
status() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" > "$RUN_DIR/STATUS"; log "STATUS: $*"; }

# One runner at a time (a stale lock of a dead process is taken over).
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

export AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD="$BUDGET_USD"
aictl() { "$COMPOSE" run --rm --no-deps aictl "$@"; }
psql_q() { docker exec -i bgw-p2-postgres-1 sh -c 'psql -X -q -A -t -U "$POSTGRES_USER" -d "$POSTGRES_DB"'; }
ledger() { echo "SELECT coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0) FROM ai_usage;" | psql_q; }
unfinished() { echo "SELECT count(*) FROM ai_jobs WHERE kind = 'graph_extract' AND payload->>'policy' IS NOT NULL AND state NOT IN ('succeeded', 'failed', 'canceled');" | psql_q; }
finished() { echo "SELECT count(*) FROM ai_jobs WHERE kind = 'graph_extract' AND payload->>'policy' IS NOT NULL AND state IN ('succeeded', 'failed', 'canceled');" | psql_q; }

stop_worker() {
	# Keep the worker's log (errors of failed calls) before removing it.
	if docker ps -a --format '{{.Names}}' | grep -qx bgw-p2-ai-worker-1; then
		docker logs bgw-p2-ai-worker-1 > "$RUN_DIR/worker-$(date -u +%Y%m%dT%H%M%SZ).log" 2>&1 || true
	fi
	"$COMPOSE" stop ai-worker >>"$LOG" 2>&1 || true
	"$COMPOSE" rm -f ai-worker >>"$LOG" 2>&1 || true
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

[ -f "$RUN_DIR/RUN_START" ] || date -u +%Y-%m-%dT%H:%M:%SZ > "$RUN_DIR/RUN_START"
SINCE=$(cat "$RUN_DIR/RUN_START")
status "RUNNING (pid $$)"
log "runner start (pid $$): budget \$$BUDGET_USD, batch bound \$$BATCH_USD, max batches ${MAX_BATCHES:-0}, audit since $SINCE"

"$COMPOSE" check >>"$LOG" 2>&1 || fail "compose.sh check failed (isolation or configuration)"
"$COMPOSE" up -d --no-deps postgres redis >>"$LOG" 2>&1 || fail "starting the Phase 2 stores failed"
for _ in $(seq 1 30); do echo "SELECT 1;" | psql_q >/dev/null 2>&1 && break; sleep 2; done
"$COMPOSE" up -d --no-deps ai-worker >>"$LOG" 2>&1 || fail "starting the real-provider ai-worker failed"

batch=$(cat "$RUN_DIR/last-batch" 2>/dev/null || echo 0)
done_here=0
while :; do
	[ "$(unfinished)" = "0" ] || log "jobs of an earlier batch are unfinished: waiting for them first"
	spent=$(ledger)
	left=$(awk -v b="$BUDGET_USD" -v s="$spent" 'BEGIN { printf "%.4f", b - s }')
	bound=$(awk -v l="$left" -v m="$MARGIN_USD" -v c="$BATCH_USD" 'BEGIN { x = l - m; if (x > c) x = c; printf "%.4f", x }')
	if awk -v x="$bound" -v m="$MIN_BATCH_USD" 'BEGIN { exit !(x < m) }'; then
		fail "budget: ledger \$$spent of \$$BUDGET_USD leaves \$$left, below a minimum batch"
	fi
	if [ "$(unfinished)" = "0" ]; then
		n=$((batch + 1)); tag=$(printf '%03d' "$n")
		"$COMPOSE" run --rm --no-deps ai-worker key-status -need "$bound" > "$RUN_DIR/batches/$tag-key.txt" 2>&1 || fail "credits or key limit: $(tail -1 "$RUN_DIR/batches/$tag-key.txt")"
		aictl graph-extract -skip-done -batch-max-usd "$bound" > "$RUN_DIR/batches/$tag-plan.txt" 2>&1 || fail "planning batch $n: $(tail -1 "$RUN_DIR/batches/$tag-plan.txt")"
		versions=$(sed -n 's/.*versions in this plan \([0-9]*\);.*/\1/p' "$RUN_DIR/batches/$tag-plan.txt")
		[ -n "$versions" ] || fail "could not read the plan of batch $n"
		if [ "$versions" = "0" ]; then
			status "FINISHED: every current version is extracted (ledger \$$spent)"
			exit 0
		fi
		aictl graph-extract -skip-done -batch-max-usd "$bound" -execute -max-usd "$bound" > "$RUN_DIR/batches/$tag-submit.txt" 2>&1 ||
			fail "submitting batch $n (eligibility, gate or queue): $(tail -1 "$RUN_DIR/batches/$tag-submit.txt")"
		batch=$n
		echo "$batch" > "$RUN_DIR/last-batch"
		log "batch $n submitted: $versions versions, bound \$$bound; $(grep -o 'Model calls [0-9]*' "$RUN_DIR/batches/$tag-plan.txt")"
	fi
	tag=$(printf '%03d' "$batch")
	last=$(finished); still=0
	while [ "$(unfinished)" != "0" ]; do
		sleep "$POLL_SECONDS"
		docker ps --format '{{.Names}}' | grep -qx bgw-p2-ai-worker-1 || fail "the ai-worker stopped"
		now=$(finished)
		if [ "$now" = "$last" ]; then
			still=$((still + POLL_SECONDS))
			[ "$still" -lt $((STALL_MINUTES * 60)) ] || fail "stalled: no job finished for $STALL_MINUTES minutes"
		else
			last=$now; still=0
		fi
	done
	aictl graph-verify -since "$SINCE" -budget "$BUDGET_USD" > "$RUN_DIR/batches/$tag-verify.txt" 2>&1 ||
		fail "verification after batch $batch: $(grep FAIL "$RUN_DIR/batches/$tag-verify.txt" | tr '\n' ' ')"
	spent=$(ledger)
	printf 'batch=%s\nledger_usd=%s\nverified_at=%s\n' "$batch" "$spent" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$RUN_DIR/checkpoint"
	log "batch $batch verified; ledger \$$spent; $(grep 'enriched by the model' "$RUN_DIR/batches/$tag-verify.txt" | sed 's/  */ /g')"
	done_here=$((done_here + 1))
	if [ "$MAX_BATCHES" -gt 0 ] && [ "$done_here" -ge "$MAX_BATCHES" ]; then
		status "PAUSED after $done_here batch(es) as asked; resume by running the script again"
		exit 0
	fi
done
