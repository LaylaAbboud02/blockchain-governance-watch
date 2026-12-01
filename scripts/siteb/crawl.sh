#!/usr/bin/env bash
# Operations for an authorized Site B (Forkcast) pilot or full crawl (D-79,
# D-80, docs/compliance.md "Site B"). Every step is checked; the first
# failure stops the script. Run from the repository root, against the
# development Compose project. Nothing here runs without an explicit
# authorization, and nothing resumes, retries or deletes anything.
#
# Prerequisites (once, by hand): images rebuilt from this branch, one at a
# time (docker compose build dispatcher, then crawlctl); PostgreSQL and Redis
# published on loopback for the host browser worker (volumes kept):
#   docker compose -f docker-compose.yml -f docker-compose.host-browser.yml up -d postgres redis
#
#   scripts/siteb/crawl.sh check
#       read-only entry gates; changes nothing
#   AUTHORIZATION="<who, date, scope>" ROBOTS_REVIEWED=<YYYY-MM-DD, today UTC> \
#     scripts/siteb/crawl.sh setup pilot|full EVIDENCE_DIR
#       gates, private backup, Sites A and C fingerprints, the crawlctl
#       helper, the watchdog, the scope-mode stage (pilot: budget 124 for 3
#       pages; full: budget 4200 for 121 pages), the dispatcher with
#       CRAWL_MAX_RETRY=0 and RENDER_TIMEOUT=180s, and ONE browser worker on
#       the host (local Chrome, one tab); if any step fails, Site B is
#       stopped and the services are stopped before exiting
#   scripts/siteb/crawl.sh submit EVIDENCE_DIR
#       submits the one crawl (the calls listing; pilot: 3 pages, full: 121;
#       depth 1) after re-checking the gates; one submission per setup
#   scripts/siteb/crawl.sh finish EVIDENCE_DIR
#       stops the browser worker and the dispatcher, stops Site B, records
#       the counters, clears the stage, stops the helper and the watchdog,
#       and checks that Sites A and C are unchanged
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
cd "$REPO"
SITE=forkcast
HOST=forkcast.org
SEED='https://forkcast.org/calls/'
DEPTH=1
RENDER_TIMEOUT=180s # 40 requests at 2 s, the page, settling and margin
PG=blockchain-governance-watch-postgres-1
RD=blockchain-governance-watch-redis-1
CTL=bgw-pilot-ctl
PROJECT=blockchain-governance-watch
HOST_PG_PORT=${HOST_POSTGRES_PORT:-55433}
HOST_RD_PORT=${HOST_REDIS_PORT:-56380}
CHROME=${CHROME_PATH:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}
# Crawl URL errors that stop Site B at once, besides the watchdog's own.
SERIOUS='no valid robots.txt|outside the site.s crawl scope|render timeout too short'
umask 077

die() {
	echo "STOP: $*" >&2
	exit 1
}
say() { echo "[$(date -u +%FT%TZ)] $*" | tee -a "${LOG:-/dev/null}"; }
sql() { docker exec "$PG" sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atqc "$1"' _ "$1"; }
rcli() { docker exec "$RD" redis-cli "$@"; }
ctl() { docker exec "$CTL" /usr/local/bin/app "$@"; }
running() { docker ps --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=$1" -q | wc -l | tr -d ' '; }

# mode_settings MODE: the stage budget, crawl URL limit and failures allowed.
mode_settings() {
	case $1 in
	pilot) BUDGET=124 MAX_URLS=3 ALLOW_FAILED=0 ;;      # robots.txt + 3 pages x 41
	full) BUDGET=4200 MAX_URLS=121 ALLOW_FAILED=5 ;;    # ~31 requests per page observed; cap 4962
	*) die "mode must be pilot or full" ;;
	esac
}

check() {
	local v q
	[ "$(docker inspect -f '{{.State.Running}}' "$PG" 2>/dev/null)" = true ] || die "PostgreSQL ($PG) is not running"
	[ "$(docker inspect -f '{{.State.Running}}' "$RD" 2>/dev/null)" = true ] || die "Redis ($RD) is not running"
	docker port "$PG" 5432 | grep -qx "127.0.0.1:$HOST_PG_PORT" || die "PostgreSQL is not published on 127.0.0.1:$HOST_PG_PORT (docker-compose.host-browser.yml)"
	docker port "$RD" 6379 | grep -qx "127.0.0.1:$HOST_RD_PORT" || die "Redis is not published on 127.0.0.1:$HOST_RD_PORT (docker-compose.host-browser.yml)"
	[ "$(running worker)" = 0 ] || die "a Compose worker is running; stop it first"
	[ "$(running dispatcher)" = 0 ] || die "the dispatcher is running; stop it first"
	! pgrep -f "bgw-siteb-browser-worker" >/dev/null || die "a Site B browser worker is already running"
	v=$(sql "SELECT count(*) FROM crawls WHERE status = 'running'") || die "cannot read crawls"
	[ "$v" = 0 ] || die "$v crawl(s) running"
	v=$(sql "SELECT count(*) FROM crawl_urls WHERE state IN ('pending', 'queued')") || die "cannot read crawl URLs"
	[ "$v" = 0 ] || die "$v crawl URL(s) pending or queued"
	for q in crawl crawl-browser; do
		for k in pending active; do
			v=$(rcli LLEN "asynq:{$q}:$k") || die "cannot read the queue"
			[ "$v" = 0 ] || die "queue $q has $v $k task(s)"
		done
		for k in scheduled retry; do
			v=$(rcli ZCARD "asynq:{$q}:$k") || die "cannot read the queue"
			[ "$v" = 0 ] || die "queue $q has $v $k task(s)"
		done
	done
	v=$(rcli EXISTS "bgw:pilot:$HOST" "bgw:pilot-urls:$HOST") || die "cannot read the pilot stage"
	[ "$v" = 0 ] || die "a pilot stage already exists for $HOST; clear it explicitly after review"
	v=$(sql "SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL") || die "cannot read site stops"
	[ "$v" = 0 ] || die "Site B has an active stop: review it, then resume it explicitly (crawlctl resume-site)"
	grep -qE '^CRAWLER_CONTACT=[^@ ]+@[^@ ]+\.[^@ ]+$' .env || die "CRAWLER_CONTACT is not set in .env"
	v=$(docker compose --profile tools config 2>/dev/null | grep -cE 'CRAWLER_CONTACT: [^@ ]+@[^@ ]+\.[^@ ]+' || true)
	[ "$v" -ge 3 ] || die "CRAWLER_CONTACT is not set for the dispatcher and crawlctl"
	docker run --rm --entrypoint sh "${PROJECT}_dispatcher" -c "grep -q 'forkcast.org' /usr/local/bin/app" ||
		die "the dispatcher image does not know Site B; rebuild it from this branch"
	docker run --rm --entrypoint sh "${PROJECT}_crawlctl" -c "grep -q 'use pilot-set -scope' /usr/local/bin/app && grep -q 'forkcast.org' /usr/local/bin/app" ||
		die "the crawlctl image lacks Site B's stage rules (D-80); rebuild it from this branch"
	[ -x "$CHROME" ] || die "Chrome not found at $CHROME (set CHROME_PATH)"
	command -v go >/dev/null || die "Go is required to build the host browser worker"
	say "entry gates passed (contact set, value not shown)"
}

evidence() {
	[ $# -eq 1 ] || die "EVIDENCE_DIR required"
	local parent
	parent=$(cd "$(dirname "$1")" 2>/dev/null && pwd -P) || die "the parent of EVIDENCE_DIR must exist"
	E=$parent/$(basename "$1")
	case $E/ in "$(pwd -P)"/*) die "EVIDENCE_DIR must be outside the repository" ;; esac
	mkdir -p "$E" && chmod 700 "$E"
	LOG=$E/operations.log
}

# fingerprint SITE: pages, versions and a checksum of the site's versions.
fingerprint() {
	sql "SELECT count(*) || ' pages, ' || (SELECT count(*) FROM document_versions dv JOIN pages q ON q.id = dv.page_id WHERE q.site = '$1') || ' versions, ' ||
		(SELECT md5(string_agg(dv.id || ':' || dv.content_hash, ',' ORDER BY dv.id)) FROM document_versions dv JOIN pages q ON q.id = dv.page_id WHERE q.site = '$1')
		FROM pages WHERE site = '$1'"
}

worker_pid() { [ -f "$E/browser-worker.pid" ] && cat "$E/browser-worker.pid"; }

stop_everything() { # reason
	docker compose stop dispatcher >/dev/null 2>&1 || true
	local pid
	pid=$(worker_pid || true)
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		kill -TERM "$pid" || true
		for _ in $(seq 1 30); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
	fi
	if [ "$(sql "SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL" 2>/dev/null)" = 0 ]; then
		docker compose --profile tools run --rm crawlctl stop-site -reason "$1" "$SITE" >&2 ||
			echo "COULD NOT STOP SITE B: stop it by hand now" >&2
	fi
}

failed_setup() {
	echo "setup failed: stopping Site B, the dispatcher and the browser worker" >&2
	stop_everything "Site B setup failed; stopped by the setup script"
}

setup() {
	[ $# -eq 2 ] || die "usage: setup pilot|full EVIDENCE_DIR"
	local mode=$1
	mode_settings "$mode"
	evidence "$2"
	[ ! -e "$E/mode" ] || die "$E was already set up ($(cat "$E/mode")); use a new evidence directory"
	[ -n "${AUTHORIZATION:-}" ] || die "AUTHORIZATION (who authorized this $mode crawl, when, scope) is required"
	[ "${ROBOTS_REVIEWED:-}" = "$(date -u +%F)" ] || die "ROBOTS_REVIEWED must be today's date (UTC): robots.txt and the terms re-read today"
	say "setup ($mode): $AUTHORIZATION (robots.txt reviewed $ROBOTS_REVIEWED)"
	check

	local dump
	dump=$E/bgw-dev-pre-siteb-$mode-$(date -u +%Y%m%dT%H%M%SZ).dump
	docker exec "$PG" sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$dump" || die "backup failed"
	docker exec -i "$PG" pg_restore --list <"$dump" >/dev/null || die "the backup is not readable"
	shasum -a 256 "$dump" >"$dump.sha256"
	fingerprint bips >"$E/site-a-before.txt" || die "cannot fingerprint Site A"
	fingerprint bitcointalk >"$E/site-c-before.txt" || die "cannot fingerprint Site C"
	sql "SELECT coalesce(max(id), 0) FROM crawls" >"$E/crawls-before.txt" || die "cannot read crawls"
	echo "$mode $BUDGET $MAX_URLS" >"$E/mode"
	say "backup $(basename "$dump") verified; Site A: $(cat "$E/site-a-before.txt"); Site C: $(cat "$E/site-c-before.txt")"

	mkdir -p "$E/bin"
	go build -o "$E/bin/bgw-siteb-browser-worker" ./cmd/worker || die "building the browser worker failed"
	git rev-parse HEAD >"$E/worker-commit.txt"

	trap failed_setup EXIT
	# The helper outlives the longest crawl (about 2.5 h at most), so the
	# watchdog's stop is always one docker exec.
	if ! docker ps --format '{{.Names}}' | grep -qx "$CTL"; then
		docker compose --profile tools run -d --name "$CTL" --entrypoint sleep crawlctl 14400 >/dev/null || die "starting the helper failed"
	fi
	SITE=$SITE HOST=$HOST ALLOW_FAILED=$ALLOW_FAILED EXTRA_SERIOUS=$SERIOUS \
		nohup scripts/sitec/pilot-watchdog.sh "$BUDGET" "$MAX_URLS" "$E/watchdog.log" >/dev/null 2>&1 &
	echo $! >"$E/watchdog.pid"
	local i
	for i in $(seq 1 60); do
		[ "$(grep -c 'releases=' "$E/watchdog.log" 2>/dev/null || true)" -ge 2 ] && break
		kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog exited"
		sleep 1
	done
	grep -q 'watchdog start' "$E/watchdog.log" || die "the watchdog did not start"
	say "watchdog running (pid $(cat "$E/watchdog.pid"))"

	ctl pilot-set -scope -budget "$BUDGET" -stage "$AUTHORIZATION" "$SITE" | tee -a "$LOG"
	ctl pilot-status "$SITE" | tee -a "$LOG" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the stage is not as expected"

	CRAWL_MAX_RETRY=0 RENDER_TIMEOUT=$RENDER_TIMEOUT docker compose up -d dispatcher >/dev/null || die "starting the dispatcher failed"
	[ "$(running dispatcher)" = 1 ] || die "the dispatcher is not running"
	docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$PROJECT-dispatcher-1" | grep -qx 'CRAWL_MAX_RETRY=0' || die "the dispatcher does not run with CRAWL_MAX_RETRY=0"
	docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$PROJECT-dispatcher-1" | grep -qx "RENDER_TIMEOUT=$RENDER_TIMEOUT" || die "the dispatcher does not run with RENDER_TIMEOUT=$RENDER_TIMEOUT"

	# One browser worker, one tab, on the host with the installed Chrome (O-4).
	local contact
	contact=$(sed -n 's/^CRAWLER_CONTACT=//p' .env)
	DATABASE_URL="postgres://${POSTGRES_USER:-bgw}:${POSTGRES_PASSWORD:-bgw_local_dev}@127.0.0.1:$HOST_PG_PORT/${POSTGRES_DB:-bgw}?sslmode=disable" \
		REDIS_ADDR="127.0.0.1:$HOST_RD_PORT" CRAWLER_CONTACT="$contact" BROWSER_WORKER=true WORKER_CONCURRENCY=1 \
		RENDER_TIMEOUT=$RENDER_TIMEOUT FETCH_TIMEOUT=30s CRAWL_MAX_RETRY=0 CHROME_PATH="$CHROME" LOG_LEVEL=info \
		nohup "$E/bin/bgw-siteb-browser-worker" >>"$E/browser-worker.log" 2>&1 &
	echo $! >"$E/browser-worker.pid"
	for i in $(seq 1 30); do
		grep -q '"worker started"' "$E/browser-worker.log" 2>/dev/null && break
		kill -0 "$(worker_pid)" 2>/dev/null || die "the browser worker exited (see browser-worker.log)"
		sleep 1
	done
	grep '"worker started"' "$E/browser-worker.log" | grep -q '"queue":"crawl-browser"' || die "the browser worker did not start on the browser queue"
	grep '"worker started"' "$E/browser-worker.log" | grep -q '"concurrency":1' || die "the browser worker does not run with one tab"
	trap - EXIT
	say "setup complete ($mode): stage set (scope, budget $BUDGET), dispatcher (no retries, render $RENDER_TIMEOUT) and one browser worker running"
	say "next: scripts/siteb/crawl.sh submit $E"
}

submit() {
	evidence "$@"
	[ -s "$E/mode" ] || die "no setup record in $E: run setup first"
	read -r MODE BUDGET MAX_URLS <"$E/mode"
	[ ! -e "$E/crawl.id" ] || die "a crawl was already submitted for this setup (crawl $(cat "$E/crawl.id"))"
	local since
	since=$(sql "SELECT count(*) FROM crawls WHERE site = '$SITE' AND id > $(cat "$E/crawls-before.txt")") || die "cannot read crawls"
	[ "$since" = 0 ] || die "$since Site B crawl(s) exist since setup: refusing a second submission"
	[ ! -e "$E/.submit.lock" ] || die "a submission for this setup was already started"
	[ "$(running dispatcher)" = 1 ] || die "the dispatcher must be running"
	[ "$(running worker)" = 0 ] || die "a Compose worker is running"
	kill -0 "$(worker_pid)" 2>/dev/null || die "the browser worker is not running"
	kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog is not running"
	grep -q "watchdog start: budget $BUDGET request(s), $MAX_URLS crawl URL(s)" "$E/watchdog.log" || die "the watchdog was not started for budget $BUDGET"
	local before after
	before=$(grep -c 'releases=' "$E/watchdog.log")
	sleep 5
	after=$(grep -c 'releases=' "$E/watchdog.log")
	[ "$after" -gt "$before" ] || die "the watchdog is not polling"
	ctl pilot-status "$SITE" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the stage is missing or already used"

	mkdir "$E/.submit.lock" 2>/dev/null || die "another submission holds the lock for this setup"
	local out id
	out=$(ctl submit -max-pages "$MAX_URLS" -max-depth "$DEPTH" "$SEED") || die "submission failed: $out"
	echo "$out" | tee -a "$LOG"
	id=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
	[ -n "$id" ] || die "no crawl ID in: $out"
	echo "$id" >"$E/crawl.id"
	say "submitted $MODE crawl $id; monitor with the commands in docs/compliance.md; finish with: scripts/siteb/crawl.sh finish $E"
}

finish() {
	evidence "$@"
	[ -s "$E/mode" ] || die "no setup record in $E"
	stop_everything "Site B $(cut -d' ' -f1 "$E/mode") crawl finished; stopped by the finish step"
	[ "$(running dispatcher)" = 0 ] || die "the dispatcher is still running"
	! kill -0 "$(worker_pid)" 2>/dev/null || die "the browser worker is still running"
	say "final stage: $(ctl pilot-status "$SITE" | head -1); limiter releases for $HOST: $(rcli GET "bgw:rate-seq:$HOST")"
	if [ -s "$E/crawl.id" ]; then
		say "crawl $(cat "$E/crawl.id"): $(sql "SELECT count(*) FILTER (WHERE state = 'done') || ' done, ' || count(*) FILTER (WHERE state = 'failed') || ' failed, ' ||
			count(*) || ' crawl URLs' FROM crawl_urls WHERE crawl_id = $(cat "$E/crawl.id")"); documents with a transcript: $(sql "SELECT count(DISTINCT dv.page_id) FROM document_versions dv
			JOIN fetches f ON f.id = dv.fetch_id JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $(cat "$E/crawl.id") AND (dv.fields->>'transcript_lines')::int > 0")"
	fi
	ctl pilot-clear -note "Site B crawl finished; services stopped" "$SITE" | tee -a "$LOG"
	docker stop "$CTL" >/dev/null || die "stopping the helper failed"
	if [ -f "$E/watchdog.pid" ] && kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null; then
		kill "$(cat "$E/watchdog.pid")"
	fi
	fingerprint bips >"$E/site-a-after.txt"
	fingerprint bitcointalk >"$E/site-c-after.txt"
	cmp -s "$E/site-a-before.txt" "$E/site-a-after.txt" || die "Site A CHANGED: compare site-a-before.txt and site-a-after.txt"
	cmp -s "$E/site-c-before.txt" "$E/site-c-after.txt" || die "Site C CHANGED: compare site-c-before.txt and site-c-after.txt"
	say "finished: services stopped, Site B stopped, stage cleared, Sites A and C unchanged"
}

case ${1:-} in
check) check ;;
setup) shift && setup "$@" ;;
submit) shift && submit "$@" ;;
finish) shift && finish "$@" ;;
*) die "usage: $0 check | setup pilot|full EVIDENCE_DIR | submit EVIDENCE_DIR | finish EVIDENCE_DIR" ;;
esac
