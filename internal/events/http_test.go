package events_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/events"
	apphttp "gyver/internal/http"
)

func newDB(t *testing.T) *db.DB { t.Helper(); return dbtest.New(t) }
func newUUID() uuid.UUID        { return uuid.New() }

type sseFrame struct{ id, event, data string }

type sseClient struct {
	frames chan sseFrame
}

func startServer(t *testing.T, d *db.DB) *httptest.Server {
	t.Helper()
	srv, _ := startServerWithCancel(t, d)
	return srv
}

// startServerWithCancel also returns a func that stops the hub.
func startServerWithCancel(t *testing.T, d *db.DB) (*httptest.Server, context.CancelFunc) {
	t.Helper()
	h := events.NewHub(d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = h.Run(ctx) }()
	select {
	case <-h.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("hub not ready")
	}
	srv := httptest.NewServer(apphttp.NewServer(apphttp.Deps{Config: config.Config{}, Hub: h, DB: d}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); cancel(); <-done })
	return srv, cancel
}

func connect(t *testing.T, srv *httptest.Server, lastID string) *sseClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/events", nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type %q", ct)
	}
	c := &sseClient{frames: make(chan sseFrame, 100)}
	go readFrames(resp, c)
	return c
}

func readFrames(resp *http.Response, c *sseClient) {
	defer resp.Body.Close()
	defer close(c.frames)
	sc := bufio.NewScanner(resp.Body)
	var f sseFrame
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if f != (sseFrame{}) {
				c.frames <- f
			}
			f = sseFrame{}
		case strings.HasPrefix(line, "id: "):
			f.id = line[4:]
		case strings.HasPrefix(line, "event: "):
			f.event = line[7:]
		case strings.HasPrefix(line, "data: "):
			f.data = line[6:]
		}
	}
}

func (c *sseClient) next(t *testing.T) sseFrame {
	t.Helper()
	select {
	case f, ok := <-c.frames:
		if !ok {
			t.Fatal("stream closed")
		}
		return f
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for frame")
	}
	return sseFrame{}
}

func (c *sseClient) expectNone(t *testing.T) {
	t.Helper()
	select {
	case f := <-c.frames:
		t.Fatalf("unexpected frame %+v", f)
	case <-time.After(500 * time.Millisecond):
	}
}

func TestSSE_ReplayThenLive(t *testing.T) {
	d := newDB(t)
	a := notify(t, d, "a")
	b := notify(t, d, "b")
	srv := startServer(t, d)

	c := connect(t, srv, a.String())
	if f := c.next(t); f.id != b.String() || f.event != "notification" {
		t.Fatalf("replay: %+v", f)
	}
	third := notify(t, d, "c")
	if f := c.next(t); f.id != third.String() {
		t.Fatalf("live: %+v", f)
	}
	c.expectNone(t)
}

func TestSSE_NoGapDuringConnect(t *testing.T) {
	d := newDB(t)
	srv := startServer(t, d)

	ids := make(chan string, 1)
	events.SetAfterSubscribeHook(func() { ids <- notify(t, d, "mid").String() })
	t.Cleanup(func() { events.SetAfterSubscribeHook(nil) })

	c := connect(t, srv, "")
	id := <-ids
	if f := c.next(t); f.id != id {
		t.Fatalf("got %+v want %s", f, id)
	}
	c.expectNone(t)
}

func TestSSE_UnknownLastEventID(t *testing.T) {
	d := newDB(t)
	a := notify(t, d, "a")
	b := notify(t, d, "b")
	srv := startServer(t, d)

	for _, last := range []string{"00000000-0000-7000-8000-000000000000", "not-a-uuid"} {
		c := connect(t, srv, last)
		if f := c.next(t); f.id != a.String() {
			t.Fatalf("%s: %+v", last, f)
		}
		if f := c.next(t); f.id != b.String() {
			t.Fatalf("%s: %+v", last, f)
		}
	}
}

func TestSSE_ProgressHasNoID(t *testing.T) {
	d := newDB(t)
	srv := startServer(t, d)
	subscribed := make(chan struct{}, 1)
	events.SetAfterSubscribeHook(func() { subscribed <- struct{}{} })
	t.Cleanup(func() { events.SetAfterSubscribeHook(nil) })
	c := connect(t, srv, "")
	select {
	case <-subscribed:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not subscribe")
	}
	if err := events.Progress(context.Background(), d, newUUID(), map[string]any{"rows": 1}); err != nil {
		t.Fatal(err)
	}
	if f := c.next(t); f.event != "progress" || f.id != "" {
		t.Fatalf("%+v", f)
	}
}

func TestSSE_EndsWhenHubStops(t *testing.T) {
	d := newDB(t)
	srv, stopHub := startServerWithCancel(t, d)
	c := connect(t, srv, "")
	c.expectNone(t) // handler is up and streaming
	stopHub()
	select {
	case _, ok := <-c.frames:
		if ok {
			t.Fatal("unexpected frame")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not end after hub stopped")
	}
}

func TestHub_SlowSubscriberClosed(t *testing.T) {
	d := newDB(t)
	h := events.NewHub(d)
	slow, unsubSlow := h.Subscribe()
	defer unsubSlow()
	fast, unsubFast := h.Subscribe()
	defer unsubFast()

	for i := 0; i < events.SubscriberBuffer+1; i++ {
		h.Publish(events.Event{Kind: "progress", Data: json.RawMessage(`{}`)})
		<-fast // fast keeps up
	}
	// slow never read: its buffer is full, so it must now be closed after draining.
	n := 0
	for range slow {
		n++
	}
	if n != events.SubscriberBuffer {
		t.Fatalf("slow got %d buffered events", n)
	}
	h.Publish(events.Event{Kind: "progress", Data: json.RawMessage(`{}`)})
	select {
	case <-fast:
	case <-time.After(time.Second):
		t.Fatal("fast subscriber stopped receiving")
	}
}

type listResp struct {
	Items []struct {
		ID     string  `json:"id"`
		ReadAt *string `json:"read_at"`
	} `json:"items"`
	Total int `json:"total"`
}

func getList(t *testing.T, srv *httptest.Server, q string) listResp {
	t.Helper()
	resp, err := http.Get(srv.URL + "/notifications" + q)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out listResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func post(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Post(url, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestMarkRead(t *testing.T) {
	d := newDB(t)
	a := notify(t, d, "a")
	b := notify(t, d, "b")
	srv := startServer(t, d)

	l := getList(t, srv, "?unread=true")
	if l.Total != 2 || len(l.Items) != 2 || l.Items[0].ID != b.String() {
		t.Fatalf("initial: %+v", l)
	}
	if code := post(t, srv.URL+"/notifications/"+a.String()+"/read"); code != 204 {
		t.Fatalf("status %d", code)
	}
	l = getList(t, srv, "?unread=true")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != b.String() {
		t.Fatalf("after read: %+v", l)
	}
	all := getList(t, srv, "")
	if all.Total != 2 {
		t.Fatalf("all: %+v", all)
	}
	if l := getList(t, srv, "?limit=1&offset=1"); len(l.Items) != 1 || l.Items[0].ID != a.String() || l.Total != 2 {
		t.Fatalf("paging: %+v", l)
	}
	if code := post(t, srv.URL+"/notifications/"+newUUID().String()+"/read"); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
	if code := post(t, srv.URL+"/notifications/nope/read"); code != 400 {
		t.Fatalf("malformed: %d", code)
	}
}

// The per-job stream carries only that import's pipeline events (replayed
// from the notifications store, then live) and nothing from other imports.
func TestSSE_JobStreamFiltered(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	var a, b string
	if err := d.SQL.QueryRow(`INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ('a.xlsx','xlsx',1,'upa','k','profiling') RETURNING id::text`).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if err := d.SQL.QueryRow(`INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ('b.xlsx','xlsx',1,'upb','k','profiling') RETURNING id::text`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	stageFor := func(job uuid.UUID, stage string) {
		if err := d.WithTx(ctx, func(tx *db.Tx) error {
			return events.NotifyStage(ctx, tx, job, stage, "started")
		}); err != nil {
			t.Fatal(err)
		}
	}
	aID := uuid.MustParse(a)
	stageFor(aID, "profile")
	stageFor(uuid.MustParse(b), "profile")

	srv := startServer(t, d)
	c := connectPath(t, srv, "/events/jobs/"+a)
	if f := c.next(t); f.event != "notification" || !strings.Contains(f.data, `"kind":"gyver_stage"`) || !strings.Contains(f.data, a) {
		t.Fatalf("replay: %+v", f)
	}
	// Live: b's event must not arrive, a's must.
	stageFor(uuid.MustParse(b), "split")
	c.expectNone(t)
	stageFor(aID, "split")
	if f := c.next(t); f.event != "notification" || !strings.Contains(f.data, `"stage":"split"`) {
		t.Fatalf("live: %+v", f)
	}
	c.expectNone(t)
}

func connectPath(t *testing.T, srv *httptest.Server, path string) *sseClient {
	t.Helper()
	return connectPathWithHeader(t, srv, path, "")
}

func connectPathWithHeader(t *testing.T, srv *httptest.Server, path, lastEventID string) *sseClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	c := &sseClient{frames: make(chan sseFrame, 100)}
	go readFrames(resp, c)
	return c
}

func TestMarkAllRead(t *testing.T) {
	d := newDB(t)
	a := notify(t, d, "a")
	b := notify(t, d, "b")
	srv := startServer(t, d)

	if code := post(t, srv.URL+"/notifications/read-all"); code != 204 {
		t.Fatalf("read-all status %d", code)
	}
	if l := getList(t, srv, "?unread=true"); l.Total != 0 || len(l.Items) != 0 {
		t.Fatalf("unread after read-all: %+v", l)
	}
	all := getList(t, srv, "")
	if all.Total != 2 || all.Items[0].ReadAt == nil || all.Items[1].ReadAt == nil {
		t.Fatalf("all after read-all: %+v", all)
	}
	if code := post(t, srv.URL+"/notifications/read-all"); code != 204 {
		t.Fatalf("idempotent read-all status %d", code)
	}
	_ = a
	_ = b
	c := notify(t, d, "c")
	l := getList(t, srv, "?unread=true")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != c.String() {
		t.Fatalf("new notification after read-all: %+v", l)
	}
}

func TestSSE_LastEventIDQueryParameter(t *testing.T) {
	d := newDB(t)
	a := notify(t, d, "a")
	b := notify(t, d, "b")
	c := notify(t, d, "c")
	srv := startServer(t, d)

	// The query parameter replays everything after a, like the header.
	cl := connectPath(t, srv, "/events?last_event_id="+a.String())
	if f := cl.next(t); f.id != b.String() {
		t.Fatalf("query replay first: %+v, want %s", f, b)
	}
	if f := cl.next(t); f.id != c.String() {
		t.Fatalf("query replay second: %+v, want %s", f, c)
	}
	// The header wins when both are present.
	cl = connectPathWithHeader(t, srv, "/events?last_event_id="+b.String(), a.String())
	if f := cl.next(t); f.id != b.String() {
		t.Fatalf("header should win: %+v, want replay from %s", f, b)
	}
	if f := cl.next(t); f.id != c.String() {
		t.Fatalf("header replay second: %+v, want %s", f, c)
	}
}

func TestSSE_JobLastEventIDQueryParameter(t *testing.T) {
	d := newDB(t)
	ctx := context.Background()
	var jobID string
	if err := d.SQL.QueryRow(`INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ('a.xlsx','xlsx',1,'upq','k','profiling') RETURNING id::text`).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	job := uuid.MustParse(jobID)
	var first uuid.UUID
	for i := 0; i < 2; i++ {
		if err := d.WithTx(ctx, func(tx *db.Tx) error {
			id, err := events.Notify(ctx, tx, events.Notification{
				Kind: events.KindStage, ImportJobID: &job,
				Payload: map[string]any{"import_job_id": job.String()},
			})
			if i == 0 {
				first = id
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	srv := startServer(t, d)
	cl := connectPath(t, srv, "/events/jobs/"+jobID+"?last_event_id="+first.String())
	if f := cl.next(t); f.event != "notification" || f.id == first.String() || f.id == "" {
		t.Fatalf("job query replay: %+v", f)
	}
}

func TestChanged_TransientNotReplayed(t *testing.T) {
	d := newDB(t)
	ch := startHub(t, d)
	invoiceID := uuid.New()
	ctx := context.Background()
	if err := events.PublishChanged(ctx, d.X, events.ResourceInvoices, invoiceID); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		if ev.Kind != events.KindChanged || ev.ID != "" {
			t.Fatalf("changed event = %+v", ev)
		}
		var p events.ChangedEvent
		if err := json.Unmarshal(ev.Data, &p); err != nil {
			t.Fatal(err)
		}
		if p.Resource != events.ResourceInvoices || len(p.IDs) != 1 || p.IDs[0] != invoiceID.String() {
			t.Fatalf("changed payload = %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no changed event")
	}
	var stored int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM notifications`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("notifications stored = %d (%v), want 0", stored, err)
	}
	replay, err := events.Since(ctx, d, nil)
	if err != nil || len(replay) != 0 {
		t.Fatalf("Since = %v (%v), want none", replay, err)
	}
	srv := startServer(t, d)
	cl := connectPath(t, srv, "/events")
	cl.expectNone(t)
}
