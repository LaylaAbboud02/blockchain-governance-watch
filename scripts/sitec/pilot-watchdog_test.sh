#!/usr/bin/env bash
# Regression test of the watchdog's failure classification (D-78): ordinary
# failures (404/410, invalid documents) are tolerated up to ALLOW_FAILED;
# access restrictions, throttling, server errors, refused redirects and
# challenges stop the site at once. Runs against throwaway PostgreSQL and
# Redis containers on their own network (label bgw.disposable=wd-test),
# migrated with the current migrate image, with fabricated rows; never the
# development database. DRY_RUN: nothing is stopped.
#
#   scripts/sitec/pilot-watchdog_test.sh
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
LABEL=bgw.disposable=wd-test
NET=bgw-wd-test-net
PG=bgw-wd-pg
RD=bgw-wd-redis
OUT=$(mktemp -d)
failures=0

cleanup() {
	local c
	for c in $(docker ps -aq --filter "label=$LABEL"); do docker rm -f "$c" >/dev/null; done
	docker network ls -q --filter "label=$LABEL" | while read -r n; do docker network rm "$n" >/dev/null; done
	rm -rf "$OUT"
}
trap cleanup EXIT
cleanup >/dev/null 2>&1
OUT=$(mktemp -d)

docker network create --label "$LABEL" "$NET" >/dev/null
docker run -d --name "$PG" --label "$LABEL" --network "$NET" -e POSTGRES_USER=bgw -e POSTGRES_PASSWORD=wd_test_only -e POSTGRES_DB=bgw postgres:17-alpine >/dev/null
docker run -d --name "$RD" --label "$LABEL" --network "$NET" redis:7-alpine >/dev/null
until docker exec "$PG" pg_isready -U bgw -d bgw >/dev/null 2>&1; do sleep 1; done
sleep 2
docker run --rm --network "$NET" -e "DATABASE_URL=postgres://bgw:wd_test_only@$PG:5432/bgw?sslmode=disable" blockchain-governance-watch_migrate >/dev/null 2>&1 ||
	{ echo "migration of the throwaway database failed"; exit 1; }
sql() { docker exec "$PG" psql -U bgw -d bgw -Atqc "$1" >/dev/null; }

# scenario NAME EXPECT ROWS...: fresh crawl 1 of bitcointalk with one URL per
# row "status|error" (status 0 = no fetch stored); EXPECT is "stop" or "ok".
scenario() {
	local name=$1 expect=$2 i=0 row status err
	shift 2
	sql "TRUNCATE crawls, crawl_urls, pages, fetches, document_versions, page_links, site_stops RESTART IDENTITY CASCADE"
	sql "INSERT INTO crawls (site, status, mode, max_pages, max_depth) VALUES ('bitcointalk', 'running', 'full', 600, 1)"
	for row in "$@"; do
		i=$((i + 1))
		status=${row%%|*}
		err=${row#*|}
		sql "INSERT INTO crawl_urls (crawl_id, url, state, last_error) VALUES (1, 'https://bitcointalk.org/index.php?topic=$i.0', '$([ -n "$err" ] && echo failed || echo done)', NULLIF('$err', ''))"
		sql "INSERT INTO pages (site, url) VALUES ('bitcointalk', 'https://bitcointalk.org/index.php?topic=$i.0')"
		[ "$status" = 0 ] || sql "INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body) VALUES ($i, $i, $status, now(), '')"
	done
	local log=$OUT/$name.log
	WATCHDOG_PG=$PG WATCHDOG_RD=$RD DRY_RUN=1 BASE=0 AFTER_CRAWL=0 ALLOW_FAILED=5 \
		CONN_FAILED_LIMIT=${CONN:-0} SEED_FILE=${SEEDF:-} "$HERE/pilot-watchdog.sh" 601 600 "$log" >/dev/null 2>&1
	local got=ok
	grep -q 'DRY RUN: would stop' "$log" && got=stop
	if [ "$got" = "$expect" ]; then
		echo "PASS: $name ($got)"
	else
		echo "FAIL: $name: got $got, want $expect"; grep 'DRY RUN' "$log"
		failures=$((failures + 1))
	fi
}

scenario "200s only" ok "200|" "200|" "200|"
scenario "five ordinary failures (404, 410, invalid documents)" ok "404|HTTP 404" "410|HTTP 410" "200|invalid document: x" "200|invalid document: y" "404|HTTP 404"
scenario "six ordinary failures" stop "404|HTTP 404" "410|HTTP 410" "200|invalid document: x" "200|invalid document: y" "404|HTTP 404" "404|HTTP 404"
for s in 401 403 407 429 451 511 500 502 503 520; do
	scenario "one HTTP $s response" stop "200|" "$s|HTTP $s"
done
scenario "a refused redirect (no response stored)" stop "200|" "0|fetch https://bitcointalk.org/index.php?topic=2.0: refused: redirect not allowed: redirects are refused for pilot-only site"
scenario "a challenge" stop "200|" "0|site stopped: bot challenge in the page"
scenario "a timeout (ordinary, tolerated)" ok "200|" "0|gave up after 1 attempts: timeout"

# Site B continuation rules (D-84): the second connection or render
# failure stops the site; so does any crawl URL outside the seed list.
CONN=2 scenario "one connection failure (limit 2)" ok "200|" "0|gave up after 1 attempts: fetch x: timeout: dial tcp 1.2.3.4:443: i/o timeout"
CONN=2 scenario "second connection or render failure (limit 2)" stop "200|" "0|gave up after 1 attempts: fetch x: timeout: dial tcp 1.2.3.4:443: i/o timeout" \
	"0|gave up after 1 attempts: page not rendered in time (3m0s; waiting for \"#c\")"
CONN=2 scenario "connection limit ignores ordinary failures" ok "404|HTTP 404" "200|invalid document: x" "0|gave up after 1 attempts: tls: handshake timeout"
SEEDF=$OUT/seeds-all.txt
printf 'https://bitcointalk.org/index.php?topic=%s.0\n' 1 2 >"$OUT/seeds-short.txt"
printf 'https://bitcointalk.org/index.php?topic=%s.0\n' 1 2 3 >"$SEEDF"
scenario "only seeded URLs" ok "200|" "200|" "200|"
SEEDF=$OUT/seeds-short.txt scenario "a URL outside the seed list" stop "200|" "200|" "200|"
SEEDF=""

[ $failures -eq 0 ] && echo "all watchdog classification checks passed" || { echo "$failures failure(s)"; exit 1; }
