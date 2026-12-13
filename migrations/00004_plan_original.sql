-- +goose Up
-- The plan as the profile stage proposed it (LLM proposal, remembered mapping
-- or the empty fallback), before any user edit. import_sheets.plan is the
-- working plan the user edits in review; plan_original stays frozen so
-- telemetry can measure how much the user changed the proposal
-- (columns_changed on import_plan_confirmed).
ALTER TABLE import_sheets ADD COLUMN plan_original jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE import_sheets DROP COLUMN plan_original;
