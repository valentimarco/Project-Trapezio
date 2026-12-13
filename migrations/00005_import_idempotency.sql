-- +goose Up
-- Idempotency keys: a client can repeat POST /uploads with the same
-- Idempotency-Key and get the same import back instead of a second one.
-- The key is free again once its import failed or was cancelled (the partial
-- index only holds it while the import is live), and a repeated tus finish
-- callback still deduplicates by upload_id.
ALTER TABLE import_jobs ADD COLUMN idempotency_key text;

CREATE UNIQUE INDEX import_jobs_idempotency_key_idx ON import_jobs (idempotency_key)
	WHERE idempotency_key IS NOT NULL AND status NOT IN ('failed', 'cancelled');

-- The pipeline's stage pre/post events ride the notifications table too.
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'gyver_stage';
