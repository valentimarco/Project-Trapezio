-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;

-- unaccent() is STABLE, not IMMUTABLE; this wrapper pins the dictionary so it can be used in indexes.
-- +goose StatementBegin
CREATE FUNCTION f_unaccent(text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT
AS $$ SELECT public.unaccent('public.unaccent', $1) $$;
-- +goose StatementEnd

-- Normalized match keys (name-only). The one definition used by resolve, diff, row-fix SQL and the indexes.

-- Company: lowercase, unaccent, drop dots and apostrophes, other punctuation to space,
-- collapse whitespace, strip trailing legal-form suffixes (spa, srl, snc, ltd, gmbh, ...).
-- +goose StatementBegin
CREATE FUNCTION norm_company(name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT btrim(regexp_replace(
    regexp_replace(
      regexp_replace(
        regexp_replace(lower(public.f_unaccent(coalesce(name, ''))), '[.'']', '', 'g'),
        '[^[:alnum:]]+', ' ', 'g'),
      '\s+', ' ', 'g'),
    '(\s+(spa|srl|srls|snc|sas|sapa|ltd|gmbh|llc|inc|plc|bv|nv))+\s*$', '', 'g'))
$$;
-- +goose StatementEnd

-- Person: "first last", lowercase, unaccent, punctuation to space, collapsed whitespace.
-- +goose StatementBegin
CREATE FUNCTION norm_person(first_name text, last_name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT btrim(regexp_replace(
    regexp_replace(
      lower(public.f_unaccent(coalesce(first_name, '') || ' ' || coalesce(last_name, ''))),
      '[^[:alnum:]]+', ' ', 'g'),
    '\s+', ' ', 'g'))
$$;
-- +goose StatementEnd

-- Account manager: name only.
-- +goose StatementBegin
CREATE FUNCTION norm_am(name text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
  SELECT btrim(regexp_replace(
    regexp_replace(lower(public.f_unaccent(coalesce(name, ''))), '[^[:alnum:]]+', ' ', 'g'),
    '\s+', ' ', 'g'))
$$;
-- +goose StatementEnd

-- Shared updated_at trigger function.
-- +goose StatementBegin
CREATE FUNCTION touch_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION touch_updated_at();
DROP FUNCTION norm_am(text);
DROP FUNCTION norm_person(text, text);
DROP FUNCTION norm_company(text);
DROP FUNCTION f_unaccent(text);
DROP EXTENSION unaccent;
DROP EXTENSION pg_trgm;
