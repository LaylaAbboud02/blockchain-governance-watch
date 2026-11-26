-- Milestone 2 schema (D-22). See docs/architecture.md §6 and §10.

-- +goose Up

-- One row per crawl run.
CREATE TABLE crawls (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site       TEXT        NOT NULL CHECK (site <> ''),
    status     TEXT        NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'finished')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- URLs to process in a crawl run. PostgreSQL is the source of truth for this
-- work; Asynq only distributes it. UNIQUE (crawl_id, url) is the shared
-- "seen" set (D-13).
CREATE TABLE crawl_urls (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    crawl_id    BIGINT      NOT NULL REFERENCES crawls (id),
    url         TEXT        NOT NULL CHECK (url <> ''),
    depth       INTEGER     NOT NULL DEFAULT 0 CHECK (depth >= 0),
    state       TEXT        NOT NULL DEFAULT 'pending'
                            CHECK (state IN ('pending', 'queued', 'done', 'failed')),
    last_error  TEXT,
    enqueued_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (crawl_id, url)
);

-- Supports the dispatcher's scan for pending and stale queued rows.
CREATE INDEX crawl_urls_dispatch_idx ON crawl_urls (state, enqueued_at)
    WHERE state IN ('pending', 'queued');

-- Stable identity of a document across crawl runs (the document ID).
CREATE TABLE pages (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site            TEXT        NOT NULL CHECK (site <> ''),
    url             TEXT        NOT NULL UNIQUE CHECK (url <> ''),
    first_seen_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_crawled_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Raw responses (T4-1). Insert-only: rows are never updated or deleted, so the
-- raw HTML behind a document version cannot change (D-23).
CREATE TABLE fetches (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    crawl_url_id  BIGINT      NOT NULL REFERENCES crawl_urls (id),
    page_id       BIGINT      NOT NULL REFERENCES pages (id),
    status_code   INTEGER     NOT NULL CHECK (status_code BETWEEN 100 AND 599),
    fetched_at    TIMESTAMPTZ NOT NULL,
    content_type  TEXT,
    etag          TEXT,
    last_modified TEXT,
    body          BYTEA       NOT NULL
);

CREATE INDEX fetches_crawl_url_id_idx ON fetches (crawl_url_id);
CREATE INDEX fetches_page_id_idx ON fetches (page_id);

-- Cleaned, validated content. A new version is created only when the content
-- hash changes (D-7). Old versions are kept.
CREATE TABLE document_versions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    page_id      BIGINT      NOT NULL REFERENCES pages (id),
    version      INTEGER     NOT NULL CHECK (version >= 1),
    title        TEXT        NOT NULL CHECK (btrim(title) <> ''),
    blocks       JSONB       NOT NULL
                             CHECK (jsonb_typeof(blocks) = 'array' AND jsonb_array_length(blocks) > 0),
    fields       JSONB       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(fields) = 'object'),
    content_hash TEXT        NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    fetch_id     BIGINT      NOT NULL REFERENCES fetches (id),
    crawled_at   TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (page_id, version)
);

-- +goose Down

DROP TABLE document_versions;
DROP TABLE fetches;
DROP TABLE pages;
DROP TABLE crawl_urls;
DROP TABLE crawls;
