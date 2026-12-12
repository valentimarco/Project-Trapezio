-- +goose Up
CREATE TYPE subscription_status AS ENUM ('active', 'cancelled');
CREATE TYPE invoice_kind AS ENUM ('subscription', 'placement', 'both', 'manual');
CREATE TYPE invoice_status AS ENUM ('blocked', 'ready_for_review', 'issued');

CREATE TABLE account_managers (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  name       text NOT NULL,
  email      text NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT account_managers_email_lower CHECK (email = lower(email))
);

CREATE TABLE clients (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  name           text NOT NULL,
  fee_percentage numeric(5,2) NOT NULL,
  billing_config jsonb NOT NULL DEFAULT '{}',
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE candidates (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  first_name  text NOT NULL,
  last_name   text NOT NULL,
  birth_date  date,
  nationality text,
  role        text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE placements (
  id                 uuid PRIMARY KEY DEFAULT uuidv7(),
  client_id          uuid NOT NULL REFERENCES clients (id),
  candidate_id       uuid NOT NULL REFERENCES candidates (id),
  account_manager_id uuid NOT NULL REFERENCES account_managers (id),
  signed_at          date NOT NULL,
  start_date         date NULL,
  end_date           date NULL,
  ral                numeric(12,2) NULL,
  fee_percentage     numeric(5,2) NOT NULL,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT placements_dates_check CHECK (end_date IS NULL OR start_date IS NULL OR end_date >= start_date),
  CONSTRAINT placements_natural_key UNIQUE (client_id, candidate_id, signed_at)
);

CREATE TABLE subscriptions (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  client_id   uuid NOT NULL REFERENCES clients (id),
  amount      numeric(12,2) NOT NULL,
  renewal_day smallint NOT NULL CHECK (renewal_day BETWEEN 1 AND 28),
  status      subscription_status NOT NULL DEFAULT 'active',
  started_at  date NOT NULL,
  cancelled_at date NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT subscriptions_natural_key UNIQUE (client_id, started_at)
);

CREATE TABLE invoices (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  client_id      uuid NOT NULL REFERENCES clients (id),
  number         text NULL UNIQUE,
  kind           invoice_kind NOT NULL,
  status         invoice_status NOT NULL DEFAULT 'blocked',
  period_start   date NULL,
  period_end     date NULL,
  po_number      text NULL,
  missing_fields jsonb NOT NULL DEFAULT '[]',
  issued_at      timestamptz NULL,
  notes          text,
  audit_reason   text,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT invoices_period_check CHECK ((period_start IS NULL) = (period_end IS NULL))
);

CREATE TABLE invoice_charges (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  invoice_id      uuid NOT NULL REFERENCES invoices (id) ON DELETE CASCADE,
  placement_id    uuid NULL UNIQUE REFERENCES placements (id),
  subscription_id uuid NULL REFERENCES subscriptions (id),
  description     text NOT NULL,
  amount          numeric(12,2) NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT invoice_charges_one_link CHECK (NOT (placement_id IS NOT NULL AND subscription_id IS NOT NULL))
);

CREATE VIEW active_placements AS
SELECT * FROM placements
WHERE start_date <= current_date
  AND (end_date IS NULL OR end_date >= current_date);

-- Entity indexes
CREATE INDEX placements_client_id_idx ON placements (client_id);
CREATE INDEX placements_candidate_id_idx ON placements (candidate_id);
CREATE INDEX placements_start_date_idx ON placements (start_date);
CREATE INDEX placements_account_manager_id_idx ON placements (account_manager_id);
CREATE INDEX invoices_client_id_idx ON invoices (client_id);
CREATE INDEX invoices_open_status_idx ON invoices (status) WHERE status <> 'issued';
CREATE INDEX invoice_charges_invoice_id_idx ON invoice_charges (invoice_id);
CREATE INDEX invoice_charges_subscription_id_idx ON invoice_charges (subscription_id);
CREATE INDEX subscriptions_client_id_idx ON subscriptions (client_id);

-- Fuzzy matching: trigram (GIN) and exact (btree) indexes on the norm_* expressions
CREATE INDEX clients_name_trgm_idx ON clients USING gin (norm_company(name) gin_trgm_ops);
CREATE INDEX candidates_name_trgm_idx ON candidates USING gin (norm_person(first_name, last_name) gin_trgm_ops);
CREATE INDEX account_managers_name_trgm_idx ON account_managers USING gin (norm_am(name) gin_trgm_ops);
CREATE INDEX clients_name_norm_idx ON clients (norm_company(name));
CREATE INDEX candidates_name_norm_idx ON candidates (norm_person(first_name, last_name));
CREATE INDEX account_managers_name_norm_idx ON account_managers (norm_am(name));

-- updated_at triggers
CREATE TRIGGER account_managers_touch BEFORE UPDATE ON account_managers FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER clients_touch BEFORE UPDATE ON clients FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER candidates_touch BEFORE UPDATE ON candidates FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER placements_touch BEFORE UPDATE ON placements FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER subscriptions_touch BEFORE UPDATE ON subscriptions FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER invoices_touch BEFORE UPDATE ON invoices FOR EACH ROW EXECUTE FUNCTION touch_updated_at();
CREATE TRIGGER invoice_charges_touch BEFORE UPDATE ON invoice_charges FOR EACH ROW EXECUTE FUNCTION touch_updated_at();

-- +goose Down
DROP VIEW active_placements;
DROP TABLE invoice_charges;
DROP TABLE invoices;
DROP TABLE subscriptions;
DROP TABLE placements;
DROP TABLE candidates;
DROP TABLE clients;
DROP TABLE account_managers;
DROP TYPE invoice_status;
DROP TYPE invoice_kind;
DROP TYPE subscription_status;
