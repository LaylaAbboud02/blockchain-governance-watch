#!/usr/bin/env bash
# Browser worker container validation (D-85, T1-4, T2-2) in the isolated
# Compose project bgw-m8, against the local synthetic Forkcast site only
# (forkcast-fixture, invented calls). Nothing else is contacted.
#
#   EVIDENCE_DIR=../bgw-m8-evidence/browser scripts/demo/browser.sh
#
# It builds the images one at a time, starts the stack with the HTTP worker,
# the browser-worker container and the synthetic site, and checks:
#   - the container: browser target with Chromium, non-root, read-only root
#     filesystem, tmpfs /tmp, no capabilities, no privilege gain, memory cap,
#     Chrome's own sandbox active (seccomp unconfined for it, D-85);
#   - the queues: the browser worker serves only crawl-browser, one tab,
#     and refuses real sites (BROWSER_REAL_SITES=false, D-85);
#   - the request budget: without a pilot stage nothing is sent;
#   - a full crawl of the listing and 20 calls rendered in the container:
#     every document extracted from the rendered DOM only, exactly the
#     expected 144 requests, all released by the stage (stage = server
#     count), all with the crawler's User-Agent, the stylesheet never
#     requested, Chrome running without a network of its own;
#   - Chrome stopped with the worker; no lost or duplicated work.
# The project is reset (down -v, its own volumes only) first.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

SITE=forkcast-fixtures
SEED=http://forkcast-fixture:8080/calls/
CALLS=20                         # forkcastCalls in cmd/fixtureserver
SUMMARIES=$(((CALLS + 1) / 2))   # the newer half has a summary and decisions
PAGES=$((CALLS + 1))             # the listing and the calls
# robots.txt, every page with its 2 scripts, 3 files per call, 2 summary files.
EXPECTED=$((1 + PAGES * 2 + PAGES + CALLS * 3 + SUMMARIES * 2))
BUDGET=1000
CONTAINER_UA=BlockchainGovernanceWatch

served() { dc logs --no-color forkcast-fixture 2>/dev/null | grep '"forkcast fixture served"' || true; }
served_count() { served | grep -c . || true; }
released() { dc run --rm crawlctl pilot-status "$SITE" | sed -n 's/.*: \([0-9][0-9]*\) of [0-9][0-9]* request(s) released.*/\1/p'; }
bw() { dc ps -q browser-worker | head -1; }

log "=== browser worker container (D-85): local synthetic Forkcast site only ==="
reset_project
for s in migrate api dispatcher worker crawlctl forkcast-fixture browser-worker; do
	log "building $s"
	dc build "$s" >/dev/null || fail "building $s failed"
done
dc up -d postgres redis migrate api dispatcher worker browser-worker forkcast-fixture >/dev/null || fail "starting the stack failed"
waited=0
until dc logs --no-color browser-worker 2>/dev/null | grep -q '"worker started"' &&
	dc logs --no-color worker 2>/dev/null | grep -q '"worker started"' &&
	curl -fsS "$API/health" >/dev/null 2>&1 &&
	dc exec -T forkcast-fixture wget -q -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; do
	sleep 1
	waited=$((waited + 1))
	[ $waited -lt 180 ] || fail "stack did not start"
done
log "stack up: $(dc ps --services --filter status=running | tr '\n' ' ')"

log "--- the container ---"
c=$(bw)
check "browser worker runs in its own container" test -n "$c"
check "Chromium is installed in the image" dc exec -T browser-worker sh -c 'test -x "$CHROME_PATH"'
log "Chromium: $(dc exec -T browser-worker sh -c '"$CHROME_PATH" --version' 2>/dev/null | tr -d '\r')"
check "runs as the unprivileged user (uid 10001)" test "$(dc exec -T browser-worker id -u | tr -d '\r')" = 10001
check "read-only root filesystem" test "$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$c")" = true
check "no capabilities" test "$(docker inspect -f '{{json .HostConfig.CapDrop}}' "$c")" = '["ALL"]'
check "no privilege gain" grep -q 'no-new-privileges:true' <<<"$(docker inspect -f '{{json .HostConfig.SecurityOpt}}' "$c")"
check "seccomp unconfined for Chrome's sandbox (this container only)" grep -q 'seccomp=unconfined' <<<"$(docker inspect -f '{{json .HostConfig.SecurityOpt}}' "$c")"
check "memory capped" test "$(docker inspect -f '{{.HostConfig.Memory}}' "$c")" -gt 0
check "/tmp is a tmpfs" grep -q ' /tmp tmpfs ' <<<"$(dc exec -T browser-worker cat /proc/mounts)"
check "no published port" test -z "$(docker port "$c")"

log "--- the queues ---"
bwlog=$(dc logs --no-color browser-worker | grep '"worker started"' | tail -1)
log "browser worker: $bwlog"
check "browser worker serves the browser queue only" grep -q '"queue":"crawl-browser"' <<<"$bwlog"
check "browser worker in browser mode, one tab" grep -q '"concurrency":1,.*"browser":true' <<<"$bwlog"
check "browser worker refuses real sites (BROWSER_REAL_SITES=false)" grep -q '"real_sites":false' <<<"$bwlog"
check "real sites pinned off in the container's environment" \
	test "$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$(bw)" | grep '^BROWSER_REAL_SITES=')" = BROWSER_REAL_SITES=false
check "HTTP worker serves the plain-HTTP queue" grep -q '"queue":"crawl",' <<<"$(dc logs --no-color worker | grep '"worker started"' | tail -1)"
curl -fsS "$API/health" >"$EVIDENCE_DIR/health.json" || fail "GET /health failed"
log "health: $(head -c 600 "$EVIDENCE_DIR/health.json")"
check "Chrome is not started before the first browser task" test -z "$(dc exec -T browser-worker sh -c 'pgrep chromium || true' | tr -d '\r')"

log "--- the request budget: no stage, nothing sent ---"
crawl=$(submit -max-pages 1 -max-depth 0 "$SEED")
wait_crawl "$crawl" 120
id=$(url_id "$crawl")
log "crawl $crawl: state $(sql "SELECT state FROM crawl_urls WHERE id = $id"); error: $(sql "SELECT coalesce(last_error, '') FROM crawl_urls WHERE id = $id")"
check "without a stage the crawl URL fails" test "$(sql "SELECT state FROM crawl_urls WHERE id = $id")" = failed
check "without a stage the site received no request" test "$(served_count)" = 0

log "--- full crawl rendered in the container: listing and $CALLS calls ---"
dc run --rm crawlctl pilot-set -scope -budget "$BUDGET" -stage "D-85 container validation" "$SITE" | tee -a "$TRANSCRIPT"
crawl=$(submit -max-pages "$PAGES" -max-depth 1 "$SEED")
start=$(now)
# Chrome runs once the first browser task has started; wait for a renderer.
waited=0
until [ -n "$(dc exec -T browser-worker sh -c 'pgrep -f -- --type=rendere[r] || true' | tr -d '\r')" ] ||
	[ "$(sql "SELECT status FROM crawls WHERE id = $crawl")" = finished ]; do
	sleep 1
	waited=$((waited + 1))
	[ $waited -lt 60 ] || break
done
dc exec -T browser-worker ps -o user,args >"$EVIDENCE_DIR/browser-processes.txt" 2>&1 || true
# Seccomp mode of every renderer: 2 = filtered by Chrome's own sandbox.
# (The bracket keeps pgrep from matching this shell's own command line.)
dc exec -T browser-worker sh -c 'for p in $(pgrep -f -- "--type=rendere[r]"); do grep -E "^(Seccomp|NoNewPrivs):" /proc/$p/status | tr "\n" " "; echo; done' \
	>"$EVIDENCE_DIR/renderer-sandbox.txt" 2>&1 || true
wait_crawl "$crawl" 900
log "crawl $crawl finished in $(perl -e "printf '%.0f', $(now) - $start") s"
log "crawl URLs: $(sql "SELECT string_agg(state || ' ' || n, ', ') FROM (SELECT state, count(*) n FROM crawl_urls WHERE crawl_id = $crawl GROUP BY 1) x")"
check "every crawl URL done ($PAGES)" test "$(sql "SELECT count(*) FROM crawl_urls WHERE crawl_id = $crawl AND state = 'done'")" = "$PAGES"
docs="SELECT count(*) FROM document_versions v JOIN fetches f ON f.id = v.fetch_id JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = $crawl"
check "$CALLS call documents" test "$(sql "$docs")" = "$CALLS"
check "every document has its transcript and provenance" \
	test "$(sql "$docs AND (v.fields->>'transcript_lines')::int > 0 AND v.fields->>'transcript_provenance' <> ''")" = "$CALLS"
check "$SUMMARIES documents with the summary and decisions marked AI-generated" \
	test "$(sql "$docs AND v.fields->>'summary' = 'true' AND v.blocks::text LIKE '%AI-generated%'")" = "$SUMMARIES"
check "every call's content only in the rendered DOM, not the initial HTML" \
	test "$(sql "SELECT count(*) FROM fetches f JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = $crawl
		AND position('data-timestamp' in convert_from(f.initial_body, 'UTF8')) = 0
		AND position('data-timestamp' in convert_from(f.body, 'UTF8')) > 0")" = "$CALLS"
n=$(served_count)
r=$(released)
log "requests: $n at the server, $r released by the stage (budget $BUDGET), $EXPECTED expected"
check "exactly the expected requests at the server" test "$n" = "$EXPECTED"
check "every request released by the stage (stage = server count)" test "$r" = "$n"
check "every request with the crawler's User-Agent" test "$(served | grep -vc "$CONTAINER_UA" || true)" = 0
check "only robots.txt, pages, scripts and data files requested" \
	test "$(served | grep -o '"path":"[^"]*"' | grep -vcE '"path":"(/robots\.txt|/calls/[^"]*|/_astro/[a-z]+\.js|/artifacts/[^"]*)"' || true)" = 0
check "the stylesheet never requested" test "$(served | grep -c 'Layout.css' || true)" = 0
log "browser processes: $(grep -c chromium "$EVIDENCE_DIR/browser-processes.txt" || true) (saved to browser-processes.txt)"
check "Chrome ran as the unprivileged user" test "$(grep chromium "$EVIDENCE_DIR/browser-processes.txt" | grep -vc '^ *app ' || true)" = 0
check "Chrome had no network of its own (proxy and resolver flags)" \
	grep -q -- '--proxy-server=http://no-network.invalid:9' "$EVIDENCE_DIR/browser-processes.txt"
check "Chrome's host resolver maps every name to nothing" grep -q -- '--host-resolver-rules=MAP \* ~NOTFOUND' "$EVIDENCE_DIR/browser-processes.txt"
check "Chrome's sandbox is on (no --no-sandbox)" test "$(grep -c -- '--no-sandbox' "$EVIDENCE_DIR/browser-processes.txt" || true)" = 0
log "renderers: $(tr '\n' '|' <"$EVIDENCE_DIR/renderer-sandbox.txt")"
check "every renderer runs under Chrome's seccomp filter" \
	test "$(grep -c 'Seccomp:[[:space:]]*2' "$EVIDENCE_DIR/renderer-sandbox.txt" || true)" -ge 1 -a \
	"$(grep -vc 'Seccomp:[[:space:]]*2' "$EVIDENCE_DIR/renderer-sandbox.txt" || true)" = 0
dc run --rm crawlctl pilot-clear -note "D-85 container validation done" "$SITE" | tee -a "$TRANSCRIPT"

log "--- shutdown ---"
dc stop browser-worker >/dev/null
check "Chrome stopped with the worker" grep -q '"browser stopped"' <<<"$(dc logs --no-color browser-worker)"
integrity
mkdir -p "$EVIDENCE_DIR/logs"
for s in browser-worker worker dispatcher forkcast-fixture; do
	dc logs --no-color --timestamps "$s" >"$EVIDENCE_DIR/logs/browser-$s.log" 2>&1 || true
done
log "=== browser worker container: all checks passed ==="
