package repository

import (
	"context"

	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// DashboardInvoices is the contract's invoices object in GET /dashboard.
type DashboardInvoices struct {
	Blocked        int    `json:"blocked"`
	ReadyForReview int    `json:"ready_for_review"`
	IssuedUnpaid   int    `json:"issued_unpaid"`
	Overdue        int    `json:"overdue"`
	SendFailed     int    `json:"send_failed"`
	UnpaidTotal    string `json:"unpaid_total"`
	OverdueTotal   string `json:"overdue_total"`
}

// Dashboard is the contract's Dashboard schema.
type Dashboard struct {
	ImportsNeedsAction  int               `json:"imports_needs_action"`
	ImportsRunning      int               `json:"imports_running"`
	ImportsFailedRecent int               `json:"imports_failed_recent"`
	ClientsRulesMissing int               `json:"clients_rules_missing"`
	Invoices            DashboardInvoices `json:"invoices"`
	LastBillingRun      *BillingRun       `json:"last_billing_run"`
}

// DashboardRepo builds the home page counters.
type DashboardRepo struct{}

// Get computes the counters in one query and fetches the newest billing run.
// Money totals are SQL numeric sums rendered with two decimals.
func (DashboardRepo) Get(ctx context.Context, b dbx.Builder) (*Dashboard, error) {
	var row struct {
		ImportsNeedsAction  int             `db:"imports_needs_action"`
		ImportsRunning      int             `db:"imports_running"`
		ImportsFailedRecent int             `db:"imports_failed_recent"`
		ClientsRulesMissing int             `db:"clients_rules_missing"`
		Blocked             int             `db:"blocked"`
		ReadyForReview      int             `db:"ready_for_review"`
		IssuedUnpaid        int             `db:"issued_unpaid"`
		Overdue             int             `db:"overdue"`
		SendFailed          int             `db:"send_failed"`
		UnpaidTotal         decimal.Decimal `db:"unpaid_total"`
		OverdueTotal        decimal.Decimal `db:"overdue_total"`
	}
	if err := b.NewQuery(`SELECT
			(SELECT count(*) FROM import_jobs WHERE status::text IN
				('awaiting_review', 'awaiting_matches', 'awaiting_commit'))::int AS imports_needs_action,
			(SELECT count(*) FROM import_jobs WHERE status::text IN
				('profiling', 'splitting', 'processing', 'resolving', 'diffing', 'commit_queued', 'committing'))::int AS imports_running,
			(SELECT count(*) FROM import_jobs
				WHERE (status = 'failed' AND COALESCE(finished_at, updated_at) >= now() - interval '7 days')
				   OR (status = 'awaiting_commit' AND error IS NOT NULL))::int AS imports_failed_recent,
			(SELECT count(*) FROM clients c
				LEFT JOIN client_rule_sets rs ON rs.client_id = c.id
				WHERE rs.client_id IS NULL)::int AS clients_rules_missing,
			(SELECT count(*) FROM invoices WHERE status = 'blocked')::int AS blocked,
			(SELECT count(*) FROM invoices WHERE status = 'ready_for_review')::int AS ready_for_review,
			(SELECT count(*) FROM invoices WHERE status = 'issued')::int AS issued_unpaid,
			(SELECT count(*) FROM invoices
				WHERE status = 'issued' AND due_date IS NOT NULL AND due_date < current_date)::int AS overdue,
			(SELECT count(*) FROM invoices WHERE delivery_status = 'failed')::int AS send_failed,
			COALESCE((SELECT sum(t.total) FROM (
				SELECT COALESCE((SELECT sum(c.amount) FROM invoice_charges c WHERE c.invoice_id = i.id), 0) AS total
				FROM invoices i WHERE i.status = 'issued') t), 0)::numeric AS unpaid_total,
			COALESCE((SELECT sum(t.total) FROM (
				SELECT COALESCE((SELECT sum(c.amount) FROM invoice_charges c WHERE c.invoice_id = i.id), 0) AS total
				FROM invoices i
				WHERE i.status = 'issued' AND i.due_date IS NOT NULL AND i.due_date < current_date) t), 0)::numeric AS overdue_total`).
		WithContext(ctx).One(&row); err != nil {
		return nil, err
	}
	last, err := (BillingRuns{}).Latest(ctx, b)
	if err != nil {
		return nil, err
	}
	return &Dashboard{
		ImportsNeedsAction:  row.ImportsNeedsAction,
		ImportsRunning:      row.ImportsRunning,
		ImportsFailedRecent: row.ImportsFailedRecent,
		ClientsRulesMissing: row.ClientsRulesMissing,
		Invoices: DashboardInvoices{
			Blocked:        row.Blocked,
			ReadyForReview: row.ReadyForReview,
			IssuedUnpaid:   row.IssuedUnpaid,
			Overdue:        row.Overdue,
			SendFailed:     row.SendFailed,
			UnpaidTotal:    row.UnpaidTotal.StringFixed(2),
			OverdueTotal:   row.OverdueTotal.StringFixed(2),
		},
		LastBillingRun: last,
	}, nil
}
