-- +goose Up
-- Invoice issuing: the stored PDF's storage key and the per-year invoice
-- number counter (numbers are <year>/<4-digit counter>, assigned at issue).
ALTER TABLE invoices ADD COLUMN pdf_key text NULL;

CREATE TABLE invoice_counters (
  year int PRIMARY KEY,
  last int NOT NULL
);

-- +goose Down
DROP TABLE invoice_counters;
ALTER TABLE invoices DROP COLUMN pdf_key;
