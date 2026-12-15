-- +goose Up
-- A placement is active when it is signed and has not ended. The start date is
-- ignored: it is often unknown (imported rows) or still ahead of an assignment
-- that already exists.
CREATE OR REPLACE VIEW active_placements AS
SELECT * FROM placements
WHERE signed_at <= current_date
  AND (end_date IS NULL OR end_date >= current_date);

-- +goose Down
CREATE OR REPLACE VIEW active_placements AS
SELECT * FROM placements
WHERE start_date <= current_date
  AND (end_date IS NULL OR end_date >= current_date);
