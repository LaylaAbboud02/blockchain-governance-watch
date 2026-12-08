-- Expected changes of an evaluation run (M3, docs/phase2/m3-evaluation-plan.md
-- §3.1), reconciled against the run's baseline: the highest ai_jobs and
-- ai_usage IDs before the run. Read-only.
--   docker exec -i -e BASE_JOB=<id> -e BASE_USAGE=<id> bgw-p2-postgres-1 sh -c \
--     'psql -X -q -A -t -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v base_job="$BASE_JOB" -v base_usage="$BASE_USAGE"' < scripts/phase2/eval-reconcile.sql
--
-- A settled call is "answered" when the provider responded (tokens, the
-- serving provider or a generation ID recorded) and "unanswered" when it was
-- sent without a response (its estimate kept); a released reservation was
-- never billed (rate_limited: HTTP 429; not_sent). As in aictl graph-verify.
SELECT 'ledger_total|' || coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0) FROM ai_usage;
SELECT 'query_embeddings|' || count(*) FROM embeddings e WHERE NOT EXISTS (SELECT 1 FROM chunks c WHERE c.embedding_hash = e.text_hash);
SELECT 'new_jobs|' || coalesce(kind, '') || '|' || coalesce(payload->>'mode', 'rag') || '|' || coalesce(payload->>'config', '') || '|' || state || '|' || count(*)
  FROM ai_jobs WHERE id > :base_job GROUP BY kind, payload->>'mode', payload->>'config', state ORDER BY 1;
SELECT 'new_usage|' || operation || '|' || state || '|' || class || '|' || provider || '|' || has_generation || '|' || count(*) || '|' || sum(amount)
  FROM (SELECT u.operation, u.state,
          CASE WHEN u.state = 'settled' AND (u.input_tokens > 0 OR u.served_by IS NOT NULL OR u.generation_id IS NOT NULL) THEN 'answered'
               WHEN u.state = 'settled' THEN 'unanswered'
               WHEN u.state = 'released' THEN 'released:' || coalesce(u.release_reason, '')
               ELSE 'open' END AS class,
          coalesce(lower(u.served_by), '-') AS provider, (u.generation_id IS NOT NULL)::text AS has_generation,
          CASE u.state WHEN 'settled' THEN u.cost_usd WHEN 'reserved' THEN u.reserved_usd ELSE 0 END AS amount
        FROM ai_usage u WHERE u.id > :base_usage) x
  GROUP BY operation, state, class, provider, has_generation ORDER BY 1;
SELECT 'usage_outside_run|' || count(*) FROM ai_usage u LEFT JOIN ai_jobs j ON j.id = u.job_id
  WHERE u.id > :base_usage AND (j.id IS NULL OR j.kind <> 'ask' OR j.id <= :base_job OR u.operation = 'extract');
SELECT 'run_spent|' || coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0) FROM ai_usage WHERE id > :base_usage;
SELECT 'ask_job_cost|' || mode || '|' || count(*) || '|' || coalesce(sum(cost), 0)
  FROM (SELECT coalesce(payload->>'mode', 'rag') AS mode, (result->'usage'->>'cost_usd')::numeric AS cost
        FROM ai_jobs WHERE id > :base_job AND kind = 'ask') x GROUP BY mode ORDER BY 1;
