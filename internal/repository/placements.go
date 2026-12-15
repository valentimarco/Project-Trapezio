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

// ErrDuplicateRole is returned when the candidate already has the same
// effective role at the client.
var ErrDuplicateRole = errors.New("store: duplicate placement role")

// Placement is a row of placements, enriched with the referenced names and the
// effective role (the placement's own role, falling back to the candidate's
// main role).
type Placement struct {
	ID                 uuid.UUID        `db:"id" json:"id"`
	ClientID           uuid.UUID        `db:"client_id" json:"client_id"`
	CandidateID        uuid.UUID        `db:"candidate_id" json:"candidate_id"`
	AccountManagerID   uuid.UUID        `db:"account_manager_id" json:"account_manager_id"`
	SignedAt           time.Time        `db:"signed_at" json:"signed_at"`
	StartDate          *time.Time       `db:"start_date" json:"start_date"`
	EndDate            *time.Time       `db:"end_date" json:"end_date"`
	RAL                *decimal.Decimal `db:"ral" json:"ral"`
	FeePercentage      decimal.Decimal  `db:"fee_percentage" json:"fee_percentage"`
	Role               *string          `db:"role" json:"role"`
	ClientName         string           `db:"client_name" json:"client_name"`
	CandidateName      string           `db:"candidate_name" json:"candidate_name"`
	AccountManagerName string           `db:"account_manager_name" json:"account_manager_name"`
	CreatedAt          time.Time        `db:"created_at" json:"created_at"`
	UpdatedAt          time.Time        `db:"updated_at" json:"updated_at"`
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
// client's current percentage on create, and an omitted role keeps the stored
// one on update).
type PlacementInput struct {
	ClientID         uuid.UUID        `json:"client_id" validate:"required"`
	CandidateID      uuid.UUID        `json:"candidate_id" validate:"required"`
	AccountManagerID uuid.UUID        `json:"account_manager_id" validate:"required"`
	SignedAt         string           `json:"signed_at" validate:"required,datetime=2006-01-02"`
	StartDate        *string          `json:"start_date" validate:"omitempty,datetime=2006-01-02"`
	EndDate          *string          `json:"end_date" validate:"omitempty,datetime=2006-01-02"`
	RAL              *decimal.Decimal `json:"ral" validate:"omitempty,money_pos"`
	FeePercentage    *decimal.Decimal `json:"fee_percentage" validate:"omitempty,percent"`
	Role             *string          `json:"role" validate:"omitempty,min=1,max=200"`
}

// Normalize trims blanks to nil (role is trimmed but kept, so blank is rejected).
func (in *PlacementInput) Normalize() {
	in.SignedAt = trim(in.SignedAt)
	in.StartDate, in.EndDate = blankNil(in.StartDate), blankNil(in.EndDate)
	if in.Role != nil {
		r := trim(*in.Role)
		in.Role = &r
	}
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
	var ral, fee, role any
	if in.RAL != nil {
		ral = *in.RAL
	}
	if in.FeePercentage != nil {
		fee = *in.FeePercentage
	}
	if in.Role != nil {
		role = *in.Role
	}
	return dbx.Params{"client": in.ClientID, "cand": in.CandidateID, "am": in.AccountManagerID,
		"signed": signed, "start": start, "end": end, "ral": ral, "fee": fee, "role": role}, nil
}

// PlacementFilter filters placement lists. Active reads the active_placements
// view; Unbilled keeps placements whose start date is reached or unknown and
// have no invoice charge yet.
type PlacementFilter struct {
	ClientID, CandidateID *uuid.UUID
	Active, Unbilled      bool
}

// Placements is the placements repository.
type Placements struct{}

const placementColumns = `p.id, p.client_id, p.candidate_id, p.account_manager_id, p.signed_at,
	p.start_date, p.end_date, p.ral, p.fee_percentage, p.created_at, p.updated_at,
	COALESCE(p.role, ca.main_role) AS role,
	cl.name AS client_name,
	ca.first_name || ' ' || ca.last_name AS candidate_name,
	am.name AS account_manager_name`

const placementJoins = ` JOIN clients cl ON cl.id = p.client_id
	JOIN candidates ca ON ca.id = p.candidate_id
	JOIN account_managers am ON am.id = p.account_manager_id`

func placementFrom(active bool) string {
	if active {
		return " FROM active_placements p" + placementJoins
	}
	return " FROM placements p" + placementJoins
}

func (Placements) List(ctx context.Context, b dbx.Builder, f PlacementFilter, p Page) (List[Placement], error) {
	p = p.Normalize()
	out := List[Placement]{Items: []Placement{}}
	from := placementFrom(f.Active)
	where := "({:client}::uuid IS NULL OR p.client_id = {:client}::uuid) AND ({:cand}::uuid IS NULL OR p.candidate_id = {:cand}::uuid)"
	if f.Unbilled {
		where += ` AND (p.start_date IS NULL OR p.start_date <= current_date)
			AND NOT EXISTS (SELECT 1 FROM invoice_charges ch WHERE ch.placement_id = p.id)`
	}
	params := dbx.Params{"client": optUUID(f.ClientID), "cand": optUUID(f.CandidateID)}
	if err := b.NewQuery("SELECT count(*)" + from + " WHERE " + where).
		WithContext(ctx).Bind(params).Row(&out.Total); err != nil {
		return out, err
	}
	bound := dbx.Params{"limit": p.Limit, "offset": p.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err := b.NewQuery("SELECT " + placementColumns + from + " WHERE " + where +
		" ORDER BY p.signed_at DESC, p.id LIMIT {:limit} OFFSET {:offset}").
		WithContext(ctx).Bind(bound).All(&out.Items)
	if out.Items == nil {
		out.Items = []Placement{}
	}
	return out, err
}

func optUUID(u *uuid.UUID) any {
	if u == nil {
		return nil
	}
	return u.String()
}

func (Placements) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Placement, error) {
	return one[Placement](ctx, b, "SELECT "+placementColumns+placementFrom(false)+" WHERE p.id = {:id}",
		dbx.Params{"id": id})
}

// checkDuplicateRole rejects a placement whose effective role matches another
// placement of the same candidate at the same client.
func checkDuplicateRole(ctx context.Context, b dbx.Builder, clientID, candidateID uuid.UUID, role string, exclude *uuid.UUID) error {
	q := `SELECT EXISTS (SELECT 1 FROM placements p
		JOIN candidates c ON c.id = p.candidate_id
		WHERE p.client_id = {:client}::uuid AND p.candidate_id = {:cand}::uuid
		AND lower(btrim(COALESCE(p.role, c.main_role))) = lower(btrim({:role}::text))`
	params := dbx.Params{"client": clientID, "cand": candidateID, "role": role}
	if exclude != nil {
		q += " AND p.id <> {:exclude}::uuid"
		params["exclude"] = *exclude
	}
	q += ")"
	var exists bool
	if err := b.NewQuery(q).WithContext(ctx).Bind(params).Row(&exists); err != nil {
		return err
	}
	if exists {
		return ErrDuplicateRole
	}
	return nil
}

// Create inserts a placement. When fee_percentage is omitted it is copied from
// the client's current percentage; the client row is locked (FOR SHARE) so the
// copied value cannot change before the insert. Call it inside a transaction.
// A missing client yields *RefError{"client_id"}; a duplicate role yields
// ErrDuplicateRole.
func (Placements) Create(ctx context.Context, b dbx.Builder, in PlacementInput) (*Placement, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	if in.Role != nil {
		if err := checkDuplicateRole(ctx, b, in.ClientID, in.CandidateID, *in.Role, nil); err != nil {
			return nil, err
		}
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
	var idStr string
	err = b.NewQuery(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage, role)
		VALUES ({:client}, {:cand}, {:am}, {:signed}, {:start}, {:end}, {:ral}, {:fee}, {:role})
		RETURNING id`).Bind(p).WithContext(ctx).Row(&idStr)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, err
	}
	return (Placements{}).Get(ctx, b, id)
}

func (Placements) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in PlacementInput) (*Placement, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	var exists bool
	if err := b.NewQuery("SELECT EXISTS (SELECT 1 FROM placements WHERE id = {:id})").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	if in.Role != nil {
		if err := checkDuplicateRole(ctx, b, in.ClientID, in.CandidateID, *in.Role, &id); err != nil {
			return nil, err
		}
	}
	p["id"] = id
	var idStr string
	err = b.NewQuery(`UPDATE placements SET client_id = {:client}, candidate_id = {:cand},
		account_manager_id = {:am}, signed_at = {:signed}, start_date = {:start}, end_date = {:end},
		ral = {:ral}, fee_percentage = COALESCE({:fee}::numeric, fee_percentage),
		role = COALESCE({:role}::text, role), updated_at = now()
		WHERE id = {:id} RETURNING id`).Bind(p).WithContext(ctx).Row(&idStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return (Placements{}).Get(ctx, b, id)
}

func (Placements) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "placements", id)
}
