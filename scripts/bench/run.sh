#!/usr/bin/env bash
# Scaling benchmark (BEN-1 to BEN-3, D-72): crawls the identical local
# benchmark site (600 synthetic pages, http://bench-server:8080) with 1, 2 and
# 4 worker CONTAINERS, each run on a fresh, disposable dataset.
#
#   scripts/bench/run.sh OUT_DIR [REPEATS] [WORKER_COUNTS...]
#   scripts/bench/run.sh ../bgw-m8-evidence/benchmark 3 1 2 4
#
# For every run it:
#   1. removes the isolated Compose project's containers AND VOLUMES
#      (docker compose -p "$BENCH_PROJECT" down -v; default project bgw-m8,
#      never the development project), so no earlier content, validators or
#      versions exist;
#   2. starts postgres, redis, migrate, dispatcher, bench-server and N worker
#      containers (--scale worker=N) with the fixed settings in bench.env;
#   3. submits one full crawl of http://bench-server:8080/ with crawlctl;
#   4. samples queue depth (PostgreSQL and Asynq) and PostgreSQL sessions
#      waiting for a lock about every second (each sample takes ~1 s), and container
#      CPU/memory (docker stats) until the crawl is finished;
#   5. writes OUT_DIR/run-wN-rR.json, the samples and the service logs.
# Then scripts/bench/summarize.go writes summary.csv and chart.svg.
#
# Only local containers are contacted. Images are built once, before the runs.
set -euo pipefail

if [ $# -lt 1 ]; then
	echo "usage: $0 OUT_DIR [REPEATS] [WORKER_COUNTS...]" >&2
	exit 2
fi
OUT=$1
REPEATS=${2:-3}
shift $(($# < 2 ? $# : 2))
COUNTS=${*:-"1 2 4"}

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
. "$REPO/scripts/lib/safety.sh"
PROJECT=${BENCH_PROJECT:-bgw-m8}
ENV_FILE=$HERE/bench.env
SEED=http://bench-server:8080/
EXPECTED_DOCS=$(grep '^BENCH_PAGES=' "$ENV_FILE" | cut -d= -f2)

# "down -v" deletes this project's volumes: only a disposable bgw-m8
# project, checked again before every reset (scripts/lib/safety.sh).
require_disposable_project "$PROJECT"

mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)

dc() { docker compose -p "$PROJECT" --env-file "$ENV_FILE" -f "$REPO/docker-compose.yml" --profile bench --profile tools "$@"; }
sql() { dc exec -T postgres psql -U bgw -d bgw -Atqc "$1"; }
rcli() { dc exec -T redis redis-cli "$@"; }
now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }

# One image at a time: parallel Go builds exceed a 2 GB Docker VM.
echo "building images once, sequentially (project $PROJECT)"
for service in migrate dispatcher worker crawlctl bench-server; do
	dc build "$service" >/dev/null
done

sample_queues() { # crawl_id file stopfile
	echo "t,pg_pending,pg_queued,pg_done,pg_failed,pg_lock_waits,asynq_pending,asynq_active" >"$2"
	while [ ! -e "$3" ]; do
		local t pg ap aa
		t=$(now)
		pg=$(sql "SELECT count(*) FILTER (WHERE state='pending') || ',' || count(*) FILTER (WHERE state='queued') || ',' ||
			count(*) FILTER (WHERE state='done') || ',' || count(*) FILTER (WHERE state='failed') || ',' ||
			(SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock') FROM crawl_urls WHERE crawl_id = $1" 2>/dev/null || echo ",,,,")
		ap=$(rcli LLEN 'asynq:{crawl}:pending' 2>/dev/null | tr -d '\r' || echo "")
		aa=$(rcli LLEN 'asynq:{crawl}:active' 2>/dev/null | tr -d '\r' || echo "")
		echo "$t,$pg,$ap,$aa" >>"$2"
		sleep 1
	done
}

sample_stats() { # file stopfile
	echo "t,container,cpu_percent,mem_usage" >"$1"
	while [ ! -e "$2" ]; do
		local t
		t=$(now)
		docker stats --no-stream --format '{{.Name}},{{.CPUPerc}},{{.MemUsage}}' 2>/dev/null |
			grep "^$PROJECT[-_]" | sed "s|^|$t,|; s|%||; s| / .*||" >>"$1" || true
	done
}

# stats_summary prints a JSON array: per container, mean and peak CPU % and peak memory MiB.
stats_summary() {
	awk -F, 'NR > 1 {
		mem = $4; mib = mem + 0
		if (mem ~ /GiB/) mib *= 1024; else if (mem ~ /KiB/) mib /= 1024; else if (mem ~ /[0-9]B$/ && mem !~ /iB/) mib /= 1048576
		n[$2]++; cpu[$2] += $3; if ($3 > peak[$2]) peak[$2] = $3; if (mib > mem_peak[$2]) mem_peak[$2] = mib
	} END {
		printf "["; sep = ""
		for (c in n) { printf "%s{\"container\":\"%s\",\"samples\":%d,\"cpu_mean\":%.1f,\"cpu_peak\":%.1f,\"mem_peak_mib\":%.1f}", sep, c, n[c], cpu[c]/n[c], peak[c], mem_peak[c]; sep = "," }
		printf "]"
	}' "$1"
}

run_one() { # workers repeat
	local n=$1 r=$2 tag="w$1-r$2"
	local dir="$OUT/$tag"
	mkdir -p "$dir"
	echo "=== run $tag: resetting project $PROJECT (containers and volumes) ==="
	safe_down "$PROJECT" dc
	dc up -d --scale worker="$n" postgres redis migrate dispatcher worker bench-server >/dev/null ||
		die "starting the services of run $tag failed"

	# Wait for every worker, the dispatcher and the benchmark site.
	local waited=0
	until [ "$(dc logs --no-color worker 2>/dev/null | grep -c 'worker started')" -ge "$n" ] &&
		dc logs --no-color dispatcher 2>/dev/null | grep -q . &&
		dc exec -T bench-server wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; do
		sleep 1
		waited=$((waited + 1))
		[ $waited -lt 120 ] || { dc ps; die "services of run $tag did not start"; }
	done
	sleep 3 # let every Asynq server send its first heartbeat
	local running
	running=$(dc ps --services --filter status=running | tr '\n' ' ')
	local containers
	containers=$(docker ps --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=worker" --format '{{.Names}}' | sort | tr '\n' ' ')

	local stop="$dir/.stop"
	rm -f "$stop"
	sample_stats "$dir/stats.csv" "$stop" &
	local stats_pid=$!

	local t_submit out crawl
	t_submit=$(now)
	out=$(dc run --rm crawlctl submit -mode full "$SEED")
	crawl=$(echo "$out" | sed -n 's/^crawl \([0-9][0-9]*\) .*/\1/p')
	[ -n "$crawl" ] || { touch "$stop"; die "submission failed: $out"; }
	echo "$out" >"$dir/submit.txt"
	sample_queues "$crawl" "$dir/queues.csv" "$stop" &
	local queues_pid=$!

	local status=""
	waited=0
	until [ "$status" = finished ]; do
		sleep 0.5
		status=$(sql "SELECT status FROM crawls WHERE id = $crawl") || { touch "$stop"; die "reading crawl $crawl failed"; }
		waited=$((waited + 1))
		[ $waited -lt 1800 ] || { touch "$stop"; die "crawl $crawl did not finish in 15 min"; }
	done
	local t_finished
	t_finished=$(now)
	touch "$stop"
	wait "$stats_pid" "$queues_pid" 2>/dev/null || true

	dc logs --no-color --timestamps worker >"$dir/worker.log" 2>&1
	dc logs --no-color --timestamps dispatcher >"$dir/dispatcher.log" 2>&1
	dc logs --no-color --timestamps bench-server >"$dir/bench-server.log" 2>&1

	local db served distinct per_worker archived limiter
	db=$(sql "WITH c AS (SELECT * FROM crawls WHERE id = $crawl),
		cu AS (SELECT * FROM crawl_urls WHERE crawl_id = $crawl),
		f AS (SELECT f.* FROM fetches f JOIN cu ON cu.id = f.crawl_url_id)
		SELECT json_build_object(
			'crawl_id', $crawl,
			'mode', (SELECT mode FROM c),
			'crawl_urls', (SELECT count(*) FROM cu),
			'done', (SELECT count(*) FROM cu WHERE state = 'done'),
			'failed', (SELECT count(*) FROM cu WHERE state = 'failed'),
			'unfinished', (SELECT count(*) FROM cu WHERE state IN ('pending', 'queued')),
			'documents', (SELECT count(DISTINCT dv.page_id) FROM document_versions dv JOIN f ON f.id = dv.fetch_id),
			'versions_total', (SELECT count(*) FROM document_versions),
			'pages_with_several_versions', (SELECT count(*) FROM (SELECT page_id FROM document_versions GROUP BY page_id HAVING count(*) > 1) x),
			'fetches', (SELECT count(*) FROM f),
			'fetch_statuses', (SELECT json_object_agg(status_code, n) FROM (SELECT status_code, count(*) n FROM f GROUP BY 1) s),
			'crawl_urls_fetched_twice', (SELECT count(*) FROM (SELECT crawl_url_id FROM f GROUP BY 1 HAVING count(*) > 1) x),
			'duplicate_crawl_urls', (SELECT count(*) - count(DISTINCT url) FROM cu),
			'links_stored', (SELECT count(*) FROM page_links),
			'created_at', (SELECT created_at FROM c),
			'last_completion_at', (SELECT max(updated_at) FROM cu),
			'completion_seconds', (SELECT extract(epoch FROM (SELECT max(updated_at) FROM cu) - (SELECT created_at FROM c))),
			'fetch_span_seconds', (SELECT extract(epoch FROM max(fetched_at) - min(fetched_at)) FROM f))")
	served=$(grep -c '"bench page served"' "$dir/bench-server.log" || true)
	distinct=$(grep '"bench page served"' "$dir/bench-server.log" | grep -o '"path":"[^"]*"' | sort -u | wc -l | tr -d ' ')
	per_worker=$(grep '"crawl URL done"' "$dir/worker.log" | awk '{print $1}' | sort | uniq -c |
		awk 'BEGIN{printf "{"} {printf "%s\"%s\":%d", (NR>1 ? "," : ""), $2, $1} END{printf "}"}')
	archived=$(rcli ZCARD 'asynq:{crawl}:archived' | tr -d '\r')
	# The shared limiter counts every request it releases per host (a key
	# without expiry): page requests plus robots.txt went through it.
	limiter=$(rcli GET 'bgw:rate-seq:bench-server:8080' | tr -d '\r')

	cat >"$OUT/run-$tag.json" <<EOF
{
  "workers": $n,
  "repeat": $r,
  "worker_containers": "$(echo $containers)",
  "services_running": "$(echo $running)",
  "settings": "$(grep -v '^#' "$ENV_FILE" | grep -v PASSWORD | tr '\n' ' ' | sed 's/ *$//')",
  "expected_documents": $EXPECTED_DOCS,
  "host_wall_seconds": $(echo "$t_finished - $t_submit" | bc),
  "db": $db,
  "server_requests": $served,
  "server_distinct_paths": $distinct,
  "tasks_done_per_container": $per_worker,
  "dlq_archived_tasks": $archived,
  "rate_limiter_releases": ${limiter:-null},
  "containers": $(stats_summary "$dir/stats.csv")
}
EOF
	echo "run $tag: $(grep -o '"completion_seconds"[^,]*' "$OUT/run-$tag.json"), documents $(echo "$db" | grep -o '"documents" : [0-9]*')"
	# A run that is not complete and clean is not a measurement: stop loudly.
	local check
	check=$(sql "SELECT count(*) FILTER (WHERE state <> 'done') || ' ' ||
		(SELECT count(DISTINCT dv.page_id) FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id JOIN crawl_urls x ON x.id = f.crawl_url_id WHERE x.crawl_id = $crawl)
		FROM crawl_urls WHERE crawl_id = $crawl")
	[ "$check" = "0 $EXPECTED_DOCS" ] || die "run $tag is invalid (not-done URLs, documents: $check; expected 0 $EXPECTED_DOCS)"
	[ "$served" = "$distinct" ] || die "run $tag: $served server requests for $distinct distinct paths (duplicates)"
}

for r in $(seq 1 "$REPEATS"); do
	for n in $COUNTS; do
		run_one "$n" "$r"
	done
done
echo "=== removing project $PROJECT (its containers and volumes) ==="
safe_down "$PROJECT" dc
(cd "$REPO" && go run ./scripts/bench/summarize.go "$OUT")
