-- +goose Up
-- Billing runs: one row per calculation pass. A partial unique index allows
-- only one live (queued/running) run at a time; invoices created or touched
-- by a run point back to it.

CREATE TABLE billing_runs (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  trigger       text NOT NULL CHECK (trigger IN ('manual', 'import_commit', 'schedule')),
  status        text NOT NULL DEFAULT 'queued'
    CHECK (status IN ('queued', 'running', 'completed', 'failed')),
  import_job_id uuid NULL REFERENCES import_jobs (id) ON DELETE SET NULL,
  counts        jsonb NOT NULL DEFAULT '{}',
  error         text NULL,
  started_at    timestamptz NULL,
  finished_at   timestamptz NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX billing_runs_one_live_idx ON billing_runs ((true))
  WHERE status IN ('queued', 'running');
CREATE INDEX billing_runs_created_at_idx ON billing_runs (created_at DESC, id DESC);

ALTER TABLE invoices
  ADD CONSTRAINT invoices_billing_run_id_fkey
  FOREIGN KEY (billing_run_id) REFERENCES billing_runs (id) ON DELETE SET NULL;
CREATE INDEX invoices_billing_run_id_idx ON invoices (billing_run_id)
  WHERE billing_run_id IS NOT NULL;

-- +goose Down
DROP INDEX invoices_billing_run_id_idx;
ALTER TABLE invoices DROP CONSTRAINT invoices_billing_run_id_fkey;
DROP TABLE billing_runs;
