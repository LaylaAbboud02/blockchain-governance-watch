-- Milestone 3, Checkpoint A: crawl limits and mode, discovered-URL parents,
-- and the links each page contains (D-42, D-43, D-48).
-- Additive only: existing rows keep their data and get the defaults below.

-- +goose Up

-- max_depth defaults to 0 (seed URLs only), which is what every crawl before
-- this migration did. New crawls set their limits explicitly at submission.
ALTER TABLE crawls
    ADD COLUMN mode      TEXT    NOT NULL DEFAULT 'full' CHECK (mode IN ('full', 'incremental')),
    ADD COLUMN max_pages INTEGER NOT NULL DEFAULT 1000   CHECK (max_pages >= 1),
    ADD COLUMN max_depth INTEGER NOT NULL DEFAULT 0      CHECK (max_depth >= 0);

-- The crawl URL whose page linked to this one; NULL for seed URLs.
ALTER TABLE crawl_urls
    ADD COLUMN parent_id BIGINT REFERENCES crawl_urls (id);

-- Links found on a page (T4-11): source page, normalized target URL, link
-- text. One row per distinct (source, target, text); re-crawls only move
-- last_seen_fetch_id, so a repeated job never adds rows.
CREATE TABLE page_links (
    id                  BIGINT  GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_page_id      BIGINT  NOT NULL REFERENCES pages (id),
    target_url          TEXT    NOT NULL CHECK (target_url <> ''),
    link_text           TEXT    NOT NULL DEFAULT '',
    internal            BOOLEAN NOT NULL,
    first_seen_fetch_id BIGINT  NOT NULL REFERENCES fetches (id),
    last_seen_fetch_id  BIGINT  NOT NULL REFERENCES fetches (id),
    UNIQUE (source_page_id, target_url, link_text)
);

-- "Which pages link to this URL?"
CREATE INDEX page_links_target_idx ON page_links (target_url);

-- +goose Down

DROP TABLE page_links;
ALTER TABLE crawl_urls DROP COLUMN parent_id;
ALTER TABLE crawls DROP COLUMN mode, DROP COLUMN max_pages, DROP COLUMN max_depth;
