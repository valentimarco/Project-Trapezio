-- +goose Up
CREATE TYPE import_status AS ENUM (
  'uploaded', 'profiling', 'awaiting_review', 'splitting', 'processing', 'resolving',
  'awaiting_matches', 'diffing', 'awaiting_commit', 'commit_queued', 'committing',
  'completed', 'failed', 'cancelled');
CREATE TYPE record_kind AS ENUM ('placement', 'subscription');
CREATE TYPE notification_kind AS ENUM (
  'review_ready', 'matches_ready', 'conflicts_ready', 'completed', 'failed', 'commit_failed', 'duplicate_upload');
CREATE TYPE conflict_kind AS ENUM ('db_vs_file', 'within_file');
CREATE TYPE conflict_entity AS ENUM ('client', 'placement', 'subscription', 'candidate', 'account_manager');
CREATE TYPE conflict_decision AS ENUM ('take_file', 'keep_db');
CREATE TYPE sheet_role AS ENUM ('records', 'continuation', 'skip');
CREATE TYPE chunk_status AS ENUM ('pending', 'processing', 'done', 'failed');
CREATE TYPE staged_row_status AS ENUM ('valid', 'needs_review', 'error', 'skipped');
CREATE TYPE match_entity AS ENUM ('client', 'candidate', 'account_manager');
CREATE TYPE match_decision AS ENUM ('pending', 'link', 'create', 'merge');

CREATE TABLE import_jobs (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  file_name             text NOT NULL,
  file_ext              text NOT NULL,
  file_size             bigint NOT NULL,
  upload_id             text NOT NULL UNIQUE,
  posthog_distinct_id   text NULL,
  posthog_session_id    text NULL,
  file_sha256           bytea NULL,
  duplicate_of          uuid NULL REFERENCES import_jobs (id) ON DELETE SET NULL,
  storage_key           text NOT NULL,
  status                import_status NOT NULL DEFAULT 'uploaded',
  committed_records     bigint NOT NULL DEFAULT 0,
  total_records         bigint NULL,
  error                 text NULL,
  report                jsonb NOT NULL DEFAULT '{}',
  total_rows            bigint NOT NULL DEFAULT 0,
  processed_rows        bigint NOT NULL DEFAULT 0,
  valid_rows            bigint NOT NULL DEFAULT 0,
  needs_review_rows     bigint NOT NULL DEFAULT 0,
  error_rows            bigint NOT NULL DEFAULT 0,
  skipped_rows          bigint NOT NULL DEFAULT 0,
  total_chunks          int NULL,
  done_chunks           int NOT NULL DEFAULT 0,
  started_at            timestamptz NULL,
  finished_at           timestamptz NULL,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now()
);

-- Two racing uploads of one file can't both proceed.
CREATE UNIQUE INDEX import_jobs_file_sha256_live_idx ON import_jobs (file_sha256)
  WHERE status NOT IN ('failed', 'cancelled');
-- Single committer across all processes.
CREATE UNIQUE INDEX one_committing_import ON import_jobs ((true)) WHERE status = 'committing';

CREATE TABLE import_mappings (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  header_signature bytea NOT NULL UNIQUE,
  headers          text[] NOT NULL,
  plan             jsonb NOT NULL,
  times_used       int NOT NULL DEFAULT 0,
  last_used_at     timestamptz NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE import_sheets (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  import_job_id    uuid NOT NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  sheet_index      int NOT NULL,
  sheet_name       text NOT NULL,
  role             sheet_role NOT NULL,
  continuation_of  uuid NULL REFERENCES import_sheets (id) ON DELETE SET NULL,
  header_row       int NULL,
  header_signature bytea NULL,
  mapping_id       uuid NULL REFERENCES import_mappings (id) ON DELETE SET NULL,
  plan             jsonb NOT NULL DEFAULT '{}',
  plan_source      text NOT NULL,
  samples          jsonb NOT NULL DEFAULT '{}',
  column_stats     jsonb NOT NULL DEFAULT '{}',
  total_rows       bigint NOT NULL DEFAULT 0,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT import_sheets_job_index_key UNIQUE (import_job_id, sheet_index)
);
CREATE INDEX import_sheets_mapping_id_idx ON import_sheets (mapping_id);

CREATE TABLE import_chunks (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  import_job_id  uuid NOT NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  import_sheet_id uuid NOT NULL REFERENCES import_sheets (id) ON DELETE CASCADE,
  chunk_index    int NOT NULL,
  first_row      int NOT NULL,
  last_row       int NOT NULL,
  storage_key    text NOT NULL,
  status         chunk_status NOT NULL DEFAULT 'pending',
  attempts       int NOT NULL DEFAULT 0,
  error          text NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT import_chunks_sheet_index_key UNIQUE (import_sheet_id, chunk_index)
);
CREATE INDEX import_chunks_job_idx ON import_chunks (import_job_id);

-- No created_at/updated_at: bulk-insert speed.
CREATE TABLE staged_rows (
  import_sheet_id    uuid NOT NULL REFERENCES import_sheets (id) ON DELETE CASCADE,
  row_number         int NOT NULL,
  import_job_id      uuid NOT NULL,
  chunk_id           uuid NOT NULL REFERENCES import_chunks (id) ON DELETE CASCADE,
  row_hash           bytea NOT NULL,
  status             staged_row_status NOT NULL,
  data               jsonb NOT NULL,
  extra              jsonb NOT NULL DEFAULT '{}',
  issues             jsonb NOT NULL DEFAULT '[]',
  placement_ready    boolean NOT NULL DEFAULT false,
  subscription_ready boolean NOT NULL DEFAULT false,
  PRIMARY KEY (import_sheet_id, row_number)
);
CREATE INDEX staged_rows_job_status_idx ON staged_rows (import_job_id, status);
CREATE INDEX staged_rows_row_hash_idx ON staged_rows (row_hash);
CREATE INDEX staged_rows_chunk_id_idx ON staged_rows (chunk_id);

CREATE TABLE import_matches (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  import_job_id  uuid NOT NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  entity         match_entity NOT NULL,
  source_key     text NOT NULL,
  source_display text NOT NULL,
  variants       text[] NOT NULL,
  row_count      int NOT NULL,
  suggestions    jsonb NOT NULL DEFAULT '[]',
  decision       match_decision NOT NULL DEFAULT 'pending',
  matched_id     uuid NULL,
  merged_into    uuid NULL REFERENCES import_matches (id) ON DELETE SET NULL,
  expected       jsonb NULL,
  applied_at     timestamptz NULL,
  stale          boolean NOT NULL DEFAULT false,
  attributes     jsonb NOT NULL DEFAULT '{}',
  decided_at     timestamptz NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT import_matches_key UNIQUE (import_job_id, entity, source_key),
  CONSTRAINT import_matches_merge_check CHECK ((decision = 'merge') = (merged_into IS NOT NULL))
);
CREATE INDEX import_matches_merged_into_idx ON import_matches (merged_into) WHERE merged_into IS NOT NULL;

CREATE TABLE import_records (
  import_job_id          uuid NOT NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  seq                    bigint NOT NULL,
  kind                   record_kind NOT NULL,
  client_match_id        uuid NULL REFERENCES import_matches (id) ON DELETE CASCADE,
  candidate_match_id     uuid NULL REFERENCES import_matches (id) ON DELETE CASCADE,
  account_manager_match_id uuid NULL REFERENCES import_matches (id) ON DELETE CASCADE,
  client_id              uuid NULL,
  candidate_id           uuid NULL,
  account_manager_id     uuid NULL,
  data                   jsonb NOT NULL,
  source_rows            int[] NOT NULL,
  target_id              uuid NULL,
  expected               jsonb NULL,
  stale                  boolean NOT NULL DEFAULT false,
  blocked_reason         text NULL,
  committed_at           timestamptz NULL,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (import_job_id, seq)
);
CREATE INDEX import_records_uncommitted_idx ON import_records (import_job_id, seq) WHERE committed_at IS NULL;
CREATE INDEX import_records_client_match_idx ON import_records (client_match_id);
CREATE INDEX import_records_candidate_match_idx ON import_records (candidate_match_id);
CREATE INDEX import_records_am_match_idx ON import_records (account_manager_match_id);

CREATE TABLE notifications (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  kind          notification_kind NOT NULL,
  import_job_id uuid NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  title         text NOT NULL,
  payload       jsonb NOT NULL DEFAULT '{}',
  read_at       timestamptz NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_unread_idx ON notifications (created_at) WHERE read_at IS NULL;
CREATE INDEX notifications_import_job_idx ON notifications (import_job_id) WHERE import_job_id IS NOT NULL;

CREATE TABLE import_conflicts (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  import_job_id   uuid NOT NULL REFERENCES import_jobs (id) ON DELETE CASCADE,
  kind            conflict_kind NOT NULL,
  entity          conflict_entity NOT NULL,
  entity_id       uuid NULL,
  record_seq      bigint NULL,
  import_match_id uuid NULL REFERENCES import_matches (id) ON DELETE CASCADE,
  field           text NOT NULL,
  db_value        text NULL,
  file_value      text NULL,
  options         jsonb NULL,
  chosen_value    text NULL,
  source_rows     int[] NOT NULL,
  decision        conflict_decision NULL,
  decided_at      timestamptz NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT import_conflicts_one_owner CHECK ((record_seq IS NULL) <> (import_match_id IS NULL)),
  CONSTRAINT import_conflicts_record_fk FOREIGN KEY (import_job_id, record_seq)
    REFERENCES import_records (import_job_id, seq) ON DELETE CASCADE
);
CREATE UNIQUE INDEX import_conflicts_record_key ON import_conflicts (import_job_id, kind, record_seq, field)
  WHERE record_seq IS NOT NULL;
CREATE UNIQUE INDEX import_conflicts_match_key ON import_conflicts (import_match_id, kind, field)
  WHERE import_match_id IS NOT NULL;

-- Invoices recorded as already issued by an import; deleting an import never deletes invoices.
ALTER TABLE invoices ADD COLUMN import_job_id uuid NULL REFERENCES import_jobs (id) ON DELETE SET NULL;
CREATE INDEX invoices_import_job_id_idx ON invoices (import_job_id) WHERE import_job_id IS NOT NULL;

-- updated_at triggers (every table that has the column)
CREATE TRIGGER import_jobs_touch BEFORE UPDATE ON import_jobs FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_mappings_touch BEFORE UPDATE ON import_mappings FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_sheets_touch BEFORE UPDATE ON import_sheets FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_chunks_touch BEFORE UPDATE ON import_chunks FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_matches_touch BEFORE UPDATE ON import_matches FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_records_touch BEFORE UPDATE ON import_records FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER notifications_touch BEFORE UPDATE ON notifications FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER import_conflicts_touch BEFORE UPDATE ON import_conflicts FOR EACH ROW EXECUTE FUNCTION touch_updated_at();

-- +goose Down
ALTER TABLE invoices DROP COLUMN import_job_id;
DROP TABLE import_conflicts;
DROP TABLE notifications;
DROP TABLE import_records;
DROP TABLE import_matches;
DROP TABLE staged_rows;
DROP TABLE import_chunks;
DROP TABLE import_sheets;
DROP TABLE import_mappings;
DROP TABLE import_jobs;
DROP TYPE match_decision;
DROP TYPE match_entity;
DROP TYPE staged_row_status;
DROP TYPE chunk_status;
DROP TYPE sheet_role;
DROP TYPE conflict_decision;
DROP TYPE conflict_entity;
DROP TYPE conflict_kind;
DROP TYPE notification_kind;
DROP TYPE record_kind;
DROP TYPE import_status;
