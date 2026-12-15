package repository

import (
	"context"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// RuleTypeInfo is one entry of the rule block catalogue served by GET /rule-types.
type RuleTypeInfo struct {
	Type         string `json:"type"`
	Label        string `json:"label"`
	Description  string `json:"description"`
	Phase        string `json:"phase"`
	MaxPerClient int    `json:"max_per_client"`
}

// RuleTypes is the static block catalogue, in palette order. It mirrors the
// frontend's fixtureRuleTypes exactly.
var RuleTypes = []RuleTypeInfo{
	{
		Type:         "courtesy_copies",
		Label:        "Courtesy copies",
		Description:  "Email addresses that receive a copy of every invoice sent to the agency.",
		Phase:        "on_send",
		MaxPerClient: 1,
	},
	{
		Type:         "require_external_id",
		Label:        "Require external id",
		Description:  "The invoice must carry an external reference id before it can be sent.",
		Phase:        "before_ready",
		MaxPerClient: 3,
	},
	{
		Type:         "payment_terms",
		Label:        "Payment terms",
		Description:  "Days after the issue date until the invoice is due.",
		Phase:        "on_send",
		MaxPerClient: 1,
	},
	{
		Type:         "billing_date",
		Label:        "Billing date",
		Description:  "Bills the fee a fixed number of days after a placement date.",
		Phase:        "before_calculation",
		MaxPerClient: 1,
	},
	{
		Type:         "require_po",
		Label:        "Require PO number",
		Description:  "The invoice must carry a purchase order number before it can be sent.",
		Phase:        "before_ready",
		MaxPerClient: 1,
	},
}

// Rule is one rule block. The optional fields are emitted by type only, so the
// stored JSON and the API response match the contract's oneOf shapes.
type Rule struct {
	ID         uuid.UUID `json:"id"`
	Type       string    `json:"type"`
	Emails     []string  `json:"emails,omitempty"`
	Key        string    `json:"key,omitempty"`
	Label      string    `json:"label,omitempty"`
	Days       *int      `json:"days,omitempty"`
	Anchor     string    `json:"anchor,omitempty"`
	OffsetDays *int      `json:"offset_days,omitempty"`
}

// RuleSet is the client's saved rule configuration, or the unconfigured
// default (Configured=false, no rules, null template/updated_at).
type RuleSet struct {
	ClientID   uuid.UUID        `db:"client_id" json:"client_id"`
	Configured bool             `db:"configured" json:"configured"`
	TemplateID *uuid.UUID       `db:"template_id" json:"template_id"`
	Rules      db.JSONB[[]Rule] `db:"rules" json:"rules"`
	UpdatedAt  *time.Time       `db:"updated_at" json:"updated_at"`
}

// RuleSets is the client_rule_sets repository.
type RuleSets struct{}

// Get returns the client's rule set, or the unconfigured default when the
// client exists but has no saved row yet. An unknown client is ErrNotFound.
func (RuleSets) Get(ctx context.Context, b dbx.Builder, clientID uuid.UUID) (*RuleSet, error) {
	var exists bool
	if err := b.NewQuery("SELECT EXISTS (SELECT 1 FROM clients WHERE id = {:id})").
		WithContext(ctx).Bind(dbx.Params{"id": clientID}).Row(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rs, err := one[RuleSet](ctx, b, `SELECT client_id, true AS configured, template_id, rules, updated_at
		FROM client_rule_sets WHERE client_id = {:id}`, dbx.Params{"id": clientID})
	if err == ErrNotFound {
		return &RuleSet{
			ClientID: clientID, Configured: false, TemplateID: nil,
			Rules: db.JSONB[[]Rule]{V: []Rule{}}, UpdatedAt: nil,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if rs.Rules.V == nil {
		rs.Rules.V = []Rule{}
	}
	return rs, nil
}

// Put replaces the client's rule set and marks it configured. The client must
// exist (ErrNotFound) and a non-null template must exist (RefError).
func (RuleSets) Put(ctx context.Context, b dbx.Builder, clientID uuid.UUID, templateID *uuid.UUID, rules []Rule) (*RuleSet, error) {
	var exists bool
	if err := b.NewQuery("SELECT EXISTS (SELECT 1 FROM clients WHERE id = {:id})").
		WithContext(ctx).Bind(dbx.Params{"id": clientID}).Row(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	if templateID != nil {
		if err := b.NewQuery("SELECT EXISTS (SELECT 1 FROM invoice_templates WHERE id = {:id})").
			WithContext(ctx).Bind(dbx.Params{"id": *templateID}).Row(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, &RefError{Field: "template_id"}
		}
	}
	if rules == nil {
		rules = []Rule{}
	}
	rs, err := one[RuleSet](ctx, b, `INSERT INTO client_rule_sets (client_id, template_id, rules, updated_at)
		VALUES ({:client}, {:template}, {:rules}, now())
		ON CONFLICT (client_id) DO UPDATE SET template_id = EXCLUDED.template_id,
			rules = EXCLUDED.rules, updated_at = now()
		RETURNING client_id, true AS configured, template_id, rules, updated_at`,
		dbx.Params{"client": clientID, "template": templateID, "rules": db.JSONB[[]Rule]{V: rules}})
	if err != nil {
		return nil, err
	}
	if rs.Rules.V == nil {
		rs.Rules.V = []Rule{}
	}
	return rs, nil
}
