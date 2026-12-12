package events

// SetAfterSubscribeHook installs the test seam run between subscribe and replay.
func SetAfterSubscribeHook(f func()) { afterSubscribeHook = f }

// Publish exposes publish for tests.
func (h *Hub) Publish(ev Event) { h.publish(ev) }

// SubscriberBuffer is the per-subscriber channel capacity.
const SubscriberBuffer = subscriberBuffer
