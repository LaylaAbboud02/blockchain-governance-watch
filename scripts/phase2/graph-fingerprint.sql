-- Fingerprint of the knowledge graph, its extraction cache and the ledger
-- (M2 closure): compares a database with its restored backup. Read-only.
--   docker exec -i bgw-p2-postgres-1 sh -c 'psql -X -q -A -t -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < scripts/phase2/graph-fingerprint.sql
SELECT 'graph_nodes|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || type || ':' || key || ':' || name || ':' || props::text || ':' || coalesce(page_id::text, ''), ',' ORDER BY id), '')) FROM graph_nodes;
SELECT 'graph_aliases|' || count(*) || '|' || md5(coalesce(string_agg(node_id || ':' || md5(alias) || ':' || md5(norm), ',' ORDER BY node_id, md5(alias)), '')) FROM graph_aliases;
SELECT 'graph_edges|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || type || ':' || source_id || ':' || target_id, ',' ORDER BY id), '')) FROM graph_edges;
SELECT 'graph_evidence|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || edge_id || ':' || document_version_id || ':' || coalesce(chunk_id::text, '') || ':' || method || ':' || md5(supporting_text) || ':' || coalesce(span_start::text, '') || ':' || coalesce(stage, '') || ':' || coalesce(extraction_id::text, ''), ',' ORDER BY id), '')) FROM graph_evidence;
SELECT 'graph_extractions|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || input_hash || ':' || md5(response) || ':' || finish_reason || ':' || coalesce(cost_usd::text, ''), ',' ORDER BY id), '')) FROM graph_extractions;
SELECT 'ai_usage|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || state || ':' || coalesce(cost_usd::text, '') || ':' || coalesce(generation_id, ''), ',' ORDER BY id), '')) FROM ai_usage;
SELECT 'graph_extract_jobs|' || count(*) || '|' || md5(coalesce(string_agg(id || ':' || state || ':' || coalesce(result::text, ''), ',' ORDER BY id), '')) FROM ai_jobs WHERE kind = 'graph_extract';
