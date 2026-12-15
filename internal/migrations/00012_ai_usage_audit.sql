-- Phase 2: per-call audit evidence in the budget ledger. A settled paid call
-- records the provider's generation ID and the upstream provider that served
-- it, so strict-ZDR routing can be audited per request at scale (not only
-- through the synthetic probe). A released reservation records why it was
-- released: the request was never sent, or the provider rejected it with
-- HTTP 429 (not billed). Additive only.

-- +goose Up

ALTER TABLE ai_usage
    ADD COLUMN generation_id  TEXT,
    ADD COLUMN served_by      TEXT,
    ADD COLUMN release_reason TEXT;

-- +goose Down

ALTER TABLE ai_usage
    DROP COLUMN release_reason,
    DROP COLUMN served_by,
    DROP COLUMN generation_id;
