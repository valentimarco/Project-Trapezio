-- +goose Up
-- Billing configuration: agency settings (singleton), invoice templates and
-- per-client rule sets. A client_rule_sets row exists only after the first
-- save; its presence is what "rules configured" means.

CREATE TABLE settings (
  id               boolean PRIMARY KEY DEFAULT true CHECK (id),
  agency_name      text NULL,
  agency_email     text NULL,
  agency_address   text NULL,
  agency_vat_number text NULL,
  logo_data_url    text NULL,
  updated_at       timestamptz NULL
);

CREATE TABLE invoice_templates (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  name       text NOT NULL,
  body_html  text NOT NULL,
  fields     jsonb NOT NULL DEFAULT '[]',
  is_default boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX invoice_templates_one_default_idx
  ON invoice_templates (is_default) WHERE is_default;

CREATE TABLE client_rule_sets (
  client_id   uuid PRIMARY KEY REFERENCES clients (id) ON DELETE CASCADE,
  template_id uuid NULL REFERENCES invoice_templates (id),
  rules       jsonb NOT NULL DEFAULT '[]',
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX client_rule_sets_template_id_idx
  ON client_rule_sets (template_id) WHERE template_id IS NOT NULL;

CREATE TRIGGER invoice_templates_touch BEFORE UPDATE ON invoice_templates
  FOR EACH ROW EXECUTE FUNCTION touch_updated_at();

-- Billing notification kinds. The last two stay unused until email delivery
-- exists; keeping them in the enum matches the contract.
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'clients_created';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'billing_run_completed';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'billing_run_failed';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'invoice_sent';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'invoice_send_failed';

-- +goose Down
-- Postgres enum values cannot be removed cheaply; the Down leaves them in place.
DROP TABLE client_rule_sets;
DROP TABLE invoice_templates;
DROP TABLE settings;
