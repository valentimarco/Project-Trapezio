package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

const dateLayout = "2006-01-02"

// Candidate is a row of candidates.
type Candidate struct {
	ID          uuid.UUID  `db:"id" json:"id"`
	FirstName   string     `db:"first_name" json:"first_name"`
	LastName    string     `db:"last_name" json:"last_name"`
	BirthDate   *time.Time `db:"birth_date" json:"birth_date"`
	Nationality *string    `db:"nationality" json:"nationality"`
	MainRole    *string    `db:"main_role" json:"main_role"`
	CreatedAt   time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at" json:"updated_at"`
}

// MarshalJSON renders birth_date as YYYY-MM-DD.
func (c Candidate) MarshalJSON() ([]byte, error) {
	type plain Candidate
	var bd *string
	if c.BirthDate != nil {
		s := c.BirthDate.Format(dateLayout)
		bd = &s
	}
	return json.Marshal(struct {
		plain
		BirthDate *string `json:"birth_date"`
	}{plain(c), bd})
}

// CandidateInput is the editable field set (PUT replaces all of it).
type CandidateInput struct {
	FirstName   string  `json:"first_name" validate:"required,max=200"`
	LastName    string  `json:"last_name" validate:"required,max=200"`
	BirthDate   *string `json:"birth_date" validate:"omitempty,datetime=2006-01-02"`
	Nationality *string `json:"nationality" validate:"omitempty,max=100"`
	MainRole    *string `json:"main_role" validate:"omitempty,max=200"`
}

// Normalize trims text fields and turns blanks into nil.
func (in *CandidateInput) Normalize() {
	in.FirstName, in.LastName = trim(in.FirstName), trim(in.LastName)
	in.BirthDate, in.Nationality, in.MainRole = blankNil(in.BirthDate), blankNil(in.Nationality), blankNil(in.MainRole)
}

func (in CandidateInput) params() (dbx.Params, error) {
	var bd *time.Time
	if in.BirthDate != nil {
		t, err := time.Parse(dateLayout, *in.BirthDate)
		if err != nil {
			return nil, err
		}
		bd = &t
	}
	return dbx.Params{"first": in.FirstName, "last": in.LastName, "bd": bd, "nat": in.Nationality, "main_role": in.MainRole}, nil
}

// Candidates is the candidates repository.
type Candidates struct{}

func (Candidates) List(ctx context.Context, b dbx.Builder, f ListFilter, p Page) (List[Candidate], error) {
	return list[Candidate](ctx, b, "candidates",
		"(first_name || ' ' || last_name) ILIKE {:q} OR (last_name || ' ' || first_name) ILIKE {:q}",
		"last_name, first_name, id", dbx.Params{"q": likePattern(f.Q)}, p)
}

func (Candidates) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Candidate, error) {
	return one[Candidate](ctx, b, "SELECT * FROM candidates WHERE id = {:id}", dbx.Params{"id": id})
}

func (Candidates) Create(ctx context.Context, b dbx.Builder, in CandidateInput) (*Candidate, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	return one[Candidate](ctx, b, `INSERT INTO candidates (first_name, last_name, birth_date, nationality, main_role)
		VALUES ({:first}, {:last}, {:bd}, {:nat}, {:main_role}) RETURNING *`, p)
}

func (Candidates) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in CandidateInput) (*Candidate, error) {
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	p["id"] = id
	return one[Candidate](ctx, b, `UPDATE candidates SET first_name = {:first}, last_name = {:last},
		birth_date = {:bd}, nationality = {:nat}, main_role = {:main_role}, updated_at = now()
		WHERE id = {:id} RETURNING *`, p)
}

func (Candidates) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "candidates", id)
}
