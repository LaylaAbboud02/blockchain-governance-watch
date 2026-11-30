# Shared helpers of the local demonstrations (scripts/demo). Sourced, not run.
#
# Everything runs in the disposable Compose project $DEMO_PROJECT (default
# bgw-m8): its own containers, network and volumes, host ports 18080/18081,
# never the development project. Evidence goes to $EVIDENCE_DIR, outside the
# repository. Only local containers are contacted.

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
. "$REPO/scripts/lib/safety.sh"
PROJECT=${DEMO_PROJECT:-bgw-m8}
require_disposable_project "$PROJECT"
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to a directory outside the repository}"
mkdir -p "$EVIDENCE_DIR"
EVIDENCE_DIR=$(cd "$EVIDENCE_DIR" && pwd)
case $EVIDENCE_DIR/ in
"$REPO"/*)
	echo "EVIDENCE_DIR must be outside the repository" >&2
	exit 2
	;;
esac

# A private copy of demo.env with random, throwaway API accounts for the
# isolated project (mode 600, outside the repository, never committed).
ENV_FILE=$EVIDENCE_DIR/.demo.env
if [ ! -s "$ENV_FILE" ]; then
	umask 077
	{
		cat "$HERE/demo.env"
		echo "API_ADMIN_USER=demo-admin"
		echo "API_ADMIN_PASSWORD=$(openssl rand -hex 16)"
		echo "API_VIEWER_USER=demo-viewer"
		echo "API_VIEWER_PASSWORD=$(openssl rand -hex 16)"
	} >"$ENV_FILE"
	umask 022
fi
envval() { grep "^$1=" "$ENV_FILE" | tail -1 | cut -d= -f2-; }
API=http://127.0.0.1:$(envval API_PORT)
WEB=http://127.0.0.1:$(envval WEB_PORT)

dc() { docker compose -p "$PROJECT" --env-file "$ENV_FILE" -f "$REPO/docker-compose.yml" --profile demo --profile bench --profile tools "$@"; }
sql() { dc exec -T postgres psql -U bgw -d bgw -Atqc "$1"; }
rcli() { dc exec -T redis redis-cli "$@" | tr -d '\r'; }
now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
stamp() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# log prints a line and appends it to the transcript.
TRANSCRIPT=${TRANSCRIPT:-$EVIDENCE_DIR/transcript.txt}
log() { echo "[$(stamp)] $*" | tee -a "$TRANSCRIPT"; }
fail() {
	log "FAIL: $*"
	exit 1
}
check() { # description, then a command that must succeed
	local what=$1
	shift
	if "$@"; then log "PASS: $what"; else fail "$what"; fi
}

# api ROLE METHOD PATH [CURL ARGS...]: an authenticated API call. The
# account is passed to curl on stdin, not on the command line.
api() {
	local role=$1 method=$2 path=$3 user pass
	shift 3
	if [ "$role" = admin ]; then
		user=$(envval API_ADMIN_USER) pass=$(envval API_ADMIN_PASSWORD)
	else
		user=$(envval API_VIEWER_USER) pass=$(envval API_VIEWER_PASSWORD)
	fi
	printf 'user = "%s:%s"\n' "$user" "$pass" | curl -sS -K - -X "$method" "$@" "$API$path"
}

# build_images builds each image once, one at a time (parallel Go builds
# exceed a 2 GB Docker VM); unchanged images come from the build cache.
build_images() {
	local s
	for s in migrate api web dispatcher worker crawlctl fixture-server bench-server; do
		dc build "$s" >/dev/null || fail "building $s failed"
	done
}

# reset_project removes the isolated project's containers and volumes.
reset_project() {
	log "resetting project $PROJECT (its containers and volumes only)"
	safe_down "$PROJECT" dc
}

# start_stack WORKERS: the full stack plus the local test servers.
start_stack() {
	dc up -d --scale worker="$1" postgres redis migrate api web dispatcher worker fixture-server bench-server >/dev/null ||
		fail "starting the stack failed"
	local waited=0
	until [ "$(dc logs --no-color worker 2>/dev/null | grep -c 'worker started')" -ge "$1" ] &&
		curl -fsS "$API/health" >/dev/null 2>&1 && curl -fsS "$WEB/healthz" >/dev/null 2>&1 &&
		dc exec -T fixture-server wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null &&
		dc exec -T bench-server wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; do
		sleep 1
		waited=$((waited + 1))
		[ $waited -lt 180 ] || fail "stack did not start"
	done
	sleep 3
	log "stack up: $(dc ps --services --filter status=running | tr '\n' ' ')"
}

# submit [crawlctl submit flags] URL: prints the crawl ID.
submit() {
	local out id
	out=$(dc run --rm crawlctl submit "$@") || fail "crawlctl submit $* failed: $out"
	echo "$out" >>"$TRANSCRIPT"
	id=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
	[ -n "$id" ] || fail "no crawl ID in: $out"
	echo "$id"
}

# wait_crawl ID [SECONDS]: until the crawl is finished.
wait_crawl() {
	local waited=0 limit=${2:-300}
	until [ "$(sql "SELECT status FROM crawls WHERE id = $1")" = finished ]; do
		sleep 1
		waited=$((waited + 1))
		[ $waited -lt "$limit" ] || fail "crawl $1 not finished after ${limit}s"
	done
}

# url_id CRAWL: the crawl's only (seed) crawl URL ID.
url_id() { sql "SELECT min(id) FROM crawl_urls WHERE crawl_id = $1"; }

# save_logs NAME: the services' logs for the evidence.
save_logs() {
	local s
	mkdir -p "$EVIDENCE_DIR/logs"
	for s in worker dispatcher fixture-server bench-server api; do
		dc logs --no-color --timestamps "$s" >"$EVIDENCE_DIR/logs/$1-$s.log" 2>&1 || true
	done
}

# integrity: no lost jobs and no duplicates anywhere in the project's data.
integrity() {
	check "no crawl URL left pending or queued (no lost jobs)" \
		test "$(sql "SELECT count(*) FROM crawl_urls WHERE state IN ('pending','queued')")" = 0
	check "every crawl finished" test "$(sql "SELECT count(*) FROM crawls WHERE status <> 'finished'")" = 0
	check "no crawl URL completed by two successful fetches" \
		test "$(sql "SELECT count(*) FROM (SELECT crawl_url_id FROM fetches WHERE status_code IN (200, 304) GROUP BY 1 HAVING count(*) > 1) x")" = 0
	check "no two consecutive versions of a page with the same content (no duplicate versions)" \
		test "$(sql "SELECT count(*) FROM document_versions a JOIN document_versions b ON b.page_id = a.page_id AND b.version = a.version + 1 WHERE a.content_hash = b.content_hash")" = 0
	check "no duplicate pages" test "$(sql "SELECT count(*) - count(DISTINCT url) FROM pages")" = 0
}
