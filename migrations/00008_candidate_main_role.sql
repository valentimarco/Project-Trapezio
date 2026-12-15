-- +goose Up
ALTER TABLE candidates RENAME COLUMN role TO main_role;

-- Stored mappings/plans and in-flight imports still name the old target.
UPDATE import_mappings
SET plan = replace(plan::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE plan::text LIKE '%"candidate.role"%';

UPDATE import_sheets
SET plan = replace(plan::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE plan::text LIKE '%"candidate.role"%';

UPDATE import_sheets
SET plan_original = replace(plan_original::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE plan_original::text LIKE '%"candidate.role"%';

UPDATE staged_rows
SET data = replace(data::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE data::text LIKE '%"candidate.role"%';

UPDATE staged_rows
SET issues = replace(issues::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE issues::text LIKE '%"candidate.role"%';

UPDATE import_matches
SET expected = replace(expected::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE expected IS NOT NULL AND expected::text LIKE '%"candidate.role"%';

-- The candidate's match attribute key is the short name "role"; other
-- entities keep their own keys, so rename it only on candidate matches.
UPDATE import_matches
SET attributes = jsonb_set(attributes - 'role', '{main_role}', attributes -> 'role')
WHERE entity = 'candidate' AND attributes ? 'role';

UPDATE import_records
SET data = replace(data::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE data::text LIKE '%"candidate.role"%';

UPDATE import_records
SET expected = replace(expected::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE expected IS NOT NULL AND expected::text LIKE '%"candidate.role"%';

UPDATE import_conflicts
SET field = 'candidate.main_role'
WHERE field = 'candidate.role';

UPDATE notifications
SET payload = replace(payload::text, '"candidate.role"', '"candidate.main_role"')::jsonb
WHERE payload::text LIKE '%"candidate.role"%';

-- +goose Down
ALTER TABLE candidates RENAME COLUMN main_role TO role;

UPDATE import_mappings
SET plan = replace(plan::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE plan::text LIKE '%"candidate.main_role"%';

UPDATE import_sheets
SET plan = replace(plan::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE plan::text LIKE '%"candidate.main_role"%';

UPDATE import_sheets
SET plan_original = replace(plan_original::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE plan_original::text LIKE '%"candidate.main_role"%';

UPDATE staged_rows
SET data = replace(data::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE data::text LIKE '%"candidate.main_role"%';

UPDATE staged_rows
SET issues = replace(issues::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE issues::text LIKE '%"candidate.main_role"%';

UPDATE import_matches
SET expected = replace(expected::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE expected IS NOT NULL AND expected::text LIKE '%"candidate.main_role"%';

UPDATE import_matches
SET attributes = jsonb_set(attributes - 'main_role', '{role}', attributes -> 'main_role')
WHERE entity = 'candidate' AND attributes ? 'main_role';

UPDATE import_records
SET data = replace(data::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE data::text LIKE '%"candidate.main_role"%';

UPDATE import_records
SET expected = replace(expected::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE expected IS NOT NULL AND expected::text LIKE '%"candidate.main_role"%';

UPDATE import_conflicts
SET field = 'candidate.role'
WHERE field = 'candidate.main_role';

UPDATE notifications
SET payload = replace(payload::text, '"candidate.main_role"', '"candidate.role"')::jsonb
WHERE payload::text LIKE '%"candidate.main_role"%';
