#!/usr/bin/env bash
# Regression tests for scripts/siteb/crawl.sh, with stub docker and go
# commands: nothing real is started, stopped or contacted. Each case runs the
# script in a throwaway copy of the repository (a clean git checkout) and
# checks what it did through the stubs' call log and state files.
#
#   scripts/siteb/crawl_test.sh
#
# Cases: a stopped helper container is removed and a new one started, and a
# full setup/finish leaves everything stopped; a dispatcher on an older image
# or without the task fetch bound,
# a submit check failure and a failed submission each stop the dispatcher,
# the browser worker and the watchdog and record a Site B stop; a running
# helper on an older image and a dirty checkout are refused before anything
# starts. Continuation (D-84): a valid seed list is submitted alone, at depth
# 0, and the watchdog gets the seeds and the connection-failure limit; a
# malformed seed, an overlap with another crawl or a document, a budget
# above the cap, a changed database at submit time and a crawl that does
# not hold exactly its seeds are each refused, and a refusal after setup
# stops everything. The dispatcher starts only after the submitted crawl was
# verified to hold exactly the seeds; a seed file changed after setup, or a
# watchdog not bound to its hash, is refused.
# No "set -e": every check reports a failure instead of ending the run.
set -uo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
TMP=$(mktemp -d)
trap 'pkill -f "$TMP" 2>/dev/null || true; rm -rf "$TMP"' EXIT
FAILS=0

fail() {
	echo "FAIL: $*" >&2
	FAILS=$((FAILS + 1))
}

mkstubs() { # STUBDIR
	mkdir -p "$1"
	cat >"$1/docker" <<'STUB'
#!/usr/bin/env bash
# Stub docker: logs every call; behavior from files in $ST.
echo "docker $*" >>"$ST/calls"
CTL=bgw-pilot-ctl
PG=blockchain-governance-watch-postgres-1
RD=blockchain-governance-watch-redis-1
DISP=blockchain-governance-watch-dispatcher-1
helper=$(cat "$ST/helper")
last=${*: -1}
case $1 in
inspect)
	case "$3" in
	*State.Running*)
		case $4 in "$PG" | "$RD") echo true ;; "$CTL") [ "$helper" = running ] && echo true || echo false ;; esac ;;
	*.Image*)
		case $4 in "$CTL") echo "sha:$(cat "$ST/helper_image")" ;; "$DISP") echo "sha:$(cat "$ST/dispatcher_image")" ;; esac ;;
	*Config.Env*) printf 'CRAWL_MAX_RETRY=0\nRENDER_TIMEOUT=180s\nFETCH_TIMEOUT=%s\n' "$(cat "$ST/dispatcher_fetch")" ;;
	*Labels*) echo crawlctl ;;
	esac ;;
image) echo "sha:current" ;;
port)
	case $2 in "$PG") echo 127.0.0.1:55433 ;; "$RD") echo 127.0.0.1:56380 ;; esac ;;
ps)
	case "$*" in
	*service=dispatcher*) [ -f "$ST/dispatcher_running" ] && echo abc123 ;;
	*service=worker*) ;;
	*service=browser-worker*) [ -f "$ST/browser_container" ] && echo def456 ;;
	*"-a --filter"*) [ "$helper" != none ] && echo "$helper" ;;
	*Names*) [ "$helper" = running ] && echo "$CTL" ;;
	esac
	exit 0 ;;
exec)
	if [ "$2" = -i ]; then cat >/dev/null; exit 0; fi
	case $2 in
	"$PG")
		case "$last" in
		*seeds_valid*) cat "$ST/seed_check" ;;
		*submitted_urls*) cat "$ST/submitted" ;;
		*pg_dump*) echo DUMP ;;
		*"status = 'running'"*) echo 0 ;;
		*site_stops*) [ -f "$ST/site_stopped" ] && echo 1 || echo 0 ;;
		*"FROM pages WHERE site"*) echo "1 pages, 1 versions, abc" ;;
		*"max(id)"*) echo 5 ;;
		*) echo 0 ;;
		esac ;;
	"$RD") echo 0 ;;
	"$CTL")
		case "$*" in
		*"sh -c"*) exit 0 ;;
		*pilot-set*) echo "full-crawl stage set" ;;
		*pilot-status*) echo "pilot stage \"t\" for forkcast (scope mode): 0 of 124 request(s) released" ;;
		*pilot-clear*) echo cleared ;;
		*" submit "*) if [ -f "$ST/submit_fails" ]; then echo "submission refused" ; exit 1; fi; echo "crawl 6 (full) started for site forkcast" ;;
		*stop-site*) touch "$ST/site_stopped" ;;
		esac ;;
	"$DISP") exit 0 ;;
	esac ;;
rm) [ "$2" = "$CTL" ] && echo none >"$ST/helper" ;;
stop) [ "$2" = "$CTL" ] && echo exited >"$ST/helper" ;;
run) exit 0 ;;
compose)
	case "$*" in
	*config*) printf '  CRAWLER_CONTACT: ops@example.org\n  CRAWLER_CONTACT: ops@example.org\n  CRAWLER_CONTACT: ops@example.org\n' ;;
	*"run -d --name $CTL"*)
		# Like Docker: the name of an existing (even stopped) container is taken.
		if [ "$helper" != none ]; then echo "Conflict. The container name \"/$CTL\" is already in use" >&2; exit 1; fi
		echo running >"$ST/helper"; echo current >"$ST/helper_image" ;;
	*stop-site*) touch "$ST/site_stopped" ;;
	*"up -d"*) touch "$ST/dispatcher_running" ;;
	*"stop dispatcher"*) rm -f "$ST/dispatcher_running" ;;
	esac ;;
esac
exit 0
STUB
	cat >"$1/go" <<'STUB'
#!/usr/bin/env bash
# Stub go build: writes a fake browser worker that logs a start line.
echo "go $*" >>"$ST/calls"
out=$3
cat >"$out" <<'BIN'
#!/bin/sh
# marker: this site stops on its first 429 or 5xx response
echo "{\"msg\":\"worker started\",\"queue\":\"crawl-browser\",\"concurrency\":1,\"real_sites\":${BROWSER_REAL_SITES:-false}}"
exec sleep 600
BIN
chmod +x "$out"
STUB
	chmod +x "$1/docker" "$1/go"
}

# newcase NAME: a fresh repository copy, stubs and state; sets R, ST, E.
newcase() {
	local d=$TMP/$1
	R=$d/repo ST=$d/state E=$d/evidence
	mkdir -p "$R/scripts/siteb" "$R/scripts/sitec" "$ST"
	cp "$HERE/crawl.sh" "$R/scripts/siteb/"
	cat >"$R/scripts/sitec/pilot-watchdog.sh" <<'WD'
#!/usr/bin/env bash
echo "[x] watchdog start: budget $1 request(s), $2 crawl URL(s) at most" >>"$3"
echo "[x] env CONN=${CONN_FAILED_LIMIT:-} SEED=${SEED_FILE:-}" >>"$3"
if [ -n "${SEED_FILE:-}" ] && [ ! -f "$ST/watchdog_unbound" ]; then
	echo "[x] only the URL(s) of $SEED_FILE may be crawled (sha256 $(shasum -a 256 <"$SEED_FILE" | cut -d' ' -f1))" >>"$3"
fi
while :; do echo "x releases=0/$1" >>"$3"; sleep 0.2; done
WD
	chmod +x "$R/scripts/sitec/pilot-watchdog.sh"
	echo "CRAWLER_CONTACT=ops@example.org" >"$R/.env"
	(cd "$R" && git init -q && git add -A && git -c user.name=t -c user.email=t@example.org commit -qm init) ||
		{ echo "cannot create the test repository" >&2; exit 2; }
	mkstubs "$d/bin"
	echo none >"$ST/helper"
	echo current >"$ST/helper_image"
	echo current >"$ST/dispatcher_image"
	echo 110s >"$ST/dispatcher_fetch"
	echo "3|0|0" >"$ST/seed_check"
	echo "3|3" >"$ST/submitted"
	printf 'https://forkcast.org/calls/acdc/163/\nhttps://forkcast.org/calls/acde/218/\nhttps://forkcast.org/calls/acdt/049/\n' >"$d/seeds.txt"
	export SEEDS_FILE=$d/seeds.txt CONTINUE_BUDGET=124 CONTINUE_ALLOW_FAILED=0
	: >"$ST/calls"
	export ST
	RUN_PATH=$d/bin:$PATH
}

crawl() { # args...
	(cd "$R" && PATH=$RUN_PATH CHROME_PATH=/bin/sh AUTHORIZATION="test authorization" ROBOTS_REVIEWED=$(date -u +%F) \
		scripts/siteb/crawl.sh "$@") >"$ST/out" 2>&1
}

worker_alive() { [ -f "$E/browser-worker.pid" ] && kill -0 "$(cat "$E/browser-worker.pid")" 2>/dev/null; }
watchdog_alive() { [ -f "$E/watchdog.pid" ] && kill -0 "$(cat "$E/watchdog.pid")" 2>/dev/null; }

# all_stopped NAME: dispatcher, worker and watchdog stopped, Site B stopped.
all_stopped() {
	[ ! -f "$ST/dispatcher_running" ] || fail "$1: the dispatcher is still running"
	! worker_alive || fail "$1: the browser worker is still running"
	! watchdog_alive || fail "$1: the watchdog is still running"
	[ -f "$ST/site_stopped" ] || fail "$1: Site B was not stopped"
}

# 1. A stopped helper is removed and replaced; setup and finish succeed.
newcase stale-helper
echo exited >"$ST/helper"
crawl setup pilot "$E" || fail "stale helper: setup failed: $(tail -3 "$ST/out")"
rm_line=$(grep -n "^docker rm bgw-pilot-ctl" "$ST/calls" | head -1 | cut -d: -f1 || true)
run_line=$(grep -n "run -d --name bgw-pilot-ctl" "$ST/calls" | head -1 | cut -d: -f1 || true)
[ -n "$rm_line" ] && [ -n "$run_line" ] && [ "$rm_line" -lt "$run_line" ] || fail "stale helper: not removed before the new one started"
[ -f "$ST/dispatcher_running" ] && worker_alive && watchdog_alive || fail "stale helper: services not running after setup"
grep -q "compose up -d dispatcher" "$ST/calls" || fail "stale helper: dispatcher not started"
grep -q '"real_sites":true' "$E/browser-worker.log" || fail "stale helper: the host browser worker was not started with BROWSER_REAL_SITES=true"
! grep -q -- "--no-build" "$ST/calls" || fail "stale helper: --no-build used (Compose v2.2.1 rejects it)"
! grep -q "integer expression expected" "$ST/out" || fail "stale helper: watchdog log wait printed a shell error"
crawl finish "$E" || fail "stale helper: finish failed: $(tail -3 "$ST/out")"
all_stopped "finish"
[ "$(cat "$ST/helper")" = none ] || fail "finish: the helper was not removed"

# 2. A dispatcher on an older image: setup fails and stops everything.
newcase old-dispatcher
echo old >"$ST/dispatcher_image"
if crawl setup pilot "$E"; then fail "old dispatcher: setup succeeded"; fi
grep -q "does not run the current dispatcher image" "$ST/out" || fail "old dispatcher: wrong reason: $(tail -2 "$ST/out")"
all_stopped "old dispatcher"

# 3. A submit check fails (the watchdog died): everything is stopped.
newcase submit-check
crawl setup pilot "$E" || fail "submit check: setup failed: $(tail -3 "$ST/out")"
kill "$(cat "$E/watchdog.pid")"
if crawl submit "$E"; then fail "submit check: submit succeeded without the watchdog"; fi
grep -q "the watchdog is not running" "$ST/out" || fail "submit check: wrong reason: $(tail -2 "$ST/out")"
all_stopped "submit check"
[ ! -e "$E/crawl.id" ] || fail "submit check: a crawl was recorded"

# 4. The submission itself fails: everything is stopped.
newcase submit-fails
crawl setup pilot "$E" || fail "submit fails: setup failed: $(tail -3 "$ST/out")"
touch "$ST/submit_fails"
if crawl submit "$E"; then fail "submit fails: submit succeeded"; fi
all_stopped "submit fails"

# 5. A successful submission leaves the crawl running.
newcase submit-ok
crawl setup pilot "$E" || fail "submit ok: setup failed: $(tail -3 "$ST/out")"
crawl submit "$E" || fail "submit ok: submit failed: $(tail -3 "$ST/out")"
[ "$(cat "$E/crawl.id" 2>/dev/null)" = 6 ] || fail "submit ok: crawl ID not recorded"
[ -f "$ST/dispatcher_running" ] && worker_alive && [ ! -f "$ST/site_stopped" ] || fail "submit ok: services not left running"
crawl finish "$E" || fail "submit ok: finish failed: $(tail -3 "$ST/out")"
all_stopped "submit ok finish"

# 6. A running helper on an older image is refused before anything starts.
newcase old-helper
echo running >"$ST/helper"
echo old >"$ST/helper_image"
if crawl setup pilot "$E"; then fail "old helper: setup succeeded"; fi
grep -q "not on the current crawlctl image" "$ST/out" || fail "old helper: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d" "$ST/calls" || fail "old helper: the dispatcher was started"
[ ! -f "$E/browser-worker.pid" ] || fail "old helper: the browser worker was started"

# 7. A dispatcher without the task fetch bound (FETCH_TIMEOUT=110s): setup
# fails and stops everything.
newcase dispatcher-fetch
echo 30s >"$ST/dispatcher_fetch"
if crawl setup pilot "$E"; then fail "dispatcher fetch: setup succeeded"; fi
grep -q "does not run with FETCH_TIMEOUT=110s" "$ST/out" || fail "dispatcher fetch: wrong reason: $(tail -2 "$ST/out")"
all_stopped "dispatcher fetch"

# 8. A dirty checkout is refused before anything starts.
newcase dirty
echo change >"$R/untracked.txt"
if crawl setup pilot "$E"; then fail "dirty: setup succeeded"; fi
grep -q "uncommitted changes" "$ST/out" || fail "dirty: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d" "$ST/calls" || fail "dirty: the dispatcher was started"

# 9. A continuation submits exactly its seeds, at depth 0, with the seed
# list and the connection-failure limit given to the watchdog.
newcase continue-ok
crawl setup continue "$E" || fail "continue: setup failed: $(tail -3 "$ST/out")"
[ ! -f "$ST/dispatcher_running" ] || fail "continue: the dispatcher was started before the seed check"
worker_alive && watchdog_alive || fail "continue: worker or watchdog not running after setup"
[ "$(cut -d' ' -f4 "$E/mode")" = "$(shasum -a 256 <"$E/seeds.txt" | cut -d' ' -f1)" ] || fail "continue: seed hash not in the setup record"
grep -q "env CONN=2 SEED=.*/continue-ok/evidence/seeds.txt$" "$E/watchdog.log" || fail "continue: watchdog without the seeds or the connection limit"
grep -q "watchdog start: budget 124 request(s), 3 crawl URL(s)" "$E/watchdog.log" || fail "continue: watchdog limits"
crawl submit "$E" || fail "continue: submit failed: $(tail -3 "$ST/out")"
grep -q "app submit -max-pages 3 -max-depth 0 https://forkcast.org/calls/acdc/163/ https://forkcast.org/calls/acde/218/ https://forkcast.org/calls/acdt/049/\$" "$ST/calls" ||
	fail "continue: not submitted as exactly the seeds at depth 0: $(grep ' submit ' "$ST/calls")"
! grep -q "submit.*https://forkcast.org/calls/\$" "$ST/calls" || fail "continue: the listing was submitted"
[ "$(cat "$E/crawl.id" 2>/dev/null)" = 6 ] || fail "continue: crawl ID not recorded"
submit_line=$(grep -n "app submit " "$ST/calls" | head -1 | cut -d: -f1)
check_line=$(grep -n "submitted_urls" "$ST/calls" | head -1 | cut -d: -f1)
up_line=$(grep -n "compose up -d dispatcher" "$ST/calls" | head -1 | cut -d: -f1)
[ -n "$submit_line" ] && [ -n "$check_line" ] && [ -n "$up_line" ] && [ "$submit_line" -lt "$check_line" ] && [ "$check_line" -lt "$up_line" ] ||
	fail "continue: the dispatcher did not start after the submission and the seed check ($submit_line, $check_line, $up_line)"
[ -f "$ST/dispatcher_running" ] || fail "continue: the dispatcher was not started after the seed check"
crawl finish "$E" || fail "continue: finish failed: $(tail -3 "$ST/out")"
all_stopped "continue finish"

# 10-12. Refused before anything starts: a seed that is not a call URL, a
# seed already in another crawl or with a document, a budget over the cap.
newcase continue-bad-seed
echo "https://forkcast.org/calls/" >>"$SEEDS_FILE"
if crawl setup continue "$E"; then fail "bad seed: setup succeeded"; fi
grep -q "not a Forkcast call URL" "$ST/out" || fail "bad seed: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d" "$ST/calls" || fail "bad seed: the dispatcher was started"
newcase continue-overlap
echo "2|1|1" >"$ST/seed_check"
if crawl setup continue "$E"; then fail "overlap: setup succeeded"; fi
grep -q "seed check failed" "$ST/out" || fail "overlap: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d" "$ST/calls" || fail "overlap: the dispatcher was started"
newcase continue-budget
export CONTINUE_BUDGET=125
if crawl setup continue "$E"; then fail "budget: setup succeeded"; fi
grep -q "outside 1..124" "$ST/out" || fail "budget: wrong reason: $(tail -2 "$ST/out")"

# 13. The database changed between setup and submit: nothing is submitted
# and everything is stopped.
newcase continue-recheck
crawl setup continue "$E" || fail "recheck: setup failed: $(tail -3 "$ST/out")"
echo "3|0|1" >"$ST/seed_check"
if crawl submit "$E"; then fail "recheck: submit succeeded"; fi
! grep -q "app submit " "$ST/calls" || fail "recheck: a crawl was submitted"
all_stopped "recheck"

# 14. The submitted crawl does not hold exactly its seeds: everything stops.
newcase continue-mismatch
crawl setup continue "$E" || fail "mismatch: setup failed: $(tail -3 "$ST/out")"
echo "4|3" >"$ST/submitted"
if crawl submit "$E"; then fail "mismatch: submit succeeded"; fi
grep -q "does not hold exactly its 3 seeds" "$ST/out" || fail "mismatch: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d dispatcher" "$ST/calls" || fail "mismatch: the dispatcher was started"
all_stopped "mismatch"

# 15. The seed file changed after setup: nothing is submitted.
newcase continue-changed-seeds
crawl setup continue "$E" || fail "changed seeds: setup failed: $(tail -3 "$ST/out")"
chmod u+w "$E/seeds.txt" && sed -i.bak 's#acdt/049#acdt/048#' "$E/seeds.txt"
if crawl submit "$E"; then fail "changed seeds: submit succeeded"; fi
grep -q "differs from the one validated at setup" "$ST/out" || fail "changed seeds: wrong reason: $(tail -2 "$ST/out")"
! grep -q "app submit " "$ST/calls" || fail "changed seeds: a crawl was submitted"
all_stopped "changed seeds"

# 16. A watchdog not bound to the validated seed file: setup fails and
# stops everything, before any dispatcher.
newcase continue-unbound
touch "$ST/watchdog_unbound"
if crawl setup continue "$E"; then fail "unbound: setup succeeded"; fi
grep -q "not bound to the validated seed file" "$ST/out" || fail "unbound: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d dispatcher" "$ST/calls" || fail "unbound: the dispatcher was started"
all_stopped "unbound"

# 17. The Compose browser worker container is running (D-85): setup refuses
# before starting anything, so the host worker stays the only consumer.
newcase browser-container
touch "$ST/browser_container"
if crawl setup pilot "$E"; then fail "browser container: setup succeeded"; fi
grep -q "the Compose browser worker is running" "$ST/out" || fail "browser container: wrong reason: $(tail -2 "$ST/out")"
! grep -q "up -d dispatcher" "$ST/calls" || fail "browser container: the dispatcher was started"
! grep -q "run -d --name bgw-pilot-ctl" "$ST/calls" || fail "browser container: the helper was started"
! worker_alive || fail "browser container: the host browser worker was started"

if [ "$FAILS" -gt 0 ]; then
	echo "$FAILS failure(s)" >&2
	exit 1
fi
echo "ok: 17 cases"
