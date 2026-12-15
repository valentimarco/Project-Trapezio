package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/repository"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

const maxTemplateBody = 2_000_000

var (
	fieldKeyRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	fieldMarkerRe  = regexp.MustCompile(`<span data-field="([^"]*)"></span>`)
	inputKinds     = map[string]bool{"text": true, "money": true, "percent": true, "date": true, "email": true, "int": true}
	ruleMaxPerType = func() map[string]int {
		m := make(map[string]int, len(repository.RuleTypes))
		for _, t := range repository.RuleTypes {
			m[t.Type] = t.MaxPerClient
		}
		return m
	}()
)

const (
	chargesBlock       = `<div data-block="charges"></div>`
	chargesSampleTable = `<table><tr><th>Description</th><th>Amount</th></tr><tr><td>Sample line</td><td>€ 1.000,00</td></tr></table>`
)

// registerBillingConfig mounts the billing configuration endpoints:
// /settings, /rule-types, /clients/:id/rules and /invoice-templates.
func registerBillingConfig(e *echo.Echo, d *db.DB) {
	settings := repository.SettingsRepo{}
	ruleSets := repository.RuleSets{}
	templates := repository.Templates{}
	invoices := repository.Invoices{}

	// ------------------------------------------------------------- settings
	e.GET("/settings", func(c *echo.Context) error {
		out, err := settings.Get(c.Request().Context(), d.X)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.PUT("/settings", func(c *echo.Context) error {
		in, err := bindLarge[repository.SettingsInput](c)
		if err != nil {
			return err
		}
		out, err := settings.Put(c.Request().Context(), d.X, in)
		if err != nil {
			return mapBillingErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})

	// ---------------------------------------------------------------- rules
	e.GET("/rule-types", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, struct {
			Items []repository.RuleTypeInfo `json:"items"`
		}{repository.RuleTypes})
	})
	e.GET("/clients/:id/rules", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		out, err := ruleSets.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.PUT("/clients/:id/rules", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		var in ruleSetInput
		if err := validate.BindLarge(c, &in); err != nil {
			return err
		}
		rules, ferrs := parseRules(in.Rules)
		if len(ferrs) > 0 {
			return apperr.Validation(ferrs)
		}
		var out *repository.RuleSet
		var openIDs []uuid.UUID
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			out, err = ruleSets.Put(c.Request().Context(), tx.X, id, in.TemplateID, rules)
			if err != nil {
				return err
			}
			if openIDs, err = invoices.OpenIDsForClient(c.Request().Context(), tx.X, id); err != nil {
				return err
			}
			for _, invID := range openIDs {
				if err := invoices.Recalculate(c.Request().Context(), tx.X, invID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return mapBillingErr(err)
		}
		emitChanged(c.Request().Context(), d, "clients", id)
		emitChanged(c.Request().Context(), d, "invoices", openIDs...)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, out)
	})

	// ------------------------------------------------------------ templates
	e.GET("/invoice-templates", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		out, err := templates.List(c.Request().Context(), d.X, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.POST("/invoice-templates", func(c *echo.Context) error {
		in, ferrs, err := bindTemplateInput(c)
		if err != nil {
			return err
		}
		if len(ferrs) > 0 {
			return apperr.Validation(ferrs)
		}
		var out *repository.InvoiceTemplate
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			out, err = templates.Create(c.Request().Context(), tx.X, in)
			return err
		})
		if err != nil {
			return mapBillingErr(err)
		}
		emitChanged(c.Request().Context(), d, "templates", out.ID)
		return c.JSON(http.StatusCreated, out)
	})
	e.GET("/invoice-templates/catalog", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, struct {
			Items []repository.CatalogField `json:"items"`
		}{repository.TemplateCatalog})
	})
	e.POST("/invoice-templates/preview", func(c *echo.Context) error {
		var in previewInput
		if err := validate.BindLarge(c, &in); err != nil {
			return err
		}
		if in.BodyHTML == nil {
			return fieldError("body_html", "required", "The HTML body is required")
		}
		fields := []repository.TemplateField{}
		if len(in.Fields) > 0 && string(in.Fields) != "null" {
			parsed, ferrs := parseTemplateFields(in.Fields)
			if len(ferrs) > 0 {
				return apperr.Validation(ferrs)
			}
			fields = parsed
		}
		if in.InvoiceID != nil {
			data, err := repository.Invoices{}.RenderData(c.Request().Context(), d.X, *in.InvoiceID)
			if err != nil {
				return mapErr(err)
			}
			data.BodyHTML = *in.BodyHTML
			data.TemplateFields = fields
			return c.JSON(http.StatusOK, map[string]string{
				"html": repository.RenderInvoiceHTML(*data),
			})
		}
		return c.JSON(http.StatusOK, map[string]string{
			"html": renderSample(*in.BodyHTML, repository.TemplateCatalog, fields),
		})
	})
	e.GET("/invoice-templates/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		out, err := templates.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.PUT("/invoice-templates/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, ferrs, err := bindTemplateInput(c)
		if err != nil {
			return err
		}
		if len(ferrs) > 0 {
			return apperr.Validation(ferrs)
		}
		var out *repository.InvoiceTemplate
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			out, err = templates.Update(c.Request().Context(), tx.X, id, in)
			return err
		})
		if errors.Is(err, repository.ErrCannotUnsetDefault) {
			return fieldError("is_default", "check", "The default template cannot be un-set directly; make another template the default")
		}
		if err != nil {
			return mapBillingErr(err)
		}
		emitChanged(c.Request().Context(), d, "templates", out.ID)
		return c.JSON(http.StatusOK, out)
	})
	e.DELETE("/invoice-templates/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			return templates.Delete(c.Request().Context(), tx.X, id)
		})
		if err != nil {
			var inUse *repository.TemplateInUseError
			if errors.As(err, &inUse) {
				if inUse.Default {
					return apperr.Conflict("in_use", "The default template cannot be deleted")
				}
				details := []inUseDetail{}
				if inUse.Clients > 0 {
					details = append(details, inUseDetail{Resource: "clients", Count: inUse.Clients})
				}
				if inUse.OpenInvoices > 0 {
					details = append(details, inUseDetail{Resource: "invoices", Count: inUse.OpenInvoices})
				}
				msg := "This template is used by a client rule set"
				if inUse.Clients == 0 {
					msg = "This template is used by an open invoice"
				} else if inUse.OpenInvoices > 0 {
					msg = "This template is in use"
				}
				return &apperr.Error{
					Status:  http.StatusConflict,
					Code:    "in_use",
					Message: msg,
					Details: details,
				}
			}
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "templates", id)
		return c.NoContent(http.StatusNoContent)
	})
}

type inUseDetail struct {
	Resource string `json:"resource"`
	Count    int    `json:"count"`
}

// bindLarge decodes with the large body cap, normalizes and validates.
func bindLarge[In any, P normalizer[In]](c *echo.Context) (In, error) {
	var in In
	if err := validate.BindLarge(c, &in); err != nil {
		return in, err
	}
	P(&in).Normalize()
	return in, validate.Struct(&in)
}

// ---------------------------------------------------------------- rules input

type ruleSetInput struct {
	TemplateID *uuid.UUID      `json:"template_id"`
	Rules      json.RawMessage `json:"rules"`
}

func allowedRuleKeys(typ string) map[string]bool {
	switch typ {
	case "courtesy_copies":
		return map[string]bool{"id": true, "type": true, "emails": true}
	case "require_external_id":
		return map[string]bool{"id": true, "type": true, "key": true, "label": true}
	case "payment_terms":
		return map[string]bool{"id": true, "type": true, "days": true}
	case "billing_date":
		return map[string]bool{"id": true, "type": true, "anchor": true, "offset_days": true}
	case "require_po":
		return map[string]bool{"id": true, "type": true}
	}
	return map[string]bool{}
}

func checkExtraKeys(prefix string, m map[string]json.RawMessage, allowed map[string]bool, ferrs *[]validate.FieldError) {
	var extra []string
	for k := range m {
		if !allowed[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		*ferrs = append(*ferrs, validate.FieldError{
			Field: prefix + "." + k, Rule: "additional_properties", Message: "unknown field",
		})
	}
}

func rawInt(m map[string]json.RawMessage, key string) (int, bool) {
	raw, ok := m[key]
	if !ok || string(raw) == "null" {
		return 0, false
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false
	}
	return n, true
}

func parseRules(raw json.RawMessage) ([]repository.Rule, []validate.FieldError) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, []validate.FieldError{{Field: "rules", Rule: "required", Message: "rules must be a list of blocks"}}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, []validate.FieldError{{Field: "rules", Rule: "type", Message: "rules must be a list of blocks"}}
	}
	out := make([]repository.Rule, 0, len(items))
	var ferrs []validate.FieldError
	counts := map[string]int{}

	for i, item := range items {
		prefix := fmt.Sprintf("rules[%d]", i)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(item, &m); err != nil || m == nil {
			ferrs = append(ferrs, validate.FieldError{Field: prefix, Rule: "type", Message: "must be an object"})
			continue
		}
		var typ string
		if rawType, ok := m["type"]; !ok || json.Unmarshal(rawType, &typ) != nil {
			ferrs = append(ferrs, validate.FieldError{Field: prefix + ".type", Rule: "unknown", Message: "Unknown rule block type"})
			continue
		}
		max, ok := ruleMaxPerType[typ]
		if !ok {
			ferrs = append(ferrs, validate.FieldError{Field: prefix + ".type", Rule: "unknown", Message: "Unknown rule block type"})
			continue
		}
		counts[typ]++
		if counts[typ] > max {
			plural := ""
			if max != 1 {
				plural = "s"
			}
			ferrs = append(ferrs, validate.FieldError{
				Field: prefix + ".type", Rule: "max_per_client",
				Message: fmt.Sprintf("At most %d %s block%s per client", max, typ, plural),
			})
		}
		checkExtraKeys(prefix, m, allowedRuleKeys(typ), &ferrs)

		rule := repository.Rule{Type: typ}
		if rawID, ok := m["id"]; ok && string(rawID) != "null" {
			var s string
			if err := json.Unmarshal(rawID, &s); err != nil {
				ferrs = append(ferrs, validate.FieldError{Field: prefix + ".id", Rule: "uuid", Message: "must be a valid UUID"})
			} else if s != "" {
				id, err := uuid.Parse(s)
				if err != nil {
					ferrs = append(ferrs, validate.FieldError{Field: prefix + ".id", Rule: "uuid", Message: "must be a valid UUID"})
				} else {
					rule.ID = id
				}
			}
		}
		if rule.ID == uuid.Nil {
			rule.ID = uuid.New()
		}

		switch typ {
		case "courtesy_copies":
			var emails []string
			rawEmails, ok := m["emails"]
			if !ok || string(rawEmails) == "null" || json.Unmarshal(rawEmails, &emails) != nil || len(emails) == 0 {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".emails", Rule: "min_items", Message: "At least one courtesy email is required",
				})
				break
			}
			emailsOK := true
			for j := range emails {
				emails[j] = strings.TrimSpace(emails[j])
				if !validate.Email(emails[j]) {
					emailsOK = false
				}
			}
			if !emailsOK {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".emails", Rule: "email", Message: "must be a valid email address",
				})
			}
			rule.Emails = emails

		case "require_external_id":
			var key string
			rawKey, ok := m["key"]
			if !ok || string(rawKey) == "null" || json.Unmarshal(rawKey, &key) != nil || !fieldKeyRe.MatchString(key) {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".key", Rule: "pattern",
					Message: "The key must be lowercase letters, digits or underscores, starting with a letter",
				})
			} else {
				rule.Key = key
			}
			var label string
			rawLabel, ok := m["label"]
			if !ok || string(rawLabel) == "null" || json.Unmarshal(rawLabel, &label) != nil {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".label", Rule: "required", Message: "A label is required",
				})
				break
			}
			label = strings.TrimSpace(label)
			switch {
			case label == "":
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".label", Rule: "required", Message: "A label is required",
				})
			case utf8.RuneCountInString(label) > 100:
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".label", Rule: "max", Message: "is too long",
				})
			default:
				rule.Label = label
			}

		case "payment_terms":
			days, ok := rawInt(m, "days")
			if !ok || (days != 28 && days != 30 && days != 31) {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".days", Rule: "enum", Message: "days must be 28, 30 or 31",
				})
			} else {
				d := days
				rule.Days = &d
			}

		case "billing_date":
			var anchor string
			rawAnchor, ok := m["anchor"]
			if !ok || string(rawAnchor) == "null" || json.Unmarshal(rawAnchor, &anchor) != nil ||
				(anchor != "start_date" && anchor != "signed_at") {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".anchor", Rule: "enum", Message: "anchor must be start_date or signed_at",
				})
			} else {
				rule.Anchor = anchor
			}
			offset, ok := rawInt(m, "offset_days")
			if !ok || offset < -365 || offset > 365 {
				ferrs = append(ferrs, validate.FieldError{
					Field: prefix + ".offset_days", Rule: "range",
					Message: "offset_days must be an integer between -365 and 365",
				})
			} else {
				v := offset
				rule.OffsetDays = &v
			}
		}
		out = append(out, rule)
	}
	if len(ferrs) > 0 {
		return nil, ferrs
	}
	return out, nil
}

// ------------------------------------------------------------- template input

type templateInputRaw struct {
	Name      *string         `json:"name"`
	BodyHTML  *string         `json:"body_html"`
	Fields    json.RawMessage `json:"fields"`
	IsDefault *bool           `json:"is_default"`
}

type previewInput struct {
	BodyHTML  *string         `json:"body_html"`
	Fields    json.RawMessage `json:"fields"`
	InvoiceID *uuid.UUID      `json:"invoice_id"`
}

func bindTemplateInput(c *echo.Context) (repository.InvoiceTemplateInput, []validate.FieldError, error) {
	var in templateInputRaw
	if err := validate.BindLarge(c, &in); err != nil {
		return repository.InvoiceTemplateInput{}, nil, err
	}
	return parseTemplateInput(in)
}

func parseTemplateInput(in templateInputRaw) (repository.InvoiceTemplateInput, []validate.FieldError, error) {
	var ferrs []validate.FieldError
	out := repository.InvoiceTemplateInput{IsDefault: in.IsDefault}

	if in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		ferrs = append(ferrs, validate.FieldError{Field: "name", Rule: "required", Message: "A name is required"})
	} else {
		name := strings.TrimSpace(*in.Name)
		if utf8.RuneCountInString(name) > 200 {
			ferrs = append(ferrs, validate.FieldError{Field: "name", Rule: "max", Message: "is too long"})
		} else {
			out.Name = name
		}
	}

	if in.BodyHTML == nil {
		ferrs = append(ferrs, validate.FieldError{Field: "body_html", Rule: "required", Message: "The HTML body is required"})
	} else if utf8.RuneCountInString(*in.BodyHTML) > maxTemplateBody {
		ferrs = append(ferrs, validate.FieldError{Field: "body_html", Rule: "max", Message: "is too long"})
	} else {
		out.BodyHTML = *in.BodyHTML
	}

	if len(in.Fields) == 0 || string(in.Fields) == "null" {
		ferrs = append(ferrs, validate.FieldError{Field: "fields", Rule: "required", Message: "fields must be a list"})
	} else {
		fields, ffieldErrs := parseTemplateFields(in.Fields)
		ferrs = append(ferrs, ffieldErrs...)
		out.Fields = fields
	}
	return out, ferrs, nil
}

func parseTemplateFields(raw json.RawMessage) ([]repository.TemplateField, []validate.FieldError) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, []validate.FieldError{{Field: "fields", Rule: "required", Message: "fields must be a list"}}
	}
	out := make([]repository.TemplateField, 0, len(items))
	var ferrs []validate.FieldError
	seen := map[string]bool{}
	allowed := map[string]bool{"key": true, "label": true, "input": true, "required": true}

	for i, item := range items {
		prefix := fmt.Sprintf("fields[%d]", i)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(item, &m); err != nil || m == nil {
			ferrs = append(ferrs, validate.FieldError{Field: prefix, Rule: "type", Message: "must be an object"})
			continue
		}
		checkExtraKeys(prefix, m, allowed, &ferrs)
		var field repository.TemplateField

		var key string
		rawKey, ok := m["key"]
		if !ok || string(rawKey) == "null" || json.Unmarshal(rawKey, &key) != nil || !fieldKeyRe.MatchString(key) {
			ferrs = append(ferrs, validate.FieldError{
				Field: prefix + ".key", Rule: "pattern",
				Message: "must start with a lowercase letter and use only lowercase letters, digits and underscores (max 40 characters)",
			})
		} else if seen[key] {
			ferrs = append(ferrs, validate.FieldError{Field: prefix + ".key", Rule: "duplicate", Message: "is already used"})
		} else {
			seen[key] = true
			field.Key = key
		}

		var label string
		rawLabel, ok := m["label"]
		if !ok || string(rawLabel) == "null" || json.Unmarshal(rawLabel, &label) != nil {
			ferrs = append(ferrs, validate.FieldError{Field: prefix + ".label", Rule: "required", Message: "A custom field label is required"})
		} else {
			label = strings.TrimSpace(label)
			switch {
			case label == "":
				ferrs = append(ferrs, validate.FieldError{Field: prefix + ".label", Rule: "required", Message: "A custom field label is required"})
			case utf8.RuneCountInString(label) > 100:
				ferrs = append(ferrs, validate.FieldError{Field: prefix + ".label", Rule: "max", Message: "is too long"})
			default:
				field.Label = label
			}
		}

		var kind string
		rawKind, ok := m["input"]
		if !ok || string(rawKind) == "null" || json.Unmarshal(rawKind, &kind) != nil || !inputKinds[kind] {
			ferrs = append(ferrs, validate.FieldError{
				Field: prefix + ".input", Rule: "oneof", Message: "must be one of: text, money, percent, date, email, int",
			})
		} else {
			field.Input = kind
		}

		rawReq, ok := m["required"]
		var req bool
		if !ok || string(rawReq) == "null" || json.Unmarshal(rawReq, &req) != nil {
			ferrs = append(ferrs, validate.FieldError{Field: prefix + ".required", Rule: "required", Message: "is required"})
		} else {
			field.Required = req
		}
		out = append(out, field)
	}
	return out, ferrs
}

// renderSample mirrors the frontend's renderSample: charges block -> sample
// table, catalogue fields -> sample values, custom fields -> [Label], unknown
// markers stay untouched.
func renderSample(html string, catalog []repository.CatalogField, custom []repository.TemplateField) string {
	samples := make(map[string]string, len(catalog))
	for _, c := range catalog {
		samples[c.Key] = c.Sample
	}
	labels := make(map[string]string, len(custom))
	for _, f := range custom {
		labels[f.Key] = f.Label
	}
	out := strings.ReplaceAll(html, chargesBlock, chargesSampleTable)
	return fieldMarkerRe.ReplaceAllStringFunc(out, func(marker string) string {
		m := fieldMarkerRe.FindStringSubmatch(marker)
		if len(m) != 2 {
			return marker
		}
		key := m[1]
		if strings.HasPrefix(key, "fields.") {
			if label, ok := labels[strings.TrimPrefix(key, "fields.")]; ok {
				return "[" + label + "]"
			}
			return marker
		}
		if sample, ok := samples[key]; ok {
			return sample
		}
		return marker
	})
}
