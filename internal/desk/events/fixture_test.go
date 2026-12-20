package events_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/events"
)

type StreamEvent = events.StreamEvent

type App struct {
	stream  events.Hub
	opToken string
}

func (a *App) OperatorToken() string {
	if a.opToken == "" {
		a.opToken = "test-operator-token-events"
	}
	return a.opToken
}

func (a *App) ShutdownEvents(ctx context.Context) error {
	return a.stream.Shutdown(ctx)
}

func (a *App) Handler(_ string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		topic := events.SseTopicAgent
		if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz == "Bearer "+a.OperatorToken() {
			topic = events.SseTopicOperator
		}
		a.stream.Ensure().ServeTopic(w, r, topic)
	})
	return mux
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("SSE stream closed before receiving %q event", wantType)
			}
			if wantType == "" || ev.Type == wantType {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SSE event %q", wantType)
		}
	}
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	var ev StreamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("invalid StreamEvent JSON %q: %v", raw, err)
	}
	return ev
}
