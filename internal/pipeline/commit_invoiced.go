// Fees already invoiced (design doc, Stage 5, user's choice): record them, so
// billing never bills them again. Inside each C2 batch, for each committed
// placement whose merged record has placement.fee_invoiced = true and which
// has no invoice_charges row yet, one invoice is recorded:
//
//   - kind = placement, status = issued;
//   - issued_at from the file's invoice.issued_at if mapped, else now();
//   - number = NULL (imported numbers must not take up slots in the real
//     numbering scheme — that is the billing design's business);
//   - the file's invoice.number, if any, kept in notes;
//   - import_job_id set (marks it as imported);
//   - audit_reason = 'imported as already invoiced'.
//
// and one invoice_charges row with that placement_id. The amount is the
// computed fee (ral × pct / 100); without a RAL, the file's
// placement.fee_amount; with neither, nothing is recorded — the placement is
// committed anyway and the job report lists it (invoiced_amount_unknown was
// flagged at the chunk step and is still unresolved).
//
// INSERT … ON CONFLICT (placement_id) DO NOTHING on the charges keeps a
// redone batch from recording an invoice twice; the invoice is only inserted
// when the charge doesn't exist yet, in one CTE, so no empty issued invoice
// is ever left behind.
package pipeline

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
)

// invoiceAlreadyInvoicedSQL: one CTE per batch — the invoiced placements of
// this batch's records with their merged fee, the ones with no charge yet,
// the invoice insert (the id is generated per pair, so the pairing is
// deterministic), and the charge insert guarded by UNIQUE (placement_id).
const invoiceAlreadyInvoicedSQL = `WITH invoiced AS (
	SELECT b.seq, p.id AS placement_id, p.client_id,
		p.ral, p.fee_percentage,
		b.data->>'placement.fee_amount' AS fee_amount,
		b.data->>'invoice.number' AS invoice_number,
		b.data->>'invoice.issued_at' AS issued_at
	FROM c2_records b
	JOIN placements p ON p.client_id = b.client_id
		AND p.candidate_id = b.candidate_id
		AND p.signed_at = (b.data->>'placement.signed_at')::date
	WHERE b.kind = 'placement' AND NOT b.is_stale
	  AND b.data->>'placement.fee_invoiced' = 'true'
), due AS (
	SELECT i.*,
		CASE WHEN i.ral IS NOT NULL AND i.fee_percentage IS NOT NULL
			THEN round(i.ral * i.fee_percentage / 100, 2)
			WHEN coalesce(i.fee_amount, '') <> ''
			THEN i.fee_amount::numeric END AS amount
	FROM invoiced i
	WHERE NOT EXISTS (SELECT 1 FROM invoice_charges ic WHERE ic.placement_id = i.placement_id)
), pairs AS (
	SELECT d.*, uuidv7() AS invoice_id FROM due d WHERE d.amount IS NOT NULL
), inv AS (
	INSERT INTO invoices
		(id, client_id, kind, status, issued_at, notes, import_job_id, audit_reason)
	SELECT invoice_id, client_id, 'placement'::invoice_kind, 'issued'::invoice_status,
		COALESCE(nullif(issued_at, '')::timestamptz, now()),
		nullif(invoice_number, ''),
		{:job}::uuid, 'imported as already invoiced'
	FROM pairs
), chg AS (
	INSERT INTO invoice_charges (invoice_id, placement_id, description, amount)
	SELECT invoice_id, placement_id, 'placement fee (imported)', amount FROM pairs
	ON CONFLICT (placement_id) DO NOTHING
	RETURNING 1
)
SELECT count(*)::int FROM chg`

// invoiceAlreadyInvoiced records the already-invoiced fees of this batch.
func invoiceAlreadyInvoiced(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
	var n int
	if err := tx.X.NewQuery(invoiceAlreadyInvoicedSQL).
		Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&n); err != nil {
		return fmt.Errorf("commit: already-invoiced fees of %s: %w", id, err)
	}
	return nil
}
