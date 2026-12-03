#!/usr/bin/env bash
# Autoscaling demonstration (BONUS-1, D-87): the host-side autoscaler
# (cmd/autoscaler) scales the HTTP worker containers of the isolated Compose
# project bgw-m8 up and back down while one full crawl of the local
# benchmark site (900 slow synthetic pages, scripts/demo/autoscale.env) runs.
#
#   EVIDENCE_DIR=../bgw-m10-evidence/autoscaling scripts/demo/autoscale.sh
#
# It
#   1. starts postgres, redis, migrate, api, dispatcher, bench-server and ONE
#      worker container from the EXISTING images: it stops before starting
#      anything if Compose cannot list the images, lists none, or one is
#      missing (Compose would build it; "--no-build" is rejected by
#      Compose v2.2.1) and fails if any image ID changed by the end of the
#      run; then it checks that a second autoscaler for the
#      same project is refused;
#   2. runs the autoscaler (one JSON line per poll: pending/active tasks,
#      actual/demanded/target workers, decision) and samples the crawl's
#      PostgreSQL progress every 2 s;
#   3. submits one full crawl of http://bench-server:8080/, waits until it
#      is finished and the autoscaler has scaled back down to one worker;
#   4. checks the crawl: every URL done, the expected documents, no
#      failure, duplicate fetch, duplicate server request, lost job or DLQ
#      entry, and that every removed worker stopped gracefully;
#   5. stops the project's containers ("docker compose down", WITHOUT -v:
#      no volume is removed) and checks the development project is unchanged.
#
# Only local containers are contacted. Evidence goes to EVIDENCE_DIR, outside
# the repository.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
. "$REPO/scripts/lib/safety.sh"
PROJECT=bgw-m8
require_disposable_project "$PROJECT"
ENV_FILE=$HERE/autoscale.env
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to a directory outside the repository}"
mkdir -p "$EVIDENCE_DIR"
OUT=$(cd "$EVIDENCE_DIR" && pwd)
case $OUT/ in "$REPO"/*) die "EVIDENCE_DIR must be outside the repository" ;; esac
[ -z "$(ls -A "$OUT")" ] || die "EVIDENCE_DIR $OUT must be new or empty"

EXPECTED_DOCS=$(grep '^BENCH_PAGES=' "$ENV_FILE" | cut -d= -f2)
API_PORT=$(grep '^API_PORT=' "$ENV_FILE" | cut -d= -f2)
SEED=http://bench-server:8080/

dc() { docker compose -p "$PROJECT" --env-file "$ENV_FILE" -f "$REPO/docker-compose.yml" --profile bench --profile tools "$@"; }
sql() { dc exec -T postgres psql -U bgw -d bgw -Atqc "$1"; }
rcli() { dc exec -T redis redis-cli "$@" | tr -d '\r'; }
stamp() { perl -MTime::HiRes=time -MPOSIX=strftime -e '$t = time; printf "%s.%03dZ\n", strftime("%Y-%m-%dT%H:%M:%S", gmtime $t), ($t - int $t) * 1000'; }
TRANSCRIPT=$OUT/transcript.txt
log() { echo "[$(stamp)] $*" | tee -a "$TRANSCRIPT"; }
fail() {
	log "FAIL: $*"
	exit 1
}
pass() { log "PASS: $*"; }

workers() { docker ps -q --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=worker" --filter status=running | wc -l | tr -d ' '; }

PIDS=()
cleanup() {
	local p
	for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
	wait 2>/dev/null || true
	log "stopping project $PROJECT (docker compose down, volumes kept)"
	dc down >/dev/null 2>&1 || log "WARNING: docker compose down failed; stop $PROJECT by hand"
}

[ -z "$(docker ps -q --filter "label=com.docker.compose.project=$PROJECT")" ] ||
	die "project $PROJECT already has running containers; stop them first"
before=$(dev_fingerprint)
log "autoscaling demonstration, project $PROJECT, $EXPECTED_DOCS pages, evidence in $OUT"
log "source commit $(git -C "$REPO" rev-parse HEAD)"
grep -v PASSWORD "$ENV_FILE" | grep -v '^#' >"$OUT/settings.env"

# The autoscaler runs on the host: one small static binary, no image.
(cd "$REPO" && go build -o "$OUT/autoscaler" ./cmd/autoscaler) || fail "building the autoscaler failed"

# Never build: every image Compose would use for these services (and the
# crawlctl tool) must already exist; their IDs must not change.
SERVICES="postgres redis migrate api dispatcher bench-server worker crawlctl"
# Fails (status 1, reason on stderr) if Compose cannot list the images or
# lists none; prints "IMAGE ID" or "MISSING IMAGE" per image otherwise.
image_ids() {
	local listed images image id
	listed=$(dc config --images $SERVICES) || {
		echo "docker compose config --images failed" >&2
		return 1
	}
	images=$(printf '%s\n' "$listed" | awk 'NF' | sort -u)
	[ -n "$images" ] || {
		echo "docker compose config --images listed no image" >&2
		return 1
	}
	for image in $images; do
		id=$(docker image inspect -f '{{.Id}}' "$image" 2>/dev/null) || {
			echo "MISSING $image"
			continue
		}
		echo "$image $id"
	done
}
images_before=$(image_ids 2>>"$TRANSCRIPT") || fail "listing the Compose images failed (see transcript); refusing to start anything"
echo "$images_before" >"$OUT/images-before.txt"
! echo "$images_before" | grep -q '^MISSING' ||
	fail "image(s) missing, refusing to build: $(echo "$images_before" | grep '^MISSING' | tr '\n' ' ')"
log "all $(echo "$images_before" | wc -l | tr -d ' ') images present (preflight check); nothing to build"

trap cleanup EXIT
dc up -d --scale worker=1 postgres redis migrate api dispatcher bench-server worker >/dev/null 2>"$OUT/compose-up.log" ||
	fail "starting the services failed (see compose-up.log)"
waited=0
until curl -fsS "http://127.0.0.1:$API_PORT/health" >/dev/null 2>&1 &&
	[ "$(dc logs --no-color worker 2>/dev/null | grep -c 'worker started')" -ge 1 ] &&
	dc exec -T bench-server wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; do
	sleep 1
	waited=$((waited + 1))
	[ $waited -lt 120 ] || fail "services did not start"
done
sleep 3 # first Asynq heartbeat
log "services up: $(dc ps --services --filter status=running | tr '\n' ' '); worker containers: $(workers)"
docker ps --filter "label=com.docker.compose.project=$PROJECT" --format '{{.Names}} {{.Image}}' |
	while read -r name image; do echo "$name $image $(docker image inspect -f '{{.Id}} {{.Created}}' "$image")"; done >"$OUT/images.txt"

# Follow every worker container's log from its start: containers removed by
# a scale-down take their logs with them.
follow_logs() {
	local seen=" " id name
	while :; do
		for id in $(docker ps -q --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=worker"); do
			case $seen in *" $id "*) continue ;; esac
			seen="$seen$id "
			name=$(docker inspect -f '{{.Name}}' "$id" | tr -d /)
			docker logs -f -t "$id" >>"$OUT/worker-$name.log" 2>&1 &
		done
		sleep 1
	done
}
follow_logs &
PIDS+=($!)

AS_ENV=(AUTOSCALE_MIN_WORKERS=1 AUTOSCALE_MAX_WORKERS=4 AUTOSCALE_TASKS_PER_WORKER=25 AUTOSCALE_INTERVAL=2s
	AUTOSCALE_SCALE_UP_COOLDOWN=10s AUTOSCALE_IDLE_BEFORE_SCALE_DOWN=30s)
(cd "$REPO" && exec env "${AS_ENV[@]}" "$OUT/autoscaler" -project "$PROJECT" -env-file "$ENV_FILE" -f "$REPO/docker-compose.yml") \
	>"$OUT/autoscaler.jsonl" 2>"$OUT/autoscaler.stderr" &
AS_PID=$!
PIDS+=("$AS_PID")
sleep 3
kill -0 "$AS_PID" 2>/dev/null || fail "the autoscaler did not start: $(cat "$OUT/autoscaler.stderr")"
log "autoscaler running (pid $AS_PID): ${AS_ENV[*]}"

# Concurrent-instance protection, live: a second autoscaler is refused.
if second=$(cd "$REPO" && "$OUT/autoscaler" -project "$PROJECT" -env-file "$ENV_FILE" 2>&1); then
	fail "a second autoscaler for $PROJECT started"
fi
echo "$second" >"$OUT/second-instance.txt"
case $second in *"already running"*) pass "a second autoscaler for $PROJECT is refused: $second" ;; *) fail "second instance: $second" ;; esac

# --no-deps: the stores are running; Compose 2.2.1 "run" would otherwise
# recreate them.
out=$(dc run --rm --no-deps crawlctl submit -mode full "$SEED")
crawl=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
[ -n "$crawl" ] || fail "submission failed: $out"
echo "$out" >"$OUT/submit.txt"
log "submitted crawl $crawl of $SEED"

sample_db() {
	echo "at,crawl_urls,pending,queued,done,failed,documents,worker_containers" >"$OUT/progress.csv"
	while :; do
		echo "$(stamp),$(sql "SELECT count(*) || ',' || count(*) FILTER (WHERE state='pending') || ',' || count(*) FILTER (WHERE state='queued') || ',' ||
			count(*) FILTER (WHERE state='done') || ',' || count(*) FILTER (WHERE state='failed') || ',' ||
			(SELECT count(DISTINCT f.page_id) FROM fetches f JOIN crawl_urls x ON x.id = f.crawl_url_id WHERE x.crawl_id = $crawl
				AND EXISTS (SELECT 1 FROM document_versions dv WHERE dv.page_id = f.page_id))
			FROM crawl_urls WHERE crawl_id = $crawl" 2>/dev/null || echo ",,,,,"),$(workers)" >>"$OUT/progress.csv"
		sleep 2
	done
}
sample_db &
PIDS+=($!)

status="" waited=0
until [ "$status" = finished ]; do
	sleep 1
	status=$(sql "SELECT status FROM crawls WHERE id = $crawl") || fail "reading crawl $crawl failed"
	waited=$((waited + 1))
	[ $waited -lt 1200 ] || fail "crawl $crawl did not finish in 20 min"
done
log "crawl $crawl finished; worker containers: $(workers)"

waited=0
until grep -q '"action":"scale_down"' "$OUT/autoscaler.jsonl" && [ "$(workers)" = 1 ]; do
	sleep 1
	waited=$((waited + 1))
	[ $waited -lt 180 ] || fail "no automatic scale-down within 3 min of the crawl's end"
done
sleep 6 # a few more polls at one worker
# SIGTERM: a background job ignores SIGINT. The autoscaler handles both.
kill -TERM "$AS_PID"
wait "$AS_PID" || fail "the autoscaler did not exit cleanly"
log "autoscaler stopped; worker containers: $(workers)"

# --- Evidence and checks ---
grep -E '"action":"(scale_up|scale_down|scale_failed)"' "$OUT/autoscaler.jsonl" >"$OUT/decisions.jsonl" || true
perl -MJSON::PP -ne 'BEGIN { @k = qw(at action reason actual_workers demand_workers target_workers after_workers health_http_processes pending scheduled retry active active_tasks browser_waiting backlog_pending backlog_queued); print join(",", @k), "\n" }
	$j = eval { decode_json($_) } or next; next unless ($j->{msg} // "") eq "autoscaler tick";
	print join(",", map { my $v = $j->{$_} // ""; $v =~ s/,/;/g; $v } @k), "\n"' "$OUT/autoscaler.jsonl" >"$OUT/timeline.csv"
while read -r line; do log "decision: $line"; done < <(perl -MJSON::PP -ne '$j = decode_json($_); printf "%s %s %d -> %d (pending %d, active tasks %d, after %d) %s\n", $j->{at}, $j->{action}, $j->{actual_workers}, $j->{target_workers}, $j->{pending}, $j->{active_tasks}, $j->{after_workers}, $j->{reason}' "$OUT/decisions.jsonl")

ups=$(grep -c '"action":"scale_up"' "$OUT/decisions.jsonl" || true)
downs=$(grep -c '"action":"scale_down"' "$OUT/decisions.jsonl" || true)
peak=$(cut -d, -f4 "$OUT/timeline.csv" | sort -n | tail -1)
[ "$ups" -ge 1 ] && [ "$peak" -gt 1 ] && pass "automatic scale-up: $ups decision(s), peak $peak worker containers" || fail "no automatic scale-up"
[ "$downs" -ge 1 ] && [ "$(workers)" = 1 ] && pass "automatic scale-down to 1 worker after sustained idleness ($downs decision(s))" || fail "no automatic scale-down"
! grep -q '"action":"scale_failed"' "$OUT/autoscaler.jsonl" && pass "no failed scaling command" || log "NOTE: a scaling command failed (see decisions.jsonl)"
noact=$(grep -c '"action":"no_action_metrics_unavailable"' "$OUT/autoscaler.jsonl" || true)
log "polls without usable metrics (no action taken): $noact"

dc logs --no-color --timestamps dispatcher >"$OUT/dispatcher.log" 2>&1
dc logs --no-color --timestamps bench-server >"$OUT/bench-server.log" 2>&1
dc logs --no-color --timestamps api >"$OUT/api.log" 2>&1

db=$(sql "WITH cu AS (SELECT * FROM crawl_urls WHERE crawl_id = $crawl),
	f AS (SELECT f.* FROM fetches f JOIN cu ON cu.id = f.crawl_url_id)
	SELECT json_build_object(
		'crawl_id', $crawl,
		'crawl_status', (SELECT status FROM crawls WHERE id = $crawl),
		'crawl_urls', (SELECT count(*) FROM cu),
		'done', (SELECT count(*) FROM cu WHERE state = 'done'),
		'failed', (SELECT count(*) FROM cu WHERE state = 'failed'),
		'unfinished', (SELECT count(*) FROM cu WHERE state NOT IN ('done', 'failed')),
		'documents', (SELECT count(DISTINCT f.page_id) FROM f WHERE EXISTS (SELECT 1 FROM document_versions dv WHERE dv.page_id = f.page_id)),
		'new_versions_of_crawl', (SELECT count(*) FROM document_versions dv JOIN f ON f.id = dv.fetch_id),
		'pages_with_several_versions', (SELECT count(*) FROM (SELECT dv.page_id FROM document_versions dv WHERE dv.page_id IN (SELECT page_id FROM f) GROUP BY 1 HAVING count(*) > 1) x),
		'fetches', (SELECT count(*) FROM f),
		'fetch_statuses', (SELECT json_object_agg(status_code, n) FROM (SELECT status_code, count(*) n FROM f GROUP BY 1) s),
		'crawl_urls_fetched_twice', (SELECT count(*) FROM (SELECT crawl_url_id FROM f GROUP BY 1 HAVING count(*) > 1) x),
		'duplicate_crawl_urls', (SELECT count(*) - count(DISTINCT url) FROM cu),
		'created_at', (SELECT created_at FROM crawls WHERE id = $crawl),
		'last_completion_at', (SELECT max(updated_at) FROM cu),
		'completion_seconds', (SELECT extract(epoch FROM (SELECT max(updated_at) FROM cu) - (SELECT created_at FROM crawls WHERE id = $crawl))))")
echo "$db" >"$OUT/database.json"
log "database: $db"

served=$(grep -c '"bench page served"' "$OUT/bench-server.log" || true)
distinct=$(grep '"bench page served"' "$OUT/bench-server.log" | grep -o '"path":"[^"]*"' | sort -u | wc -l | tr -d ' ')
archived=$(rcli ZCARD 'asynq:{crawl}:archived')
queues="pending=$(rcli LLEN 'asynq:{crawl}:pending') active=$(rcli LLEN 'asynq:{crawl}:active') scheduled=$(rcli ZCARD 'asynq:{crawl}:scheduled') retry=$(rcli ZCARD 'asynq:{crawl}:retry')"
log "bench-server requests $served for $distinct distinct paths; DLQ (archived) $archived; Asynq crawl queue: $queues"
per_container=$(for f in "$OUT"/worker-*.log; do printf '%s=%s ' "$(basename "$f" .log | sed 's/^worker-//')" "$(grep -c '"crawl URL done"' "$f" || true)"; done)
log "tasks done per worker container: $per_container"

check_db() { echo "$db" | grep -q "\"$1\" : $2[,}]"; }
check_db done "$((EXPECTED_DOCS + 1))" && check_db failed 0 && check_db unfinished 0 &&
	pass "every crawl URL done ($((EXPECTED_DOCS + 1)): home page + $EXPECTED_DOCS pages), none failed or unfinished (no lost job)" || fail "crawl URLs not all done"
# On a reused bgw-m8 database (volumes are never deleted here) the pages
# already exist and unchanged content creates no new version.
check_db documents "$EXPECTED_DOCS" && check_db pages_with_several_versions 0 &&
	pass "$EXPECTED_DOCS documents, one version each ($(echo "$db" | grep -o '"new_versions_of_crawl" : [0-9]*' | grep -o '[0-9]*$') new in this crawl)" || fail "document count"
check_db crawl_urls_fetched_twice 0 && check_db duplicate_crawl_urls 0 && [ "$served" = "$distinct" ] &&
	pass "no duplicates: no crawl URL fetched twice, no duplicate URL, $served server requests for $distinct paths" || fail "duplicates found"
[ "$archived" = 0 ] && pass "dead-letter queue empty" || fail "DLQ has $archived entries"

# Graceful shutdown of the removed workers (Asynq's 10 s shutdown, D-56).
removed=0 graceful=0
for f in "$OUT"/worker-*.log; do
	grep -q '"worker stopping"' "$f" || continue
	removed=$((removed + 1))
	grep -q '"worker stopped"' "$f" && graceful=$((graceful + 1))
done
[ "$removed" -ge 1 ] && [ "$removed" = "$graceful" ] && pass "$graceful removed worker container(s) stopped gracefully (worker stopping -> worker stopped)" ||
	fail "graceful shutdown: $graceful of $removed removed workers logged 'worker stopped'"

# Database integrity beyond this crawl: no orphan or out-of-order version.
integrity=$(sql "SELECT (SELECT count(*) FROM crawl_urls cu WHERE cu.crawl_id = $crawl AND cu.state = 'done' AND NOT EXISTS (SELECT 1 FROM fetches f WHERE f.crawl_url_id = cu.id)) || ' ' ||
	(SELECT count(*) FROM (SELECT page_id FROM document_versions GROUP BY page_id HAVING count(*) <> max(version) OR min(version) <> 1) x)")
[ "$integrity" = "0 0" ] && pass "database integrity: every done crawl URL has its fetch, every page's versions are numbered 1..n" ||
	fail "database integrity: $integrity"

trap - EXIT
cleanup
after=$(dev_fingerprint)
[ "$before" = "$after" ] && pass "development project unchanged" || fail "the development project changed"
images_after=$(image_ids 2>>"$TRANSCRIPT") || fail "listing the Compose images after the run failed (see transcript)"
echo "$images_after" >"$OUT/images-after.txt"
[ "$images_before" = "$images_after" ] && pass "no image built or replaced (image IDs unchanged)" || fail "image IDs changed during the run"
[ -z "$(docker ps -q --filter "label=com.docker.compose.project=$PROJECT")" ] && pass "project $PROJECT stopped (volumes kept)" || fail "containers of $PROJECT still running"
log "DONE"
