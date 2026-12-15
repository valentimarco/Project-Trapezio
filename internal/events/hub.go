package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"gyver/internal/db"
)

const (
	subscriberBuffer = 64
	maxBackoff       = 5 * time.Second
)

// Hub listens on Postgres channels and fans events out to subscribers.
type Hub struct {
	d *db.DB

	mu     sync.Mutex
	subs   map[int]chan Event
	next   int
	closed bool
	ready  chan struct{}
	once   sync.Once
}

// NewHub creates a hub; call Run to start listening.
func NewHub(d *db.DB) *Hub {
	return &Hub{d: d, subs: map[int]chan Event{}, ready: make(chan struct{})}
}

// Ready is closed once the hub has issued LISTEN for the first time.
func (h *Hub) Ready() <-chan struct{} { return h.ready }

// Subscribe registers a subscriber. The returned func unsubscribes and closes the channel.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, subscriberBuffer)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	id := h.next
	h.next++
	h.subs[id] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		// Only close if still registered: publish/closeAll may have closed it already.
		if _, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(ch)
		}
	}
}

// publish delivers ev to every subscriber. A subscriber whose buffer is full is
// closed and removed rather than silently losing events; its client reconnects
// with Last-Event-ID and replays.
func (h *Hub) publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, ch := range h.subs {
		select {
		case ch <- ev:
		default:
			slog.Warn("events: subscriber buffer full, closing subscriber", "kind", ev.Kind, "id", ev.ID)
			delete(h.subs, id)
			close(ch)
		}
	}
}

// closeAll closes every subscriber and refuses new ones (they get a closed channel).
func (h *Hub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for id, ch := range h.subs {
		delete(h.subs, id)
		close(ch)
	}
}

// closeSubscribers closes every current subscriber WITHOUT closing the hub: a
// listener failure ends the SSE streams (clients reconnect with Last-Event-ID
// and replay from the notifications table) but Subscribe stays available, so
// reconnecting clients are served again.
func (h *Hub) closeSubscribers() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, ch := range h.subs {
		delete(h.subs, id)
		close(ch)
	}
}

// Run listens until ctx is done, reconnecting with backoff on errors. When it
// returns, all subscriber channels are closed and the hub is closed for good.
func (h *Hub) Run(ctx context.Context) error {
	defer h.closeAll()
	backoff := 100 * time.Millisecond
	for {
		err := h.listen(ctx)
		if ctx.Err() != nil {
			return nil
		}
		// End the current subscribers' streams, but keep the hub open: new
		// subscriptions keep working once the listener reconnects.
		h.closeSubscribers()
		slog.Warn("events: listener failed, reconnecting", "error", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (h *Hub) listen(ctx context.Context) error {
	conn, err := h.d.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire: %w", err)
	}
	// Never just release: a pooled connection left LISTENing on gyver_progress
	// would buffer notifications without bound and then replay them whenever
	// the pool hands it out again. Close (destroy) it on every exit, failure
	// or ctx cancel alike, then release the puddle resource.
	defer func() {
		_ = conn.Conn().Close(context.Background())
		conn.Release()
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+channelNotifications); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+channelProgress); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+channelChanged); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	h.once.Do(func() { close(h.ready) })
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		h.handle(ctx, n.Channel, n.Payload)
	}
}

func (h *Hub) handle(ctx context.Context, channel, payload string) {
	switch channel {
	case channelNotifications:
		id, err := uuid.Parse(payload)
		if err != nil {
			slog.Warn("events: bad notification id", "payload", payload)
			return
		}
		ev, found, err := loadNotification(ctx, h.d, id)
		if err != nil {
			slog.Warn("events: load notification failed", "id", payload, "error", err)
			return
		}
		if found {
			h.publish(ev)
		}
	case channelProgress:
		h.publish(Event{Kind: "progress", Data: json.RawMessage(payload)})
	case channelChanged:
		var changed ChangedEvent
		if err := json.Unmarshal([]byte(payload), &changed); err != nil || changed.Resource == "" {
			slog.Warn("events: bad changed event", "payload", payload)
			return
		}
		h.publish(Event{Kind: KindChanged, Data: json.RawMessage(payload)})
	}
}
