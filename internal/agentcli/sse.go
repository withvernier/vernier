package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tmaxmax/go-sse"
)

var (
	errSSEUnavailable = errors.New("SSE-эндпоинт /api/events недоступен")
	errSSEClosed      = errors.New("SSE-поток /api/events закрыт сервером")
)

type streamEvent struct {
	Rev     int64  `json:"rev"`
	Kind    string `json:"kind"`
	Task    string `json:"task,omitempty"`
	Letter  int64  `json:"letter,omitempty"`
	Request int64  `json:"request,omitempty"`
	TS      string `json:"ts,omitempty"`
}

func (c client) streamClient() *http.Client {
	if c.stream != nil {
		return c.stream
	}
	return &http.Client{
		Timeout:   0,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// waitRevisionEvent subscribes to GET /api/events and blocks until an update event
// reports a revision different from lastRev, the stream closes, or ctx ends.
func (c client) waitRevisionEvent(ctx context.Context, lastRev int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+"/api/events", nil)
	if err != nil {
		return 0, err
	}
	c.applyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	if lastRev > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(lastRev, 10))
	}
	res, err := c.streamClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()

	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return 0, errSSEUnavailable
	default:
		if res.StatusCode >= 500 {
			return 0, fmt.Errorf("%w: GET /api/events: HTTP %d", errTemporary, res.StatusCode)
		}
		return 0, fmt.Errorf("%w: HTTP %d", errSSEUnavailable, res.StatusCode)
	}

	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
		return 0, errSSEUnavailable
	}

	for ev, err := range sse.Read(res.Body, nil) {
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, fmt.Errorf("%w: %w", errTemporary, err)
		}
		if ev.Type == "ping" {
			continue
		}
		if ev.Type != "" && ev.Type != "update" {
			continue
		}
		var payload streamEvent
		if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
			continue
		}
		rev := payload.Rev
		if rev == 0 && ev.LastEventID != "" {
			if parsed, perr := strconv.ParseInt(ev.LastEventID, 10, 64); perr == nil {
				rev = parsed
			}
		}
		if rev > 0 && rev != lastRev {
			return rev, nil
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return 0, errSSEClosed
}
