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
//
// Payload is the kind-specific JSON object the notification carries: its key
// set is open by design (each kind owns its keys — counts, ids, a file name,
// a stage), and the map is marshaled into the notifications.payload jsonb and
// the SSE frame once, in this transaction. Producers build it per call; it is
// never shared between goroutines.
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

// StageEvent is the payload of a gyver_stage notification: the import the
// stage belongs to, the stage (profile, split, chunk, resolve, diff, commit,
// pipeline) and the phase (queued, started, completed, stopped).
type StageEvent struct {
	ImportJobID uuid.UUID `json:"import_job_id"`
	Stage       string    `json:"stage"`
	Phase       string    `json:"phase"`
}

// KindStage is the gyver_stage notification kind: one pre/post event per
// pipeline stage, in the same transaction as the state transition.
const KindStage = "gyver_stage"

// NotifyStage writes a gyver_stage notification in the caller's transaction
// (a rolled-back transition emits nothing).
func NotifyStage(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, stage, phase string) error {
	var job *uuid.UUID
	j := importJobID
	job = &j
	b, err := json.Marshal(StageEvent{ImportJobID: importJobID, Stage: stage, Phase: phase})
	if err != nil {
		return fmt.Errorf("events: marshal stage event: %w", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(b, &payload); err != nil {
		return fmt.Errorf("events: unmarshal stage event: %w", err)
	}
	_, err = Notify(ctx, tx, Notification{Kind: KindStage, ImportJobID: job, Payload: payload})
	return err
}

// Counters is the counters object of the chunk phase's gyver_progress notify
// payload: the running row and chunk counters of an import. The JSON keys
// are the SSE contract (the client's progress bar reads them); do not rename
// or drop keys. There is no omitempty: a legitimate zero (all rows of a
// chunk in error) must still be sent as 0, not omitted.
type Counters struct {
	ProcessedRows   int64 `json:"processed_rows"`
	ValidRows       int64 `json:"valid_rows"`
	NeedsReviewRows int64 `json:"needs_review_rows"`
	ErrorRows       int64 `json:"error_rows"`
	DoneChunks      int   `json:"done_chunks"`
	TotalChunks     int   `json:"total_chunks"`
}

// CommitCounters is the counters object of the commit phase's gyver_progress
// notify payload. Its key set is disjoint from Counters (the two phases
// update different counters), so it is its own struct rather than a second
// half of Counters: one shared struct would emit the other phase's keys as
// zeros (or omit them with omitempty) and change the payload shape either
// way.
type CommitCounters struct {
	CommittedRecords int64 `json:"committed_records"`
	TotalRecords     int64 `json:"total_records"`
}

// progressPayload is the outer gyver_progress notify JSON: the import the
// counters belong to plus the phase's counters object (Counters or
// CommitCounters; tests may pass a bare map).
type progressPayload struct {
	ImportJobID uuid.UUID `json:"import_job_id"`
	Counters    any       `json:"counters"`
}

// Progress broadcasts transient counters for an import job. Nothing is stored.
// counters is a events.Counters (chunk phase) or events.CommitCounters (commit
// phase); the outer payload shape and the counters' JSON keys are the SSE
// contract.
//
// Convention: Progress issues pg_notify on a pooled connection taken from the
// pool (d.X). Do not call it while holding a transaction on the same pool —
// code holding a Tx must not acquire from d.X / d.Pool (see db.Open). Run it
// outside the Tx, or after the Tx commits (a notify sent inside a transaction
// is only delivered on commit anyway, so callers that need atomicity should
// use Notify with the tx instead).
func Progress(ctx context.Context, d *db.DB, importJobID uuid.UUID, counters any) error {
	b, err := json.Marshal(progressPayload{ImportJobID: importJobID, Counters: counters})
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
