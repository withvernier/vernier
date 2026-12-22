package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tmaxmax/go-sse"
)

var (
	ErrSSEUnavailable = errors.New("SSE-эндпоинт /api/events недоступен")
	ErrUnauthorized   = errors.New("ошибка аутентификации vrn-desk: выполните vrn login или проверьте VRN_TOKEN")
)

var (
	WaitIntervalFunc            = func() time.Duration { return time.Second }
	WatchReconnectInitialFunc   = func() time.Duration { return 200 * time.Millisecond }
	WatchReconnectMaxFunc       = func() time.Duration { return 10 * time.Second }
	WatchRemoteReconnectMaxFunc = func() time.Duration { return 10 * time.Second }
)

// WaitRevisionEvent subscribes to GET /api/events and blocks until an update event
// reports a revision different from lastRev, the stream closes, or ctx ends.
func (c Client) WaitRevisionEvent(ctx context.Context, lastRev int64) error {
	if c.ConfigErr != nil {
		return c.ConfigErr
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.EffectiveBaseURL()+"/api/events", nil)
	if err != nil {
		return err
	}
	c.ApplyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Last-Event-ID", strconv.FormatInt(lastRev, 10))
	if c.Stream == nil {
		_, sc, buildErr := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{
			Origin:            c.EffectiveOrigin(),
			Remote:            c.Remote,
			ExpectedProjectID: c.ProjectID,
			CACertPath:        c.CACert,
		})
		if buildErr != nil {
			return buildErr
		}
		c.Stream = sc
	}
	res, err := c.Stream.Do(req)
	if err != nil {
		return UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: HTTP %d", ErrUnauthorized, res.StatusCode)
	}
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
	if errors.Is(err, ErrUnauthorized) {
		return false
	}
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
	attempt := 0
	for {
		origin := c.EffectiveBaseURL()
		changed, err := w.changed(ctx, c, refresh, attempt > 0)
		var s State
		if changed && err == nil {
			s, err = c.ReadSummary(ctx)
		}
		if err == nil {
			if c.EffectiveBaseURL() != origin || attempt > 0 {
				w.RetryAt = time.Time{}
			}
			attempt = 0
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
		if errors.Is(err, ErrUnauthorized) || !w.Watch || !IsWatchRetryableError(err) {
			return State{}, err
		}
		c.TryReResolvePort()
		sleepDelay := backoffWithJitter(attempt, WatchReconnectInitialFunc(), effectiveWatchReconnectMax(c))
		attempt++
		if err := SleepWithContext(ctx, sleepDelay); err != nil {
			return State{}, err
		}
		c.TryReResolvePort()
	}
}

func effectiveWatchReconnectMax(c *Client) time.Duration {
	maxDelay := WatchReconnectMaxFunc()
	if c != nil && c.Remote && WatchRemoteReconnectMaxFunc != nil && maxDelay == time.Second {
		if rm := WatchRemoteReconnectMaxFunc(); rm > maxDelay {
			return rm
		}
	}
	return maxDelay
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
		case errors.Is(err, ErrUnauthorized):
			return false, err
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
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			return false, err
		}
		if !w.Watch {
			// Legacy servers may serve /api/state only.
			w.NoRevision = !IsWatchRetryableError(err)
			return true, nil
		}
	}
	return rev != w.Last, err
}
