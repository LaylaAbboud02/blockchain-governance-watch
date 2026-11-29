-- Milestone 5, Site B: for headless-browser sites, fetches.body holds the
-- rendered DOM the document was extracted from, and initial_body the page
-- as the site served it, before rendering (D-63). NULL for plain-HTTP
-- fetches and for every fetch stored before this migration.
-- Additive only.

-- +goose Up
ALTER TABLE fetches ADD COLUMN initial_body BYTEA;

-- +goose Down
ALTER TABLE fetches DROP COLUMN initial_body;
