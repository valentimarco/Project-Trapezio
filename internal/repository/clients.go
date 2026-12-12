package repository

import (
	"context"
	"encoding/json"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// BillingConfig is the per-client billing settings stored as jsonb.
//
// Shape contract: a client created without billing_config stores and returns
// {"courtesy_emails":[],"requires_po":false} — delivery is omitted when empty
// (never stored as "") and no field is ever null.
type BillingConfig struct {
	CourtesyEmails []string `json:"courtesy_emails" validate:"dive,email"`
	Delivery       string   `json:"delivery,omitempty" validate:"omitempty,oneof=email invoicing_software"`
	RequiresPO     bool     `json:"requires_po"`
}

// Client is a row of clients.
type Client struct {
	ID            uuid.UUID               `db:"id" json:"id"`
	Name          string                  `db:"name" json:"name"`
	FeePercentage decimal.Decimal         `db:"fee_percentage" json:"fee_percentage"`
	BillingConfig db.JSONB[BillingConfig] `db:"billing_config" json:"billing_config"`
	CreatedAt     time.Time               `db:"created_at" json:"created_at"`
	UpdatedAt     time.Time               `db:"updated_at" json:"updated_at"`
}

// MarshalJSON renders the fee with exactly 2 decimals and unwraps billing_config.
func (c Client) MarshalJSON() ([]byte, error) {
	type plain Client
	bc := c.BillingConfig.V
	if bc.CourtesyEmails == nil {
		bc.CourtesyEmails = []string{}
	}
	return json.Marshal(struct {
		plain
		FeePercentage string        `json:"fee_percentage"`
		BillingConfig BillingConfig `json:"billing_config"`
	}{plain(c), c.FeePercentage.StringFixed(2), bc})
}

// ClientInput is the editable field set (PUT replaces all of it).
type ClientInput struct {
	Name          string           `json:"name" validate:"required,max=200"`
	FeePercentage *decimal.Decimal `json:"fee_percentage" validate:"required,percent"`
	BillingConfig BillingConfig    `json:"billing_config"`
}

// Normalize trims text fields and fixes the billing_config shape: nil
// courtesy_emails become an empty array and empty delivery is dropped by the
// omitempty tag, so a default client never stores "" or null.
func (in *ClientInput) Normalize() {
	in.Name = trim(in.Name)
	if in.BillingConfig.CourtesyEmails == nil {
		in.BillingConfig.CourtesyEmails = []string{}
	}
	for i := range in.BillingConfig.CourtesyEmails {
		in.BillingConfig.CourtesyEmails[i] = trim(in.BillingConfig.CourtesyEmails[i])
	}
}

// ListFilter filters lists by a name substring.
type ListFilter struct{ Q string }

// Clients is the clients repository.
type Clients struct{}

func (Clients) List(ctx context.Context, b dbx.Builder, f ListFilter, p Page) (List[Client], error) {
	return list[Client](ctx, b, "clients", "name ILIKE {:q}", "name, id",
		dbx.Params{"q": likePattern(f.Q)}, p)
}

func (Clients) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Client, error) {
	return one[Client](ctx, b, "SELECT * FROM clients WHERE id = {:id}", dbx.Params{"id": id})
}

func (Clients) Create(ctx context.Context, b dbx.Builder, in ClientInput) (*Client, error) {
	return one[Client](ctx, b, `INSERT INTO clients (name, fee_percentage, billing_config)
		VALUES ({:name}, {:fee}, {:bc}) RETURNING *`, dbx.Params{
		"name": in.Name, "fee": *in.FeePercentage, "bc": db.JSONB[BillingConfig]{V: in.BillingConfig}})
}

func (Clients) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in ClientInput) (*Client, error) {
	return one[Client](ctx, b, `UPDATE clients SET name = {:name}, fee_percentage = {:fee},
		billing_config = {:bc}, updated_at = now() WHERE id = {:id} RETURNING *`, dbx.Params{
		"id": id, "name": in.Name, "fee": *in.FeePercentage, "bc": db.JSONB[BillingConfig]{V: in.BillingConfig}})
}

func (Clients) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "clients", id)
}
