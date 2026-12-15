-- +goose Up
ALTER TABLE placements ADD COLUMN role text NULL;
ALTER TABLE placements
	ADD CONSTRAINT placements_role_not_blank CHECK (role IS NULL OR btrim(role) <> '');
CREATE UNIQUE INDEX placements_client_candidate_role_uniq
	ON placements (client_id, candidate_id, lower(btrim(role)))
	WHERE role IS NOT NULL;

-- The view was expanded at creation time and does not pick up role otherwise.
CREATE OR REPLACE VIEW active_placements AS
SELECT * FROM placements
WHERE start_date <= current_date
  AND (end_date IS NULL OR end_date >= current_date);

-- +goose Down
DROP VIEW active_placements;
DROP INDEX placements_client_candidate_role_uniq;
ALTER TABLE placements DROP CONSTRAINT placements_role_not_blank;
ALTER TABLE placements DROP COLUMN role;
CREATE VIEW active_placements AS
SELECT * FROM placements
WHERE start_date <= current_date
  AND (end_date IS NULL OR end_date >= current_date);
