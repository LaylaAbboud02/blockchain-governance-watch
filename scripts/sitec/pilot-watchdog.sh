#!/usr/bin/env bash
# Request-budget watchdog for an authorized Site C pilot stage (incident
# corrective action, 2026-11-30; docs/compliance.md §3 and §5).
#
#   scripts/sitec/pilot-watchdog.sh BUDGET SEEDS EVIDENCE_FILE
#
# Start it BEFORE submitting the stage, in the development project, with the
# worker and dispatcher started with CRAWL_MAX_RETRY=0. It records the shared
# limiter's release counter for bitcointalk.org (bgw:rate-seq:bitcointalk.org)
# and the newest crawl ID, then about every 0.5 s checks the new crawl(s):
#
#   - limiter releases since start >= BUDGET   -> stop the site (budget used up)
#   - crawl URLs > SEEDS, or more than one new crawl -> stop the site
#   - any SERIOUS condition, at once, whatever ALLOW_FAILED says: a stored
#     response 401, 403, 407, 429, 451, 511 or 5xx, or a crawl URL error
#     naming one of them, a refused redirect, a challenge or a site stop
#                                              -> stop the site
#   - ordinary failures (other non-200 responses such as 404/410, invalid
#     documents) > ALLOW_FAILED                -> stop the site
#     (ALLOW_FAILED defaults to 0, as for the pilot stages; the full crawl
#     tolerates up to 5 explained ordinary failures, docs/compliance.md)
#   - a site stop recorded by the crawler      -> report it
#
# It stops the site through a crawlctl container started in advance, so the
# stop is written in well under the 2 s the shared limiter keeps between two
# releases; the fetcher checks the stop immediately before every release and
# again after every wait (D-51, D-62), so the request after the budget is not
# released. Residual: a request already released is not interrupted, and a
# stalled Docker or database call can delay the stop (the watchdog logs its
# own reaction time). Every check and action is appended to EVIDENCE_FILE.
# It never resumes a site, deletes data or starts a crawl.
#
# EXTRA_SERIOUS=<regex> adds crawl URL errors that stop the site at once
# (Site B: an invalid robots.txt or a resource outside the scope); empty by
# default, so Site C's behavior is unchanged.
#
# CONN_FAILED_LIMIT=<n> (n > 0) stops the site once n crawl URLs have failed
# on a connection or render error (timeouts, TLS, resets, a page not
# rendered): Site B's "second connection or render failure" rule (crawl 40,
# D-84). 0, the default, leaves it off.
#
# SEED_FILE=<file> lists, one per line, the only URLs the new crawl may
# have; any other crawl URL stops the site at once (Site B continuation,
# D-84). Each line must be a plain https URL without quotes or spaces.
#
# DRY_RUN=1 makes one check, prints the decision and exits without stopping
# anything; BASE=<n> and AFTER_CRAWL=<id> replace the recorded baseline, and
# SITE/HOST select another registered site (default bitcointalk,
# bitcointalk.org), so the logic can be checked on stored local data.
set -euo pipefail
[ $# -eq 3 ] || { echo "usage: $0 BUDGET SEEDS EVIDENCE_FILE" >&2; exit 2; }
BUDGET=$1 SEEDS=$2 OUT=$3
case $BUDGET$SEEDS in *[!0-9]*) echo "BUDGET and SEEDS must be numbers" >&2; exit 2 ;; esac
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
cd "$REPO"
SITE=${SITE:-bitcointalk}
HOST=${HOST:-bitcointalk.org}
ALLOW_FAILED=${ALLOW_FAILED:-0}
EXTRA_SERIOUS=${EXTRA_SERIOUS:-}
case $EXTRA_SERIOUS in *"'"*) echo "EXTRA_SERIOUS must not contain a quote" >&2; exit 2 ;; esac
case $ALLOW_FAILED in *[!0-9]* | "") echo "ALLOW_FAILED must be a number" >&2; exit 2 ;; esac
CONN_FAILED_LIMIT=${CONN_FAILED_LIMIT:-0}
case $CONN_FAILED_LIMIT in *[!0-9]* | "") echo "CONN_FAILED_LIMIT must be a number" >&2; exit 2 ;; esac
CONN_ERRORS='timeout|tls|handshake|connection|reset|eof|dial tcp|not ready|not rendered|rendering'
# SEEDS_SQL: the seed file as an SQL array; 'NULL' (no check) without one.
SEEDS_SQL=NULL
if [ -n "${SEED_FILE:-}" ]; then
	[ -s "$SEED_FILE" ] || { echo "SEED_FILE $SEED_FILE is missing or empty" >&2; exit 2; }
	SEEDS_SQL=""
	SEED_URL='^https://[A-Za-z0-9.-]+/[A-Za-z0-9/_.~?=&%-]*$' # no quotes, spaces or backslashes
	while IFS= read -r u; do
		[[ $u =~ $SEED_URL ]] || { echo "SEED_FILE: not a plain URL: $u" >&2; exit 2; }
		SEEDS_SQL="$SEEDS_SQL${SEEDS_SQL:+,}'$u'"
	done <"$SEED_FILE"
	SEEDS_SQL="ARRAY[$SEEDS_SQL]::text[]"
fi
PG=${WATCHDOG_PG:-blockchain-governance-watch-postgres-1}
RD=${WATCHDOG_RD:-blockchain-governance-watch-redis-1}
CTL=bgw-pilot-ctl
umask 077

now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
log() { echo "[$(date -u +%FT%TZ)] $*" | tee -a "$OUT"; }
sql() { docker exec "$PG" sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atqc "$1"' _ "$1"; }
seq_now() { local v; v=$(docker exec "$RD" redis-cli GET "bgw:rate-seq:$HOST") || return 1; echo "${v:-0}"; }

stop_site() { # reason
	local t0 t1
	t0=$(now)
	if [ "${DRY_RUN:-}" = 1 ]; then
		log "DRY RUN: would stop the site: $1"
		return
	fi
	docker exec "$CTL" /usr/local/bin/app stop-site -reason "pilot watchdog: $1" "$SITE" >>"$OUT" 2>&1 ||
		log "ERROR: stop-site via $CTL failed; stop the site by hand NOW"
	t1=$(now)
	log "SITE STOPPED by watchdog ($1); stop took $(echo "$t1 - $t0" | bc) s"
}

if [ "${DRY_RUN:-}" != 1 ]; then
	# A crawlctl container kept running so that a stop takes one docker exec.
	if ! docker ps --format '{{.Names}}' | grep -qx "$CTL"; then
		docker compose --profile tools run -d --name "$CTL" --entrypoint sleep crawlctl 7200 >/dev/null
	fi
fi

BASE=${BASE:-$(seq_now)}
AFTER=${AFTER_CRAWL:-$(sql "SELECT coalesce(max(id), 0) FROM crawls")}
log "watchdog start: budget $BUDGET request(s), $SEEDS crawl URL(s) at most, $ALLOW_FAILED failure(s) allowed, limiter counter base $BASE, crawls after $AFTER"
[ "$CONN_FAILED_LIMIT" = 0 ] || log "stops at $CONN_FAILED_LIMIT connection or render failure(s)"
[ "$SEEDS_SQL" = NULL ] || log "only the $(wc -l <"$SEED_FILE" | tr -d ' ') URL(s) of $SEED_FILE may be crawled (sha256 $(shasum -a 256 <"$SEED_FILE" | cut -d' ' -f1))"

while :; do
	t=$(now)
	s=$(seq_now) || { stop_site "cannot read the limiter counter"; break; }
	delta=$((s - BASE))
	row=$(sql "SELECT count(DISTINCT c.id) || '|' || count(cu.id) || '|' ||
		count(cu.id) FILTER (WHERE cu.state = 'failed') || '|' ||
		count(cu.id) FILTER (WHERE cu.state IN ('pending', 'queued')) || '|' ||
		(SELECT count(*) FROM fetches f JOIN crawl_urls x ON x.id = f.crawl_url_id JOIN crawls y ON y.id = x.crawl_id
		 WHERE y.id > $AFTER AND y.site = '$SITE' AND f.status_code <> 200) || '|' ||
		(SELECT count(*) FROM site_stops WHERE site = '$SITE' AND cleared_at IS NULL) || '|' ||
		(SELECT count(*) FROM fetches f JOIN crawl_urls x ON x.id = f.crawl_url_id JOIN crawls y ON y.id = x.crawl_id
		 WHERE y.id > $AFTER AND y.site = '$SITE' AND (f.status_code IN (401, 403, 407, 429, 451, 511) OR f.status_code >= 500)) +
		(SELECT count(*) FROM crawl_urls x JOIN crawls y ON y.id = x.crawl_id
		 WHERE y.id > $AFTER AND y.site = '$SITE' AND x.last_error ~* '(redirect not allowed|redirects are refused|challenge|captcha|site stopped|HTTP (401|403|407|429|451|511|5[0-9][0-9])${EXTRA_SERIOUS:+|$EXTRA_SERIOUS})') || '|' ||
		count(cu.id) FILTER (WHERE cu.state = 'failed' AND cu.last_error ~* '($CONN_ERRORS)') || '|' ||
		coalesce(count(cu.id) FILTER (WHERE NOT (cu.url = ANY($SEEDS_SQL))), 0)
		FROM crawls c LEFT JOIN crawl_urls cu ON cu.crawl_id = c.id WHERE c.id > $AFTER AND c.site = '$SITE'") ||
		{ stop_site "cannot read the database"; break; }
	IFS='|' read -r crawls urls failed open non200 stops serious connfailed unseeded <<<"$row"
	[ "$SEEDS_SQL" = NULL ] && unseeded=0
	echo "$(date -u +%T) releases=$delta/$BUDGET crawls=$crawls urls=$urls/$SEEDS open=$open failed=$failed non200=$non200 serious=$serious connfailed=$connfailed unseeded=$unseeded stops=$stops" >>"$OUT"
	if [ "$stops" != 0 ]; then
		log "site is stopped (by the crawler or a person): releases=$delta urls=$urls failed=$failed non200=$non200"
		break
	fi
	reason=""
	[ "$delta" -ge "$BUDGET" ] && reason="$reason; request budget reached ($delta of $BUDGET releases)"
	[ "$crawls" -gt 1 ] && reason="$reason; more than one new crawl ($crawls)"
	[ "$urls" -gt "$SEEDS" ] && reason="$reason; crawl URLs beyond the seeds ($urls > $SEEDS)"
	[ "$serious" -gt 0 ] && reason="$reason; SERIOUS: access restriction, throttling, server error, refused redirect or challenge ($serious)"
	[ "$non200" -gt "$ALLOW_FAILED" ] && reason="$reason; ordinary non-200 responses ($non200 > $ALLOW_FAILED)"
	[ "$failed" -gt "$ALLOW_FAILED" ] && reason="$reason; failed crawl URLs ($failed > $ALLOW_FAILED)"
	[ "$CONN_FAILED_LIMIT" -gt 0 ] && [ "$connfailed" -ge "$CONN_FAILED_LIMIT" ] &&
		reason="$reason; repeated connection or render failures ($connfailed >= $CONN_FAILED_LIMIT)"
	[ "$unseeded" -gt 0 ] && reason="$reason; SERIOUS: crawl URLs outside the seed list ($unseeded)"
	reason=${reason#; }
	if [ -n "$reason" ]; then
		stop_site "$reason"
		log "final: releases=$delta urls=$urls open=$open failed=$failed non200=$non200 (reacted $(echo "$(now) - $t" | bc) s after the check began)"
		break
	fi
	[ "${DRY_RUN:-}" = 1 ] && { log "DRY RUN: no stop condition"; break; }
	sleep 0.4
done
