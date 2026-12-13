package events_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/events"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

func startHub(t *testing.T, d *db.DB) <-chan events.Event {
	t.Helper()
	h := events.NewHub(d)
	ch, unsub := h.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = h.Run(ctx) }()
	t.Cleanup(func() { unsub(); cancel(); <-done })
	select {
	case <-h.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("hub not ready")
	}
	return ch
}

func notify(t *testing.T, d *db.DB, title string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := d.WithTx(context.Background(), func(tx *db.Tx) error {
		var err error
		id, err = events.Notify(context.Background(), tx, events.Notification{Kind: "completed", Title: title})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestNotify_DeliveredOnlyOnCommit(t *testing.T) {
	d := dbtest.New(t)
	ch := startHub(t, d)
	ctx := context.Background()

	errRollback := context.Canceled
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		if _, err := events.Notify(ctx, tx, events.Notification{Kind: "failed", Title: "x"}); err != nil {
			return err
		}
		return errRollback
	})
	if err != errRollback {
		t.Fatalf("got %v", err)
	}
	select {
	case ev := <-ch:
		t.Fatalf("unexpected delivery on rollback: %+v", ev)
	case <-time.After(time.Second):
	}

	id := notify(t, d, "ok")
	select {
	case ev := <-ch:
		if ev.Kind != "notification" || ev.ID != id.String() {
			t.Fatalf("got %+v want id %s", ev, id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event after commit")
	}
}

func TestSince_Order(t *testing.T) {
	d := dbtest.New(t)
	ids := []uuid.UUID{notify(t, d, "a"), notify(t, d, "b"), notify(t, d, "c")}

	all, err := events.Since(context.Background(), d, nil)
	if err != nil || len(all) != 3 {
		t.Fatalf("all: %v %v", all, err)
	}
	for i := range ids {
		if all[i].ID != ids[i].String() || all[i].Kind != "notification" {
			t.Fatalf("order mismatch at %d: %+v", i, all[i])
		}
	}
	got, err := events.Since(context.Background(), d, &ids[1])
	if err != nil || len(got) != 1 || got[0].ID != ids[2].String() {
		t.Fatalf("since: %+v %v", got, err)
	}
	var data map[string]any
	if err := json.Unmarshal(got[0].Data, &data); err != nil || data["title"] != "c" {
		t.Fatalf("data: %s %v", got[0].Data, err)
	}
}

func TestSince_UnknownID(t *testing.T) {
	d := dbtest.New(t)
	notify(t, d, "a")
	notify(t, d, "b")
	u := uuid.New()
	got, err := events.Since(context.Background(), d, &u)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestProgress_NotStored(t *testing.T) {
	d := dbtest.New(t)
	ch := startHub(t, d)
	job := uuid.New()
	if err := events.Progress(context.Background(), d, job, map[string]any{"rows": 5}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		if ev.Kind != "progress" {
			t.Fatalf("got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no progress event")
	}
	var n int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM notifications`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("count %d %v", n, err)
	}
}

// TestProgress_PayloadKeys pins the gyver_progress notify JSON: the SSE
// contract is the outer {import_job_id, counters} shape and each phase's
// counters keys, so a rename here breaks the client's progress bar silently.
func TestProgress_PayloadKeys(t *testing.T) {
	d := dbtest.New(t)
	ch := startHub(t, d)
	job := uuid.New()
	if err := events.Progress(context.Background(), d, job, events.Counters{
		ProcessedRows: 3, ValidRows: 2, NeedsReviewRows: 1, ErrorRows: 0,
		DoneChunks: 1, TotalChunks: 4,
	}); err != nil {
		t.Fatal(err)
	}
	if err := events.Progress(context.Background(), d, job, events.CommitCounters{
		CommittedRecords: 7, TotalRecords: 9,
	}); err != nil {
		t.Fatal(err)
	}
	var counters []map[string]any
	for range 2 {
		select {
		case ev := <-ch:
			var p struct {
				ImportJobID string         `json:"import_job_id"`
				Counters    map[string]any `json:"counters"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				t.Fatalf("unmarshal %s: %v", ev.Data, err)
			}
			if p.ImportJobID != job.String() {
				t.Fatalf("import_job_id = %s, want %s", p.ImportJobID, job)
			}
			counters = append(counters, p.Counters)
		case <-time.After(2 * time.Second):
			t.Fatal("no progress event")
		}
	}
	want := []map[string]bool{
		{"processed_rows": true, "valid_rows": true, "needs_review_rows": true,
			"error_rows": true, "done_chunks": true, "total_chunks": true},
		{"committed_records": true, "total_records": true},
	}
	if len(counters) != len(want) {
		t.Fatalf("got %d events, want %d", len(counters), len(want))
	}
	for i, got := range counters {
		if len(got) != len(want[i]) {
			t.Fatalf("event %d counters keys %v, want %v", i, got, want[i])
		}
		for k := range want[i] {
			if _, ok := got[k]; !ok {
				t.Fatalf("event %d misses counter key %q (got %v)", i, k, got)
			}
		}
	}
	// error_rows is 0 and must be sent, not omitted.
	if got := counters[0]["error_rows"]; got != float64(0) {
		t.Fatalf("error_rows = %v, want 0", got)
	}
}

// killHubConn terminates the hub's LISTEN backend, simulating a dropped
// connection mid-run.
func killHubConn(t *testing.T, d *db.DB) {
	t.Helper()
	var pid int32
	err := d.SQL.QueryRow(`SELECT pid FROM pg_stat_activity
		WHERE query LIKE 'LISTEN gyver%' AND pid <> pg_backend_pid()
		  AND datname = current_database() LIMIT 1`).Scan(&pid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`SELECT pg_terminate_backend($1)`, pid); err != nil {
		t.Fatal(err)
	}
}

// A listener failure must close the current subscribers (their SSE clients see
// the stream end and reconnect with Last-Event-ID, replaying from the table)
// while the hub stays usable: a new Subscribe still receives after the hub
// reconnects.
func TestHub_ListenerFailureEndsStreamsAndStaysUsable(t *testing.T) {
	d := dbtest.New(t)
	h := events.NewHub(d)
	ch, unsub := h.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _ = h.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-h.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("hub not ready")
	}

	id := notify(t, d, "first")
	select {
	case ev := <-ch:
		if ev.ID != id.String() {
			t.Fatalf("got %s want %s", ev.ID, id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event before the failure")
	}

	killHubConn(t, d)

	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("subscriber channel delivered data after the failure")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscriber stream not closed after listener failure")
	}
	unsub()

	// The hub must still accept subscriptions and deliver after reconnecting.
	ch2, unsub2 := h.Subscribe()
	defer unsub2()
	deadline := time.Now().Add(10 * time.Second)
	for {
		id2 := notify(t, d, "second")
		select {
		case ev := <-ch2:
			if ev.ID != id2.String() {
				t.Fatalf("got %s want %s", ev.ID, id2)
			}
			return
		case <-time.After(2 * time.Second):
		}
		if time.Now().After(deadline) {
			t.Fatal("hub never delivered after reconnection")
		}
	}
}
