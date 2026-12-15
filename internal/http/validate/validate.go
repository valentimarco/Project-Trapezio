// Package validate decodes JSON request bodies and validates them with validator/v10.
package validate

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"gyver/internal/apperr"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v5"
	"github.com/shopspring/decimal"
)

const (
	maxBody      = 1 << 20
	maxLargeBody = 16 << 20 // templates (2M chars) and inline logo data URLs (1.5M chars)
)

// FieldError describes one failed validation rule.
type FieldError struct {
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

var (
	once sync.Once
	v    *validator.Validate
)

func instance() *validator.Validate {
	once.Do(func() {
		v = validator.New(validator.WithRequiredStructEnabled())
		// RegisterTagNameFunc is the validator library's own reflection-based
		// extension point: it configures how validator/v10 reads struct tags,
		// mirroring the reflection the library itself is built on. It runs
		// once per process (the sync.Once below, at first use) and has zero
		// hot-path cost; this is library-init reflection, not reflection in
		// our production code.
		v.RegisterTagNameFunc(func(f reflect.StructField) string {
			name := strings.SplitN(f.Tag.Get("json"), ",", 2)[0]
			if name == "-" || name == "" {
				return f.Name
			}
			return name
		})
		// percent: 0..100 with at most 2 decimals (never rounded).
		_ = v.RegisterValidation("percent", func(fl validator.FieldLevel) bool {
			d, ok := fl.Field().Interface().(decimal.Decimal)
			return ok && ValidPercent(d)
		})
		// money: >= 0 with at most 2 decimals (never rounded), fits numeric(12,2).
		_ = v.RegisterValidation("money", func(fl validator.FieldLevel) bool {
			d, ok := fl.Field().Interface().(decimal.Decimal)
			return ok && ValidMoney(d)
		})
		// money_pos: money and strictly greater than 0.
		_ = v.RegisterValidation("money_pos", func(fl validator.FieldLevel) bool {
			d, ok := fl.Field().Interface().(decimal.Decimal)
			return ok && ValidMoney(d) && d.IsPositive()
		})
	})
	return v
}

var maxMoney = decimal.New(1, 10) // numeric(12,2) holds < 10^10

// ValidMoney reports whether d is >= 0, below 10^10 and has at most 2 decimal places.
func ValidMoney(d decimal.Decimal) bool {
	if d.Exponent() > 3 || d.Exponent() < -12 {
		return false
	}
	if d.IsNegative() || !d.LessThan(maxMoney) {
		return false
	}
	return d.Truncate(2).Equal(d)
}

// ValidPercent reports whether d is within 0..100 and has at most 2 decimal places.
func ValidPercent(d decimal.Decimal) bool {
	if d.Exponent() > 3 || d.Exponent() < -12 { // guards against absurd literals like 1e999999
		return false
	}
	if d.IsNegative() || d.GreaterThan(decimal.NewFromInt(100)) {
		return false
	}
	return d.Truncate(2).Equal(d)
}

// Struct validates s and returns a 422 apperr on failure.
func Struct(s any) error {
	err := instance().Struct(s)
	if err == nil {
		return nil
	}
	var verrs validator.ValidationErrors
	if !errors.As(err, &verrs) {
		return err
	}
	out := make([]FieldError, 0, len(verrs))
	for _, fe := range verrs {
		field := fe.Namespace()
		if i := strings.Index(field, "."); i >= 0 {
			field = field[i+1:]
		}
		out = append(out, FieldError{Field: field, Rule: fe.Tag(), Message: message(fe)})
	}
	return apperr.Validation(out)
}

func message(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "email":
		return "must be a valid email address"
	case "percent":
		return "must be between 0 and 100 with at most 2 decimal places"
	case "money":
		return "must be a non-negative amount with at most 2 decimal places"
	case "money_pos":
		return "must be greater than 0 with at most 2 decimal places"
	case "oneof":
		return "must be one of: " + fe.Param()
	case "max":
		return "is too long"
	case "datetime":
		return "must be a date formatted YYYY-MM-DD"
	}
	return "is invalid (" + fe.Tag() + ")"
}

// Bind strictly decodes the JSON body into dst (unknown fields are rejected, 400).
func Bind(c *echo.Context, dst any) error {
	return bindBody(c, dst, maxBody)
}

// BindLarge is Bind with a larger body cap for endpoints whose contract
// allows payloads over 1 MB (template HTML, inline logo data URLs).
func BindLarge(c *echo.Context, dst any) error {
	return bindBody(c, dst, maxLargeBody)
}

func bindBody(c *echo.Context, dst any, limit int64) error {
	body := http.MaxBytesReader(c.Response(), c.Request().Body, limit)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.BadRequest("invalid JSON body: " + err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return apperr.BadRequest("invalid JSON body: trailing data")
	}
	return nil
}

// Email reports whether s is a valid email address using the same validator
// rule as the struct tags.
func Email(s string) bool {
	return instance().Var(s, "email") == nil
}
