#!/usr/bin/env bash
# Tests the documented one-command start (D-104) on a NEW, disposable
# Compose project, from the checkout this script is in:
#
#   BGW_DATA_ENV=release docker compose -p PROJECT up -d --build
#
#   scripts/compose/release-start_test.sh [PROJECT]   # default bgw-release-check
#
# Part 1, fresh start, nothing configured (no .env read, no accounts):
#   every default service runs, migrations reach the latest schema, both
#   volumes are marked "release", the AI provider is the offline mock,
#   GET /health answers 200 and every other route 503 (fail closed).
# Part 2, authenticated use, separately: the API is restarted with accounts
#   generated for this run only (random, kept in a private temporary file,
#   never printed); 401 without or with wrong credentials, 403 for a viewer
#   on an admin route; a practice crawl of the local fixture server; search;
#   a question answered by the mock provider; an indexing dry run.
# Only local containers are contacted; part 2 never recreates PostgreSQL or
# Redis (--no-deps). It refuses a project that already has
# containers or volumes, and it never removes anything: it prints the
# cleanup command, which needs its own approval. SKIP_BUILD=1 omits --build
# (images built beforehand, one at a time, on a small Docker VM).
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
P=${1:-bgw-release-check}
case $P in bgw-release*) ;; *)
	echo "ERROR: the project name must start with bgw-release" >&2
	exit 1
	;;
esac
API_PORT=${API_PORT:-8080}
WEB_PORT=${WEB_PORT:-8081}
API=http://127.0.0.1:$API_PORT
fails=0
fail() {
	echo "FAIL $1"
	fails=$((fails + 1))
}
die() {
	echo "ERROR: $*" >&2
	exit 1
}
ok() { echo "ok   $1"; }

[ -z "$(docker ps -aq --filter "label=com.docker.compose.project=$P")" ] || die "project $P already has containers"
[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$P")" ] || die "project $P already has volumes"

# No developer settings: an empty env file and no inherited Compose or app variables.
unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES BGW_DATA_ENV POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB \
	API_ADMIN_USER API_ADMIN_PASSWORD API_VIEWER_USER API_VIEWER_PASSWORD AI_PROVIDER AI_EXTERNAL_CALLS OPENROUTER_API_KEY CRAWLER_CONTACT
export API_PORT WEB_PORT
dc() { (cd "$REPO" && BGW_DATA_ENV=release docker compose -p "$P" --env-file /dev/null -f docker-compose.yml "$@"); }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

# ---- Part 1: fresh start -------------------------------------------------
build=--build
[ "${SKIP_BUILD:-}" = 1 ] && build=
echo "starting: BGW_DATA_ENV=release docker compose -p $P up -d $build"
dc up -d $build >/dev/null || die "the one-command start failed"
waited=0
until [ "$(code "$API/health")" = 200 ] && [ "$(code "http://127.0.0.1:$WEB_PORT/healthz")" = 200 ]; do
	sleep 2
	waited=$((waited + 2))
	[ $waited -lt 300 ] || die "API or web not healthy after 300 s"
done
ok "API and web healthy after ${waited}s"

running=$(dc ps --services --filter status=running | sort | tr '\n' ' ')
for s in ai-worker api browser-worker dispatcher postgres redis web worker; do
	grep -qw "$s" <<<"$running" || fail "service $s not running (running: $running)"
done
ok "default services running: $running"
[ "$(docker inspect -f '{{.State.ExitCode}}' "$P-migrate-1")" = 0 ] && ok "migrate exited 0" || fail "migrate exit code"
latest=$(ls "$REPO/internal/migrations" | sed -n 's/^0*\([0-9][0-9]*\)_.*\.sql$/\1/p' | sort -n | tail -1)
schema=$(dc exec -T postgres psql -U bgw -d bgw -Atqc "SELECT max(version_id) FROM goose_db_version WHERE is_applied")
[ "$schema" = "$latest" ] && ok "schema at the latest migration ($schema)" || fail "schema $schema, want $latest"
[ "$(dc exec -T postgres psql -U bgw -d bgw -Atqc "SELECT count(*) FROM pg_extension WHERE extname = 'vector'")" = 1 ] &&
	ok "pgvector extension installed" || fail "pgvector extension missing"
[ "$(dc exec -T postgres cat /var/lib/postgresql/data/bgw-data-env | tr -d '\r')" = release ] && ok "PostgreSQL volume marked release" || fail "PostgreSQL marker"
[ "$(dc exec -T redis cat /data/bgw-data-env | tr -d '\r')" = release ] && ok "Redis volume marked release" || fail "Redis marker"
dc config --format json | jq -e '.services["ai-worker"].environment | .AI_PROVIDER == "mock" and .AI_EXTERNAL_CALLS == "" and .OPENROUTER_API_KEY == ""' >/dev/null &&
	ok "AI provider: offline mock, no external calls, no key" || fail "AI provider settings"
[ "$(code "$API/sites")" = 503 ] && [ "$(code -u x:y "$API/sites")" = 503 ] && [ "$(code -X POST "$API/ask")" = 503 ] &&
	ok "no accounts configured: protected routes answer 503 (fail closed)" || fail "protected routes without accounts"
[ "$(code "http://127.0.0.1:$WEB_PORT/login")" = 200 ] && ok "web login page served" || fail "web login page"

# ---- Part 2: authenticated use (accounts for this run only) --------------
SECRETS=$(mktemp -d)
trap 'rm -rf -- "${SECRETS:?}"' EXIT
chmod 700 "$SECRETS"
rnd() { od -An -N18 -tx1 /dev/urandom | tr -d ' \n'; }
export API_ADMIN_USER=admin-check API_ADMIN_PASSWORD API_VIEWER_USER=viewer-check API_VIEWER_PASSWORD
API_ADMIN_PASSWORD=$(rnd)
API_VIEWER_PASSWORD=$(rnd)
printf 'user = "%s:%s"\n' "$API_ADMIN_USER" "$API_ADMIN_PASSWORD" >"$SECRETS/admin"
printf 'user = "%s:%s"\n' "$API_VIEWER_USER" "$API_VIEWER_PASSWORD" >"$SECRETS/viewer"
as() { local who=$1; shift; curl -sS -K "$SECRETS/$who" "$@"; }
dc up -d --no-deps api >/dev/null || die "restarting the API with accounts failed"
waited=0
until [ "$(code "$API/health")" = 200 ]; do
	sleep 1
	waited=$((waited + 1))
	[ $waited -lt 60 ] || die "API not healthy after restart"
done
[ "$(code "$API/sites")" = 401 ] && ok "no credentials: 401" || fail "no credentials"
[ "$(code -u "$API_VIEWER_USER:wrong-password" "$API/sites")" = 401 ] && ok "wrong password: 401" || fail "wrong password"
[ "$(as viewer -o /dev/null -w '%{http_code}' "$API/sites")" = 200 ] && ok "viewer: GET /sites 200" || fail "viewer GET /sites"
[ "$(as viewer -o /dev/null -w '%{http_code}' "$API/dlq")" = 403 ] && ok "viewer: GET /dlq 403 (admin only)" || fail "viewer GET /dlq"
[ "$(as admin -o /dev/null -w '%{http_code}' "$API/dlq")" = 200 ] && ok "admin: GET /dlq 200" || fail "admin GET /dlq"

dc --profile demo up -d --no-deps fixture-server >/dev/null || die "starting fixture-server failed"
for _ in $(seq 60); do dc exec -T fixture-server wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null && break; sleep 1; done
out=$(dc --profile tools run --rm --no-deps crawlctl submit http://fixture-server:8080/) || die "practice crawl submit failed: $out"
crawl=$(sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p' <<<"$out")
[ -n "$crawl" ] || die "no crawl ID in: $out"
for _ in $(seq 180); do
	[ "$(dc exec -T postgres psql -U bgw -d bgw -Atqc "SELECT status FROM crawls WHERE id = $crawl")" = finished ] && break
	sleep 1
done
docs=$(dc exec -T postgres psql -U bgw -d bgw -Atqc "SELECT count(DISTINCT page_id) FROM document_versions")
[ "${docs:-0}" -gt 0 ] && ok "practice crawl $crawl finished: $docs documents" || fail "practice crawl: $docs documents"
hits=$(as viewer "$API/search?q=bitcoin" | jq -r '.total // (.items | length) // 0' 2>/dev/null || echo 0)
[ "${hits:-0}" -gt 0 ] && ok "full-text search: $hits hits" || fail "full-text search returned no hits"
ask=$(as viewer -X POST -H 'Content-Type: application/json' -d '{"question":"What does BIP 9 define?","mode":"rag"}' "$API/ask?wait=30")
state=$(jq -r '.status // empty' <<<"$ask" 2>/dev/null || true)
[ "$state" = succeeded ] && ok "POST /ask answered by the mock provider (state $state)" || fail "POST /ask: $(head -c 300 <<<"$ask")"
dc --profile tools run --rm --no-deps aictl index >/dev/null 2>&1 && ok "aictl index dry run" || fail "aictl index dry run"

echo "Project $P (containers and volumes) is left in place; stop it with: BGW_DATA_ENV=release docker compose -p $P stop"
echo "Removing its volumes needs its own approval: BGW_DATA_ENV=release docker compose -p $P down -v"
[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
