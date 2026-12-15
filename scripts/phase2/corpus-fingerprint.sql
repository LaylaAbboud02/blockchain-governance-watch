-- Corpus fingerprint of the Phase 2 database (D-102): what graph
-- population must never change. Run before and after; the outputs must be
-- identical. Read-only.
--   docker exec -i bgw-p2-postgres-1 sh -c 'psql -X -q -A -t -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < scripts/phase2/corpus-fingerprint.sql
SELECT 'schema_version|' || max(version_id) FROM goose_db_version WHERE is_applied;
SELECT 'pages|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || site || ':' || url || ':' || coalesce(removed_at::text, ''), ',' ORDER BY id), '')) FROM pages;
SELECT 'document_versions|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || page_id || ':' || version || ':' || content_hash, ',' ORDER BY id), '')) FROM document_versions;
SELECT 'chunks|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || chunk_config || ':' || content_hash, ',' ORDER BY id), '')) FROM chunks;
SELECT 'embeddings|' || count(*) || '|' || md5(coalesce(string_agg(space || ':' || text_hash, ',' ORDER BY space, text_hash), '')) FROM embeddings;
SELECT 'page_links|' || count(*) FROM page_links;
SELECT 'non_graph_ai_jobs|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || state, ',' ORDER BY id), '')) FROM ai_jobs WHERE kind <> 'graph_extract';
