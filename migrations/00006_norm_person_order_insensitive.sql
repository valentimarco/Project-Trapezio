-- +goose Up
-- Person keys ignore name order: sheets write "Name Surname" and "Surname Name"
-- for the same person, and an ordered key split them into two candidates. The
-- normalized tokens are sorted, so both spellings give one key ("andrea
-- fabbri"); a compound surname stays several tokens ("de luca mario").
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION norm_person(first_name text, last_name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT coalesce(string_agg(t, ' ' ORDER BY t), '')
  FROM regexp_split_to_table(
    regexp_replace(
      lower(public.f_unaccent(coalesce(first_name, '') || ' ' || coalesce(last_name, ''))),
      '[^[:alnum:]]+', ' ', 'g'),
    ' ') AS t
  WHERE t <> ''
$$;
-- +goose StatementEnd

-- The sorted key costs about twice the ordered one, and the trigram index
-- rechecks recompute an expression key for every candidate a probe returns:
-- keep the key in a stored column (computed once per write) and index that.
DROP INDEX candidates_name_trgm_idx;
DROP INDEX candidates_name_norm_idx;
ALTER TABLE candidates
	ADD COLUMN name_key text GENERATED ALWAYS AS (norm_person(first_name, last_name)) STORED;
CREATE INDEX candidates_name_trgm_idx ON candidates USING gin (name_key gin_trgm_ops);
CREATE INDEX candidates_name_norm_idx ON candidates (name_key);

-- +goose Down
DROP INDEX candidates_name_trgm_idx;
DROP INDEX candidates_name_norm_idx;
ALTER TABLE candidates DROP COLUMN name_key;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION norm_person(first_name text, last_name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT btrim(regexp_replace(
    regexp_replace(
      lower(public.f_unaccent(coalesce(first_name, '') || ' ' || coalesce(last_name, ''))),
      '[^[:alnum:]]+', ' ', 'g'),
    '\s+', ' ', 'g'))
$$;
-- +goose StatementEnd

CREATE INDEX candidates_name_trgm_idx ON candidates USING gin (norm_person(first_name, last_name) gin_trgm_ops);
CREATE INDEX candidates_name_norm_idx ON candidates (norm_person(first_name, last_name));
