#!/usr/bin/env bash
# Versioning and removed-page demonstration (DED-1 to DED-4, T4-9, T4-10;
# D-73, D-74) in the isolated Compose project bgw-m8, on a 20-page copy of
# the local benchmark site (http://bench-server:8080). No real site is
# crawled and no Site A document is touched.
#
#   EVIDENCE_DIR=../bgw-m8-evidence/versioning scripts/demo/versioning.sh
#
#   1. full crawl                          -> every page version 1
#   2. incremental crawl, nothing changed  -> 304s, no new version
#   3. controlled edit (BENCH_EDITED=7)    -> page 7 version 2, others unchanged
#   4. page 8 removed (BENCH_REMOVED=8): a targeted incremental crawl does
#      not request it (nothing marked); an incremental crawl with the
#      explicit -recheck-known option does -> 404 -> marked removed, history kept
#   5. page 8 back (linked again)          -> requested unconditionally,
#                                             restored, still version 1
# Both versions of page 7 are read back through the API and shown in the
# web UI (screenshots). The project is reset (down -v) first.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

SEED=http://bench-server:8080/
P7=http://bench-server:8080/7/
P8=http://bench-server:8080/8/

# restart_bench EDITED REMOVED: serve the benchmark site with these edits.
restart_bench() {
	log "bench-server now serves BENCH_EDITED='$1' BENCH_REMOVED='$2'"
	BENCH_EDITED=$1 BENCH_REMOVED=$2 dc up -d --no-deps bench-server >/dev/null
	local waited=0
	until dc logs --no-color bench-server 2>/dev/null | grep 'serving benchmark pages' | tail -1 | grep -q "\"edited\":\[${1}\],\"removed\":\[${2}\]"; do
		sleep 1
		waited=$((waited + 1))
		[ $waited -lt 60 ] || fail "bench-server did not restart with the edit"
	done
}

crawl_stats() { # crawl: "statuses | new versions"
	sql "SELECT (SELECT string_agg(status_code || 'x' || n, ' ' ORDER BY status_code) FROM (SELECT f.status_code, count(*) n FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $1 GROUP BY 1) s)
		|| ' | new versions: ' || (SELECT count(*) FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $1)"
}
versions_of() { sql "SELECT count(*) FROM document_versions dv JOIN pages p ON p.id = dv.page_id WHERE p.url = '$1'"; }
removed_of() { sql "SELECT removed_at IS NOT NULL FROM pages WHERE url = '$1'"; }

log "=== versioning and removed-page demonstration, project $PROJECT ==="
build_images
reset_project
start_stack 2
restart_bench "" ""

log "--- 1. initial full crawl ---"
c1=$(submit -mode full "$SEED")
wait_crawl "$c1"
log "crawl $c1: $(crawl_stats "$c1")"
check "20 documents, each version 1" test "$(sql "SELECT count(*) FROM document_versions WHERE version = 1")" = 20
total1=$(sql "SELECT count(*) FROM document_versions")

log "--- 2. incremental crawl, nothing changed ---"
c2=$(submit -mode incremental "$SEED")
wait_crawl "$c2"
log "crawl $c2: $(crawl_stats "$c2")"
check "unchanged incremental crawl creates no version" test "$(sql "SELECT count(*) FROM document_versions")" = "$total1"
check "unchanged pages answered 304 to conditional requests" test "$(sql "SELECT count(*) FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $c2 AND f.status_code = 304")" = 21

log "--- 3. controlled fixture edit of page 7 ---"
restart_bench 7 ""
c3=$(submit -mode incremental "$SEED")
wait_crawl "$c3"
log "crawl $c3: $(crawl_stats "$c3")"
check "page 7 now has 2 versions" test "$(versions_of "$P7")" = 2
check "exactly one new version in the crawl" test "$(sql "SELECT count(*) FROM document_versions")" = $((total1 + 1))
id7=$(sql "SELECT id FROM pages WHERE url = '$P7'")
api viewer GET "/documents/$id7/versions" >"$EVIDENCE_DIR/api-page7-versions.json"
api viewer GET "/documents/$id7/versions/1" >"$EVIDENCE_DIR/api-page7-v1.json"
api viewer GET "/documents/$id7/versions/2" >"$EVIDENCE_DIR/api-page7-v2.json"
check "API lists both versions of page 7" grep -q '"total":2' "$EVIDENCE_DIR/api-page7-versions.json"
check "version 1 is still readable through the API (original text)" bash -c "! grep -q 'Revision 2' '$EVIDENCE_DIR/api-page7-v1.json' && grep -q '\"version\":1' '$EVIDENCE_DIR/api-page7-v1.json'"
check "version 2 has the edited text" grep -q 'Revision 2' "$EVIDENCE_DIR/api-page7-v2.json"

log "--- 4. page 8 disappears (404, dropped from the home page) ---"
restart_bench 7 8
c4t=$(submit -mode incremental "$SEED")
wait_crawl "$c4t"
log "targeted crawl $c4t: $(crawl_stats "$c4t")"
check "a targeted incremental crawl does not request page 8" test "$(sql "SELECT count(*) FROM crawl_urls WHERE crawl_id = $c4t AND url = '$P8'")" = 0
check "so page 8 is not marked removed" test "$(removed_of "$P8")" = f
c4=$(submit -mode incremental -recheck-known "$SEED")
wait_crawl "$c4"
log "re-check crawl $c4 (-recheck-known): $(crawl_stats "$c4")"
id8=$(sql "SELECT id FROM pages WHERE url = '$P8'")
api viewer GET "/documents/$id8" >"$EVIDENCE_DIR/api-page8-removed.json"
api viewer GET "/crawls/$c4" >"$EVIDENCE_DIR/api-recheck-crawl.json"
check "the re-check crawl is recorded as such" grep -q '"recheck_known":true' "$EVIDENCE_DIR/api-recheck-crawl.json"
check "page 8 re-checked although no longer linked" test "$(sql "SELECT count(*) FROM crawl_urls WHERE crawl_id = $c4 AND url = '$P8' AND parent_id IS NULL")" = 1
check "page 8 marked removed" test "$(removed_of "$P8")" = t
check "API shows removed: true with the 404 evidence" grep -q '"removed":true' "$EVIDENCE_DIR/api-page8-removed.json"
check "page 8 keeps its version and raw fetches" test "$(versions_of "$P8")" = 1
check "no other page marked removed" test "$(sql "SELECT count(*) FROM pages WHERE removed_at IS NOT NULL")" = 1

mkdir -p "$EVIDENCE_DIR/screenshots"
(cd "$REPO" && go run ./scripts/demo/screenshot.go -base "$WEB" -env "$ENV_FILE" -out "$EVIDENCE_DIR/screenshots" \
	page7-latest-v2="/documents/$id7" page7-historical-v1="/documents/$id7/versions/1" page8-removed="/documents/$id8" dashboard=/) | tee -a "$TRANSCRIPT"

log "--- 5. page 8 is back ---"
restart_bench 7 ""
c5=$(submit -mode incremental "$SEED")
wait_crawl "$c5"
log "crawl $c5: $(crawl_stats "$c5")"
api viewer GET "/documents/$id8" >"$EVIDENCE_DIR/api-page8-restored.json"
check "page 8 restored" test "$(removed_of "$P8")" = f
check "restored with its old content: still 1 version" test "$(versions_of "$P8")" = 1
check "the removed page was requested unconditionally (200, not 304)" test "$(sql "SELECT f.status_code FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $c5 AND cu.url = '$P8'")" = 200
check "API shows removed: false" grep -q '"removed":false' "$EVIDENCE_DIR/api-page8-restored.json"
(cd "$REPO" && go run ./scripts/demo/screenshot.go -base "$WEB" -env "$ENV_FILE" -out "$EVIDENCE_DIR/screenshots" \
	page8-restored="/documents/$id8") | tee -a "$TRANSCRIPT"

log "--- integrity of the whole dataset ---"
integrity
dc exec -T postgres psql -U bgw -d bgw -c "SELECT p.id, p.url, count(dv.*) AS versions, p.removed_at FROM pages p LEFT JOIN document_versions dv ON dv.page_id = p.id GROUP BY p.id ORDER BY p.id" >"$EVIDENCE_DIR/pages.txt"
dc exec -T postgres psql -U bgw -d bgw -c "SELECT p.url, dv.version, dv.content_hash, dv.fetch_id, dv.crawled_at FROM document_versions dv JOIN pages p ON p.id = dv.page_id WHERE p.url IN ('$P7', '$P8') ORDER BY 1, 2" >"$EVIDENCE_DIR/versions-page7-page8.txt"
save_logs versioning
log "=== done; evidence in $EVIDENCE_DIR ==="
