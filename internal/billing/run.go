package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/repository"
)

// Worker runs billing_run River jobs.
type Worker struct {
	river.WorkerDefaults[Args]
	DB *db.DB
}

func (w *Worker) Work(ctx context.Context, job *river.Job[Args]) error {
	if err := Run(ctx, w.DB, job.Args.RunID); err != nil {
		if ferr := markFailed(w.DB, job.Args.RunID, err); ferr != nil {
			return errors.Join(err, ferr)
		}
		return nil
	}
	return nil
}

// Run executes one billing run. The queued -> running transition commits
// first so pollers can observe it; the whole calculation, completion and
// completion notification then happen in one transaction. On error nothing of
// that transaction is persisted and the caller marks the run failed.
func Run(ctx context.Context, d *db.DB, runID uuid.UUID) error {
	skip := false
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		var status string
		err := tx.X.NewQuery(`SELECT status FROM billing_runs WHERE id = {:id} FOR UPDATE`).
			Bind(dbx.Params{"id": runID}).Row(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("billing: run %s not found", runID)
		}
		if err != nil {
			return err
		}
		if status == "completed" || status == "failed" {
			skip = true
			return nil
		}
		_, err = tx.X.NewQuery(`UPDATE billing_runs SET status = 'running',
			started_at = COALESCE(started_at, now()), error = NULL WHERE id = {:id}`).
			Bind(dbx.Params{"id": runID}).Execute()
		return err
	})
	if err != nil || skip {
		return err
	}
	return d.WithTx(ctx, func(tx *db.Tx) error {
		return runInTx(ctx, tx, runID)
	})
}

func markFailed(d *db.DB, runID uuid.UUID, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return d.WithTx(ctx, func(tx *db.Tx) error {
		var row struct {
			Status  string                                `db:"status"`
			Trigger string                                `db:"trigger"`
			Counts  db.JSONB[repository.BillingRunCounts] `db:"counts"`
		}
		err := tx.X.NewQuery(`SELECT status, trigger, counts FROM billing_runs
			WHERE id = {:id} FOR UPDATE`).Bind(dbx.Params{"id": runID}).One(&row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.Status == "completed" || row.Status == "failed" {
			return nil
		}
		errText := cause.Error()
		if _, err := tx.X.NewQuery(`UPDATE billing_runs SET status = 'failed', error = {:err},
			started_at = COALESCE(started_at, now()), finished_at = now()
			WHERE id = {:id}`).
			Bind(dbx.Params{"id": runID, "err": errText}).Execute(); err != nil {
			return err
		}
		_, err = events.Notify(ctx, tx, events.Notification{
			Kind:  "billing_run_failed",
			Title: "Billing run failed: " + errText,
			Payload: map[string]any{
				"billing_run_id": runID.String(),
				"trigger":        row.Trigger,
				"counts":         row.Counts.V,
				"error":          errText,
			},
		})
		return err
	})
}

type runRow struct {
	Trigger string `db:"trigger"`
	Status  string `db:"status"`
}

type placementGroup struct {
	ClientID   uuid.UUID
	Placements []unbilledPlacement
}

type unbilledPlacement struct {
	ID            uuid.UUID        `db:"id"`
	ClientID      uuid.UUID        `db:"client_id"`
	RAL           *decimal.Decimal `db:"ral"`
	FeePercentage decimal.Decimal  `db:"fee_percentage"`
	CandidateName string           `db:"candidate_name"`
}

type subscriptionRow struct {
	ID       uuid.UUID       `db:"id"`
	ClientID uuid.UUID       `db:"client_id"`
	Amount   decimal.Decimal `db:"amount"`
}

func runInTx(ctx context.Context, tx *db.Tx, runID uuid.UUID) error {
	var run runRow
	err := tx.X.NewQuery(`SELECT trigger, status FROM billing_runs WHERE id = {:id} FOR UPDATE`).
		Bind(dbx.Params{"id": runID}).One(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("billing: run %s not found", runID)
	}
	if err != nil {
		return err
	}
	if run.Status == "completed" || run.Status == "failed" {
		return nil
	}
	if _, err := tx.X.NewQuery(`UPDATE billing_runs SET status = 'running',
		started_at = COALESCE(started_at, now()), error = NULL WHERE id = {:id}`).
		Bind(dbx.Params{"id": runID}).Execute(); err != nil {
		return err
	}

	repo := repository.Invoices{}
	counts := repository.BillingRunCounts{}
	created := map[uuid.UUID]bool{}
	recalculated := map[uuid.UUID]bool{}
	touched := map[uuid.UUID]bool{}

	// (a) PLACEMENTS: unbilled placements whose start date is reached or unknown.
	var placements []unbilledPlacement
	if err := tx.X.NewQuery(`SELECT p.id, p.client_id, p.ral, p.fee_percentage,
			ca.first_name || ' ' || ca.last_name AS candidate_name
		FROM placements p JOIN candidates ca ON ca.id = p.candidate_id
		WHERE (p.start_date IS NULL OR p.start_date <= current_date)
		  AND NOT EXISTS (SELECT 1 FROM invoice_charges c WHERE c.placement_id = p.id)
		ORDER BY p.client_id, p.start_date, p.id`).WithContext(ctx).All(&placements); err != nil {
		return err
	}
	var groups []placementGroup
	for _, p := range placements {
		if len(groups) == 0 || groups[len(groups)-1].ClientID != p.ClientID {
			groups = append(groups, placementGroup{ClientID: p.ClientID})
		}
		groups[len(groups)-1].Placements = append(groups[len(groups)-1].Placements, p)
	}
	for _, g := range groups {
		var openID uuid.UUID
		err := tx.X.NewQuery(`SELECT id FROM invoices
			WHERE client_id = {:client}
			  AND status IN ('blocked', 'ready_for_review')
			  AND kind IN ('placement', 'both')
			ORDER BY created_at, id LIMIT 1`).
			Bind(dbx.Params{"client": g.ClientID}).Row(&openID)
		switch {
		case err == nil:
			for _, p := range g.Placements {
				if err := runInsertPlacementCharge(ctx, tx.X, openID, p); err != nil {
					return err
				}
			}
			if _, err := tx.X.NewQuery(`UPDATE invoices SET billing_run_id = {:run}, updated_at = now()
				WHERE id = {:id}`).Bind(dbx.Params{"run": runID, "id": openID}).Execute(); err != nil {
				return err
			}
			if err := repo.Recalculate(ctx, tx.X, openID); err != nil {
				return err
			}
			counts.Recalculated++
			recalculated[openID] = true
			touched[openID] = true
		case errors.Is(err, sql.ErrNoRows):
			id, err := createRunInvoice(ctx, tx.X, g.ClientID, "placement", nil, nil, runID)
			if err != nil {
				return err
			}
			for _, p := range g.Placements {
				if err := runInsertPlacementCharge(ctx, tx.X, id, p); err != nil {
					return err
				}
			}
			if err := repo.Recalculate(ctx, tx.X, id); err != nil {
				return err
			}
			counts.Created++
			created[id] = true
			touched[id] = true
		default:
			return err
		}
	}

	// (b) SUBSCRIPTIONS: active subscriptions without a charge in the current
	// month's invoice period.
	var periodStart, periodEnd time.Time
	if err := tx.X.NewQuery(`SELECT date_trunc('month', current_date)::date,
		(date_trunc('month', current_date) + interval '1 month - 1 day')::date`).
		WithContext(ctx).Row(&periodStart, &periodEnd); err != nil {
		return err
	}
	var subs []subscriptionRow
	if err := tx.X.NewQuery(`SELECT s.id, s.client_id, s.amount
		FROM subscriptions s
		WHERE s.status = 'active'
		  AND NOT EXISTS (
		    SELECT 1 FROM invoice_charges c JOIN invoices i ON i.id = c.invoice_id
		    WHERE c.subscription_id = s.id AND i.period_start = {:start}::date
		  )
		ORDER BY s.client_id, s.id`).
		Bind(dbx.Params{"start": periodStart}).WithContext(ctx).All(&subs); err != nil {
		return err
	}
	for _, s := range subs {
		id, err := createRunInvoice(ctx, tx.X, s.ClientID, "subscription", &periodStart, &periodEnd, runID)
		if err != nil {
			return err
		}
		if err := runInsertSubscriptionCharge(ctx, tx.X, id, s); err != nil {
			return err
		}
		if err := repo.Recalculate(ctx, tx.X, id); err != nil {
			return err
		}
		counts.Created++
		created[id] = true
		touched[id] = true
	}

	// (c) RECALCULATE every other open invoice. Never touch issued/paid.
	var openRows []struct {
		ID uuid.UUID `db:"id"`
	}
	if err := tx.X.NewQuery(`SELECT id FROM invoices
		WHERE status IN ('blocked', 'ready_for_review') ORDER BY id`).
		WithContext(ctx).All(&openRows); err != nil {
		return err
	}
	for _, row := range openRows {
		id := row.ID
		if created[id] || recalculated[id] {
			continue
		}
		before, err := recalcFingerprint(ctx, tx.X, id)
		if err != nil {
			return err
		}
		if err := repo.Recalculate(ctx, tx.X, id); err != nil {
			return err
		}
		after, err := recalcFingerprint(ctx, tx.X, id)
		if err != nil {
			return err
		}
		if before != after {
			counts.Recalculated++
			touched[id] = true
		} else {
			counts.Unchanged++
		}
	}

	// (f) open invoices per status after the run.
	if err := tx.X.NewQuery(`SELECT
			count(*) FILTER (WHERE status = 'blocked'),
			count(*) FILTER (WHERE status = 'ready_for_review')
		FROM invoices`).WithContext(ctx).Row(&counts.Blocked, &counts.ReadyForReview); err != nil {
		return err
	}

	if _, err := tx.X.NewQuery(`UPDATE billing_runs SET status = 'completed',
		counts = {:counts}, error = NULL, finished_at = now() WHERE id = {:id}`).
		Bind(dbx.Params{
			"id": runID, "counts": db.JSONB[repository.BillingRunCounts]{V: counts},
		}).Execute(); err != nil {
		return err
	}

	title := fmt.Sprintf("Billing run done: %d new, %d blocked, %d ready",
		counts.Created, counts.Blocked, counts.ReadyForReview)
	if _, err := events.Notify(ctx, tx, events.Notification{
		Kind:  "billing_run_completed",
		Title: title,
		Payload: map[string]any{
			"billing_run_id": runID.String(),
			"trigger":        run.Trigger,
			"counts":         counts,
			"error":          nil,
		},
	}); err != nil {
		return err
	}
	// Transient changed events: the touched invoices, the dashboard and the
	// run list/detail. The notify rides this transaction and commits with it.
	touchedIDs := make([]uuid.UUID, 0, len(touched))
	for id := range touched {
		touchedIDs = append(touchedIDs, id)
	}
	sort.Slice(touchedIDs, func(i, j int) bool { return touchedIDs[i].String() < touchedIDs[j].String() })
	if err := events.PublishChanged(ctx, tx.X, events.ResourceInvoices, touchedIDs...); err != nil {
		return err
	}
	if err := events.PublishChanged(ctx, tx.X, events.ResourceDashboard); err != nil {
		return err
	}
	if err := events.PublishChanged(ctx, tx.X, events.ResourceBillingRuns, runID); err != nil {
		return err
	}
	return nil
}

func createRunInvoice(ctx context.Context, b dbx.Builder, clientID uuid.UUID, kind string,
	periodStart, periodEnd *time.Time, runID uuid.UUID) (uuid.UUID, error) {
	tmpl, err := (repository.Invoices{}).TemplateForClient(ctx, b, clientID)
	if err != nil {
		return uuid.Nil, err
	}
	var tpl any
	if tmpl != nil {
		tpl = tmpl.ID
	}
	var ps, pe any
	if periodStart != nil {
		ps = *periodStart
	}
	if periodEnd != nil {
		pe = *periodEnd
	}
	var id uuid.UUID
	err = b.NewQuery(`INSERT INTO invoices
		(client_id, kind, status, period_start, period_end, template_id, billing_run_id)
		VALUES ({:client}, {:kind}::invoice_kind, 'blocked', {:ps}::date, {:pe}::date,
			{:tpl}, {:run})
		RETURNING id`).
		Bind(dbx.Params{
			"client": clientID, "kind": kind, "ps": ps, "pe": pe, "tpl": tpl, "run": runID,
		}).WithContext(ctx).Row(&id)
	return id, err
}

func runInsertPlacementCharge(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID, p unbilledPlacement) error {
	amount, calc := repository.FeeAmount(p.RAL, p.FeePercentage)
	var amountArg, calcArg any
	if amount != nil {
		amountArg = *amount
	}
	if calc != nil {
		calcArg = *calc
	}
	_, err := b.NewQuery(`INSERT INTO invoice_charges
		(invoice_id, placement_id, source, description, amount, calculation)
		VALUES ({:inv}, {:pl}, 'placement', {:desc}, {:amount}, {:calc})`).
		WithContext(ctx).Bind(dbx.Params{
		"inv": invoiceID, "pl": p.ID,
		"desc":   "Success fee · " + p.CandidateName,
		"amount": amountArg, "calc": calcArg,
	}).Execute()
	return err
}

func runInsertSubscriptionCharge(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID, s subscriptionRow) error {
	_, err := b.NewQuery(`INSERT INTO invoice_charges
		(invoice_id, subscription_id, source, description, amount)
		VALUES ({:inv}, {:sub}, 'subscription', 'Monthly subscription', {:amount})`).
		WithContext(ctx).Bind(dbx.Params{"inv": invoiceID, "sub": s.ID, "amount": s.Amount}).Execute()
	return err
}

func recalcFingerprint(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID) (string, error) {
	var fp string
	err := b.NewQuery(`SELECT COALESCE(jsonb_build_object(
			'status', i.status::text,
			'kind', i.kind::text,
			'billing_date', i.billing_date,
			'due_date', i.due_date,
			'missing', i.missing,
			'charges', COALESCE((SELECT jsonb_agg(jsonb_build_object(
				'id', c.id, 'amount', c.amount, 'calculation', c.calculation) ORDER BY c.id)
				FROM invoice_charges c
				WHERE c.invoice_id = i.id AND c.source = 'placement' AND NOT c.overridden), '[]'::jsonb)
		)::text, '') FROM invoices i WHERE i.id = {:id}`).
		Bind(dbx.Params{"id": invoiceID}).WithContext(ctx).Row(&fp)
	return fp, err
}
