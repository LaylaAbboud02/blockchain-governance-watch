-- Milestone 3, Checkpoint E1: site-wide crawl stops (D-51 to D-53).
-- A stop blocks every request to a site, from every worker, until a person
-- resumes it. Rows are never deleted: a resumed stop keeps its history.
-- Additive only.

-- +goose Up

CREATE TABLE site_stops (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site         TEXT        NOT NULL CHECK (site <> ''),
    kind         TEXT        NOT NULL
                             CHECK (kind IN ('forbidden', 'challenge', 'auth', 'legal', 'retry_after', 'throttled', 'manual')),
    reason       TEXT        NOT NULL CHECK (btrim(reason) <> ''),
    url          TEXT,
    status_code  INTEGER     CHECK (status_code BETWEEN 100 AND 599),
    evidence     JSONB       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(evidence) = 'object'),
    stopped_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    cleared_at   TIMESTAMPTZ,
    cleared_note TEXT,
    CHECK ((cleared_at IS NULL) = (cleared_note IS NULL)),
    CHECK (cleared_note IS NULL OR btrim(cleared_note) <> '')
);

-- At most one active stop per site: workers that detect a problem at the
-- same time record exactly one stop.
CREATE UNIQUE INDEX site_stops_active_idx ON site_stops (site) WHERE cleared_at IS NULL;

-- +goose Down

DROP TABLE site_stops;
