package repository

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

func trim(s string) string { return strings.TrimSpace(s) }

// blankNil trims and maps an empty string to nil.
func blankNil(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

// AccountManager is a row of account_managers.
type AccountManager struct {
	ID        uuid.UUID `db:"id" json:"id"`
	Name      string    `db:"name" json:"name"`
	Email     *string   `db:"email" json:"email"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

// AccountManagerInput is the editable field set (PUT replaces all of it).
type AccountManagerInput struct {
	Name  string  `json:"name" validate:"required,max=200"`
	Email *string `json:"email" validate:"omitempty,email,max=254"`
}

// Normalize trims text and lowercases the email.
func (in *AccountManagerInput) Normalize() {
	in.Name = trim(in.Name)
	in.Email = blankNil(in.Email)
	if in.Email != nil {
		l := strings.ToLower(*in.Email)
		in.Email = &l
	}
}

// AccountManagers is the account managers repository.
type AccountManagers struct{}

func (AccountManagers) List(ctx context.Context, b dbx.Builder, f ListFilter, p Page) (List[AccountManager], error) {
	return list[AccountManager](ctx, b, "account_managers", "name ILIKE {:q}", "name, id",
		dbx.Params{"q": likePattern(f.Q)}, p)
}

func (AccountManagers) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*AccountManager, error) {
	return one[AccountManager](ctx, b, "SELECT * FROM account_managers WHERE id = {:id}", dbx.Params{"id": id})
}

func (AccountManagers) Create(ctx context.Context, b dbx.Builder, in AccountManagerInput) (*AccountManager, error) {
	return one[AccountManager](ctx, b, `INSERT INTO account_managers (name, email)
		VALUES ({:name}, {:email}) RETURNING *`, dbx.Params{"name": in.Name, "email": in.Email})
}

func (AccountManagers) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in AccountManagerInput) (*AccountManager, error) {
	return one[AccountManager](ctx, b, `UPDATE account_managers SET name = {:name}, email = {:email},
		updated_at = now() WHERE id = {:id} RETURNING *`, dbx.Params{"id": id, "name": in.Name, "email": in.Email})
}

func (AccountManagers) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	return del(ctx, b, "account_managers", id)
}
