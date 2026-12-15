package repository

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gyver/internal/http/validate"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Calculation is the stored explanation of a computed placement fee.
type Calculation struct {
	Base       *string `json:"base"`
	Percentage *string `json:"percentage"`
	Text       string  `json:"text"`
}

// Scan decodes the nullable jsonb calculation column.
func (c *Calculation) Scan(src any) error {
	switch s := src.(type) {
	case nil:
		*c = Calculation{}
		return nil
	case []byte:
		return json.Unmarshal(s, c)
	case string:
		return json.Unmarshal([]byte(s), c)
	}
	return fmt.Errorf("store: calculation cannot scan %T", src)
}

// Value encodes the calculation for a jsonb column.
func (c Calculation) Value() (driver.Value, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// SourceRef names the record an owned missing field is written to.
type SourceRef struct {
	Entity string    `json:"entity"`
	ID     uuid.UUID `json:"id"`
	Field  string    `json:"field"`
}

// MissingItem is one structured entry of an invoice's missing list.
type MissingItem struct {
	Key          string     `json:"key"`
	Kind         string     `json:"kind"`
	Label        string     `json:"label"`
	Input        *string    `json:"input"`
	Source       *SourceRef `json:"source"`
	RuleID       *uuid.UUID `json:"rule_id"`
	CurrentValue *string    `json:"current_value"`
}

// RuleCheck is the evaluation result of one rule block (or the built-in
// client_configured check). It is always computed on read, never stored.
type RuleCheck struct {
	RuleID  *uuid.UUID `json:"rule_id"`
	Type    string     `json:"type"`
	Passed  bool       `json:"passed"`
	Message string     `json:"message"`
}

// EvalPlacement is the placement data the invoice evaluation needs.
type EvalPlacement struct {
	ID            uuid.UUID
	RAL           *decimal.Decimal
	FeePercentage decimal.Decimal
	StartDate     *time.Time
	SignedAt      time.Time
	CandidateName string
}

// EvalCharge is one invoice charge paired with its placement (nil for
// subscription/manual charges).
type EvalCharge struct {
	Source    string
	Placement *EvalPlacement
}

// EvalInput is everything Evaluate needs. All dates are compared as dates
// (the time of day is ignored).
type EvalInput struct {
	InvoiceID   uuid.UUID
	ClientID    uuid.UUID
	Status      string
	PONumber    *string
	Fields      map[string]string
	BillingDate *time.Time
	PeriodStart *time.Time
	IssuedAt    *time.Time
	RuleSet     *RuleSet
	Template    *InvoiceTemplate
	Charges     []EvalCharge
	Today       time.Time
}

// EvalOutput is the pure evaluation result.
type EvalOutput struct {
	Missing     []MissingItem
	RuleChecks  []RuleCheck
	BillingDate *time.Time
	DueDate     *time.Time
	Status      string
}

// FeeAmount computes a placement fee with decimal arithmetic, rounded half
// up to 2 decimals. Both results are nil while the RAL is unknown.
func FeeAmount(ral *decimal.Decimal, feePercentage decimal.Decimal) (*decimal.Decimal, *Calculation) {
	if ral == nil {
		return nil, nil
	}
	fee := ral.Mul(feePercentage).Div(decimal.NewFromInt(100)).Round(2)
	base := ral.StringFixed(2)
	pct := feePercentage.StringFixed(2)
	amount := fee.StringFixed(2)
	calc := &Calculation{
		Base:       &base,
		Percentage: &pct,
		Text:       fmt.Sprintf("RAL %s × %s%% = %s", base, pct, amount),
	}
	return &fee, calc
}

// DeriveStatus keeps issued/paid as they are and derives the open status:
// blocked while anything is missing or a billing_date check has not passed,
// ready_for_review otherwise.
func DeriveStatus(current string, missing []MissingItem, checks []RuleCheck) string {
	if current == "issued" || current == "paid" {
		return current
	}
	if len(missing) > 0 {
		return "blocked"
	}
	for _, c := range checks {
		if c.Type == "billing_date" && !c.Passed {
			return "blocked"
		}
	}
	return "ready_for_review"
}

func dateOnly(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func strPtr(s string) *string { return &s }

func uuidPtr(id uuid.UUID) *uuid.UUID {
	x := id
	return &x
}

type billingDateEntry struct {
	base     time.Time
	computed time.Time
}

// placementBillingDates computes anchor+offset for every placement charge
// that has the anchor date. A placement with a missing anchor date cannot
// produce a billing date.
func placementBillingDates(charges []EvalCharge, anchor string, offset int) []billingDateEntry {
	var out []billingDateEntry
	for _, c := range charges {
		if c.Placement == nil || (c.Source != "" && c.Source != "placement") {
			continue
		}
		var base time.Time
		switch anchor {
		case "signed_at":
			base = dateOnly(c.Placement.SignedAt)
		default:
			if c.Placement.StartDate == nil {
				continue
			}
			base = dateOnly(*c.Placement.StartDate)
		}
		out = append(out, billingDateEntry{base: base, computed: base.AddDate(0, 0, offset)})
	}
	return out
}

func latestBillingDate(entries []billingDateEntry) (billingDateEntry, bool) {
	if len(entries) == 0 {
		return billingDateEntry{}, false
	}
	best := entries[0]
	for _, e := range entries[1:] {
		if e.computed.After(best.computed) {
			best = e
		}
	}
	return best, true
}

// Evaluate computes what an invoice is missing, the result of every rule
// block, the derived billing/due dates and the derived status.
//
// Ordering/behaviour assumptions chosen to match the frontend fixtures:
//   - missing items come in this order: client_setup, rule-driven fields
//     (require_po / require_external_id, in rule order), required template
//     fields, placement RAL; duplicate keys are emitted once and keep the
//     rule_id of the rule that required them first;
//   - rule checks are client_configured first, then the rule blocks in their
//     stored order;
//   - with several placement charges the invoice billing date is the latest
//     computed date (every charge must be billable);
//   - a missing anchor date (and no period_start / existing billing_date)
//     fails the billing_date check;
//   - payment_terms always passes and projects issue date (or today while
//     open) + days.
func Evaluate(in EvalInput) EvalOutput {
	today := dateOnly(in.Today)
	fields := in.Fields
	if fields == nil {
		fields = map[string]string{}
	}
	out := EvalOutput{
		Missing:    []MissingItem{},
		RuleChecks: []RuleCheck{},
	}
	seenMissing := map[string]bool{}
	addMissing := func(m MissingItem) {
		if seenMissing[m.Key] {
			return
		}
		seenMissing[m.Key] = true
		out.Missing = append(out.Missing, m)
	}

	configured := in.RuleSet != nil && in.RuleSet.Configured
	if configured {
		out.RuleChecks = append(out.RuleChecks, RuleCheck{
			Type: "client_configured", Passed: true,
			Message: "Billing rules are configured for this client",
		})
	} else {
		out.RuleChecks = append(out.RuleChecks, RuleCheck{
			Type: "client_configured", Passed: false,
			Message: "Billing rules are not configured for this client",
		})
		addMissing(MissingItem{
			Key:   fmt.Sprintf("client:%s:rules", in.ClientID),
			Kind:  "client_setup",
			Label: "Billing rules",
		})
	}

	var dueDate *time.Time
	var billingRuleDate *time.Time
	var billingRuleFailed bool

	if in.RuleSet != nil {
		for _, rule := range in.RuleSet.Rules.V {
			rid := uuidPtr(rule.ID)
			switch rule.Type {
			case "require_po":
				filled := in.PONumber != nil && strings.TrimSpace(*in.PONumber) != ""
				msg := "PO number is missing"
				if filled {
					msg = "PO number is present"
				}
				out.RuleChecks = append(out.RuleChecks, RuleCheck{
					RuleID: rid, Type: "require_po", Passed: filled, Message: msg,
				})
				if !filled {
					addMissing(MissingItem{
						Key: "invoice:po_number", Kind: "invoice_field", Label: "PO number",
						Input: strPtr("text"), RuleID: rid,
					})
				}

			case "require_external_id":
				label := strings.TrimSpace(rule.Label)
				if label == "" {
					label = rule.Key
				}
				filled := strings.TrimSpace(fields[rule.Key]) != ""
				msg := label + " is missing"
				if filled {
					msg = label + " is present"
				}
				out.RuleChecks = append(out.RuleChecks, RuleCheck{
					RuleID: rid, Type: "require_external_id", Passed: filled, Message: msg,
				})
				if !filled {
					addMissing(MissingItem{
						Key: "fields." + rule.Key, Kind: "invoice_field", Label: label,
						Input: strPtr("text"), RuleID: rid,
					})
				}

			case "payment_terms":
				days := 0
				if rule.Days != nil {
					days = *rule.Days
				}
				base := today
				if in.IssuedAt != nil {
					base = dateOnly(*in.IssuedAt)
				}
				due := base.AddDate(0, 0, days)
				dueDate = &due
				out.RuleChecks = append(out.RuleChecks, RuleCheck{
					RuleID: rid, Type: "payment_terms", Passed: true,
					Message: fmt.Sprintf("Due %d days after issue (projected %s)", days, due.Format(dateLayout)),
				})

			case "billing_date":
				anchor := rule.Anchor
				if anchor == "" {
					anchor = "start_date"
				}
				offset := 0
				if rule.OffsetDays != nil {
					offset = *rule.OffsetDays
				}
				entries := placementBillingDates(in.Charges, anchor, offset)
				if len(entries) == 0 && in.PeriodStart != nil {
					base := dateOnly(*in.PeriodStart)
					entries = []billingDateEntry{{base: base, computed: base.AddDate(0, 0, offset)}}
				}
				if len(entries) == 0 && in.BillingDate != nil {
					base := dateOnly(*in.BillingDate)
					entries = []billingDateEntry{{base: base, computed: base}}
				}
				best, ok := latestBillingDate(entries)
				if !ok {
					billingRuleFailed = true
					out.RuleChecks = append(out.RuleChecks, RuleCheck{
						RuleID: rid, Type: "billing_date", Passed: false,
						Message: "Billing date cannot be computed (no placement date)",
					})
					break
				}
				passed := !best.computed.After(today)
				if !passed {
					billingRuleFailed = true
				}
				date := best.computed
				billingRuleDate = &date
				anchorLabel := "start"
				if anchor == "signed_at" {
					anchorLabel = "signed"
				}
				offsetText := fmt.Sprintf("+ %d days", offset)
				if offset < 0 {
					offsetText = fmt.Sprintf("- %d days", -offset)
				}
				reached := "reached"
				if !passed {
					reached = "not reached"
				}
				out.RuleChecks = append(out.RuleChecks, RuleCheck{
					RuleID: rid, Type: "billing_date", Passed: passed,
					Message: fmt.Sprintf("Billing date %s (%s %s %s) %s",
						best.computed.Format(dateLayout), anchorLabel,
						best.base.Format(dateLayout), offsetText, reached),
				})

			case "courtesy_copies":
				valid := len(rule.Emails) > 0
				cleaned := make([]string, 0, len(rule.Emails))
				for _, e := range rule.Emails {
					e = strings.TrimSpace(e)
					if e == "" || !validate.Email(e) {
						valid = false
					}
					cleaned = append(cleaned, e)
				}
				msg := "Copies to " + strings.Join(cleaned, ", ")
				if !valid {
					msg = "Invalid courtesy copy addresses"
				}
				out.RuleChecks = append(out.RuleChecks, RuleCheck{
					RuleID: rid, Type: "courtesy_copies", Passed: valid, Message: msg,
				})
			}
		}
	}

	if in.Template != nil {
		for _, f := range in.Template.Fields.V {
			if !f.Required {
				continue
			}
			if seenMissing["fields."+f.Key] {
				continue
			}
			if strings.TrimSpace(fields[f.Key]) == "" {
				input := f.Input
				addMissing(MissingItem{
					Key: "fields." + f.Key, Kind: "invoice_field", Label: f.Label,
					Input: &input,
				})
			}
		}
	}

	for _, c := range in.Charges {
		if c.Source != "placement" || c.Placement == nil || c.Placement.RAL != nil {
			continue
		}
		p := c.Placement
		addMissing(MissingItem{
			Key:   fmt.Sprintf("placement:%s:ral", p.ID),
			Kind:  "owned_field",
			Label: "RAL · " + p.CandidateName,
			Input: strPtr("money"),
			Source: &SourceRef{
				Entity: "placement", ID: p.ID, Field: "ral",
			},
		})
	}

	// Billing date: keep an explicit stored value; otherwise use the
	// billing_date rule result, else the default placement start date /
	// period start.
	if in.BillingDate != nil {
		d := dateOnly(*in.BillingDate)
		out.BillingDate = &d
	} else if billingRuleDate != nil {
		out.BillingDate = billingRuleDate
	} else if !billingRuleFailed {
		if best, ok := latestBillingDate(placementBillingDates(in.Charges, "start_date", 0)); ok {
			d := best.computed
			out.BillingDate = &d
		} else if in.PeriodStart != nil {
			d := dateOnly(*in.PeriodStart)
			out.BillingDate = &d
		}
	}

	out.DueDate = dueDate
	out.Status = DeriveStatus(in.Status, out.Missing, out.RuleChecks)
	// An issued or paid invoice is settled: nothing blocks it any more, so it
	// reports no missing items (the rule checks stay as information).
	if in.Status == "issued" || in.Status == "paid" {
		out.Missing = []MissingItem{}
	}
	return out
}

// FillValue is one key/value pair of POST /invoices/{id}/fill.
type FillValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// FillError is a field-level 422 from fill, which the handler maps to the
// validation_failed envelope.
type FillError struct {
	Field   string
	Rule    string
	Message string
}

func (e *FillError) Error() string {
	return "store: fill " + e.Field + ": " + e.Message
}

// ValidateFillValue validates and normalizes a value for a template/rule
// input kind. Field values are stored as trimmed strings.
func ValidateFillValue(kind, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", fmt.Errorf("is required")
	}
	switch kind {
	case "text":
		return v, nil
	case "money":
		d, err := decimal.NewFromString(v)
		if err != nil || !validate.ValidMoney(d) {
			return "", fmt.Errorf("must be a non-negative amount with at most 2 decimal places")
		}
		return v, nil
	case "percent":
		d, err := decimal.NewFromString(v)
		if err != nil || !validate.ValidPercent(d) {
			return "", fmt.Errorf("must be between 0 and 100 with at most 2 decimal places")
		}
		return v, nil
	case "date":
		if _, err := time.Parse(dateLayout, v); err != nil {
			return "", fmt.Errorf("must be a date formatted YYYY-MM-DD")
		}
		return v, nil
	case "email":
		if !validate.Email(v) {
			return "", fmt.Errorf("must be a valid email address")
		}
		return v, nil
	case "int":
		if _, err := strconv.Atoi(v); err != nil {
			return "", fmt.Errorf("must be an integer")
		}
		return v, nil
	}
	return "", fmt.Errorf("has an unknown input kind")
}

// ParseRAL parses a positive placement RAL with at most 2 decimals.
func ParseRAL(raw string) (decimal.Decimal, error) {
	v := strings.TrimSpace(raw)
	d, err := decimal.NewFromString(v)
	if err != nil || !validate.ValidMoney(d) || !d.IsPositive() {
		return decimal.Zero, fmt.Errorf("must be greater than 0 with at most 2 decimal places")
	}
	return d, nil
}
