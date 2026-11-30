-- Milestone 8: removed pages (T4-10, D-73).
-- A document page whose own URL answers 404 or 410 on a later crawl is
-- marked removed, never deleted: its versions and fetches stay. A later
-- successful fetch clears the mark. Additive only: existing pages start
-- not removed, and existing crawls did not re-check known pages.
-- crawls.recheck_known records an explicit opt-in: an incremental crawl
-- that also requests every page the site already has a document for.

-- +goose Up

ALTER TABLE pages
    ADD COLUMN removed_at       TIMESTAMPTZ,
    ADD COLUMN removed_fetch_id BIGINT REFERENCES fetches (id),
    ADD CONSTRAINT pages_removed_evidence CHECK ((removed_at IS NULL) = (removed_fetch_id IS NULL));

ALTER TABLE crawls
    ADD COLUMN recheck_known BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT crawls_recheck_incremental CHECK (NOT recheck_known OR mode = 'incremental');

-- +goose Down

ALTER TABLE crawls
    DROP CONSTRAINT crawls_recheck_incremental,
    DROP COLUMN recheck_known;

ALTER TABLE pages
    DROP CONSTRAINT pages_removed_evidence,
    DROP COLUMN removed_fetch_id,
    DROP COLUMN removed_at;
