package events

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

const channelChanged = "gyver_changed"

// KindChanged is the transient SSE event kind announcing that a resource
// changed. It is never stored and never replayed.
const KindChanged = "changed"

// The resources named by a changed event (the contract's ChangedEvent).
const (
	ResourceInvoices    = "invoices"
	ResourceClients     = "clients"
	ResourceDashboard   = "dashboard"
	ResourceBillingRuns = "billing_runs"
	ResourceTemplates   = "templates"
)

// ChangedEvent is the payload of an SSE changed event. IDs is omitted when
// empty ("possibly many, refetch lists").
type ChangedEvent struct {
	Resource string   `json:"resource"`
	IDs      []string `json:"ids,omitempty"`
}

// PublishChanged broadcasts a transient changed event through Postgres
// NOTIFY. When b is a transaction builder the notify commits with it. Nothing
// is persisted: a reconnecting client's Last-Event-ID replay only reads the
// notifications table.
func PublishChanged(ctx context.Context, b dbx.Builder, resource string, ids ...uuid.UUID) error {
	ev := ChangedEvent{Resource: resource}
	if len(ids) > 0 {
		ev.IDs = make([]string, len(ids))
		for i, id := range ids {
			ev.IDs[i] = id.String()
		}
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("events: marshal changed: %w", err)
	}
	if _, err := b.NewQuery(`SELECT pg_notify({:ch}, {:payload})`).
		Bind(dbx.Params{"ch": channelChanged, "payload": string(payload)}).
		WithContext(ctx).Execute(); err != nil {
		return fmt.Errorf("events: pg_notify changed: %w", err)
	}
	return nil
}
