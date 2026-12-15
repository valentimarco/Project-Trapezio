-- +goose Up
-- Invoice read model: the columns behind the contract's Invoice and
-- InvoiceCharge shapes. missing_fields becomes the structured missing list
-- and is reset because old free-form values cannot be mapped; the next
-- calculation re-derives them.
--
-- ALTER TYPE ... ADD VALUE runs inside goose's transaction like 00009: the
-- new value is not used in this migration, so Postgres allows it.

ALTER TYPE invoice_status ADD VALUE IF NOT EXISTS 'paid';

ALTER TABLE invoices
  ADD COLUMN billing_date date NULL,
  ADD COLUMN due_date date NULL,
  ADD COLUMN template_id uuid NULL REFERENCES invoice_templates (id),
  ADD COLUMN fields jsonb NOT NULL DEFAULT '{}',
  ADD COLUMN paid_at date NULL,
  ADD COLUMN billing_run_id uuid NULL,
  ADD COLUMN calculated_at timestamptz NULL,
  ADD COLUMN delivery_status text NOT NULL DEFAULT 'not_sent'
    CHECK (delivery_status IN ('not_sent', 'queued', 'sent', 'failed')),
  ADD COLUMN delivery_to text NULL,
  ADD COLUMN delivery_cc text[] NOT NULL DEFAULT '{}',
  ADD COLUMN delivery_attempted_at timestamptz NULL,
  ADD COLUMN delivery_sent_at timestamptz NULL,
  ADD COLUMN delivery_error text NULL;

ALTER TABLE invoices RENAME COLUMN missing_fields TO missing;
UPDATE invoices SET missing = '[]'::jsonb;
ALTER TABLE invoices ALTER COLUMN missing SET DEFAULT '[]'::jsonb;

ALTER TABLE invoice_charges
  ALTER COLUMN amount DROP NOT NULL,
  ADD COLUMN source text NOT NULL DEFAULT 'placement'
    CHECK (source IN ('placement', 'subscription', 'manual')),
  ADD COLUMN calculation jsonb NULL,
  ADD COLUMN overridden boolean NOT NULL DEFAULT false,
  ADD COLUMN audit_reason text NULL;

UPDATE invoice_charges SET source = 'subscription' WHERE subscription_id IS NOT NULL;
UPDATE invoice_charges SET source = 'manual' WHERE placement_id IS NULL AND subscription_id IS NULL;

-- +goose Down
-- Postgres enum values cannot be removed cheaply; the Down leaves 'paid' in place.
ALTER TABLE invoice_charges
  DROP COLUMN audit_reason,
  DROP COLUMN overridden,
  DROP COLUMN calculation,
  DROP COLUMN source;
UPDATE invoice_charges SET amount = 0 WHERE amount IS NULL;
ALTER TABLE invoice_charges ALTER COLUMN amount SET NOT NULL;

ALTER TABLE invoices RENAME COLUMN missing TO missing_fields;
ALTER TABLE invoices
  DROP COLUMN delivery_error,
  DROP COLUMN delivery_sent_at,
  DROP COLUMN delivery_attempted_at,
  DROP COLUMN delivery_cc,
  DROP COLUMN delivery_to,
  DROP COLUMN delivery_status,
  DROP COLUMN calculated_at,
  DROP COLUMN billing_run_id,
  DROP COLUMN paid_at,
  DROP COLUMN fields,
  DROP COLUMN template_id,
  DROP COLUMN due_date,
  DROP COLUMN billing_date;
