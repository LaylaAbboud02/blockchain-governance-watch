#!/usr/bin/env bash
# Phase 2 changed-page demonstration (D-105): a new version of one page is
# re-chunked and re-embedded alone, changes the cited answer, replaces the
# page's graph evidence and removes the DEPENDS_ON edge it no longer
# supports, while unchanged content comes from the caches.
#
#   EVIDENCE_DIR=../bgw-demo-evidence-<date> [DEMO_PROJECT=bgw-demo-<suffix>] scripts/demo/changed-page.sh
#
# DEMO_PROJECT (default bgw-demo, always bgw-demo or bgw-demo-*) is also the
# data environment (BGW_DATA_ENV), so a rehearsal and a recording can each
# start from new volumes without removing earlier ones.
# Isolation: Compose project bgw-demo (own containers, network, volumes and
# data environment, ports 18090/18091 on 127.0.0.1), settings from
# scripts/demo/changed-page.env only; the synthetic bench site in demo mode
# (pages 9001-9005, labelled SYNTHETIC DEMONSTRATION CONTENT) on the internal
# Docker network; no real site is contacted. The demonstration site is
# indexed only through the three-part gate in internal/index/demo.go.
# It refuses to run while Phase 1 or Phase 2 (bgw-p2) containers run (2 GB
# Docker VM), and on existing bgw-demo volumes: it always starts from new
# ones and never removes anything (removing bgw-demo_* needs approval).
#
# Mock provider by default (no cost). Real models only with
#   DEMO_REAL_STEP=<journal step name> M4_JOURNAL=<private journal> OPENROUTER_API_KEY=… \
#     AI_EXTERNAL_CALLS=authorized scripts/demo/changed-page.sh
# after the owner's authorization: scripts/phase2/m4-budget.sh opens the step
# on the bgw-demo ledger with a cap of DEMO_CAP_USD (default 0.025) and
# the worker runs with AI_BUDGET_USD = ledger + cap.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
PROJECT=${DEMO_PROJECT:-bgw-demo}
case $PROJECT in bgw-demo | bgw-demo-[a-z0-9]*) ;; *)
	echo "ERROR: DEMO_PROJECT must be bgw-demo or start with bgw-demo-" >&2
	exit 1
	;;
esac
die() {
	echo "ERROR: $*" >&2
	exit 1
}
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to a new directory outside the repository}"
mkdir -p "$EVIDENCE_DIR"
EVIDENCE_DIR=$(cd "$EVIDENCE_DIR" && pwd)
case $EVIDENCE_DIR/ in "$REPO"/*) die "EVIDENCE_DIR must be outside the repository" ;; esac
chmod 700 "$EVIDENCE_DIR"
LOG=$EVIDENCE_DIR/transcript.txt
log() { echo "[$(date -u +%Y-%m-%dT%H:%M:%SZ)] $*" | tee -a "$LOG"; }

REAL=
if [ -n "${DEMO_REAL_STEP:-}" ]; then
	REAL=1
	: "${M4_JOURNAL:?real mode needs M4_JOURNAL}"
	[ -n "${OPENROUTER_API_KEY:-}" ] || die "real mode needs OPENROUTER_API_KEY in the environment"
	[ "${AI_EXTERNAL_CALLS:-}" = authorized ] || die "real mode needs AI_EXTERNAL_CALLS=authorized"
	DEMO_CAP_USD=${DEMO_CAP_USD:-0.025}
fi

# Never next to the Phase 2 production stack or the M8 demonstrations. The
# Phase 1 PostgreSQL and Redis may keep running (their own volumes; only
# memory is shared on a 2 GB Docker VM, and this stack starts no browser).
for p in bgw-p2 bgw-m8; do
	[ -z "$(docker ps -q --filter "label=com.docker.compose.project=$p")" ] || die "containers of project $p are running: stop them first"
done
[ -z "$(docker ps -q --filter "label=com.docker.compose.project=blockchain-governance-watch")" ] ||
	echo "note: Phase 1 containers are running (left untouched)" >&2
[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT")" ] && [ -z "$(docker volume ls -q --filter "name=^${PROJECT}_")" ] ||
	die "volumes of $PROJECT exist: the demonstration starts from new volumes; removing them needs the owner's approval"

# A private copy of changed-page.env with random, throwaway API accounts.
ENV_FILE=$EVIDENCE_DIR/.changed-page.env
if [ ! -s "$ENV_FILE" ]; then
	(
		umask 077
		grep -v '^BGW_DATA_ENV=' "$HERE/changed-page.env"
		echo "BGW_DATA_ENV=$PROJECT"
		echo "API_ADMIN_USER=demo-admin"
		echo "API_ADMIN_PASSWORD=$(openssl rand -hex 16)"
		echo "API_VIEWER_USER=demo-viewer"
		echo "API_VIEWER_PASSWORD=$(openssl rand -hex 16)"
	) >"$ENV_FILE"
fi
envval() { grep "^$1=" "$ENV_FILE" | tail -1 | cut -d= -f2-; }
API=http://127.0.0.1:$(envval API_PORT)
unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES BGW_DATA_ENV AI_DEMO_SITE BENCH_DEMO BENCH_EDITED
dc() { docker compose -p "$PROJECT" --env-file "$ENV_FILE" -f "$REPO/docker-compose.yml" --profile bench --profile tools "$@"; }
sql() { dc exec -T postgres psql -U bgw -d bgw -Atqc "$1"; }
viewer() { printf 'user = "%s:%s"\n' "$(envval API_VIEWER_USER)" "$(envval API_VIEWER_PASSWORD)" | curl -sS -K - "$@"; }
ledger() { sql "SELECT round(coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0), 6) FROM ai_usage"; }

# real_env CMD...: runs CMD with the real-provider settings (real mode only).
real_env() {
	if [ -n "$REAL" ]; then
		AI_PROVIDER=openrouter AI_EXTERNAL_CALLS=authorized AI_BUDGET_USD=$WORKER_BUDGET OPENROUTER_API_KEY=$OPENROUTER_API_KEY "$@"
	else
		"$@"
	fi
}
aictl() {
	local extra=()
	[ -z "$REAL" ] || extra=(-max-usd "$DEMO_CAP_USD")
	if [ "$1" = graph-verify ]; then extra=(); fi
	real_env dc run --rm --no-deps aictl "$@" ${extra[@]+"${extra[@]}"}
}
wait_ai() { # all AI jobs finished, none failed
	local i
	for i in $(seq 600); do
		[ "$(sql "SELECT count(*) FROM ai_jobs WHERE state NOT IN ('succeeded', 'failed', 'canceled')")" = 0 ] && break
		sleep 1
	done
	[ "$(sql "SELECT count(*) FROM ai_jobs WHERE state NOT IN ('succeeded', 'failed', 'canceled')")" = 0 ] || die "AI jobs still running after 600 s"
	[ "$(sql "SELECT count(*) FROM ai_jobs WHERE state <> 'succeeded'")" = 0 ] || die "AI jobs failed: $(sql "SELECT id, kind, error FROM ai_jobs WHERE state <> 'succeeded'")"
}
# extract: graph extraction of every version without a succeeded job. With a
# real provider it runs in bounded batches (aictl's -batch-max-usd), one after
# another, so that each submission's worst case fits the step's cap; the
# ledger's AI_BUDGET_USD still bounds the total.
extract() {
	if [ -z "$REAL" ]; then
		aictl graph-extract -execute >>"$LOG" 2>&1 || die "graph-extract failed"
		wait_ai
		return
	fi
	local i
	for i in $(seq 8); do
		aictl graph-extract -skip-done -batch-max-usd "${DEMO_BATCH_USD:-0.012}" -execute >>"$LOG" 2>&1 || die "graph-extract failed"
		wait_ai
		[ "$(sql "SELECT count(*) FROM ai_jobs WHERE kind = 'graph_extract' AND state = 'succeeded'")" -ge "$(sql "SELECT count(*) FROM document_versions")" ] && return
	done
	die "graph extraction not complete after 8 batches"
}
crawl() { # crawlctl submit args → waits until finished, prints the crawl ID
	local out id i
	out=$(dc run --rm --no-deps crawlctl submit "$@") || die "crawlctl submit failed: $out"
	echo "$out" >>"$LOG"
	id=$(sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p' <<<"$out")
	[ -n "$id" ] || die "no crawl ID in: $out"
	for i in $(seq 180); do
		[ "$(sql "SELECT status FROM crawls WHERE id = $id")" = finished ] && break
		sleep 1
	done
	[ "$(sql "SELECT status FROM crawls WHERE id = $id")" = finished ] || die "crawl $id not finished"
	echo "$id"
}
QUESTION="What share of blocks must signal for proposal 9003 to activate, and which proposal does it require?"
ask() { # NAME MODE
	local body
	body=$(jq -nc --arg q "$QUESTION" --arg m "$2" '{question: $q, mode: $m} + (if $m == "graph" then {depth: 2} else {} end)')
	viewer -X POST -H 'Content-Type: application/json' -d "$body" "$API/ask?wait=30" >"$EVIDENCE_DIR/$1.json"
	local id i
	id=$(jq -r '.job_id // empty' "$EVIDENCE_DIR/$1.json")
	[ -n "$id" ] || die "$1: no job ID: $(head -c 300 "$EVIDENCE_DIR/$1.json")"
	for i in $(seq 90); do # unfinished after the wait: poll the job (at most 3 more minutes)
		jq -e '.status | IN("succeeded", "failed", "canceled")' "$EVIDENCE_DIR/$1.json" >/dev/null && break
		sleep 2
		viewer "$API/ask/$id" >"$EVIDENCE_DIR/$1.json"
	done
	jq -e '.status == "succeeded"' "$EVIDENCE_DIR/$1.json" >/dev/null || die "$1: ask did not succeed: $(head -c 300 "$EVIDENCE_DIR/$1.json")"
	log "$1: $(jq -r '.result.answer.answer // "" | .[0:300]' "$EVIDENCE_DIR/$1.json")"
	log "$1 citations: $(jq -c '[.result.answer.citations[]? | {n, url, version, edge: .edge_id}]' "$EVIDENCE_DIR/$1.json")"
}
state() { # NAME: the graph and index state of page 9003 into the evidence
	{
		echo "== $1"
		echo "-- versions per page"
		sql "SELECT p.url, count(v.id) FROM pages p JOIN document_versions v ON v.page_id = p.id GROUP BY p.url ORDER BY p.url"
		echo "-- current chunks of page 9003 (config, chunks)"
		sql "SELECT c.chunk_config, count(*) FROM chunks c JOIN document_versions v ON v.id = c.document_version_id JOIN pages p ON p.id = v.page_id
			WHERE p.url LIKE '%/9003/' AND v.version = (SELECT max(version) FROM document_versions WHERE page_id = p.id) GROUP BY 1 ORDER BY 1"
		echo "-- graph evidence of page 9003 by version and method"
		sql "SELECT v.version, x.method, count(*) FROM graph_evidence x JOIN document_versions v ON v.id = x.document_version_id JOIN pages p ON p.id = v.page_id
			WHERE p.url LIKE '%/9003/' GROUP BY 1, 2 ORDER BY 1, 2"
		echo "-- DEPENDS_ON edges from proposal 9003"
		sql "SELECT s.key || ' -> ' || d.key FROM graph_edges g JOIN graph_nodes s ON s.id = g.source_id JOIN graph_nodes d ON d.id = g.target_id
			WHERE g.type = 'DEPENDS_ON' AND s.key ILIKE '%9003%'"
		echo "-- ledger"
		ledger
	} >>"$EVIDENCE_DIR/state.txt"
}
jobs_since() { # MARK KIND: result summaries of the jobs of KIND after MARK
	sql "SELECT id, payload->>'config', result::text FROM ai_jobs WHERE id > $1 AND kind = '$2' ORDER BY id"
}

log "changed-page demonstration in project $PROJECT (real models: ${REAL:-no})"
for s in migrate api web dispatcher worker crawlctl bench-server ai-worker aictl; do
	dc build "$s" >/dev/null || die "building $s failed"
done
dc up -d postgres redis migrate api dispatcher worker bench-server >/dev/null || die "starting the stack failed"
for i in $(seq 120); do curl -fsS "$API/health" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$API/health" >/dev/null || die "API not healthy"
[ "$(dc exec -T postgres cat /var/lib/postgresql/data/bgw-data-env | tr -d '\r')" = "$PROJECT" ] || die "the database volume is not marked $PROJECT"
LEDGER0=$(ledger)
WORKER_BUDGET=1
if [ -n "$REAL" ]; then
	WORKER_BUDGET=$("$REPO/scripts/phase2/m4-budget.sh" begin "$DEMO_REAL_STEP" bgw-demo "$LEDGER0" "$DEMO_CAP_USD") || die "the M4 budget journal refused the step"
	log "real models: M4 step $DEMO_REAL_STEP opened, AI_BUDGET_USD=$WORKER_BUDGET (ledger $LEDGER0 + cap $DEMO_CAP_USD)"
fi
real_env dc up -d ai-worker >/dev/null || die "starting the ai-worker failed"
for i in $(seq 60); do
	dc logs --no-color ai-worker 2>&1 | grep -q '"ai-worker started"' && break
	sleep 1
done
dc logs --no-color ai-worker 2>&1 | grep -q "DEMONSTRATION SITE ENABLED" || die "the ai-worker did not enable the demonstration site (gate): $(dc logs --no-color --tail 5 ai-worker 2>&1)"

log "1. crawl revision 1 of the synthetic site"
c1=$(crawl http://bench-server:8080/)
log "crawl $c1: $(sql "SELECT count(*) FROM document_versions") document versions"
log "2. index and extract"
aictl index >"$EVIDENCE_DIR/index-plan-1.txt" 2>&1 || die "index dry run failed"
aictl index -execute >>"$LOG" 2>&1 || die "index failed"
wait_ai
extract
state "after revision 1"
log "3. ask (rag, graph)"
ask answer-1-rag rag
ask answer-1-graph graph

log "4. serve revision 2 of page 9003 and re-crawl incrementally"
BENCH_EDITED=9003 dc up -d bench-server >/dev/null || die "restarting bench-server failed"
sleep 3
c2=$(crawl -mode incremental http://bench-server:8080/)
log "crawl $c2 responses: $(sql "SELECT string_agg(status_code || ' x' || n, ', ') FROM (SELECT f.status_code, count(*) n FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $c2 GROUP BY 1 ORDER BY 1) s")"
MARK=$(sql "SELECT coalesce(max(id), 0) FROM ai_jobs")
log "5. re-index (dry run, then execute) and re-extract"
aictl index >"$EVIDENCE_DIR/index-plan-2.txt" 2>&1 || die "index dry run failed"
aictl index -execute >>"$LOG" 2>&1 || die "index failed"
wait_ai
extract
{
	echo "== index jobs after the edit (id, config, result)"
	jobs_since "$MARK" index_version
	echo "== extraction jobs after the edit (id, -, result)"
	jobs_since "$MARK" graph_extract
} >"$EVIDENCE_DIR/jobs-after-edit.txt"
state "after revision 2"
if aictl graph-verify >"$EVIDENCE_DIR/graph-verify.txt" 2>&1; then
	log "graph-verify: all checks passed"
elif [ -z "$REAL" ] && ! grep '^FAIL' "$EVIDENCE_DIR/graph-verify.txt" | grep -qv '^FAIL audit:'; then
	log "graph-verify: every graph check passed; only the provider audit failed, as it must with the mock provider (no Azure generation IDs)"
else
	die "graph-verify failed (see graph-verify.txt)"
fi
log "6. ask again"
ask answer-2-rag rag
ask answer-2-graph graph

LEDGER1=$(ledger)
log "ledger $LEDGER0 -> $LEDGER1"
if [ -n "$REAL" ]; then
	"$REPO/scripts/phase2/m4-budget.sh" end "$DEMO_REAL_STEP" "$LEDGER1" | tee -a "$LOG"
fi
dc stop ai-worker >/dev/null
log "done; evidence in $EVIDENCE_DIR. The ai-worker is stopped; the rest of $PROJECT keeps running (stop: docker compose -p $PROJECT stop). Its volumes stay until their removal is approved."
