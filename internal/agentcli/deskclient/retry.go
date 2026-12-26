package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRemoteRetryMaxAttempts = 3
	defaultRemoteRetryMaxBackoff  = 5 * time.Second
	defaultRetryAfterCap          = 10 * time.Second
)

// RemoteRetryBaseBackoffFunc returns the base backoff for remote idempotent retries.
var RemoteRetryBaseBackoffFunc = func() time.Duration {
	return 200 * time.Millisecond
}

// RemoteRetryMaxAttemptsFunc returns the maximum number of retry attempts after the first failure.
var RemoteRetryMaxAttemptsFunc = func() int {
	return defaultRemoteRetryMaxAttempts
}

func isRetryableMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isRetryablePostStatus(status int) bool {
	switch status {
	case http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isIdempotentPost(method string, data []byte) bool {
	if !strings.EqualFold(strings.TrimSpace(method), http.MethodPost) {
		return false
	}
	return hasCommandID(data)
}

func hasCommandID(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	var payload struct {
		CommandID string `json:"command_id"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return false
	}
	return strings.TrimSpace(payload.CommandID) != ""
}

func parseRetryAfter(val string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0, true
		}
		d := time.Duration(secs) * time.Second
		if d > defaultRetryAfterCap {
			d = defaultRetryAfterCap
		}
		return d, true
	}
	if ts, err := http.ParseTime(trimmed); err == nil {
		d := ts.Sub(now)
		if d <= 0 {
			return 0, true
		}
		if d > defaultRetryAfterCap {
			d = defaultRetryAfterCap
		}
		return d, true
	}
	return 0, false
}

// backoffWithJitter computes an exponential backoff with random jitter in [0.5*base, base].
func backoffWithJitter(attempt int, base, maxDelay time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	if maxDelay < base {
		maxDelay = base
	}
	delay := base
	for i := 0; i < attempt; i++ {
		if delay >= maxDelay/2 {
			delay = maxDelay
			break
		}
		delay *= 2
	}
	if delay > maxDelay {
		delay = maxDelay
	}
	half := delay / 2
	if half <= 0 {
		return delay
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

func (c *Client) doDeskRemote(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	res, err := c.DoDeskOnce(ctx, method, rawPath, data, bearer)
	retryableMethod := isRetryableMethod(method)
	idempotentPost := !retryableMethod && isIdempotentPost(method, data)
	if !retryableMethod && !idempotentPost {
		return res, err
	}
	maxRetries := RemoteRetryMaxAttemptsFunc()
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseBackoff := RemoteRetryBaseBackoffFunc()
	for attempt := 0; attempt < maxRetries; attempt++ {
		if err == nil {
			if retryableMethod && !isRetryableStatus(res.StatusCode) {
				return res, nil
			}
			if idempotentPost && !isRetryablePostStatus(res.StatusCode) {
				return res, nil
			}
		} else {
			if !retryableMethod || ctx.Err() != nil || !isRemoteRetryableError(err) {
				return nil, err
			}
		}
		delay := backoffWithJitter(attempt, baseBackoff, defaultRemoteRetryMaxBackoff)
		if err == nil && res != nil {
			if ra, ok := parseRetryAfter(res.Header.Get("Retry-After"), time.Now()); ok {
				delay = ra
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			_ = res.Body.Close()
		}
		if sleepErr := SleepWithContext(ctx, delay); sleepErr != nil {
			return nil, sleepErr
		}
		res, err = c.DoDeskOnce(ctx, method, rawPath, data, bearer)
	}
	return res, err
}

func isRemoteRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(UnwrapProjectIsolationError(err), ErrProjectIsolationMismatch) {
		return false
	}
	return IsWatchRetryableError(err)
}
