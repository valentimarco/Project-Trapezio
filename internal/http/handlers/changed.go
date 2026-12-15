package handlers

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"gyver/internal/db"
	"gyver/internal/events"
)

// emitChanged publishes a transient changed event (best effort: the write
// already committed, so a lost notify is logged and never fails the request).
func emitChanged(ctx context.Context, d *db.DB, resource string, ids ...uuid.UUID) {
	if d == nil {
		return
	}
	if err := events.PublishChanged(ctx, d.X, resource, ids...); err != nil {
		slog.WarnContext(ctx, "events: publish changed failed", "resource", resource, "err", err)
	}
}
