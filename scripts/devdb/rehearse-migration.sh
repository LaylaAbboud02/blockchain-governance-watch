#!/usr/bin/env bash
# Backup of the development database and a rehearsal of its pending
# migrations on an isolated copy (Milestone 8, D-74). It does NOT migrate,
# write to or stop the development database: it only reads it with pg_dump.
#
#   BACKUP_DIR=../bgw-m8-evidence/devdb scripts/devdb/rehearse-migration.sh
#
# With BACKUP_FILE=<an earlier dump>, step 1 is skipped and that backup is
# verified instead: restored, compared with the development database and
# migrated on the copy (the development database must not have changed).
#
#   1. pg_dump (custom format) of the development database, read-only, into
#      BACKUP_DIR (outside the repository; it holds crawled pages);
#   2. a throwaway PostgreSQL container (bgw-m8-dbcopy, on its own network
#      bgw-m8-dbcopy-net, no published port) restored from that dump;
#   3. a fingerprint of the copy before migrating: schema version, row
#      counts and checksums of documents, versions, raw fetches and crawl
#      history;
#   4. the current migrate image (all embedded migrations) applied to the
#      copy only, then the same fingerprint again;
#   5. the copy and its network are removed; the backup is kept.
# The script fails unless every count and checksum is unchanged.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
. "$REPO/scripts/lib/safety.sh"
umask 077 # the backup holds crawled pages: private to the user
DEV_CONTAINER=${DEV_CONTAINER:-blockchain-governance-watch-postgres-1}
MIGRATE_IMAGE=${MIGRATE_IMAGE:-bgw-m8_migrate}
COPY=bgw-m8-dbcopy
NET=bgw-m8-dbcopy-net
LABEL=bgw.disposable=m8-dbcopy # only resources carrying it are ever removed
: "${BACKUP_DIR:?set BACKUP_DIR to a directory outside the repository}"
mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"
BACKUP_DIR=$(cd "$BACKUP_DIR" && pwd)
case $BACKUP_DIR/ in "$REPO"/*)
	echo "BACKUP_DIR must be outside the repository" >&2
	exit 2
	;;
esac
log() { echo "[$(date -u +%Y-%m-%dT%H:%M:%SZ)] $*" | tee -a "$BACKUP_DIR/rehearsal.txt"; }

# Fingerprint of a database: everything a migration must leave unchanged.
FINGERPRINT_SQL="
SELECT 'schema_version', max(version_id)::text FROM goose_db_version WHERE is_applied
UNION ALL SELECT 'crawls', count(*)::text FROM crawls
UNION ALL SELECT 'crawl_urls', count(*)::text FROM crawl_urls
UNION ALL SELECT 'crawl_urls_by_state', string_agg(state || '=' || n, ' ' ORDER BY state) FROM (SELECT state, count(*) n FROM crawl_urls GROUP BY 1) s
UNION ALL SELECT 'pages', count(*)::text FROM pages
UNION ALL SELECT 'pages_by_site', string_agg(site || '=' || n, ' ' ORDER BY site) FROM (SELECT site, count(*) n FROM pages GROUP BY 1) s
UNION ALL SELECT 'fetches', count(*)::text FROM fetches
UNION ALL SELECT 'fetches_body_md5', md5(string_agg(id || ':' || status_code || ':' || md5(body), ',' ORDER BY id)) FROM fetches
UNION ALL SELECT 'document_versions', count(*)::text FROM document_versions
UNION ALL SELECT 'versions_content_md5', md5(string_agg(page_id || ':' || version || ':' || content_hash || ':' || md5(blocks::text) || ':' || md5(fields::text) || ':' || title, ',' ORDER BY id)) FROM document_versions
UNION ALL SELECT 'site_a_documents', count(DISTINCT dv.page_id)::text FROM document_versions dv JOIN pages p ON p.id = dv.page_id WHERE p.site = 'bips'
UNION ALL SELECT 'page_links', count(*)::text FROM page_links
UNION ALL SELECT 'site_stops', count(*)::text FROM site_stops
UNION ALL SELECT 'crawl_history_md5', md5(string_agg(id || ':' || site || ':' || status || ':' || mode || ':' || created_at, ',' ORDER BY id)) FROM crawls
"

# cleanup removes the throwaway copy and its network, but only if they
# carry this script's label; a same-named resource without it aborts.
cleanup() {
	if docker inspect "$COPY" >/dev/null 2>&1; then
		[ "$(docker inspect -f '{{index .Config.Labels "bgw.disposable"}}' "$COPY")" = m8-dbcopy ] ||
			die "container $COPY exists without label $LABEL: not removing it"
		docker rm -f "$COPY" >/dev/null || die "removing $COPY failed"
	fi
	if docker network inspect "$NET" >/dev/null 2>&1; then
		[ "$(docker network inspect -f '{{index .Labels "bgw.disposable"}}' "$NET")" = m8-dbcopy ] ||
			die "network $NET exists without label $LABEL: not removing it"
		docker network rm "$NET" >/dev/null || die "removing $NET failed"
	fi
}
trap cleanup EXIT

[ "$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$DEV_CONTAINER")" = "$DEV_PROJECT" ] ||
	die "$DEV_CONTAINER is not the development project's database container"
if [ -n "${BACKUP_FILE:-}" ]; then
	dump=$BACKUP_FILE
	[ -s "$dump" ] || die "BACKUP_FILE $dump is missing or empty"
	log "1. verifying the existing backup $dump (no new dump)"
else
	dump=$BACKUP_DIR/bgw-dev-$(date -u +%Y%m%dT%H%M%SZ).dump
	log "1. read-only pg_dump of $DEV_CONTAINER -> $dump"
	docker exec "$DEV_CONTAINER" sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$dump"
fi
[ -s "$dump" ] || die "empty backup"
docker exec -i "$DEV_CONTAINER" pg_restore --list <"$dump" >/dev/null || die "the backup is not a readable pg_dump archive"
log "   backup size: $(du -h "$dump" | cut -f1); sha256 $(shasum -a 256 "$dump" | cut -d' ' -f1)"
docker exec "$DEV_CONTAINER" sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atqc "$1"' _ "$FINGERPRINT_SQL" >"$BACKUP_DIR/fingerprint-dev.txt"
log "   development database (unchanged): $(tr '\n' ' ' <"$BACKUP_DIR/fingerprint-dev.txt")"

log "2. restoring the dump into the throwaway container $COPY"
cleanup
docker network create --label "$LABEL" "$NET" >/dev/null
docker run -d --name "$COPY" --label "$LABEL" --network "$NET" -e POSTGRES_USER=bgw -e POSTGRES_PASSWORD=rehearsal_only -e POSTGRES_DB=bgw postgres:17-alpine >/dev/null
until docker exec "$COPY" pg_isready -U bgw -d bgw >/dev/null 2>&1; do sleep 1; done
sleep 2
docker exec -i "$COPY" pg_restore -U bgw -d bgw --no-owner --exit-on-error <"$dump"
copysql() { docker exec "$COPY" psql -U bgw -d bgw -Atqc "$1"; }
copysql "$FINGERPRINT_SQL" >"$BACKUP_DIR/fingerprint-copy-before.txt"
diff "$BACKUP_DIR/fingerprint-dev.txt" "$BACKUP_DIR/fingerprint-copy-before.txt" >/dev/null ||
	{ log "FAIL: the restored copy differs from the development database"; exit 1; }
log "   copy identical to the development database (schema version $(sed -n 's/^schema_version|//p' "$BACKUP_DIR/fingerprint-copy-before.txt"))"

log "3. applying all embedded migrations ($MIGRATE_IMAGE) to the copy only"
docker run --rm --network "$NET" -e LOG_LEVEL=info -e "DATABASE_URL=postgres://bgw:rehearsal_only@$COPY:5432/bgw?sslmode=disable" "$MIGRATE_IMAGE" 2>&1 |
	tee -a "$BACKUP_DIR/rehearsal.txt"
copysql "$FINGERPRINT_SQL" >"$BACKUP_DIR/fingerprint-copy-after.txt"
log "   after: $(tr '\n' ' ' <"$BACKUP_DIR/fingerprint-copy-after.txt")"

log "4. verification"
diff <(grep -v '^schema_version|' "$BACKUP_DIR/fingerprint-copy-before.txt") <(grep -v '^schema_version|' "$BACKUP_DIR/fingerprint-copy-after.txt") >/dev/null ||
	{ log "FAIL: a count or checksum changed"; diff "$BACKUP_DIR/fingerprint-copy-before.txt" "$BACKUP_DIR/fingerprint-copy-after.txt" | tee -a "$BACKUP_DIR/rehearsal.txt"; exit 1; }
log "PASS: every count and checksum unchanged (documents, versions, raw fetches, links, crawl history)"
removed=$(copysql "SELECT count(*) FROM pages WHERE removed_at IS NOT NULL OR removed_fetch_id IS NOT NULL")
[ "$removed" = 0 ] || { log "FAIL: $removed page(s) marked removed by the migration"; exit 1; }
log "PASS: schema version now $(copysql "SELECT max(version_id) FROM goose_db_version WHERE is_applied"); no page marked removed by the migration"
hits=$(copysql "SELECT count(*) FROM document_versions WHERE search_vector @@ websearch_to_tsquery('english', 'segregated witness')")
indexed=$(copysql "SELECT count(*) FROM document_versions WHERE search_vector IS NOT NULL")
[ "$hits" -gt 0 ] && [ "$indexed" = "$(copysql "SELECT count(*) FROM document_versions")" ] ||
	{ log "FAIL: full-text index incomplete ($indexed indexed, $hits hits)"; exit 1; }
log "PASS: all $indexed versions indexed for search (migration 6); 'segregated witness' matches $hits"
copysql "SELECT version_id, tstamp FROM goose_db_version WHERE is_applied ORDER BY id" >>"$BACKUP_DIR/rehearsal.txt"
log "5. removing the copy; backup kept at $dump"
