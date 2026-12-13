package http

// The request logger's level: the frontend polls the import detail and the
// SSE endpoints several times a second — those GETs log at Debug; everything
// else logs at Info, and errors stay visible on any path.

import (
	"log/slog"
	"testing"
)

func TestLogLevelFor(t *testing.T) {
	cases := []struct {
		method, path string
		status       int
		want         slog.Level
	}{
		{"GET", "/imports/01a27015-3080-7ce6-b783-c7b6acc9aa34", 200, slog.LevelDebug},
		{"GET", "/imports/01a27015-3080-7ce6-b783-c7b6acc9aa34/plan", 200, slog.LevelDebug},
		{"GET", "/events", 200, slog.LevelDebug},
		{"GET", "/events/jobs/01a27015-3080-7ce6-b783-c7b6acc9aa34", 200, slog.LevelDebug},
		{"GET", "/notifications", 200, slog.LevelDebug},
		{"GET", "/imports", 200, slog.LevelInfo},
		{"POST", "/uploads", 201, slog.LevelInfo},
		{"PUT", "/imports/01a27015-3080-7ce6-b783-c7b6acc9aa34/plan", 200, slog.LevelInfo},
		{"POST", "/imports/01a27015-3080-7ce6-b783-c7b6acc9aa34/confirm", 200, slog.LevelInfo},
		{"GET", "/imports/01a27015-3080-7ce6-b783-c7b6acc9aa34", 500, slog.LevelError},
		{"GET", "/healthz", 200, slog.LevelInfo},
	}
	for _, c := range cases {
		if got := logLevelFor(c.method, c.path, c.status); got != c.want {
			t.Errorf("logLevelFor(%s %s, %d) = %v, want %v", c.method, c.path, c.status, got, c.want)
		}
	}
}
