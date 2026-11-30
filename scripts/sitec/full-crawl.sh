#!/usr/bin/env bash
# Operations for the authorized Site C full crawl (D-78, docs/compliance.md).
# Every step is checked; the first failure stops the script. Run from the
# repository root, against the development Compose project.
#
#   scripts/sitec/full-crawl.sh check
#       read-only entry gates; changes nothing
#   AUTHORIZATION="<who, date, scope>" ROBOTS_REVIEWED=<YYYY-MM-DD, today UTC> \
#     scripts/sitec/full-crawl.sh setup EVIDENCE_DIR
#       gates, private backup, Site A fingerprint, resume Site C, start the
#       watchdog, set the full-crawl stage (budget 601, scope mode), start one
#       worker and the dispatcher with CRAWL_MAX_RETRY=0; if any step after
#       the resume fails, Site C is stopped again before exiting
#   scripts/sitec/full-crawl.sh submit EVIDENCE_DIR
#       submits the one crawl (board 6 seed, 600 URLs, depth 1, full mode)
#       after re-checking: exactly one submission per setup (an atomic lock,
#       and no Site C crawl since setup, so a second submission is refused
#       even before the first request is released); the watchdog running and
#       polling; the running worker, dispatcher and helper on the current
#       images with the D-77/D-78 safeguards; the unused stage; no retries
#   scripts/sitec/full-crawl.sh finish EVIDENCE_DIR
#       stops the worker and dispatcher, keeps Site C stopped, records the
#       final counters, clears the stage (only after the services stopped),
#       stops the helper and compares Site A with the fingerprint from setup
#
# No step resumes a crawl automatically, retries a request or deletes data.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
cd "$REPO"
SITE=bitcointalk
HOST=bitcointalk.org
SEED='https://bitcointalk.org/index.php?board=6.0'
BUDGET=601 # 600 crawl URLs + robots.txt
MAX_URLS=600
DEPTH=1
ALLOW_FAILED=5
PG=blockchain-governance-watch-postgres-1
RD=blockchain-governance-watch-redis-1
CTL=bgw-pilot-ctl
PROJECT=blockchain-governance-watch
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

check() {
	local v
	[ "$(docker inspect -f '{{.State.Running}}' "$PG" 2>/dev/null)" = true ] || die "PostgreSQL ($PG) is not running"
	[ "$(docker inspect -f '{{.State.Running}}' "$RD" 2>/dev/null)" = true ] || die "Redis ($RD) is not running"
	[ "$(running worker)" = 0 ] || die "a worker is running; stop it first"
	[ "$(running dispatcher)" = 0 ] || die "the dispatcher is running; stop it first"
	v=$(sql "SELECT count(*) FROM crawls WHERE status = 'running'") || die "cannot read crawls"
	[ "$v" = 0 ] || die "$v crawl(s) running"
	v=$(sql "SELECT count(*) FROM crawl_urls WHERE state IN ('pending', 'queued')") || die "cannot read crawl URLs"
	[ "$v" = 0 ] || die "$v crawl URL(s) pending or queued"
	for k in pending active; do
		v=$(rcli LLEN "asynq:{crawl}:$k") || die "cannot read the queue"
		[ "$v" = 0 ] || die "queue crawl has $v $k task(s)"
	done
	for k in scheduled retry; do
		v=$(rcli ZCARD "asynq:{crawl}:$k") || die "cannot read the queue"
		[ "$v" = 0 ] || die "queue crawl has $v $k task(s)"
	done
	v=$(rcli EXISTS "bgw:pilot:$HOST" "bgw:pilot-urls:$HOST") || die "cannot read the pilot stage"
	[ "$v" = 0 ] || die "a pilot stage already exists for $HOST; clear it explicitly after review"
	v=$(sql "SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL") || die "cannot read site stops"
	[ "$v" = 1 ] || die "Site C is expected to be stopped before setup (active stops: $v)"
	v=$(docker compose --profile tools config 2>/dev/null | grep -cE 'CRAWLER_CONTACT: [^@ ]+@[^@ ]+\.[^@ ]+' || true)
	[ "$v" -ge 3 ] || die "CRAWLER_CONTACT is not set for worker, dispatcher and crawlctl"
	docker run --rm --entrypoint sh "${PROJECT}_worker" -c "grep -q 'pilot request budget exhausted' /usr/local/bin/app && grep -q 'redirects are refused for pilot-only site' /usr/local/bin/app" ||
		die "the worker image lacks the pilot safeguards (D-77); rebuild it from main"
	docker run --rm --entrypoint sh "${PROJECT}_crawlctl" -c "grep -q 'full-crawl stage set' /usr/local/bin/app" ||
		die "the crawlctl image lacks scope mode (D-78); rebuild it from main"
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

site_a() {
	sql "SELECT count(*) || ' pages, ' || (SELECT count(*) FROM document_versions dv JOIN pages q ON q.id = dv.page_id WHERE q.site = 'bips') || ' versions, ' ||
		(SELECT md5(string_agg(dv.id || ':' || dv.content_hash, ',' ORDER BY dv.id)) FROM document_versions dv JOIN pages q ON q.id = dv.page_id WHERE q.site = 'bips')
		FROM pages WHERE site = 'bips'"
}

resumed=0
restop() {
	if [ "$resumed" = 1 ]; then
		echo "setup failed after Site C was resumed: stopping it again" >&2
		docker compose stop worker dispatcher >/dev/null 2>&1 || true
		docker compose --profile tools run --rm crawlctl stop-site -reason "full-crawl setup failed; stopped by the setup script" "$SITE" >&2 ||
			echo "COULD NOT STOP SITE C: stop it by hand now" >&2
	fi
}

setup() {
	evidence "$@"
	[ -n "${AUTHORIZATION:-}" ] || die "AUTHORIZATION (who authorized the full crawl, when, scope) is required"
	[ "${ROBOTS_REVIEWED:-}" = "$(date -u +%F)" ] || die "ROBOTS_REVIEWED must be today's date (UTC): robots.txt and the guidance re-read today"
	say "setup: $AUTHORIZATION (robots.txt reviewed $ROBOTS_REVIEWED)"
	check

	local dump
	dump=$E/bgw-dev-pre-full-crawl-$(date -u +%Y%m%dT%H%M%SZ).dump
	docker exec "$PG" sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$dump" || die "backup failed"
	docker exec -i "$PG" pg_restore --list <"$dump" >/dev/null || die "the backup is not readable"
	shasum -a 256 "$dump" >"$dump.sha256"
	site_a >"$E/site-a-before.txt" || die "cannot fingerprint Site A"
	sql "SELECT coalesce(max(id), 0) FROM crawls" >"$E/crawls-before.txt" || die "cannot read crawls"
	say "backup $(basename "$dump") verified; Site A: $(cat "$E/site-a-before.txt")"

	trap restop EXIT
	docker compose --profile tools run --rm crawlctl resume-site -note "$AUTHORIZATION" "$SITE" | tee -a "$LOG"
	resumed=1

	ALLOW_FAILED=$ALLOW_FAILED nohup scripts/sitec/pilot-watchdog.sh "$BUDGET" "$MAX_URLS" "$E/watchdog.log" >/dev/null 2>&1 &
	echo $! >"$E/watchdog.pid"
	local i
	for i in $(seq 1 60); do
		[ "$(grep -c 'releases=' "$E/watchdog.log" 2>/dev/null || true)" -ge 2 ] && break
		kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog exited"
		sleep 1
	done
	grep -q 'watchdog start' "$E/watchdog.log" || die "the watchdog did not start"
	[ "$(docker inspect -f '{{.State.Running}}' "$CTL" 2>/dev/null)" = true ] || die "the crawlctl helper is not running"
	say "watchdog running (pid $(cat "$E/watchdog.pid"))"

	ctl pilot-set -scope -budget "$BUDGET" -stage "$AUTHORIZATION" "$SITE" | tee -a "$LOG"
	ctl pilot-status "$SITE" | tee -a "$LOG" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the full-crawl stage is not as expected"

	CRAWL_MAX_RETRY=0 docker compose up -d --scale worker=1 worker dispatcher >/dev/null || die "starting the services failed"
	for i in $(seq 1 60); do
		docker compose logs --no-color worker 2>/dev/null | grep -q '"worker started"' && break
		sleep 1
	done
	[ "$(running worker)" = 1 ] || die "expected exactly one worker container"
	[ "$(running dispatcher)" = 1 ] || die "the dispatcher is not running"
	local c
	for c in worker dispatcher; do
		docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$PROJECT-$c-1" | grep -qx 'CRAWL_MAX_RETRY=0' || die "$c does not run with CRAWL_MAX_RETRY=0"
	done
	trap - EXIT
	say "setup complete: Site C resumed, stage set (scope, budget $BUDGET), one worker and the dispatcher running with no retries"
	say "next: scripts/sitec/full-crawl.sh submit $E"
}

# running_image_ok SERVICE_CONTAINER IMAGE: the container runs the image's
# current build.
running_image_ok() {
	local want got
	want=$(docker image inspect -f '{{.Id}}' "$2") || return 1
	got=$(docker inspect -f '{{.Image}}' "$1") || return 1
	[ "$want" = "$got" ]
}

submit() {
	evidence "$@"
	[ -s "$E/crawls-before.txt" ] || die "no setup record in $E: run setup first"
	# One submission per setup: the lock is atomic and never removed, and no
	# Site C crawl may exist since setup (even one whose first request has
	# not been released yet).
	[ ! -e "$E/crawl.id" ] || die "a crawl was already submitted for this setup (crawl $(cat "$E/crawl.id"))"
	local since
	since=$(sql "SELECT count(*) FROM crawls WHERE site = '$SITE' AND id > $(cat "$E/crawls-before.txt")") || die "cannot read crawls"
	[ "$since" = 0 ] || die "$since Site C crawl(s) exist since setup: refusing a second submission"
	[ ! -e "$E/.submit.lock" ] || die "a submission for this setup was already started"

	[ "$(running worker)" = 1 ] && [ "$(running dispatcher)" = 1 ] || die "exactly one worker and the dispatcher must be running"
	local c
	for c in worker dispatcher; do
		running_image_ok "$PROJECT-$c-1" "${PROJECT}_$c" || die "$c is not running the current ${PROJECT}_$c image"
		docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$PROJECT-$c-1" | grep -qx 'CRAWL_MAX_RETRY=0' || die "$c does not run with CRAWL_MAX_RETRY=0"
	done
	running_image_ok "$CTL" "${PROJECT}_crawlctl" || die "the crawlctl helper is not running the current crawlctl image"
	docker exec "$PROJECT-worker-1" sh -c "grep -q 'pilot request budget exhausted' /usr/local/bin/app && grep -q 'redirects are refused for pilot-only site' /usr/local/bin/app" ||
		die "the running worker lacks the pilot safeguards (D-77)"
	docker exec "$CTL" sh -c "grep -q 'full-crawl stage set' /usr/local/bin/app" || die "the running crawlctl helper lacks scope mode (D-78)"

	kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog is not running"
	grep -q "watchdog start: budget $BUDGET request(s), $MAX_URLS crawl URL(s)" "$E/watchdog.log" || die "the watchdog was not started for budget $BUDGET"
	local before after
	before=$(grep -c 'releases=' "$E/watchdog.log")
	sleep 5
	after=$(grep -c 'releases=' "$E/watchdog.log")
	[ "$after" -gt "$before" ] || die "the watchdog is not polling"
	ctl pilot-status "$SITE" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the full-crawl stage is missing or already used"

	# Taken last, atomically: of two concurrent submissions only one passes.
	mkdir "$E/.submit.lock" 2>/dev/null || die "another submission holds the lock for this setup"
	local out id
	out=$(ctl submit -max-pages "$MAX_URLS" -max-depth "$DEPTH" "$SEED") || die "submission failed: $out"
	echo "$out" | tee -a "$LOG"
	id=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
	[ -n "$id" ] || die "no crawl ID in: $out"
	echo "$id" >"$E/crawl.id"
	say "submitted crawl $id; monitor with the commands in docs/compliance.md; finish with: scripts/sitec/full-crawl.sh finish $E"
}

finish() {
	evidence "$@"
	docker compose stop worker dispatcher >/dev/null || die "stopping the services failed"
	[ "$(running worker)" = 0 ] && [ "$(running dispatcher)" = 0 ] || die "services still running"
	if [ "$(sql "SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL")" = 0 ]; then
		docker compose --profile tools run --rm crawlctl stop-site -reason "full crawl finished; stopped by the finish step" "$SITE" | tee -a "$LOG"
	fi
	say "final stage: $(ctl pilot-status "$SITE" | head -1); limiter releases for $HOST: $(rcli GET "bgw:rate-seq:$HOST")"
	ctl pilot-clear -note "full crawl finished; services stopped" "$SITE" | tee -a "$LOG"
	docker stop "$CTL" >/dev/null || die "stopping the helper failed"
	if [ -f "$E/watchdog.pid" ] && kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null; then
		kill "$(cat "$E/watchdog.pid")"
	fi
	site_a >"$E/site-a-after.txt"
	cmp -s "$E/site-a-before.txt" "$E/site-a-after.txt" || die "Site A CHANGED: compare site-a-before.txt and site-a-after.txt"
	say "finished: services stopped, Site C stopped, stage cleared, Site A unchanged"
}

case ${1:-} in
check) check ;;
setup) shift && setup "$@" ;;
submit) shift && submit "$@" ;;
finish) shift && finish "$@" ;;
*) die "usage: $0 check | setup EVIDENCE_DIR | submit EVIDENCE_DIR | finish EVIDENCE_DIR" ;;
esac
