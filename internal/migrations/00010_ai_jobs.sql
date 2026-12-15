-- Phase 2: durable AI jobs, their events and the usage ledger (D-91, D-93).
-- Additive only.
--
-- ai_jobs is the source of truth for every queued AI operation; Asynq only
-- carries the job ID. dedupe_key makes submission idempotent (for example
-- one indexing job per version, configuration and embedding space).
-- ai_job_events is the ordered progress log that SSE replays (seq).
-- ai_usage is the budget ledger: a call first inserts a 'reserved' row with
-- its estimated cost, then settles it with the reported usage or releases it
-- when the call certainly did not happen. Reserved rows count as spent.

-- +goose Up

CREATE TABLE ai_jobs (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind             TEXT        NOT NULL,
    queue            TEXT        NOT NULL CHECK (queue IN ('ai-index', 'ai-query')),
    state            TEXT        NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'queued', 'running', 'retrying', 'succeeded', 'failed', 'canceled')),
    payload          JSONB       NOT NULL,
    result           JSONB,
    error            TEXT,
    error_class      TEXT,
    attempts         INT         NOT NULL DEFAULT 0,
    max_attempts     INT         NOT NULL CHECK (max_attempts > 0),
    dedupe_key       TEXT UNIQUE,
    created_by       TEXT,
    cancel_requested BOOLEAN     NOT NULL DEFAULT false,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ
);

CREATE INDEX ai_jobs_state_idx ON ai_jobs (state, updated_at);

CREATE TABLE ai_job_events (
    job_id     BIGINT      NOT NULL REFERENCES ai_jobs (id) ON DELETE CASCADE,
    seq        INT         NOT NULL,
    kind       TEXT        NOT NULL,
    data       JSONB       NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (job_id, seq)
);

CREATE TABLE ai_usage (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    job_id            BIGINT REFERENCES ai_jobs (id),
    operation         TEXT          NOT NULL CHECK (operation IN ('embed', 'extract', 'answer')),
    provider          TEXT          NOT NULL,
    model             TEXT          NOT NULL,
    state             TEXT          NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved', 'settled', 'released')),
    reserved_usd      NUMERIC(12, 6) NOT NULL CHECK (reserved_usd >= 0),
    cost_usd          NUMERIC(12, 6) CHECK (cost_usd >= 0),
    cost_reported     BOOLEAN       NOT NULL DEFAULT false,
    input_tokens      INT,
    output_tokens     INT,
    reasoning_tokens  INT,
    requests          INT           NOT NULL DEFAULT 1,
    created_at        TIMESTAMPTZ   NOT NULL DEFAULT now(),
    settled_at        TIMESTAMPTZ,
    CHECK ((state = 'settled') = (cost_usd IS NOT NULL))
);

CREATE INDEX ai_usage_job_idx ON ai_usage (job_id);

-- +goose Down

DROP TABLE ai_usage;
DROP TABLE ai_job_events;
DROP TABLE ai_jobs;
