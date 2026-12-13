package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
)

// Fake is a deterministic in-memory Client for tests. Responses are keyed by
// SchemaName + ":" + sha256hex(User); a key miss falls back to Default. With
// neither a matching entry nor a Default, Complete errors.
type Fake struct {
	Responses map[string][]byte
	Default   []byte

	mu    sync.Mutex
	calls []Request
}

// fakeKey builds the lookup key for a request.
func fakeKey(req Request) string {
	return req.SchemaName + ":" + sha256hex(req.User)
}

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Complete returns the canned response and records the request.
func (f *Fake) Complete(_ context.Context, req Request) (Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()

	data, ok := f.Responses[fakeKey(req)]
	if !ok {
		data = f.Default
	}
	if data == nil {
		return Response{}, fmt.Errorf("llm fake: no response for %q", fakeKey(req))
	}
	return Response{JSON: data}, nil
}

// Calls returns every request Complete received, in order.
func (f *Fake) Calls() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.calls...)
}
