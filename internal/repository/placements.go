package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// Placement is a row of placements.
type Placement struct {
	ID               uuid.UUID        `db:"id" json:"id"`
	ClientID         uuid.UUID        `db:"client_id" json:"client_id"`
	CandidateID      uuid.UUID        `db:"candidate_id" json:"candidate_id"`
	AccountManagerID uuid.UUID        `db:"account_manager_id" json:"account_manager_id"`
	SignedAt         time.Time        `db:"signed_at" json:"signed_at"`
	StartDate        *time.Time       `db:"start_date" json:"start_date"`
	EndDate          *time.Time       `db:"end_date" json:"end_date"`
	RAL              *decimal.Decimal `db:"ral" json:"ral"`
	FeePercentage    decimal.Decimal  `db:"fee_percentage" json:"fee_percentage"`
	CreatedAt        time.Time        `db:"created_at" json:"created_at"`
	UpdatedAt        time.Time        `db:"updated_at" json:"updated_at"`
}

// MarshalJSON renders dates as YYYY-MM-DD and money/percent with 2 decimals.
func (p Placement) MarshalJSON() ([]byte, error) {
	type plain Placement
	signed := p.SignedAt.Format(dateLayout)
	return json.Marshal(struct {
		plain
		SignedAt      string  `json:"signed_at"`
		StartDate     *string `json:"start_date"`
		EndDate       *string `json:"end_date"`
		RAL           *string `json:"ral"`
		FeePercentage string  `json:"fee_percentage"`
	}{plain(p), signed, fmtDate(p.StartDate), fmtDate(p.EndDate), fixed2(p.RAL), p.FeePercentage.StringFixed(2)})
}

// fixed2 renders an optional decimal with exactly 2 decimals.
func fixed2(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

// PlacementInput is the editable field set (PUT replaces all of it, except that
// an omitted fee_percentage keeps the stored one on update and copies the
// client's current percentage on create).
type PlacementInput struct {
	ClientID         uuid.UUID        `json:"client_id" validate:"required"`
	CandidateID      uuid.UUID        `json:"candidate_id" validate:"required"`
	AccountManagerID uuid.UUID        `json:"account_manager_id" validate:"required"`
	SignedAt         string           `json:"signed_at" validate:"required,datetime=2006-01-02"`
	StartDate        *string          `json:"start_date" validate:"omitempty,datetime=2006-01-02"`
	EndDate          *string          `json:"end_date" validate:"omitempty,datetime=2006-01-02"`
	RAL              *decimal.Decimal `json:"ral" validate:"omitempty,money"`
	FeePercentage    *decimal.Decimal `json:"fee_percentage" validate:"omitempty,percent"`
}

// Normalize trims blanks to nil.
func (in *PlacementInput) Normalize() {
	in.SignedAt = trim(in.SignedAt)
	in.StartDate, in.EndDate = blankNil(in.StartDate), blankNil(in.EndDate)
}

// DateOrderOK reports whether end_date is not before start_date (call after validation).
func (in PlacementInput) DateOrderOK() bool {
	if in.StartDate == nil || in.EndDate == nil {
		return true
	}
	return *in.EndDate >= *in.StartDate // ISO dates compare lexically
}

func (in PlacementInput) params() (dbx.Params, error) {
	signed, err := time.Parse(dateLayout, in.SignedAt)
	if err != nil {
		return nil, err
	}
	start, err := parseDate(in.StartDate)
	if err != nil {
		return nil, err
	}
	end, err := parseDate(in.EndDate)
	if err != nil {
		return nil, err
	}
	var ral, fee any
	if in.RAL != nil {
		ral = *in.RAL
	}
	if in.FeePercentage != nil {
		fee = *in.FeePercentage
	}
	return dbx.Params{"client": in.ClientID, "cand": in.CandidateID, "am": in.AccountManagerID,
		"signed": signed, "start": start, "end": end, "ral": ral, "fee": fee}, nil
}

// PlacementFilter filters placement lists. Active reads the active_placements view.
type PlacementFilter struct {
	ClientID, CandidateID *uuid.UUID
	Active                bool
}

// Placements is the placements repository.
type Placements struct{}

func (Placements) List(ctx context.Context, b dbx.Builder, f PlacementFilter, p Page) (List[Placement], error) {
	table := "placements"
	if f.Active {
		table = "active_placements"
	}
	return list[Placement](ctx, b, table,
		"({:client}::uuid IS NULL OR client_id = {:client}::uuid) AND ({:cand}::uuid IS NULL OR candidate_id = {:cand}::uuid)",
		"signed_at DESC, id", dbx.Params{"client": optUUID(f.ClientID), "cand": optUUID(f.CandidateID)}, p)
}

func optUUID(u *uuid.UUID) any {
	if u == nil {
		return nil
	}
	return u.String()
}

func (Placements) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Placement, error) {
	return one[Placement](ctx, b, "SELECT * FROM placements WHERE id = {:id}", dbx.Params{"id": id})
}

// Create inserts a placement. When fee_percentage is omitted it is copied from
// the client's current percentage; the client row is locked (FOR SHARE) so the
// copied value cannot change before the insert. Call it inside a transaction.
// A missing client yields *RefError{"client_id"}.
func (Placements) Create(ctx context.Context, b dbx.Builder, in PlacementInput) (*Placement, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	if in.FeePercentage == nil {
		var fee decimal.Decimal
		err := b.NewQuery("SELECT fee_percentage FROM clients WHERE id = {:id} FOR SHARE").
			WithContext(ctx).Bind(dbx.Params{"id": in.ClientID}).Row(&fee)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &RefError{Field: "client_id"}
		}
		if err != nil {
			return nil, err
		}
		p["fee"] = fee
	}
	return one[Placement](ctx, b, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage)
		VALUES ({:client}, {:cand}, {:am}, {:signed}, {:start}, {:end}, {:ral}, {:fee}) RETURNING *`, p)
}

func (Placements) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in PlacementInput) (*Placement, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	p["id"] = id
	return one[Placement](ctx, b, `UPDATE placements SET client_id = {:client}, candidate_id = {:cand},
		account_manager_id = {:am}, signed_at = {:signed}, start_date = {:start}, end_date = {:end},
		ral = {:ral}, fee_percentage = COALESCE({:fee}::numeric, fee_percentage), updated_at = now()
		WHERE id = {:id} RETURNING *`, p)
}

func (Placements) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "placements", id)
}
