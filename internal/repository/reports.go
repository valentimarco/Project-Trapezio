package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// SubscriptionDue is one active subscription with no invoice charge for the
// reported period.
type SubscriptionDue struct {
	SubscriptionID uuid.UUID       `db:"subscription_id"`
	ClientID       uuid.UUID       `db:"client_id"`
	ClientName     string          `db:"client_name"`
	Amount         decimal.Decimal `db:"amount"`
	RenewalDay     int16           `db:"renewal_day"`
	PeriodStart    time.Time       `db:"period_start"`
}

// MarshalJSON renders the amount with 2 decimals and the date as YYYY-MM-DD.
func (d SubscriptionDue) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID uuid.UUID `json:"subscription_id"`
		ClientID       uuid.UUID `json:"client_id"`
		ClientName     string    `json:"client_name"`
		Amount         string    `json:"amount"`
		RenewalDay     int16     `json:"renewal_day"`
		PeriodStart    string    `json:"period_start"`
	}{
		SubscriptionID: d.SubscriptionID,
		ClientID:       d.ClientID,
		ClientName:     d.ClientName,
		Amount:         d.Amount.StringFixed(2),
		RenewalDay:     d.RenewalDay,
		PeriodStart:    d.PeriodStart.Format(dateLayout),
	})
}

// ChaseItem is one blocked invoice under one account manager of the placements
// it bills (or under "No account manager" when it bills no placement).
type ChaseItem struct {
	AccountManagerID   *uuid.UUID `db:"account_manager_id"`
	AccountManagerName string     `db:"account_manager_name"`
	InvoiceID          uuid.UUID  `db:"invoice_id"`
	ClientID           uuid.UUID  `db:"client_id"`
	ClientName         string     `db:"client_name"`
	Missing            []string   `db:"missing"`
}

// MarshalJSON always renders missing as an array.
func (c ChaseItem) MarshalJSON() ([]byte, error) {
	missing := c.Missing
	if missing == nil {
		missing = []string{}
	}
	return json.Marshal(struct {
		AccountManagerID   *uuid.UUID `json:"account_manager_id"`
		AccountManagerName string     `json:"account_manager_name"`
		InvoiceID          uuid.UUID  `json:"invoice_id"`
		ClientID           uuid.UUID  `json:"client_id"`
		ClientName         string     `json:"client_name"`
		Missing            []string   `json:"missing"`
	}{
		AccountManagerID:   c.AccountManagerID,
		AccountManagerName: c.AccountManagerName,
		InvoiceID:          c.InvoiceID,
		ClientID:           c.ClientID,
		ClientName:         c.ClientName,
		Missing:            missing,
	})
}

// Reports holds the read-only report queries.
type Reports struct{}

// SubscriptionsDue lists active subscriptions that started no later than the
// end of the month containing periodStart and have no invoice charge whose
// invoice period_start equals periodStart.
func (Reports) SubscriptionsDue(ctx context.Context, b dbx.Builder, periodStart time.Time, p Page) (List[SubscriptionDue], error) {
	p = p.Normalize()
	out := List[SubscriptionDue]{Items: []SubscriptionDue{}}
	period := periodStart.Format(dateLayout)
	monthEnd := time.Date(periodStart.Year(), periodStart.Month()+1, 0, 0, 0, 0, 0, time.UTC).Format(dateLayout)

	from := ` FROM subscriptions s JOIN clients c ON c.id = s.client_id`
	where := `s.status = 'active' AND s.started_at <= {:month_end}::date
		AND NOT EXISTS (
			SELECT 1 FROM invoice_charges ch
			JOIN invoices i ON i.id = ch.invoice_id
			WHERE ch.subscription_id = s.id AND i.period_start = {:period}::date
		)`
	params := dbx.Params{"period": period, "month_end": monthEnd}
	if err := b.NewQuery("SELECT count(*)" + from + " WHERE " + where).
		WithContext(ctx).Bind(params).Row(&out.Total); err != nil {
		return out, err
	}
	bound := dbx.Params{"limit": p.Limit, "offset": p.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err := b.NewQuery(`SELECT s.id AS subscription_id, s.client_id, c.name AS client_name,
		s.amount, s.renewal_day, {:period}::date AS period_start` + from + " WHERE " + where +
		" ORDER BY c.name, s.id LIMIT {:limit} OFFSET {:offset}").
		WithContext(ctx).Bind(bound).All(&out.Items)
	if out.Items == nil {
		out.Items = []SubscriptionDue{}
	}
	return out, err
}

// ChaseList lists blocked invoices once per account manager of the placements
// they bill (a null manager when no placement is charged), sorted by account
// manager name then client name.
func (Reports) ChaseList(ctx context.Context, b dbx.Builder, p Page) (List[ChaseItem], error) {
	p = p.Normalize()
	out := List[ChaseItem]{Items: []ChaseItem{}}

	from := ` FROM invoices i
		JOIN clients c ON c.id = i.client_id
		LEFT JOIN invoice_charges ch ON ch.invoice_id = i.id AND ch.placement_id IS NOT NULL
		LEFT JOIN placements p ON p.id = ch.placement_id
		LEFT JOIN account_managers am ON am.id = p.account_manager_id`
	where := `i.status = 'blocked'`
	group := ` GROUP BY i.id, c.name, am.id, am.name`

	if err := b.NewQuery("SELECT count(*) FROM (SELECT 1" + from + " WHERE " + where + group + ") rows").
		WithContext(ctx).Row(&out.Total); err != nil {
		return out, err
	}
	err := b.NewQuery(`SELECT i.id AS invoice_id, i.client_id, c.name AS client_name,
		am.id AS account_manager_id,
		COALESCE(am.name, 'No account manager') AS account_manager_name,
		ARRAY(
			SELECT m->>'label'
			FROM jsonb_array_elements(
				CASE WHEN jsonb_typeof(i.missing) = 'array' THEN i.missing ELSE '[]'::jsonb END
			) AS m
			WHERE m ? 'label' AND m->>'label' IS NOT NULL
		) AS missing` + from + " WHERE " + where + group +
		` ORDER BY COALESCE(am.name, 'No account manager'), c.name, i.id, am.id NULLS LAST
		LIMIT {:limit} OFFSET {:offset}`).
		WithContext(ctx).
		Bind(dbx.Params{"limit": p.Limit, "offset": p.Offset}).
		All(&out.Items)
	if out.Items == nil {
		out.Items = []ChaseItem{}
	}
	for i := range out.Items {
		if out.Items[i].Missing == nil {
			out.Items[i].Missing = []string{}
		}
	}
	return out, err
}
