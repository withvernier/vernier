package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tmaxmax/go-sse"
)

var ErrSSEUnavailable = errors.New("SSE-эндпоинт /api/events недоступен")

var (
	WaitIntervalFunc          = func() time.Duration { return time.Second }
	WatchReconnectInitialFunc = func() time.Duration { return 200 * time.Millisecond }
	WatchReconnectMaxFunc     = func() time.Duration { return time.Second }
)

// WaitRevisionEvent subscribes to GET /api/events and blocks until an update event
// reports a revision different from lastRev, the stream closes, or ctx ends.
func (c Client) WaitRevisionEvent(ctx context.Context, lastRev int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Origin+"/api/events", nil)
	if err != nil {
		return err
	}
	c.ApplyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Last-Event-ID", strconv.FormatInt(lastRev, 10))
	if c.Stream == nil {
		_, c.Stream = BuildDeskHTTPClients(c.Origin)
	}
	res, err := c.Stream.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode >= 500 && res.StatusCode != http.StatusNotImplemented {
		return ErrTemporary
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if res.StatusCode != http.StatusOK || !strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
		return ErrSSEUnavailable
	}

	for ev, err := range sse.Read(res.Body, nil) {
		if err != nil {
			return err
		}
		if ev.Type != "" && ev.Type != "update" {
			continue
		}
		var payload struct {
			Rev int64 `json:"rev"`
		}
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
			return nil
		}
	}
	return io.EOF
}

func IsWatchRetryableError(err error) bool {
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, ErrTemporary) || IsConnectionRefused(err)
}

// A notification is only a wake-up hint. Always derive answers from a filtered snapshot.
type RevisionWaiter struct {
	Watch      bool
	Last       int64
	RetryAt    time.Time
	NoRevision bool
}

const RevisionRefresh = 30 * time.Second

func (w *RevisionWaiter) Next(ctx context.Context, c *Client) (State, error) {
	refresh := time.Now().Add(RevisionRefresh)
	var delay time.Duration
	for {
		origin := c.Origin
		changed, err := w.changed(ctx, c, refresh, delay != 0)
		var s State
		if changed && err == nil {
			s, err = c.ReadSummary(ctx)
		}
		if err == nil {
			if c.Origin != origin || delay != 0 {
				w.RetryAt = time.Time{}
			}
			delay = 0
			if !changed {
				continue
			}
			// Pace a replayed notification if the authoritative snapshot did not advance.
			if s.Data.Rev == w.Last && time.Now().Before(refresh) && time.Now().After(w.RetryAt) {
				w.RetryAt = time.Now().Add(time.Second)
			}
			w.Last = s.Data.Rev
			return s, nil
		}
		if ctx.Err() != nil {
			return State{}, ctx.Err()
		}
		if !w.Watch || !IsWatchRetryableError(err) {
			return State{}, err
		}
		c.TryReResolvePort()
		delay = min(max(2*delay, WatchReconnectInitialFunc()), WatchReconnectMaxFunc())
		if err := SleepWithContext(ctx, delay); err != nil {
			return State{}, err
		}
		c.TryReResolvePort()
	}
}

func (w *RevisionWaiter) changed(ctx context.Context, c *Client, refresh time.Time, recovering bool) (bool, error) {
	if w.Last == 0 || w.Watch && time.Now().After(refresh) {
		return true, nil
	}
	var pollDelay time.Duration
	if !w.Watch {
		pollDelay = WaitIntervalFunc()
		refresh = time.Now().Add(RevisionRefresh)
	}
	if !recovering && !time.Now().Before(w.RetryAt) {
		stream, stop := context.WithDeadline(ctx, refresh)
		err := c.WaitRevisionEvent(stream, w.Last)
		expired := stream.Err() != nil
		stop()
		switch {
		case err == nil || ctx.Err() != nil || w.Watch && expired:
			return true, ctx.Err()
		case errors.Is(err, ErrSSEUnavailable):
			w.RetryAt = time.Now().Add(RevisionRefresh)
			if !w.Watch {
				w.RetryAt, _ = ctx.Deadline()
			}
		case w.Watch && !c.TryReResolvePort():
			w.RetryAt = time.Now().Add(5 * time.Second)
		}
	} else if w.Watch && !recovering {
		pollDelay = time.Second
	}
	if err := SleepWithContext(ctx, pollDelay); err != nil || w.NoRevision {
		return true, err
	}
	var rev int64
	err := c.Request(ctx, "GET", "/api/revision", nil, &rev)
	if err != nil && !w.Watch {
		// Legacy servers may serve /api/state only.
		w.NoRevision = !IsWatchRetryableError(err)
		return true, nil
	}
	return rev != w.Last, err
}
