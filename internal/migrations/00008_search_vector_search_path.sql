-- Phase 2: make logical dumps restorable (D-88). Corrects a Phase 1 gap.
--
-- pg_restore runs with an empty search_path (a pg_dump safety measure). The
-- generated document_versions.search_vector column is recomputed while the
-- rows are loaded, and bgw_search_vector (migration 6) calls bgw_blocks_text
-- without a schema, so a plain pg_restore of any dump failed with "function
-- bgw_blocks_text(jsonb) does not exist".
--
-- Pinning the function's search_path fixes this. pg_catalog comes first so
-- built-in functions can never be shadowed by objects in public. The function
-- body and every stored value are unchanged: no row is rewritten.
--
-- bgw_blocks_text itself needs no setting: it calls only built-in
-- functions, and leaving it without one keeps it inlinable in queries.

-- +goose Up

ALTER FUNCTION public.bgw_search_vector(text, jsonb) SET search_path = pg_catalog, public;

-- +goose Down

ALTER FUNCTION public.bgw_search_vector(text, jsonb) RESET search_path;
