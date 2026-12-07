-- Production graph statistics and independent closure checks (M2 closure).
-- Read-only. Complements `aictl graph-verify` with queries written
-- separately from it. Set the run start with -v since=... :
--   docker exec -i bgw-p2-postgres-1 sh -c 'psql -X -q -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v since=2026-12-07T12:24:13Z' < scripts/phase2/graph-stats.sql
\pset footer off

\echo '== Nodes by type'
SELECT type, count(*) AS nodes FROM graph_nodes GROUP BY type ORDER BY type;

\echo '== Edges by type'
SELECT type, count(*) AS edges FROM graph_edges GROUP BY type ORDER BY type;

\echo '== Evidence rows by method and source kind'
SELECT method, source_kind, count(*) AS evidence FROM graph_evidence GROUP BY 1, 2 ORDER BY 1, 2;

\echo '== Edges by type and extraction method (an edge counts once per method that supports it)'
SELECT e.type,
       count(DISTINCT e.id) FILTER (WHERE x.method = 'structured') AS structured,
       count(DISTINCT e.id) FILTER (WHERE x.method = 'mention') AS mention,
       count(DISTINCT e.id) FILTER (WHERE x.method = 'model') AS model,
       count(DISTINCT e.id) FILTER (WHERE NOT EXISTS (SELECT 1 FROM graph_evidence y WHERE y.edge_id = e.id AND y.method <> 'model')) AS model_only,
       count(DISTINCT e.id) AS total
FROM graph_edges e JOIN graph_evidence x ON x.edge_id = e.id GROUP BY e.type ORDER BY e.type;

\echo '== Edges and evidence by source site'
SELECT p.site, count(DISTINCT x.edge_id) AS edges, count(*) AS evidence,
       count(*) FILTER (WHERE x.method = 'model') AS model_evidence
FROM graph_evidence x JOIN pages p ON p.id = x.page_id GROUP BY p.site ORDER BY p.site;

\echo '== TARGETS stages (current, from graph_edge_view)'
SELECT coalesce(stage, '(none)') AS stage, count(*) FROM graph_edge_view WHERE type = 'TARGETS' GROUP BY 1 ORDER BY 1;

\echo '== Integrity (all must be 0)'
SELECT 'nodes without any edge' AS check, count(*) FROM graph_nodes n
  WHERE NOT EXISTS (SELECT 1 FROM graph_edges e WHERE e.source_id = n.id OR e.target_id = n.id)
UNION ALL SELECT 'edges without evidence', count(*) FROM graph_edges e WHERE NOT EXISTS (SELECT 1 FROM graph_evidence x WHERE x.edge_id = e.id)
UNION ALL SELECT 'evidence url differs from its page url', count(*) FROM graph_evidence x JOIN pages p ON p.id = x.page_id WHERE x.url <> p.url
UNION ALL SELECT 'evidence version of another page', count(*) FROM graph_evidence x JOIN document_versions v ON v.id = x.document_version_id WHERE v.page_id <> x.page_id
UNION ALL SELECT 'evidence of a non-current version', count(*) FROM graph_evidence x
  WHERE x.document_version_id <> (SELECT v.id FROM document_versions v WHERE v.page_id = x.page_id ORDER BY v.version DESC LIMIT 1)
UNION ALL SELECT 'chunk evidence outside its chunk (bytes)', count(*) FROM graph_evidence x JOIN chunks c ON c.id = x.chunk_id
  WHERE position(convert_to(x.supporting_text, 'UTF8') IN convert_to(c.evidence_text, 'UTF8')) = 0
UNION ALL SELECT 'model evidence whose cache row differs in model or prompt', count(*) FROM graph_evidence x JOIN graph_extractions g ON g.id = x.extraction_id
  WHERE g.model <> x.model OR g.prompt_version <> x.prompt_version
UNION ALL SELECT 'model evidence from a truncated or filtered response', count(*) FROM graph_evidence x JOIN graph_extractions g ON g.id = x.extraction_id
  WHERE g.finish_reason <> 'stop'
UNION ALL SELECT 'structured evidence without a field path', count(*) FROM graph_evidence WHERE method = 'structured' AND field_path IS NULL
UNION ALL SELECT 'node documents pointing at a removed page', count(*) FROM graph_nodes n JOIN pages p ON p.id = n.page_id WHERE p.removed_at IS NOT NULL
UNION ALL SELECT 'aliases with an empty normal form', count(*) FROM graph_aliases WHERE norm = '';

\echo '== Coverage: current versions with content chunks (config B) vs policy jobs'
WITH cur AS (
  SELECT DISTINCT c.document_version_id AS v FROM chunks c JOIN pages p ON p.id = c.page_id
  WHERE c.chunk_config = 'B' AND p.removed_at IS NULL
    AND c.document_version_id = (SELECT id FROM document_versions d WHERE d.page_id = c.page_id ORDER BY version DESC LIMIT 1)
), jobs AS (
  SELECT (payload->>'version_id')::bigint AS v, state FROM ai_jobs WHERE kind = 'graph_extract' AND payload ? 'policy'
)
SELECT (SELECT count(*) FROM cur) AS current_versions,
       (SELECT count(*) FROM jobs WHERE state = 'succeeded') AS succeeded_jobs,
       (SELECT count(*) FROM cur WHERE v NOT IN (SELECT v FROM jobs WHERE state = 'succeeded')) AS current_without_job,
       (SELECT count(*) FROM jobs WHERE v NOT IN (SELECT v FROM cur)) AS jobs_of_non_current,
       (SELECT count(*) FROM (SELECT v FROM jobs GROUP BY v HAVING count(*) > 1) d) AS versions_with_two_jobs,
       (SELECT count(*) FROM cur WHERE v NOT IN (SELECT document_version_id FROM graph_evidence)) AS current_without_evidence;

\echo '== Outstanding work (all must be 0)'
SELECT 'unfinished ai_jobs (any kind)' AS check, count(*) FROM ai_jobs WHERE state NOT IN ('succeeded', 'failed', 'canceled')
UNION ALL SELECT 'failed or canceled graph_extract jobs', count(*) FROM ai_jobs WHERE kind = 'graph_extract' AND state IN ('failed', 'canceled')
UNION ALL SELECT 'open ledger reservations', count(*) FROM ai_usage WHERE state = 'reserved'
UNION ALL SELECT 'live embedding claims', count(*) FROM embedding_claims WHERE claimed_until > now();

\echo '== Production jobs: totals from job results'
SELECT count(*) AS jobs,
       sum((result->>'content_chunks')::int) AS content_chunks,
       sum((result->>'model_calls')::int) AS model_calls,
       sum((result->>'cache_hits')::int) AS cache_hits,
       sum((result->>'truncated')::int) AS truncated,
       sum((result->>'schema_invalid')::int) AS schema_invalid,
       sum((result->>'rejected_edges')::int) AS rejected_edges,
       sum((result->>'structured_edges')::int) AS structured_edges,
       sum((result->>'mention_edges')::int) AS mention_edges,
       sum((result->>'model_edges')::int) AS model_edges_kept,
       sum((result->>'input_tokens')::bigint) AS input_tokens,
       sum((result->>'output_tokens')::bigint) AS output_tokens,
       round(sum((result->>'cost_usd')::numeric), 6) AS job_cost_usd,
       count(*) FILTER (WHERE attempts > 1) AS jobs_retried,
       sum(attempts - 1) AS retries
FROM ai_jobs WHERE kind = 'graph_extract' AND payload ? 'policy';

\echo '== Policy-dropped model edges by reason'
SELECT d.key AS reason, sum(d.value::int) AS dropped
FROM ai_jobs j, jsonb_each_text(coalesce(j.result->'policy_dropped', '{}')) d
WHERE j.kind = 'graph_extract' AND j.payload ? 'policy' GROUP BY 1 ORDER BY 1;

\echo '== Production timing'
SELECT min(started_at) AS first_start, max(finished_at) AS last_finish, max(finished_at) - min(started_at) AS span
FROM ai_jobs WHERE kind = 'graph_extract' AND payload ? 'policy';

\echo '== Ledger: extraction calls since the run start'
SELECT state, coalesce(release_reason, '') AS release_reason,
       count(*) AS rows, count(*) FILTER (WHERE generation_id IS NOT NULL) AS answered,
       count(*) FILTER (WHERE state = 'settled' AND generation_id IS NULL) AS estimate_kept,
       round(sum(coalesce(cost_usd, 0)), 6) AS cost_usd,
       round(sum(coalesce(cost_usd, 0)) FILTER (WHERE generation_id IS NULL), 6) AS estimate_usd,
       count(DISTINCT served_by) AS providers, string_agg(DISTINCT served_by, ',') AS served_by
FROM ai_usage WHERE operation = 'extract' AND created_at >= :'since' GROUP BY 1, 2 ORDER BY 1, 2;

\echo '== Ledger: cumulative (settled cost plus open reservations)'
SELECT round(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 6) AS ledger_usd FROM ai_usage;

\echo '== Extraction cache'
SELECT prompt_version, model, finish_reason, count(*) AS responses, round(sum(coalesce(cost_usd, 0)), 6) AS cost_usd
FROM graph_extractions GROUP BY 1, 2, 3 ORDER BY 1, 2, 3;
SELECT 'cache rows of production jobs' AS check, count(*) FROM graph_extractions g JOIN ai_jobs j ON j.id = g.job_id
  WHERE j.kind = 'graph_extract' AND j.payload ? 'policy'
UNION ALL SELECT 'cache rows with an unknown job', count(*) FROM graph_extractions g WHERE g.job_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM ai_jobs j WHERE j.id = g.job_id)
UNION ALL SELECT 'duplicate inputs (must be 0)', count(*) FROM (SELECT input_hash FROM graph_extractions GROUP BY input_hash, model, prompt_version HAVING count(*) > 1) d
UNION ALL SELECT 'cache rows with an empty response', count(*) FROM graph_extractions WHERE response = '';
