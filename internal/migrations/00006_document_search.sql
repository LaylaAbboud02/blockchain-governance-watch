-- Milestone 6: PostgreSQL full-text search over cleaned documents (O-6,
-- D-66). Additive only: no existing row is changed except for the new,
-- computed column.
--
-- search_vector is a STORED generated column, so PostgreSQL computes it for
-- every existing version when this migration runs (the stored documents
-- become searchable at once) and for every version inserted later (new
-- versions are searchable automatically, without any change to the worker).
--
-- Weights: the title is A, the content blocks are B, so title matches rank
-- higher. The 'english' configuration stems words ("proposals" matches
-- "proposal"). At most the first 500,000 characters of a version's block
-- text are indexed. A tsvector holds at most 1 MB of lexemes and positions,
-- and dense text (many distinct multibyte words, hyphenated compounds) can
-- exceed that well within 500,000 characters; bgw_search_vector then
-- indexes a shorter prefix, so indexing never makes a document insert fail.

-- +goose Up

-- bgw_blocks_text returns the searchable text of a version's content blocks
-- in reading order: each block's text (paragraphs, headings, code, quotes),
-- list items, table header cells and table cells, one per line. Block type
-- names and other JSON keys are not included, so searching "table" does not
-- match every document that has a table. Pure function of its argument:
-- IMMUTABLE, as a generated column requires.
-- +goose StatementBegin
CREATE FUNCTION bgw_blocks_text(blocks jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $$
    SELECT coalesce(string_agg(part.value, E'\n' ORDER BY b.ord, part.ord), '')
    FROM jsonb_array_elements(CASE WHEN jsonb_typeof(blocks) = 'array' THEN blocks ELSE '[]'::jsonb END)
         WITH ORDINALITY AS b(block, ord)
    CROSS JOIN LATERAL (
        SELECT b.block ->> 'text', 0::bigint
        WHERE jsonb_typeof(b.block -> 'text') = 'string'
        UNION ALL
        SELECT i.value, i.ord
        FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(b.block -> 'items') = 'array'
                                            THEN b.block -> 'items' ELSE '[]'::jsonb END)
             WITH ORDINALITY AS i(value, ord)
        UNION ALL
        SELECT h.value, 1000000 + h.ord
        FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(b.block -> 'header') = 'array'
                                            THEN b.block -> 'header' ELSE '[]'::jsonb END)
             WITH ORDINALITY AS h(value, ord)
        UNION ALL
        SELECT c.value, 2000000 + r.ord * 10000 + c.ord
        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(b.block -> 'rows') = 'array'
                                       THEN b.block -> 'rows' ELSE '[]'::jsonb END)
             WITH ORDINALITY AS r(cells, ord)
        CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(r.cells) = 'array'
                                                          THEN r.cells ELSE '[]'::jsonb END)
             WITH ORDINALITY AS c(value, ord)
    ) AS part(value, ord)
    WHERE part.value <> ''
$$;
-- +goose StatementEnd

-- bgw_search_vector is the version's weighted search vector: title (A)
-- and the first 500,000 characters of the block text (B). If that exceeds
-- the 1 MB tsvector limit (program_limit_exceeded), it retries with half the
-- prefix until it fits; an empty prefix always fits, so it cannot fail on
-- size. Titles are at most 500 bytes (document validation). Any other error
-- is raised as usual. IMMUTABLE: it depends only on its arguments.
-- +goose StatementBegin
CREATE FUNCTION bgw_search_vector(title text, blocks jsonb) RETURNS tsvector
LANGUAGE plpgsql IMMUTABLE
AS $$
DECLARE
    content text := bgw_blocks_text(blocks);
    max_chars integer := 500000;
BEGIN
    LOOP
        BEGIN
            RETURN setweight(to_tsvector('english'::regconfig, coalesce(title, '')), 'A') ||
                   setweight(to_tsvector('english'::regconfig, left(coalesce(content, ''), max_chars)), 'B');
        EXCEPTION WHEN program_limit_exceeded THEN
            IF max_chars = 0 THEN
                RAISE;
            END IF;
            max_chars := max_chars / 2;
        END;
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER TABLE document_versions
    ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (bgw_search_vector(title, blocks)) STORED;

CREATE INDEX document_versions_search_idx ON document_versions USING GIN (search_vector);

-- +goose Down

DROP INDEX document_versions_search_idx;
ALTER TABLE document_versions DROP COLUMN search_vector;
DROP FUNCTION bgw_search_vector(text, jsonb);
DROP FUNCTION bgw_blocks_text(jsonb);
