package events

import (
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
	e.GET("/notifications", listNotifications(d))
	e.POST("/notifications/:id/read", markRead(d))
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
		var last *uuid.UUID
		if v := c.Request().Header.Get("Last-Event-ID"); v != "" {
			if id, err := uuid.Parse(v); err == nil {
				last = &id
			}
		}
		replay, err := Since(ctx, d, last)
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
