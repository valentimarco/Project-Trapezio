package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// Subscription is a row of subscriptions.
type Subscription struct {
	ID          uuid.UUID       `db:"id" json:"id"`
	ClientID    uuid.UUID       `db:"client_id" json:"client_id"`
	Amount      decimal.Decimal `db:"amount" json:"amount"`
	RenewalDay  int16           `db:"renewal_day" json:"renewal_day"`
	Status      string          `db:"status" json:"status"`
	StartedAt   time.Time       `db:"started_at" json:"started_at"`
	CancelledAt *time.Time      `db:"cancelled_at" json:"cancelled_at"`
	CreatedAt   time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time       `db:"updated_at" json:"updated_at"`
}

// MarshalJSON renders dates as YYYY-MM-DD and the amount with 2 decimals.
func (s Subscription) MarshalJSON() ([]byte, error) {
	type plain Subscription
	return json.Marshal(struct {
		plain
		Amount      string  `json:"amount"`
		StartedAt   string  `json:"started_at"`
		CancelledAt *string `json:"cancelled_at"`
	}{plain(s), s.Amount.StringFixed(2), s.StartedAt.Format(dateLayout), fmtDate(s.CancelledAt)})
}

// SubscriptionInput is the editable field set.
//
// Status rules (create and PUT):
//   - cancelled_at set            -> status becomes 'cancelled' (status 'active' alongside it is a 422).
//   - status 'active', no date    -> active, cancelled_at cleared (the only way to reactivate).
//   - status 'cancelled', no date -> cancelled, an existing cancelled_at is kept.
//   - neither given               -> on PUT the stored status and cancelled_at are kept (a
//     cancelled subscription is never silently reactivated); on create it is 'active'.
type SubscriptionInput struct {
	ClientID    uuid.UUID        `json:"client_id" validate:"required"`
	Amount      *decimal.Decimal `json:"amount" validate:"required,money"`
	RenewalDay  int16            `json:"renewal_day" validate:"required,min=1,max=28"`
	StartedAt   string           `json:"started_at" validate:"required,datetime=2006-01-02"`
	CancelledAt *string          `json:"cancelled_at" validate:"omitempty,datetime=2006-01-02"`
	Status      *string          `json:"status" validate:"omitempty,oneof=active cancelled"`
}

// Normalize trims text fields.
func (in *SubscriptionInput) Normalize() {
	in.StartedAt = trim(in.StartedAt)
	in.CancelledAt, in.Status = blankNil(in.CancelledAt), blankNil(in.Status)
}

// StatusConflict reports a contradictory status/cancelled_at pair.
func (in SubscriptionInput) StatusConflict() bool {
	return in.CancelledAt != nil && in.Status != nil && *in.Status == "active"
}

// CancelledBeforeStart reports cancelled_at earlier than started_at.
func (in SubscriptionInput) CancelledBeforeStart() bool {
	return in.CancelledAt != nil && *in.CancelledAt < in.StartedAt
}

func (in SubscriptionInput) params() (dbx.Params, error) {
	started, err := parseDate(&in.StartedAt)
	if err != nil {
		return nil, err
	}
	cancelled, err := parseDate(in.CancelledAt)
	if err != nil {
		return nil, err
	}
	var status any
	if in.Status != nil {
		status = *in.Status
	}
	return dbx.Params{"client": in.ClientID, "amount": *in.Amount, "day": in.RenewalDay,
		"started": started, "cat": cancelled, "st": status}, nil
}

// SubscriptionFilter filters subscription lists.
type SubscriptionFilter struct {
	ClientID *uuid.UUID
	Status   string // "" = any
}

// Subscriptions is the subscriptions repository.
type Subscriptions struct{}

func (Subscriptions) List(ctx context.Context, b dbx.Builder, f SubscriptionFilter, p Page) (List[Subscription], error) {
	var st any
	if f.Status != "" {
		st = f.Status
	}
	return list[Subscription](ctx, b, "subscriptions",
		"({:client}::uuid IS NULL OR client_id = {:client}::uuid) AND ({:st}::text IS NULL OR status::text = {:st}::text)",
		"started_at DESC, id", dbx.Params{"client": optUUID(f.ClientID), "st": st}, p)
}

func (Subscriptions) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Subscription, error) {
	return one[Subscription](ctx, b, "SELECT * FROM subscriptions WHERE id = {:id}", dbx.Params{"id": id})
}

func (Subscriptions) Create(ctx context.Context, b dbx.Builder, in SubscriptionInput) (*Subscription, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	return one[Subscription](ctx, b, `INSERT INTO subscriptions (client_id, amount, renewal_day, status, started_at, cancelled_at)
		VALUES ({:client}, {:amount}, {:day},
		  CASE WHEN {:cat}::date IS NOT NULL THEN 'cancelled' ELSE COALESCE({:st}::text, 'active') END::subscription_status,
		  {:started}, {:cat}::date) RETURNING *`, p)
}

func (Subscriptions) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in SubscriptionInput) (*Subscription, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	p["id"] = id
	return one[Subscription](ctx, b, `UPDATE subscriptions SET client_id = {:client}, amount = {:amount},
		renewal_day = {:day}, started_at = {:started},
		status = CASE WHEN {:cat}::date IS NOT NULL THEN 'cancelled' ELSE COALESCE({:st}::text, status::text) END::subscription_status,
		cancelled_at = CASE WHEN {:cat}::date IS NOT NULL THEN {:cat}::date
		                    WHEN {:st}::text = 'active' THEN NULL ELSE cancelled_at END,
		updated_at = now() WHERE id = {:id} RETURNING *`, p)
}

func (Subscriptions) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "subscriptions", id)
}
