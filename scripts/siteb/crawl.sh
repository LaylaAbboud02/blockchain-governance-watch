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
#       CRAWL_MAX_RETRY=0, RENDER_TIMEOUT=180s and FETCH_TIMEOUT=110s (its task
#       bound only; the worker keeps 30 s), and ONE browser worker on
#       the host (local Chrome, one tab); if any step fails, Site B is
#       stopped and the services are stopped before exiting
#   SEEDS_FILE=<absolute path> CONTINUE_BUDGET=<n> CONTINUE_ALLOW_FAILED=<0-5> AUTHORIZATION=... \
#     ROBOTS_REVIEWED=... scripts/siteb/crawl.sh setup continue EVIDENCE_DIR
#       a continuation of crawl 40 (D-84): only the call URLs in SEEDS_FILE,
#       one per line, as seeds without the listing (depth 0, max pages = the
#       number of seeds). Each seed must be a crawl 40 URL closed as "not
#       requested", have no document, and appear in no other crawl, so it
#       never overlaps the 56 collected calls, the 2 failed ones or an
#       earlier continuation; checked at setup and again at submit. The
#       budget may not exceed robots.txt plus 41 requests per seed. The
#       validated seed file is copied read-only into EVIDENCE_DIR, and its
#       SHA-256 is bound to the setup record and the watchdog, which stops
#       Site B on any crawl URL outside the seeds. The dispatcher is NOT
#       started at setup: submit starts it only after the submitted crawl
#       was verified to hold exactly the seeds, so no task is dispatched
#       before that check.
#   scripts/siteb/crawl.sh submit EVIDENCE_DIR
#       submits the one crawl (pilot: the calls listing, 3 pages; full: 121;
#       depth 1; continue: the seeds, depth 0) after re-checking the gates;
#       one submission per setup; a continuation is then checked to hold
#       exactly its seeds. If any check or the submission fails, Site B and
#       the services are stopped (as after a failed setup)
#
# Full and continue modes also stop Site B at the second connection or
# render failure (watchdog CONN_FAILED_LIMIT=2), as authorized for crawl 40.
#
# Images and binaries are verified as running, not only as built: the
# dispatcher and the crawlctl helper containers must run the current images
# and contain this version's Site B markers; the browser worker is built
# from a clean checkout at HEAD and checked the same way. A stopped helper
# container left by an earlier run is removed (it holds no data) and a new
# one is started; a running helper on an older image is refused.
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
# The dispatcher bounds a browser task by FETCH_TIMEOUT + RENDER_TIMEOUT +
# 30 s. A Forkcast task may need robots.txt (50 s: 30 s plus D-82's extra
# 20 s for a slow TLS handshake), the page (50 s), the render (180 s) and
# about 4 s of rate-limit waits, about 284 s; 110 s gives 320 s. Only the
# dispatcher gets it: the host worker keeps FETCH_TIMEOUT=30s (accepted
# pilot, crawl 39).
DISPATCHER_FETCH_TIMEOUT=110s
PG=blockchain-governance-watch-postgres-1
RD=blockchain-governance-watch-redis-1
CTL=bgw-pilot-ctl
PROJECT=blockchain-governance-watch
HOST_PG_PORT=${HOST_POSTGRES_PORT:-55433}
HOST_RD_PORT=${HOST_REDIS_PORT:-56380}
CHROME=${CHROME_PATH:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}
# Crawl URL errors that stop Site B at once, besides the watchdog's own.
SERIOUS='no valid robots.txt|outside the site.s crawl scope|render timeout too short'
WATCHDOG=scripts/sitec/pilot-watchdog.sh
# Strings only this version's binaries contain (error messages, not comments).
MARK_DISPATCHER='forkcast.org'
MARK_CTL='use pilot-set -scope'
MARK_WORKER='this site stops on its first 429 or 5xx response'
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

# The crawl a continuation takes its seeds from, and the form of a seed.
CONTINUE_FROM_CRAWL=40
SEED_FORMAT='^https://forkcast[.]org/calls/acd[ect]/[0-9]{3}/$'

# mode_settings MODE: the stage budget, crawl URL limit, failures allowed
# and the connection or render failure that stops the site (0: none).
mode_settings() {
	case $1 in
	pilot) BUDGET=124 MAX_URLS=3 ALLOW_FAILED=0 CONN_LIMIT=0 ;; # robots.txt + 3 pages x 41
	full) BUDGET=4200 MAX_URLS=121 ALLOW_FAILED=5 CONN_LIMIT=2 ;; # ~31 requests per page observed; cap 4962
	continue)
		[ -n "${SEEDS_FILE:-}" ] || die "SEEDS_FILE (the selected call URLs, one per line) is required"
		seeds_valid "$SEEDS_FILE"
		MAX_URLS=$(wc -l <"$SEEDS_FILE" | tr -d ' ')
		BUDGET=${CONTINUE_BUDGET:-}
		ALLOW_FAILED=${CONTINUE_ALLOW_FAILED:-}
		CONN_LIMIT=2
		case $BUDGET in "" | *[!0-9]*) die "CONTINUE_BUDGET must be a number" ;; esac
		case $ALLOW_FAILED in [0-5]) ;; *) die "CONTINUE_ALLOW_FAILED must be 0 to 5" ;; esac
		[ "$BUDGET" -ge 1 ] && [ "$BUDGET" -le $((1 + 41 * MAX_URLS)) ] ||
			die "CONTINUE_BUDGET $BUDGET is outside 1..$((1 + 41 * MAX_URLS)) (robots.txt + 41 per seed)"
		;;
	*) die "mode must be pilot, full or continue" ;;
	esac
}

# seeds_sql FILE: the seeds as an SQL array (each already checked to match
# SEED_FORMAT, so it holds no quote).
seeds_sql() {
	local u out=""
	while IFS= read -r u; do out="$out${out:+,}'$u'"; done <"$1"
	echo "ARRAY[$out]::text[]"
}

# seeds_valid FILE: every line a Forkcast call URL, no duplicates, and in the
# database each one a crawl 40 URL closed as "not requested", without a
# document, and in no other crawl (so never collected, failed or tried by
# an earlier continuation).
seeds_valid() {
	local f=$1 n u row arr
	[ -s "$f" ] || die "the seed file $f is missing or empty"
	n=$(wc -l <"$f" | tr -d ' ')
	[ "$n" -ge 1 ] && [ "$n" -le 120 ] || die "the seed file has $n lines"
	while IFS= read -r u; do
		[[ $u =~ $SEED_FORMAT ]] || die "not a Forkcast call URL: $u"
	done <"$f"
	[ "$(sort -u "$f" | wc -l | tr -d ' ')" = "$n" ] || die "the seed file has duplicate URLs"
	arr=$(seeds_sql "$f")
	row=$(sql "SELECT /* seeds_valid */ (SELECT count(DISTINCT url) FROM crawl_urls WHERE crawl_id = $CONTINUE_FROM_CRAWL
		AND state = 'failed' AND last_error LIKE 'not requested:%' AND url = ANY($arr)) || '|' ||
		(SELECT count(DISTINCT p.url) FROM pages p JOIN document_versions dv ON dv.page_id = p.id WHERE p.site = '$SITE' AND p.url = ANY($arr)) || '|' ||
		(SELECT count(DISTINCT url) FROM crawl_urls WHERE crawl_id <> $CONTINUE_FROM_CRAWL AND url = ANY($arr))") ||
		die "cannot check the seeds"
	[ "$row" = "$n|0|0" ] || die "seed check failed ($row; want $n|0|0: all 'not requested' in crawl $CONTINUE_FROM_CRAWL, none with a document, none in another crawl)"
}

check() {
	local v q
	[ "$(docker inspect -f '{{.State.Running}}' "$PG" 2>/dev/null)" = true ] || die "PostgreSQL ($PG) is not running"
	[ "$(docker inspect -f '{{.State.Running}}' "$RD" 2>/dev/null)" = true ] || die "Redis ($RD) is not running"
	docker port "$PG" 5432 | grep -qx "127.0.0.1:$HOST_PG_PORT" || die "PostgreSQL is not published on 127.0.0.1:$HOST_PG_PORT (docker-compose.host-browser.yml)"
	docker port "$RD" 6379 | grep -qx "127.0.0.1:$HOST_RD_PORT" || die "Redis is not published on 127.0.0.1:$HOST_RD_PORT (docker-compose.host-browser.yml)"
	[ "$(running worker)" = 0 ] || die "a Compose worker is running; stop it first"
	# The host browser worker must be the only consumer of the browser queue
	# (one worker, one tab): the Compose browser worker (D-85) must be stopped.
	[ "$(running browser-worker)" = 0 ] || die "the Compose browser worker is running; stop it first (docker compose stop browser-worker)"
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
	docker run --rm --entrypoint sh "${PROJECT}_dispatcher" -c "grep -q '$MARK_DISPATCHER' /usr/local/bin/app" ||
		die "the dispatcher image does not know Site B; rebuild it from this branch"
	docker run --rm --entrypoint sh "${PROJECT}_crawlctl" -c "grep -q '$MARK_CTL' /usr/local/bin/app && grep -q '$MARK_DISPATCHER' /usr/local/bin/app" ||
		die "the crawlctl image lacks Site B's stage rules (D-80); rebuild it from this branch"
	case $(helper_state) in
	"") ;;
	running) running_image_ok "$CTL" "${PROJECT}_crawlctl" || die "the running helper $CTL is not on the current crawlctl image; stop it (docker stop $CTL) after review" ;;
	*) echo "note: a stopped helper container $CTL exists; setup removes it and starts a new one" >&2 ;;
	esac
	[ -z "$(git status --porcelain)" ] || die "the checkout has uncommitted changes; the browser worker is built from a clean HEAD"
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

# running_image_ok CONTAINER IMAGE: the container runs the image's current build.
running_image_ok() {
	local want got
	want=$(docker image inspect -f '{{.Id}}' "$2") || return 1
	got=$(docker inspect -f '{{.Image}}' "$1") || return 1
	[ "$want" = "$got" ]
}

# helper_state: the crawlctl helper container's state ("" if there is none).
helper_state() { docker ps -a --filter "name=^${CTL}\$" --format '{{.State}}'; }

# ensure_helper starts the crawlctl helper on the current image. A stopped
# helper left by an earlier run (finish stops it; a crash or a reboot can
# too) is removed first: it holds no data, and its name would block the new
# one. A running helper must already be on the current image.
ensure_helper() {
	local state
	state=$(helper_state) || die "cannot read the helper container's state"
	case $state in
	running) ;;
	"") ;;
	*)
		[ "$(docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' "$CTL")" = crawlctl ] ||
			die "$CTL exists ($state) but is not the crawlctl helper; review it by hand"
		docker rm "$CTL" >/dev/null || die "removing the stopped helper $CTL failed"
		say "removed the stopped helper container $CTL ($state)"
		state=""
		;;
	esac
	if [ -z "$state" ]; then
		docker compose --profile tools run -d --name "$CTL" --entrypoint sleep crawlctl 14400 >/dev/null || die "starting the helper failed"
	fi
	[ "$(docker inspect -f '{{.State.Running}}' "$CTL")" = true ] || die "the helper $CTL is not running"
	running_image_ok "$CTL" "${PROJECT}_crawlctl" || die "the helper $CTL does not run the current crawlctl image"
	docker exec "$CTL" sh -c "grep -q '$MARK_CTL' /usr/local/bin/app && grep -q '$MARK_DISPATCHER' /usr/local/bin/app" ||
		die "the running helper lacks Site B's stage rules"
}

# dispatcher_ok: exactly one dispatcher, on the current image with this
# version's markers, without retries and with Site B's render bound.
dispatcher_ok() {
	local c=$PROJECT-dispatcher-1 envs
	[ "$(running dispatcher)" = 1 ] || die "the dispatcher is not running"
	running_image_ok "$c" "${PROJECT}_dispatcher" || die "the dispatcher does not run the current dispatcher image"
	docker exec "$c" sh -c "grep -q '$MARK_DISPATCHER' /usr/local/bin/app" || die "the running dispatcher does not know Site B"
	envs=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$c") || die "cannot read the dispatcher's environment"
	echo "$envs" | grep -qx 'CRAWL_MAX_RETRY=0' || die "the dispatcher does not run with CRAWL_MAX_RETRY=0"
	echo "$envs" | grep -qx "RENDER_TIMEOUT=$RENDER_TIMEOUT" || die "the dispatcher does not run with RENDER_TIMEOUT=$RENDER_TIMEOUT"
	echo "$envs" | grep -qx "FETCH_TIMEOUT=$DISPATCHER_FETCH_TIMEOUT" || die "the dispatcher does not run with FETCH_TIMEOUT=$DISPATCHER_FETCH_TIMEOUT"
}

# worker_ok: the host browser worker is running the binary built at setup.
worker_ok() {
	local pid
	pid=$(worker_pid) || die "no browser worker was started"
	kill -0 "$pid" 2>/dev/null || die "the browser worker is not running"
	grep -q "$MARK_WORKER" "$E/bin/bgw-siteb-browser-worker" || die "the browser worker binary lacks this version's safeguards"
}

# stop_everything leaves nothing running that could send a request: the
# dispatcher, the browser worker and the watchdog stop, and Site B gets a
# stop unless it has one. The stage and the helper stay for the finish step.
stop_everything() { # reason
	docker compose stop dispatcher >/dev/null 2>&1 || echo "COULD NOT STOP THE DISPATCHER: stop it by hand now" >&2
	local pid
	pid=$(worker_pid || true)
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		kill -TERM "$pid" || true
		for _ in $(seq 1 30); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
		kill -0 "$pid" 2>/dev/null && { kill -KILL "$pid" || true; }
	fi
	if [ -f "$E/watchdog.pid" ] && kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null; then
		kill "$(cat "$E/watchdog.pid")" || true
	fi
	if [ "$(sql "SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL" 2>/dev/null)" != 1 ]; then
		docker compose --profile tools run --rm crawlctl stop-site -reason "$1" "$SITE" >&2 ||
			echo "COULD NOT STOP SITE B: stop it by hand now" >&2
	fi
}

failed_setup() {
	echo "setup failed: stopping Site B, the dispatcher, the browser worker and the watchdog" >&2
	stop_everything "Site B setup failed; stopped by the setup script"
}

failed_submit() {
	echo "submit failed: stopping Site B, the dispatcher, the browser worker and the watchdog" >&2
	stop_everything "Site B submission failed; stopped by the submit script"
}

setup() {
	[ $# -eq 2 ] || die "usage: setup pilot|full|continue EVIDENCE_DIR"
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
	local seedfile="" sha=""
	if [ "$mode" = continue ]; then
		cp "$SEEDS_FILE" "$E/seeds.txt" && chmod 400 "$E/seeds.txt" || die "cannot copy the seed file"
		seedfile=$E/seeds.txt
		sha=$(seeds_sha "$seedfile") || die "cannot hash the seed file"
		cmp -s "$SEEDS_FILE" "$seedfile" || die "the seed file changed while it was copied"
		say "continuation of crawl $CONTINUE_FROM_CRAWL: $MAX_URLS seed(s) (sha256 $sha), budget $BUDGET, $ALLOW_FAILED ordinary failure(s) allowed"
	fi
	echo "$mode $BUDGET $MAX_URLS $sha" >"$E/mode"
	say "backup $(basename "$dump") verified; Site A: $(cat "$E/site-a-before.txt"); Site C: $(cat "$E/site-c-before.txt")"

	mkdir -p "$E/bin"
	go build -o "$E/bin/bgw-siteb-browser-worker" ./cmd/worker || die "building the browser worker failed"
	grep -q "$MARK_WORKER" "$E/bin/bgw-siteb-browser-worker" || die "the browser worker binary lacks this version's safeguards"
	git rev-parse HEAD >"$E/worker-commit.txt"

	trap failed_setup EXIT
	# The helper outlives the longest crawl (about 2.5 h at most), so the
	# watchdog's stop is always one docker exec.
	ensure_helper
	SITE=$SITE HOST=$HOST ALLOW_FAILED=$ALLOW_FAILED EXTRA_SERIOUS=$SERIOUS CONN_FAILED_LIMIT=$CONN_LIMIT SEED_FILE=$seedfile \
		nohup "$WATCHDOG" "$BUDGET" "$MAX_URLS" "$E/watchdog.log" >/dev/null 2>&1 &
	echo $! >"$E/watchdog.pid"
	local i n
	for i in $(seq 1 60); do
		# grep -c prints nothing while the log does not exist yet: count 0.
		n=$(grep -c 'releases=' "$E/watchdog.log" 2>/dev/null) || n=0
		[ "$n" -ge 2 ] && break
		kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog exited"
		sleep 1
	done
	grep -q 'watchdog start' "$E/watchdog.log" || die "the watchdog did not start"
	if [ -n "$sha" ]; then
		grep -q "(sha256 $sha)" "$E/watchdog.log" || die "the watchdog is not bound to the validated seed file"
	fi
	say "watchdog running (pid $(cat "$E/watchdog.pid"))"

	ctl pilot-set -scope -budget "$BUDGET" -stage "$AUTHORIZATION" "$SITE" | tee -a "$LOG"
	ctl pilot-status "$SITE" | tee -a "$LOG" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the stage is not as expected"

	# A continuation's dispatcher starts at submit, after the seed check.
	[ "$mode" = continue ] || start_dispatcher

	# One browser worker, one tab, on the host with the installed Chrome (O-4).
	local contact
	contact=$(sed -n 's/^CRAWLER_CONTACT=//p' .env)
	DATABASE_URL="postgres://${POSTGRES_USER:-bgw}:${POSTGRES_PASSWORD:-bgw_local_dev}@127.0.0.1:$HOST_PG_PORT/${POSTGRES_DB:-bgw}?sslmode=disable" \
		REDIS_ADDR="127.0.0.1:$HOST_RD_PORT" CRAWLER_CONTACT="$contact" BROWSER_WORKER=true BROWSER_REAL_SITES=true WORKER_CONCURRENCY=1 \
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
	# Real sites are off by default (D-85); the authorized host worker turns them on.
	grep '"worker started"' "$E/browser-worker.log" | grep -q '"real_sites":true' || die "the browser worker does not allow real sites (BROWSER_REAL_SITES)"
	trap - EXIT
	if [ "$mode" = continue ]; then
		say "setup complete ($mode): stage set (scope, budget $BUDGET), watchdog bound to the seeds, one browser worker running; the dispatcher starts at submit, after the seed check"
	else
		say "setup complete ($mode): stage set (scope, budget $BUDGET), dispatcher (no retries, render $RENDER_TIMEOUT, task fetch bound $DISPATCHER_FETCH_TIMEOUT) and one browser worker running"
	fi
	say "next: scripts/siteb/crawl.sh submit $E"
}

# start_dispatcher starts the dispatcher without retries and with Site B's
# bounds, and checks it.
start_dispatcher() {
	# No --no-build: Compose v2.2.1 rejects it for a build-only service. The
	# image exists (check ran it), so up does not build; its ID must not change.
	local img
	img=$(docker image inspect -f '{{.Id}}' "${PROJECT}_dispatcher") || die "no dispatcher image; rebuild it from this branch"
	CRAWL_MAX_RETRY=0 RENDER_TIMEOUT=$RENDER_TIMEOUT FETCH_TIMEOUT=$DISPATCHER_FETCH_TIMEOUT docker compose up -d dispatcher >/dev/null ||
		die "starting the dispatcher failed"
	[ "$(docker image inspect -f '{{.Id}}' "${PROJECT}_dispatcher")" = "$img" ] || die "the dispatcher image changed while starting (Compose rebuilt it)"
	dispatcher_ok
}

seeds_sha() { shasum -a 256 <"$1" | cut -d' ' -f1; }

submit() {
	evidence "$@"
	[ -s "$E/mode" ] || die "no setup record in $E: run setup first"
	trap failed_submit EXIT
	read -r MODE BUDGET MAX_URLS SEEDS_SHA <"$E/mode"
	[ ! -e "$E/crawl.id" ] || die "a crawl was already submitted for this setup (crawl $(cat "$E/crawl.id"))"
	local since
	since=$(sql "SELECT count(*) FROM crawls WHERE site = '$SITE' AND id > $(cat "$E/crawls-before.txt")") || die "cannot read crawls"
	[ "$since" = 0 ] || die "$since Site B crawl(s) exist since setup: refusing a second submission"
	[ ! -e "$E/.submit.lock" ] || die "a submission for this setup was already started"
	if [ "$MODE" = continue ]; then
		# Nothing may be dispatched before the submitted crawl is verified.
		[ "$(running dispatcher)" = 0 ] || die "the dispatcher is running before the seed check"
		[ -n "${SEEDS_SHA:-}" ] && [ "$(seeds_sha "$E/seeds.txt")" = "$SEEDS_SHA" ] || die "the seed file differs from the one validated at setup"
		grep -q "(sha256 $SEEDS_SHA)" "$E/watchdog.log" || die "the watchdog is not bound to the validated seed file"
	else
		dispatcher_ok
	fi
	[ "$(running worker)" = 0 ] || die "a Compose worker is running"
	worker_ok
	[ "$(helper_state)" = running ] || die "the helper $CTL is not running"
	running_image_ok "$CTL" "${PROJECT}_crawlctl" || die "the helper $CTL does not run the current crawlctl image"
	kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null || die "the watchdog is not running"
	grep -q "watchdog start: budget $BUDGET request(s), $MAX_URLS crawl URL(s)" "$E/watchdog.log" || die "the watchdog was not started for budget $BUDGET"
	local before after
	before=$(grep -c 'releases=' "$E/watchdog.log")
	sleep 5
	after=$(grep -c 'releases=' "$E/watchdog.log")
	[ "$after" -gt "$before" ] || die "the watchdog is not polling"
	ctl pilot-status "$SITE" | grep -q "(scope mode): 0 of $BUDGET request(s) released" || die "the stage is missing or already used"

	local seeds=("$SEED") depth=$DEPTH
	if [ "$MODE" = continue ]; then
		seeds_valid "$E/seeds.txt" # again: nothing may have changed since setup
		[ "$(wc -l <"$E/seeds.txt" | tr -d ' ')" = "$MAX_URLS" ] || die "the seed file no longer matches the setup"
		seeds=()
		local u
		while IFS= read -r u; do seeds+=("$u"); done <"$E/seeds.txt"
		depth=0
	fi

	mkdir "$E/.submit.lock" 2>/dev/null || die "another submission holds the lock for this setup"
	local out id
	out=$(ctl submit -max-pages "$MAX_URLS" -max-depth "$depth" "${seeds[@]}") || die "submission failed: $out"
	echo "$out" | tee -a "$LOG"
	id=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
	[ -n "$id" ] || die "no crawl ID in: $out"
	echo "$id" >"$E/crawl.id"
	if [ "$MODE" = continue ]; then
		local got
		got=$(sql "SELECT /* submitted_urls */ count(*) || '|' || count(*) FILTER (WHERE url = ANY($(seeds_sql "$E/seeds.txt"))) FROM crawl_urls WHERE crawl_id = $id") ||
			die "cannot read crawl $id's URLs"
		[ "$got" = "$MAX_URLS|$MAX_URLS" ] || die "crawl $id does not hold exactly its $MAX_URLS seeds ($got)"
		start_dispatcher # only now can its tasks be dispatched
		say "crawl $id holds exactly its $MAX_URLS seeds; dispatcher started"
	fi
	trap - EXIT
	say "submitted $MODE crawl $id; monitor with the commands in docs/compliance.md; finish with: scripts/siteb/crawl.sh finish $E"
}

finish() {
	evidence "$@"
	[ -s "$E/mode" ] || die "no setup record in $E"
	stop_everything "Site B $(cut -d' ' -f1 "$E/mode") crawl finished; stopped by the finish step"
	ensure_helper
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
	docker rm "$CTL" >/dev/null || die "removing the stopped helper failed"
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
*) die "usage: $0 check | setup pilot|full|continue EVIDENCE_DIR | submit EVIDENCE_DIR | finish EVIDENCE_DIR" ;;
esac
