package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"

	"gyver/internal/apperr"
	"gyver/internal/db"
)

// pingInterval is how often an SSE comment is sent to keep proxies from closing idle streams.
var pingInterval = 25 * time.Second

// afterSubscribeHook is a test seam run between subscribe and replay. Nil in production.
var afterSubscribeHook func()

// Register mounts the event stream and notification routes.
func Register(e *echo.Echo, h *Hub, d *db.DB) {
	e.GET("/events", SSEHandler(h, d))
	e.GET("/events/jobs/:id", JobSSEHandler(h, d))
	e.GET("/notifications", listNotifications(d))
	e.POST("/notifications/:id/read", markRead(d))
	e.POST("/notifications/read-all", markAllRead(d))
}

func writeEvent(w http.ResponseWriter, rc *http.ResponseController, ev Event) error {
	var err error
	if ev.ID != "" {
		_, err = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.ID, ev.Kind, ev.Data)
	} else {
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Kind, ev.Data)
	}
	if err != nil {
		return err
	}
	return rc.Flush()
}

// lastEventID reads the replay cursor: the Last-Event-ID header wins over
// the last_event_id query parameter (which lets a browser EventSource pass it
// on its first connection). Anything not a UUID means a full replay.
func lastEventID(c *echo.Context) *uuid.UUID {
	v := c.Request().Header.Get("Last-Event-ID")
	if v == "" {
		v = c.QueryParam("last_event_id")
	}
	if v == "" {
		return nil
	}
	if id, err := uuid.Parse(v); err == nil {
		return &id
	}
	return nil
}

// SSEHandler streams notifications (replayed from Last-Event-ID, then live) and progress events.
func SSEHandler(h *Hub, d *db.DB) echo.HandlerFunc {
	return func(c *echo.Context) error {
		ctx := c.Request().Context()

		// 1. Subscribe first so nothing committed during replay is missed.
		ch, unsub := h.Subscribe()
		defer unsub()
		if afterSubscribeHook != nil {
			afterSubscribeHook()
		}

		// 2. Last-Event-ID; anything that is not a UUID means a full replay.
		replay, err := Since(ctx, d, lastEventID(c))
		if err != nil {
			return err
		}

		hd := c.Response().Header()
		hd.Set("Content-Type", "text/event-stream")
		hd.Set("Cache-Control", "no-cache")
		hd.Set("Connection", "keep-alive")
		hd.Set("X-Accel-Buffering", "no")
		c.Response().WriteHeader(http.StatusOK)
		w := c.Response()
		rc := http.NewResponseController(w)
		if err := rc.Flush(); err != nil {
			return nil
		}

		// 3. Replay, remembering ids to skip duplicates from the live channel.
		sent := make(map[string]struct{}, len(replay))
		for _, ev := range replay {
			sent[ev.ID] = struct{}{}
			if err := writeEvent(w, rc, ev); err != nil {
				return nil
			}
		}

		// 4. Live.
		ping := time.NewTicker(pingInterval)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case ev, ok := <-ch:
				if !ok {
					return nil
				}
				if ev.ID != "" {
					if _, dup := sent[ev.ID]; dup {
						delete(sent, ev.ID) // a given id is delivered live at most once
						continue
					}
				}
				if err := writeEvent(w, rc, ev); err != nil {
					return nil
				}
			case <-ping.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return nil
				}
				if err := rc.Flush(); err != nil {
					return nil
				}
			}
		}
	}
}

type notificationList struct {
	Items []notificationRow `json:"items"`
	Total int               `json:"total"`
}

func listNotifications(d *db.DB) echo.HandlerFunc {
	return func(c *echo.Context) error {
		ctx := c.Request().Context()
		limit, offset := 50, 0
		if v := c.QueryParam("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return apperr.BadRequest("invalid limit")
			}
			limit = min(n, 200)
		}
		if v := c.QueryParam("offset"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return apperr.BadRequest("invalid offset")
			}
			offset = n
		}
		where := ""
		if c.QueryParam("unread") == "true" {
			where = " WHERE read_at IS NULL"
		}

		var total int
		if err := d.X.NewQuery(`SELECT count(*) FROM notifications` + where).WithContext(ctx).Row(&total); err != nil {
			return fmt.Errorf("count notifications: %w", err)
		}
		var rows []notificationRow
		if err := d.X.NewQuery(`SELECT ` + notificationCols + ` FROM notifications` + where +
			` ORDER BY id DESC LIMIT {:limit} OFFSET {:offset}`).
			Bind(dbx.Params{"limit": limit, "offset": offset}).WithContext(ctx).All(&rows); err != nil {
			return fmt.Errorf("list notifications: %w", err)
		}
		for i := range rows {
			rows[i].PayloadOut = rows[i].Payload.V
			if rows[i].PayloadOut == nil {
				rows[i].PayloadOut = map[string]any{}
			}
		}
		if rows == nil {
			rows = []notificationRow{}
		}
		return c.JSON(http.StatusOK, notificationList{Items: rows, Total: total})
	}
}

func markRead(d *db.DB) echo.HandlerFunc {
	return func(c *echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return apperr.BadRequest("invalid notification id")
		}
		res, err := d.X.NewQuery(`UPDATE notifications SET read_at = COALESCE(read_at, now()), updated_at = now()
			WHERE id = {:id}`).
			Bind(dbx.Params{"id": id.String()}).WithContext(c.Request().Context()).Execute()
		if err != nil {
			return fmt.Errorf("mark read: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apperr.NotFound("notification not found")
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func markAllRead(d *db.DB) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if _, err := d.X.NewQuery(`UPDATE notifications SET read_at = now(), updated_at = now()
			WHERE read_at IS NULL`).WithContext(c.Request().Context()).Execute(); err != nil {
			return fmt.Errorf("mark all read: %w", err)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// JobSSEHandler streams ONE import's pipeline events (gyver_stage and
// gyver_progress): replayed from the notifications store for that
// import_job_id (progress is transient and not stored), then live from the
// Hub filtered by payload import_job_id. Same Hub, no second publish path.
func JobSSEHandler(h *Hub, d *db.DB) echo.HandlerFunc {
	return func(c *echo.Context) error {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return apperr.NotFound("import not found")
		}
		ctx := c.Request().Context()

		ch, unsub := h.Subscribe()
		defer unsub()
		if afterSubscribeHook != nil {
			afterSubscribeHook()
		}

		replay, err := SinceForJob(ctx, d, id, lastEventID(c))
		if err != nil {
			return err
		}

		hd := c.Response().Header()
		hd.Set("Content-Type", "text/event-stream")
		hd.Set("Cache-Control", "no-cache")
		hd.Set("Connection", "keep-alive")
		hd.Set("X-Accel-Buffering", "no")
		c.Response().WriteHeader(http.StatusOK)
		w := c.Response()
		rc := http.NewResponseController(w)
		if err := rc.Flush(); err != nil {
			return nil
		}

		sent := make(map[string]struct{}, len(replay))
		for _, ev := range replay {
			sent[ev.ID] = struct{}{}
			if err := writeEvent(w, rc, ev); err != nil {
				return nil
			}
		}

		ping := time.NewTicker(pingInterval)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case ev, ok := <-ch:
				if !ok {
					return nil
				}
				if ev.ID != "" {
					if _, dup := sent[ev.ID]; dup {
						delete(sent, ev.ID)
						continue
					}
				}
				if !eventForJob(ev, id) {
					continue
				}
				if err := writeEvent(w, rc, ev); err != nil {
					return nil
				}
			case <-ping.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return nil
				}
				if err := rc.Flush(); err != nil {
					return nil
				}
			}
		}
	}
}

// eventForJob reports whether an SSE event's payload names this import.
func eventForJob(ev Event, id uuid.UUID) bool {
	var p struct {
		ImportJobID uuid.UUID `json:"import_job_id"`
	}
	if err := json.Unmarshal(ev.Data, &p); err != nil {
		return false
	}
	return p.ImportJobID == id
}

// SinceForJob replays the stored notifications of one import after lastID.
func SinceForJob(ctx context.Context, d *db.DB, id uuid.UUID, lastID *uuid.UUID) ([]Event, error) {
	var rows []notificationRow
	q := `SELECT ` + notificationCols + ` FROM notifications WHERE import_job_id = {:job}::uuid`
	params := dbx.Params{"job": id.String()}
	if lastID != nil {
		var n int
		if err := d.X.NewQuery(`SELECT count(*) FROM notifications WHERE id = {:id}`).
			Bind(dbx.Params{"id": lastID.String()}).WithContext(ctx).Row(&n); err != nil {
			return nil, fmt.Errorf("events: check last id: %w", err)
		}
		if n > 0 {
			q += ` AND id > {:id}`
			params["id"] = lastID.String()
		}
	}
	q += ` ORDER BY id`
	if err := d.X.NewQuery(q).Bind(params).WithContext(ctx).All(&rows); err != nil {
		return nil, fmt.Errorf("events: since for job: %w", err)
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
