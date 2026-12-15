-- Phase 2: the GraphRAG knowledge graph (graph/ontology.md, D-96, D-100).
-- Additive only: no existing table or row changes.
--
-- graph_nodes: one row per entity, keyed by the ontology's normalized key
-- (BIP-341, bip-author:pieter wuille, ethereum:glamsterdam). page_id links a
-- document's own node (a BIP, a call, a thread) to its page.
-- graph_aliases: every original spelling seen for a node, with its
-- normalized form, for entity-resolution review and lookup.
-- graph_edges: one canonical edge per (type, source, target). Qualifiers
-- (TARGETS stage and role, SUPERSEDES state, PARTICIPATED_IN role) live on
-- the evidence rows, so stage history is kept; graph_edge_view derives the
-- current values, mention_count and quoted_only from active evidence.
-- graph_evidence: the provenance of every edge, one row per supporting
-- source (structured field or chunk span). A page's new version replaces the
-- evidence of its old versions; edges left without evidence are deleted.
-- graph_extractions: the extraction cache. One row per exact model input
-- (hash of the request messages), model and prompt version: identical chunks
-- across versions are never sent twice, and a job interrupted mid-version
-- resumes without paying again for the chunks it finished.

-- +goose Up

CREATE TABLE graph_nodes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    type       TEXT        NOT NULL CHECK (type IN ('Proposal', 'Contributor', 'Concept', 'Upgrade', 'DeveloperCall', 'ForumThread')),
    key        TEXT        NOT NULL CHECK (key <> ''),
    name       TEXT        NOT NULL,
    props      JSONB       NOT NULL DEFAULT '{}',
    page_id    BIGINT REFERENCES pages (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (type, key)
);

CREATE TABLE graph_aliases (
    node_id    BIGINT      NOT NULL REFERENCES graph_nodes (id) ON DELETE CASCADE,
    alias      TEXT        NOT NULL,
    norm       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, alias)
);

CREATE INDEX graph_aliases_norm_idx ON graph_aliases (norm);

CREATE TABLE graph_edges (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    type       TEXT        NOT NULL CHECK (type IN ('AUTHORED', 'DEPENDS_ON', 'SUPERSEDES', 'REFERENCES', 'DISCUSSES', 'SPECIFIES', 'TARGETS', 'PARTICIPATED_IN')),
    source_id  BIGINT      NOT NULL REFERENCES graph_nodes (id),
    target_id  BIGINT      NOT NULL REFERENCES graph_nodes (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (type, source_id, target_id),
    CHECK (source_id <> target_id)
);

CREATE INDEX graph_edges_target_idx ON graph_edges (target_id);

CREATE TABLE graph_extractions (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    input_hash     TEXT        NOT NULL,
    model          TEXT        NOT NULL,
    prompt_version TEXT        NOT NULL,
    content_hash   TEXT        NOT NULL,
    response       TEXT        NOT NULL,
    finish_reason  TEXT        NOT NULL,
    input_tokens   INT,
    output_tokens  INT,
    cost_usd       NUMERIC(12, 6),
    job_id         BIGINT REFERENCES ai_jobs (id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (input_hash, model, prompt_version)
);

CREATE TABLE graph_evidence (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    edge_id             BIGINT      NOT NULL REFERENCES graph_edges (id) ON DELETE CASCADE,
    page_id             BIGINT      NOT NULL REFERENCES pages (id),
    document_version_id BIGINT      NOT NULL REFERENCES document_versions (id),
    chunk_id            BIGINT REFERENCES chunks (id),
    url                 TEXT        NOT NULL,
    source_kind         TEXT        NOT NULL CHECK (source_kind IN ('structured_metadata', 'spec_text', 'forum_post', 'forum_quote', 'transcript_machine', 'editorial_ai')),
    method              TEXT        NOT NULL CHECK (method IN ('structured', 'mention', 'model')),
    supporting_text     TEXT        NOT NULL CHECK (supporting_text <> ''),
    span_start          INT,
    span_end            INT,
    field_path          TEXT,
    quoted              BOOLEAN     NOT NULL DEFAULT false,
    mentions            INT         NOT NULL DEFAULT 1 CHECK (mentions > 0),
    stage               TEXT CHECK (stage IN ('proposed', 'considered', 'scheduled', 'declined', 'activated')),
    state               TEXT CHECK (state IN ('proposed', 'confirmed')),
    role                TEXT CHECK (role IN ('headliner', 'speaker', 'poster', 'thread_starter')),
    evidence_date       DATE,
    extraction_id       BIGINT REFERENCES graph_extractions (id),
    model               TEXT,
    prompt_version      TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- A chunk span, or a structured field path; never neither.
    CHECK ((span_start IS NULL) = (span_end IS NULL) AND (span_start IS NULL OR (span_start >= 0 AND span_start < span_end))),
    CHECK ((chunk_id IS NOT NULL AND span_start IS NOT NULL) OR field_path IS NOT NULL),
    -- Model evidence names its model and prompt; other evidence never does.
    CHECK ((method = 'model') = (model IS NOT NULL AND prompt_version IS NOT NULL AND extraction_id IS NOT NULL)),
    CHECK (NOT quoted OR source_kind = 'forum_quote')
);

CREATE INDEX graph_evidence_edge_idx ON graph_evidence (edge_id);
CREATE INDEX graph_evidence_page_idx ON graph_evidence (page_id, document_version_id);

-- Current edge properties, derived from evidence. TARGETS: the stage of the
-- latest dated evidence (ties: the furthest stage), headliner when any
-- evidence says so. SUPERSEDES: confirmed when any evidence confirms it.
-- PARTICIPATED_IN: thread_starter over poster over speaker. DISCUSSES:
-- mention_count sums each chunk's mentions once; quoted_only when every
-- piece of evidence lies inside forum quotations.
CREATE VIEW graph_edge_view AS
SELECT e.id, e.type, e.source_id, e.target_id,
       (SELECT ev.stage FROM graph_evidence ev WHERE ev.edge_id = e.id AND ev.stage IS NOT NULL
        ORDER BY ev.evidence_date DESC NULLS LAST,
                 array_position(ARRAY['proposed', 'considered', 'scheduled', 'declined', 'activated'], ev.stage) DESC
        LIMIT 1) AS stage,
       CASE WHEN e.type = 'SUPERSEDES' THEN
            CASE WHEN bool_or(x.state = 'confirmed') THEN 'confirmed' ELSE 'proposed' END END AS state,
       CASE WHEN e.type = 'TARGETS' THEN CASE WHEN bool_or(x.role = 'headliner') THEN 'headliner' END
            WHEN e.type = 'PARTICIPATED_IN' THEN
            CASE WHEN bool_or(x.role = 'thread_starter') THEN 'thread_starter'
                 WHEN bool_or(x.role = 'poster') THEN 'poster' ELSE 'speaker' END END AS role,
       (SELECT coalesce(sum(m), 0) FROM (SELECT max(ev.mentions) AS m FROM graph_evidence ev WHERE ev.edge_id = e.id
                                     GROUP BY ev.document_version_id, ev.chunk_id, ev.field_path) per_source)::int AS mention_count,
       bool_and(x.quoted) AS quoted_only,
       count(*)::int AS evidence_count
FROM graph_edges e JOIN graph_evidence x ON x.edge_id = e.id
GROUP BY e.id;

-- +goose Down

DROP VIEW graph_edge_view;
DROP TABLE graph_evidence;
DROP TABLE graph_extractions;
DROP TABLE graph_edges;
DROP TABLE graph_aliases;
DROP TABLE graph_nodes;
