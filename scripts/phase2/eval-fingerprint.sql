-- Immutable fingerprint of the Phase 2 database for an evaluation run (M3,
-- docs/phase2/m3-evaluation-plan.md §3.1): the corpus, the document index,
-- the graph and the extraction cache, which an evaluation must never
-- change. Run before and after; the outputs must be identical. Read-only.
--
-- Unlike corpus-fingerprint.sql and graph-fingerprint.sql it leaves out
-- what an evaluation legitimately adds: ask and search jobs, query
-- embeddings (same table as document embeddings, but no chunk has their
-- key) and the spending ledger. Those are reconciled by eval-reconcile.sql.
--   docker exec -i bgw-p2-postgres-1 sh -c 'psql -X -q -A -t -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < scripts/phase2/eval-fingerprint.sql
SELECT 'schema_version|' || max(version_id) FROM goose_db_version WHERE is_applied;
SELECT 'pages|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || site || ':' || url || ':' || coalesce(removed_at::text, ''), ',' ORDER BY id), '')) FROM pages;
SELECT 'document_versions|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || page_id || ':' || version || ':' || content_hash, ',' ORDER BY id), '')) FROM document_versions;
SELECT 'chunks|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || chunk_config || ':' || content_hash || ':' || embedding_hash, ',' ORDER BY id), '')) FROM chunks;
SELECT 'document_embeddings|' || count(*) || '|' || md5(coalesce(string_agg(space || ':' || text_hash || ':' || dims, ',' ORDER BY space, text_hash), ''))
  FROM embeddings e WHERE EXISTS (SELECT 1 FROM chunks c WHERE c.embedding_hash = e.text_hash);
SELECT 'page_links|' || count(*) FROM page_links;
SELECT 'graph_nodes|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || type || ':' || key || ':' || name || ':' || props::text || ':' || coalesce(page_id::text, ''), ',' ORDER BY id), '')) FROM graph_nodes;
SELECT 'graph_aliases|' || count(*) || '|' || md5(coalesce(string_agg(node_id || ':' || md5(alias) || ':' || md5(norm), ',' ORDER BY node_id, md5(alias)), '')) FROM graph_aliases;
SELECT 'graph_edges|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || type || ':' || source_id || ':' || target_id, ',' ORDER BY id), '')) FROM graph_edges;
SELECT 'graph_evidence|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || edge_id || ':' || document_version_id || ':' || coalesce(chunk_id::text, '') || ':' || method || ':' || md5(supporting_text) || ':' || coalesce(span_start::text, '') || ':' || coalesce(stage, '') || ':' || coalesce(extraction_id::text, ''), ',' ORDER BY id), '')) FROM graph_evidence;
SELECT 'graph_extractions|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || input_hash || ':' || md5(response) || ':' || finish_reason || ':' || coalesce(cost_usd::text, ''), ',' ORDER BY id), '')) FROM graph_extractions;
SELECT 'non_query_ai_jobs|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || kind || ':' || state || ':' || coalesce(md5(result::text), ''), ',' ORDER BY id), '')) FROM ai_jobs WHERE kind NOT IN ('ask', 'search');
