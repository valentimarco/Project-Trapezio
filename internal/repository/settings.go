package repository

import (
	"context"
	"errors"
	"time"

	"github.com/pocketbase/dbx"
)

// Settings is the singleton row of agency billing settings. Before the first
// save every nullable field (and updated_at) is null.
type Settings struct {
	AgencyName      *string    `db:"agency_name" json:"agency_name"`
	AgencyEmail     *string    `db:"agency_email" json:"agency_email"`
	AgencyAddress   *string    `db:"agency_address" json:"agency_address"`
	AgencyVATNumber *string    `db:"agency_vat_number" json:"agency_vat_number"`
	LogoDataURL     *string    `db:"logo_data_url" json:"logo_data_url"`
	UpdatedAt       *time.Time `db:"updated_at" json:"updated_at"`
}

// SettingsInput is the replacement body of PUT /settings.
type SettingsInput struct {
	AgencyName      string  `json:"agency_name" validate:"required,max=200"`
	AgencyEmail     string  `json:"agency_email" validate:"required,email,max=254"`
	AgencyAddress   *string `json:"agency_address" validate:"omitempty,max=1000"`
	AgencyVATNumber *string `json:"agency_vat_number" validate:"omitempty,max=50"`
	LogoDataURL     *string `json:"logo_data_url" validate:"omitempty,max=1500000"`
}

// Normalize trims text fields and turns empty optional strings into null.
func (in *SettingsInput) Normalize() {
	in.AgencyName = trim(in.AgencyName)
	in.AgencyEmail = trim(in.AgencyEmail)
	in.AgencyAddress = blankNil(in.AgencyAddress)
	in.AgencyVATNumber = blankNil(in.AgencyVATNumber)
	in.LogoDataURL = blankNil(in.LogoDataURL)
}

const settingsColumns = `agency_name, agency_email, agency_address, agency_vat_number, logo_data_url, updated_at`

// SettingsRepo is the settings repository.
type SettingsRepo struct{}

// Get returns the saved settings, or the empty defaults before the first save.
func (SettingsRepo) Get(ctx context.Context, b dbx.Builder) (*Settings, error) {
	s, err := one[Settings](ctx, b, "SELECT "+settingsColumns+" FROM settings WHERE id = true", nil)
	if errors.Is(err, ErrNotFound) {
		return &Settings{}, nil
	}
	return s, err
}

// Put replaces the singleton settings row.
func (SettingsRepo) Put(ctx context.Context, b dbx.Builder, in SettingsInput) (*Settings, error) {
	params := dbx.Params{
		"name": in.AgencyName, "email": in.AgencyEmail,
		"addr": in.AgencyAddress, "vat": in.AgencyVATNumber, "logo": in.LogoDataURL,
	}
	return one[Settings](ctx, b, `INSERT INTO settings
		(id, agency_name, agency_email, agency_address, agency_vat_number, logo_data_url, updated_at)
		VALUES (true, {:name}, {:email}, {:addr}, {:vat}, {:logo}, now())
		ON CONFLICT (id) DO UPDATE SET agency_name = EXCLUDED.agency_name,
			agency_email = EXCLUDED.agency_email, agency_address = EXCLUDED.agency_address,
			agency_vat_number = EXCLUDED.agency_vat_number, logo_data_url = EXCLUDED.logo_data_url,
			updated_at = now()
		RETURNING `+settingsColumns, params)
}
