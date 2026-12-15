-- Phase 2: chunks and embeddings (D-94, D-95). Additive only: no existing
-- table or row changes.
--
-- chunks: the chunks of one document version under one chunking
-- configuration (A or B) and chunker version. evidence_text is the faithful
-- source text; embedding_text is what the embedding model receives (title
-- and heading context, cleaned timestamps, redactions). source_spans maps
-- the evidence back to the stored blocks or fields. Retrieval joins the
-- latest version of each page at query time, so the chunks of an obsolete
-- version are never returned as current.
--
-- embeddings: one vector per embedding space and exact input text. The space
-- names everything that changes a vector (model, provider routing,
-- dimensions, parameters), so vectors of different spaces are never compared
-- and identical text is embedded once (the cache). The vector column has no
-- fixed dimension so a later space can differ; a CHECK ties it to dims.

-- +goose Up

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE chunks (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    document_version_id BIGINT      NOT NULL REFERENCES document_versions (id),
    page_id             BIGINT      NOT NULL REFERENCES pages (id),
    site                TEXT        NOT NULL,
    url                 TEXT        NOT NULL,
    chunk_config        TEXT        NOT NULL CHECK (chunk_config IN ('A', 'B')),
    chunker_version     INT         NOT NULL,
    ord                 INT         NOT NULL CHECK (ord >= 0),
    kind                TEXT        NOT NULL CHECK (kind IN ('content', 'metadata')),
    provenance          TEXT        NOT NULL,
    heading_path        TEXT[]      NOT NULL,
    block_start         INT,
    block_end           INT,
    source_spans        JSONB       NOT NULL,
    context_text        TEXT        NOT NULL,
    evidence_text       TEXT        NOT NULL CHECK (evidence_text <> ''),
    embedding_text      TEXT        NOT NULL CHECK (embedding_text <> ''),
    content_hash        TEXT        NOT NULL,
    embedding_hash      TEXT        NOT NULL,
    token_estimate      INT         NOT NULL CHECK (token_estimate > 0),
    flags               TEXT[]      NOT NULL DEFAULT '{}',
    -- Phase 1's full-text configuration at chunk level: the context
    -- (title and headings) weighs A, the evidence B (D-66).
    search_vector       tsvector    GENERATED ALWAYS AS (
        setweight(to_tsvector('english'::regconfig, context_text), 'A') ||
        setweight(to_tsvector('english'::regconfig, evidence_text), 'B')) STORED,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (document_version_id, chunk_config, chunker_version, ord),
    CHECK ((block_start IS NULL) = (block_end IS NULL) AND (block_start IS NULL OR block_start <= block_end))
);

CREATE INDEX chunks_version_idx ON chunks (document_version_id, chunk_config, chunker_version);
CREATE INDEX chunks_page_idx ON chunks (page_id);
CREATE INDEX chunks_search_idx ON chunks USING GIN (search_vector);

CREATE TABLE embeddings (
    space        TEXT        NOT NULL,
    text_hash    TEXT        NOT NULL,
    dims         INT         NOT NULL CHECK (dims > 0),
    embedding    vector      NOT NULL CHECK (vector_dims(embedding) = dims),
    input_tokens INT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (space, text_hash)
);

-- +goose Down

DROP TABLE embeddings;
DROP TABLE chunks;
DROP EXTENSION IF EXISTS vector;
