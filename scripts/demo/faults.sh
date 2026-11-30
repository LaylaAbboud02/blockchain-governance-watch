#!/usr/bin/env bash
# Fault-tolerance demonstrations (FAIL-1 to FAIL-4, DLQ-1, DLQ-2; D-55, D-74)
# in the isolated Compose project bgw-m8, against the local demo fixture
# server and its on-demand failures (internal/failsim). Nothing else is
# contacted.
#
#   EVIDENCE_DIR=../bgw-m8-evidence/faults scripts/demo/faults.sh [SCENARIO...]
#
# Scenarios (all by default, in this order, on one fresh dataset):
#   timeout  a network timeout, retried with backoff, then success   (FAIL-2)
#   exhaust  a URL that always times out: N attempts, then the DLQ   (FAIL-2, FAIL-4, DLQ-1)
#   throttle HTTP 429 with Retry-After: 5, honored, then success      (FAIL-3, POL-4)
#   dlq      a permanent 404 goes straight to the DLQ; an admin retry
#            through the API runs it again and removes it from the DLQ (DLQ-1, DLQ-2)
#   kill     docker kill of the worker CONTAINER running a task; the
#            other worker recovers it after the lease expires          (FAIL-1)
# Each scenario prints PASS/FAIL lines; the transcript, logs and API
# responses are saved in EVIDENCE_DIR. The project is reset (down -v) first.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

SCENARIOS=${*:-"timeout exhaust throttle dlq kill"}
FIX=http://fixture-server:8080
RUN=${RUN_ID:-$(date +%s)} # fresh failsim counters per demo run

fetches_of() { sql "SELECT string_agg(status_code::text, ',' ORDER BY id) FROM fetches WHERE crawl_url_id = $1"; }
state_of() { sql "SELECT state FROM crawl_urls WHERE id = $1"; }
error_of() { sql "SELECT coalesce(last_error, '') FROM crawl_urls WHERE id = $1"; }
attempt_lines() { dc logs --no-color worker | grep "\"crawl_url_id\":$1," | grep -o '"attempt":[0-9]*' | sort -u | tr '\n' ' '; }

scenario_timeout() {
	log "--- FAIL-2: network timeout, retry with backoff, then success ---"
	local url="$FIX/9/?delay=15s&times=1&run=$RUN-timeout" crawl id
	log "URL: $url (first request held 15 s > FETCH_TIMEOUT 10 s; then served)"
	crawl=$(submit -max-depth 0 "$url")
	id=$(url_id "$crawl")
	wait_crawl "$crawl" 120
	log "crawl $crawl, crawl URL $id: state $(state_of "$id"), stored fetches [$(fetches_of "$id")], worker attempts: $(attempt_lines "$id")"
	check "timed-out URL completed after a retry" test "$(state_of "$id")" = done
	check "only the successful response stored (a timeout stores nothing)" test "$(fetches_of "$id")" = 200
	check "exactly one version" test "$(sql "SELECT count(*) FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id WHERE f.crawl_url_id = $id")" = 1
}

scenario_exhaust() {
	log "--- FAIL-2/FAIL-4: a URL that always times out reaches the dead-letter queue ---"
	local url="$FIX/3/?delay=15s&run=$RUN-exhaust" crawl id
	log "URL: $url (every request held longer than FETCH_TIMEOUT; CRAWL_MAX_RETRY=3)"
	crawl=$(submit -max-depth 0 "$url")
	id=$(url_id "$crawl")
	wait_crawl "$crawl" 180
	log "crawl URL $id: state $(state_of "$id"); last error: $(error_of "$id")"
	log "worker attempts: $(attempt_lines "$id")"
	# Request arrival times at the server (docker log timestamp, request number): growing gaps.
	dc logs --no-color --timestamps fixture-server | grep "run=$RUN-exhaust" | awk '{print $3}' |
		tee -a "$TRANSCRIPT" >"$EVIDENCE_DIR/exhaust-request-times.txt" || true
	api admin GET "/dlq?page_size=100" >"$EVIDENCE_DIR/dlq-after-exhaust.json"
	check "failed after 4 attempts" grep -q "gave up after 4 attempts" <<<"$(error_of "$id")"
	check "DLQ entry shows URL, last error and attempts" grep -q "\"crawl_url_id\":$id" "$EVIDENCE_DIR/dlq-after-exhaust.json"
	check "nothing stored for the timeouts" test -z "$(fetches_of "$id")"
}

scenario_throttle() {
	log "--- FAIL-3: HTTP 429 with Retry-After honored ---"
	local url="$FIX/173/?fail=429&retry_after=5&times=1&run=$RUN-429" crawl id
	log "URL: $url (first request: 429, Retry-After: 5)"
	crawl=$(submit -max-depth 0 "$url")
	id=$(url_id "$crawl")
	wait_crawl "$crawl" 120
	local times gap
	times=$(sql "SELECT string_agg(to_char(fetched_at AT TIME ZONE 'UTC', 'HH24:MI:SS.MS'), ' ') FROM fetches WHERE crawl_url_id = $id")
	gap=$(dc logs --no-color --timestamps fixture-server | grep "run=$RUN-429" | awk '{print $3}' | head -2 |
		perl -MTime::Piece -ne 'chomp; s/Z$//; my ($s,$f)=split /\./; $f//=0; push @t, Time::Piece->strptime($s,"%Y-%m-%dT%H:%M:%S")->epoch + "0.$f"; END { printf "%.2f", $t[1]-$t[0] if @t == 2 }')
	log "crawl URL $id: state $(state_of "$id"), stored fetches [$(fetches_of "$id")] at $times; gap between the two requests at the server: ${gap}s"
	check "429 retried and then completed" test "$(state_of "$id")" = done
	check "retry no sooner than Retry-After (5 s)" perl -e "exit !($gap >= 5)"
	check "a single 429 does not stop the site" test "$(sql "SELECT count(*) FROM site_stops WHERE cleared_at IS NULL")" = 0
}

scenario_dlq() {
	log "--- DLQ-1/DLQ-2: permanent failure to the DLQ, admin retry removes it ---"
	local url="$FIX/9/?fail=404&times=1&run=$RUN-404" crawl id
	log "URL: $url (first request 404: permanent, no retry; the page exists afterwards)"
	crawl=$(submit -max-depth 0 "$url")
	id=$(url_id "$crawl")
	wait_crawl "$crawl" 60
	api admin GET "/dlq?page_size=100" >"$EVIDENCE_DIR/dlq-before-retry.json"
	check "404 failed at once (1 attempt)" test "$(fetches_of "$id")" = 404
	check "404 is in the DLQ" grep -q "\"crawl_url_id\":$id" "$EVIDENCE_DIR/dlq-before-retry.json"
	log "admin retry: POST /dlq/$id/retry"
	api admin POST "/dlq/$id/retry" | tee -a "$TRANSCRIPT" >"$EVIDENCE_DIR/dlq-retry-response.json"
	echo >>"$TRANSCRIPT"
	wait_crawl "$crawl" 60
	api admin GET "/dlq?page_size=100" >"$EVIDENCE_DIR/dlq-after-retry.json"
	log "crawl URL $id: state $(state_of "$id"), stored fetches [$(fetches_of "$id")]"
	check "retried job completed" test "$(state_of "$id")" = done
	check "retried job left the DLQ" bash -c "! grep -q '\"crawl_url_id\":$id' '$EVIDENCE_DIR/dlq-after-retry.json'"
	check "a viewer cannot retry (403)" test "$(api viewer POST "/dlq/$id/retry" -o /dev/null -w '%{http_code}')" = 403
}

scenario_kill() {
	log "--- FAIL-1: docker kill of a worker container mid-task ---"
	local url="$FIX/9/?delay=8s&run=$RUN-kill" crawl id task key host victim t_kill
	log "URL: $url (each request held 8 s, under FETCH_TIMEOUT 10 s)"
	log "worker containers: $(docker ps --filter "label=com.docker.compose.project=$PROJECT" --filter label=com.docker.compose.service=worker --format '{{.Names}}' | sort | tr '\n' ' ')"
	crawl=$(submit -max-depth 0 "$url")
	id=$(url_id "$crawl")
	task="crawl-url-$id"
	# Asynq records every running task in asynq:workers:{host:pid:server};
	# the host is the container's hostname (its short ID).
	for _ in $(seq 1 100); do
		for key in $(rcli --scan --pattern 'asynq:workers:*'); do
			if [ -n "$(rcli HGET "$key" "$task")" ]; then
				host=${key#asynq:workers:\{}
				host=${host%%:*}
				break 2
			fi
		done
		sleep 0.2
	done
	[ -n "${host:-}" ] || fail "task $task not seen running"
	victim=$(docker ps --filter "id=$host" --format '{{.Names}}')
	case $victim in
	"$PROJECT"-worker-*) ;;
	*) fail "refusing to kill '$victim': not a $PROJECT worker container" ;;
	esac
	log "task $task is running in container $victim; sending SIGKILL (docker kill)"
	t_kill=$(now)
	docker kill "$victim" >/dev/null
	log "killed $victim: $(docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$victim")"
	wait_crawl "$crawl" 300
	local recovered
	recovered=$(sql "SELECT extract(epoch FROM updated_at) FROM crawl_urls WHERE id = $id")
	log "crawl URL $id: state $(state_of "$id"), stored fetches [$(fetches_of "$id")], recovered $(echo "$recovered - $t_kill" | bc | cut -d. -f1) s after the kill"
	local by
	by=$(dc logs --no-color worker | grep '"crawl URL done"' | grep "\"crawl_url_id\":$id," | awk '{print $1}')
	log "completed by: $by; server saw $(dc logs --no-color fixture-server | grep -c "run=$RUN-kill") request(s) for the URL"
	check "job recovered and completed" test "$(state_of "$id")" = done
	check "completed by another worker container" test -n "$by" -a "$by" != "$victim"
	check "exactly one stored fetch" test "$(fetches_of "$id")" = 200
	check "exactly one page and one version" test "$(sql "SELECT count(*) FROM document_versions dv JOIN pages p ON p.id = dv.page_id WHERE p.url = '$url'")" = 1
	api admin GET "/dlq?page_size=100" >"$EVIDENCE_DIR/dlq-after-kill.json"
	check "kill task not in the DLQ" bash -c "! grep -q '\"crawl_url_id\":$id' '$EVIDENCE_DIR/dlq-after-kill.json'"
	check "development containers untouched" test -z "$(docker ps -a --filter label=com.docker.compose.project=blockchain-governance-watch --filter status=exited --filter exited=137 -q)"
}

log "=== fault-tolerance demonstrations ($SCENARIOS), project $PROJECT ==="
build_images
reset_project
start_stack 2
for s in $SCENARIOS; do
	"scenario_$s"
done
log "--- integrity of the whole dataset ---"
integrity
save_logs faults
dc exec -T postgres psql -U bgw -d bgw -c "SELECT cu.id, cu.state, left(cu.url, 60) url, cu.last_error FROM crawl_urls cu ORDER BY cu.id" >"$EVIDENCE_DIR/crawl-urls.txt"
log "=== done; evidence in $EVIDENCE_DIR ==="
