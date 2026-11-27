-- Milestone 3, Checkpoint C: remember each link's follow decision, so a page
-- answered with HTTP 304 can continue discovery from its stored links
-- without a body to re-run the site's link rules on (D-48).
-- Additive only: existing links get 0 (record only).

-- +goose Up

-- 0 = record only, 1 = follow (depth + 1), 2 = follow at the same depth
-- (pagination); the values of sites.FollowKind.
ALTER TABLE page_links
    ADD COLUMN follow SMALLINT NOT NULL DEFAULT 0 CHECK (follow IN (0, 1, 2));

-- The link set of one fetch: discovery after a 304 reads the links last
-- seen by the page's latest successful fetch.
CREATE INDEX page_links_last_seen_idx ON page_links (source_page_id, last_seen_fetch_id);

-- +goose Down

DROP INDEX page_links_last_seen_idx;
ALTER TABLE page_links DROP COLUMN follow;
