package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
)

const (
	defaultRemoteRetryMaxAttempts = 3
	defaultRemoteRetryMaxBackoff  = 5 * time.Second
	defaultRetryAfterCap          = 10 * time.Second
)

var errRetryableHTTPStatus = errors.New("deskclient: retryable remote HTTP status")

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

func newExponentialBackOff(base, maxDelay time.Duration) *backoff.ExponentialBackOff {
	if maxDelay < base {
		maxDelay = base
	}
	exp := backoff.NewExponentialBackOff()
	exp.InitialInterval = base
	exp.MaxInterval = maxDelay
	exp.Multiplier = 2
	exp.RandomizationFactor = 0.5
	exp.Reset()
	return exp
}

// backoffWithJitter computes an exponential backoff with random jitter bounded by maxDelay.
func backoffWithJitter(attempt int, base, maxDelay time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	capDelay := max(maxDelay, base)
	exp := newExponentialBackOff(base, capDelay)
	steps := min(max(attempt, 0), 64)
	var delay time.Duration
	for i := 0; i <= steps; i++ {
		delay = exp.NextBackOff()
	}
	return min(delay, capDelay)
}

func (c *Client) doDeskRemote(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	retryableMethod := isRetryableMethod(method)
	idempotentPost := !retryableMethod && isIdempotentPost(method, data)
	if !retryableMethod && !idempotentPost {
		return c.DoDeskOnce(ctx, method, rawPath, data, bearer)
	}
	maxTries := max(RemoteRetryMaxAttemptsFunc(), 0) + 1
	var bo backoff.BackOff = &backoff.ZeroBackOff{}
	if baseBackoff := RemoteRetryBaseBackoffFunc(); baseBackoff > 0 {
		bo = newExponentialBackOff(baseBackoff, defaultRemoteRetryMaxBackoff)
	}
	attempt := 0
	return backoff.Retry(ctx, func() (*http.Response, error) {
		attempt++
		resp, err := c.DoDeskOnce(ctx, method, rawPath, data, bearer)
		if err != nil {
			if !retryableMethod || ctx.Err() != nil || !isRemoteRetryableError(err) {
				return nil, backoff.Permanent(err)
			}
			return nil, err
		}
		retryableStatus := (retryableMethod && isRetryableStatus(resp.StatusCode)) ||
			(idempotentPost && isRetryablePostStatus(resp.StatusCode))
		if !retryableStatus || attempt >= maxTries {
			return resp, nil
		}
		retryAfter, hasRetryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if hasRetryAfter {
			return nil, &backoff.RetryAfterError{Duration: retryAfter}
		}
		return nil, errRetryableHTTPStatus
	}, backoff.WithBackOff(bo), backoff.WithMaxTries(uint(maxTries)), backoff.WithMaxElapsedTime(0))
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
