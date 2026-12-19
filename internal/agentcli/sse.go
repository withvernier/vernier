package agentcli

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

	"vernier/internal/agentcli/deskclient"
)

var errSSEUnavailable = errors.New("SSE-эндпоинт /api/events недоступен")

// waitRevisionEvent subscribes to GET /api/events and blocks until an update event
// reports a revision different from lastRev, the stream closes, or ctx ends.
func (c client) waitRevisionEvent(ctx context.Context, lastRev int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+"/api/events", nil)
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Last-Event-ID", strconv.FormatInt(lastRev, 10))
	if c.stream == nil {
		_, c.stream = deskclient.BuildDeskHTTPClients(c.origin)
	}
	res, err := c.stream.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode >= 500 && res.StatusCode != http.StatusNotImplemented {
		return errTemporary
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if res.StatusCode != http.StatusOK || !strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
		return errSSEUnavailable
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

var (
	watchReconnectInitial = 200 * time.Millisecond
	watchReconnectMax     = time.Second
)

func isWatchRetryableError(err error) bool {
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, errTemporary) || deskclient.IsConnectionRefused(err)
}

// A notification is only a wake-up hint. Always derive answers from a filtered snapshot.
type revisionWaiter struct {
	watch      bool
	last       int64
	retryAt    time.Time
	noRevision bool
}

const revisionRefresh = 30 * time.Second

func (w *revisionWaiter) next(ctx context.Context, c *client) (state, error) {
	refresh := time.Now().Add(revisionRefresh)
	var delay time.Duration
	for {
		origin := c.origin
		changed, err := w.changed(ctx, c, refresh, delay != 0)
		var s state
		if changed && err == nil {
			s, err = c.read(ctx)
		}
		if err == nil {
			if c.origin != origin || delay != 0 {
				w.retryAt = time.Time{}
			}
			delay = 0
			if !changed {
				continue
			}
			// Pace a replayed notification if the authoritative snapshot did not advance.
			if s.Data.Rev == w.last && time.Now().Before(refresh) && time.Now().After(w.retryAt) {
				w.retryAt = time.Now().Add(time.Second)
			}
			w.last = s.Data.Rev
			return s, nil
		}
		if ctx.Err() != nil {
			return state{}, ctx.Err()
		}
		if !w.watch || !isWatchRetryableError(err) {
			return state{}, err
		}
		c.tryReResolvePort()
		delay = min(max(2*delay, watchReconnectInitial), watchReconnectMax)
		if err := deskclient.SleepWithContext(ctx, delay); err != nil {
			return state{}, err
		}
		c.tryReResolvePort()
	}
}

// watch periodically revalidates the subscription even on a quiet port.
// wait can keep the same snapshot until the revision changes.
func (w *revisionWaiter) changed(ctx context.Context, c *client, refresh time.Time, recovering bool) (bool, error) {
	if w.last == 0 || w.watch && time.Now().After(refresh) {
		return true, nil
	}
	var pollDelay time.Duration
	if !w.watch {
		pollDelay = waitInterval
		refresh = time.Now().Add(revisionRefresh)
	}
	if !recovering && !time.Now().Before(w.retryAt) {
		stream, stop := context.WithDeadline(ctx, refresh)
		err := c.waitRevisionEvent(stream, w.last)
		expired := stream.Err() != nil
		stop()
		switch {
		case err == nil || ctx.Err() != nil || w.watch && expired:
			return true, ctx.Err()
		case errors.Is(err, errSSEUnavailable):
			w.retryAt = time.Now().Add(revisionRefresh)
			if !w.watch {
				w.retryAt, _ = ctx.Deadline()
			}
		case w.watch && !c.tryReResolvePort():
			w.retryAt = time.Now().Add(5 * time.Second)
		}
	} else if w.watch && !recovering {
		pollDelay = time.Second
	}
	if err := deskclient.SleepWithContext(ctx, pollDelay); err != nil || w.noRevision {
		return true, err
	}
	var rev int64
	err := c.request(ctx, "GET", "/api/revision", nil, &rev)
	if err != nil && !w.watch {
		// Legacy servers may serve /api/state only.
		w.noRevision = !isWatchRetryableError(err)
		return true, nil
	}
	return rev != w.last, err
}
