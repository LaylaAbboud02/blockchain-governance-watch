-- Phase 2: claims of embedding inputs in flight (D-95). Concurrent indexing
-- jobs that share a text (identical metadata or posts across documents and
-- configurations) must not all pay for it: a job embeds only the texts it
-- claimed; a claim held by a crashed job expires. No connection is held
-- during a provider call. Additive only.

-- +goose Up

CREATE TABLE embedding_claims (
    space         TEXT        NOT NULL,
    text_hash     TEXT        NOT NULL,
    claimed_until TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (space, text_hash)
);

-- +goose Down

DROP TABLE embedding_claims;
