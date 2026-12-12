// Package events stores notifications and fans out Postgres LISTEN/NOTIFY events.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
)

const (
	channelNotifications = "gyver_events"
	channelProgress      = "gyver_progress"
)

// Notification is a persisted, user-facing event. Kind is a notification_kind value.
type Notification struct {
	Kind        string
	ImportJobID *uuid.UUID
	Title       string
	Payload     map[string]any
}

// Event is a message delivered to subscribers. Kind is "notification" or "progress".
type Event struct {
	ID   string
	Kind string
	Data json.RawMessage
}

// Notify inserts the notification and issues pg_notify in the same transaction,
// so subscribers are only woken once it commits.
func Notify(ctx context.Context, tx *db.Tx, n Notification) (uuid.UUID, error) {
	payload := n.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	var jobID any
	if n.ImportJobID != nil {
		jobID = n.ImportJobID.String()
	}
	var id uuid.UUID
	err := tx.X.NewQuery(`INSERT INTO notifications (kind, import_job_id, title, payload)
		VALUES ({:kind}::notification_kind, {:job}::uuid, {:title}, {:payload}::jsonb)
		RETURNING id`).
		Bind(dbx.Params{"kind": n.Kind, "job": jobID, "title": n.Title, "payload": db.JSONB[map[string]any]{V: payload}}).
		WithContext(ctx).Row(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("events: insert notification: %w", err)
	}
	if _, err := tx.X.NewQuery(`SELECT pg_notify({:ch}, {:id})`).
		Bind(dbx.Params{"ch": channelNotifications, "id": id.String()}).
		WithContext(ctx).Execute(); err != nil {
		return uuid.Nil, fmt.Errorf("events: pg_notify: %w", err)
	}
	return id, nil
}

// Progress broadcasts transient counters for an import job. Nothing is stored.
//
// Convention: Progress issues pg_notify on a pooled connection taken from the
// pool (d.X). Do not call it while holding a transaction on the same pool —
// code holding a Tx must not acquire from d.X / d.Pool (see db.Open). Run it
// outside the Tx, or after the Tx commits (a notify sent inside a transaction
// is only delivered on commit anyway, so callers that need atomicity should
// use Notify with the tx instead).
func Progress(ctx context.Context, d *db.DB, importJobID uuid.UUID, counters map[string]any) error {
	b, err := json.Marshal(map[string]any{"import_job_id": importJobID, "counters": counters})
	if err != nil {
		return fmt.Errorf("events: marshal progress: %w", err)
	}
	if _, err := d.X.NewQuery(`SELECT pg_notify({:ch}, {:payload})`).
		Bind(dbx.Params{"ch": channelProgress, "payload": string(b)}).
		WithContext(ctx).Execute(); err != nil {
		return fmt.Errorf("events: pg_notify progress: %w", err)
	}
	return nil
}

type notificationRow struct {
	ID          uuid.UUID                `db:"id" json:"id"`
	Kind        string                   `db:"kind" json:"kind"`
	ImportJobID *uuid.UUID               `db:"import_job_id" json:"import_job_id"`
	Title       string                   `db:"title" json:"title"`
	Payload     db.JSONB[map[string]any] `db:"payload" json:"-"`
	ReadAt      *time.Time               `db:"read_at" json:"read_at"`
	CreatedAt   time.Time                `db:"created_at" json:"created_at"`
	PayloadOut  map[string]any           `db:"-" json:"payload"`
}

const notificationCols = `id, kind::text AS kind, import_job_id, title, payload, read_at, created_at`

func (r notificationRow) event() (Event, error) {
	r.PayloadOut = r.Payload.V
	if r.PayloadOut == nil {
		r.PayloadOut = map[string]any{}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return Event{}, err
	}
	return Event{ID: r.ID.String(), Kind: "notification", Data: b}, nil
}

func loadNotification(ctx context.Context, d *db.DB, id uuid.UUID) (Event, bool, error) {
	var r notificationRow
	err := d.X.NewQuery(`SELECT ` + notificationCols + ` FROM notifications WHERE id = {:id}`).
		Bind(dbx.Params{"id": id.String()}).WithContext(ctx).One(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return Event{}, false, nil
	}
	if err != nil {
		return Event{}, false, fmt.Errorf("events: load notification: %w", err)
	}
	ev, err := r.event()
	return ev, err == nil, err
}

// Since returns notifications with id > lastID ordered by id. When lastID is nil
// or not present in the table, all notifications are returned.
func Since(ctx context.Context, d *db.DB, lastID *uuid.UUID) ([]Event, error) {
	var rows []notificationRow
	q := `SELECT ` + notificationCols + ` FROM notifications ORDER BY id`
	params := dbx.Params{}
	if lastID != nil {
		var n int
		if err := d.X.NewQuery(`SELECT count(*) FROM notifications WHERE id = {:id}`).
			Bind(dbx.Params{"id": lastID.String()}).WithContext(ctx).Row(&n); err != nil {
			return nil, fmt.Errorf("events: check last id: %w", err)
		}
		if n > 0 {
			q = `SELECT ` + notificationCols + ` FROM notifications WHERE id > {:id} ORDER BY id`
			params["id"] = lastID.String()
		}
	}
	if err := d.X.NewQuery(q).Bind(params).WithContext(ctx).All(&rows); err != nil {
		return nil, fmt.Errorf("events: since: %w", err)
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		ev, err := r.event()
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}
