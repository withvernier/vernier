package deskclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setFastRemoteRetry(t *testing.T, base time.Duration, maxAttempts int) {
	t.Helper()
	origBase := RemoteRetryBaseBackoffFunc
	origMax := RemoteRetryMaxAttemptsFunc
	RemoteRetryBaseBackoffFunc = func() time.Duration { return base }
	RemoteRetryMaxAttemptsFunc = func() int { return maxAttempts }
	t.Cleanup(func() {
		RemoteRetryBaseBackoffFunc = origBase
		RemoteRetryMaxAttemptsFunc = origMax
	})
}

func TestHasCommandIDAndIsIdempotentPost(t *testing.T) {
	cases := []struct {
		name   string
		method string
		body   []byte
		want   bool
	}{
		{name: "valid POST with command_id", method: http.MethodPost, body: []byte(`{"action":"submit","command_id":"cmd-1"}`), want: true},
		{name: "lowercase post with spaces", method: " post ", body: []byte(`{"command_id":"cmd-2"}`), want: true},
		{name: "POST without command_id", method: http.MethodPost, body: []byte(`{"action":"submit"}`), want: false},
		{name: "POST empty object", method: http.MethodPost, body: []byte(`{}`), want: false},
		{name: "POST empty command_id", method: http.MethodPost, body: []byte(`{"command_id":""}`), want: false},
		{name: "POST whitespace command_id", method: http.MethodPost, body: []byte(`{"command_id":"   "}`), want: false},
		{name: "POST null command_id", method: http.MethodPost, body: []byte(`{"command_id":null}`), want: false},
		{name: "POST non-string command_id", method: http.MethodPost, body: []byte(`{"command_id":123}`), want: false},
		{name: "POST invalid json", method: http.MethodPost, body: []byte(`{invalid`), want: false},
		{name: "POST nil body", method: http.MethodPost, body: nil, want: false},
		{name: "PUT with command_id", method: http.MethodPut, body: []byte(`{"command_id":"cmd-3"}`), want: false},
		{name: "GET with command_id", method: http.MethodGet, body: []byte(`{"command_id":"cmd-4"}`), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isIdempotentPost(tc.method, tc.body); got != tc.want {
				t.Fatalf("isIdempotentPost(%q, %q) = %v, want %v", tc.method, string(tc.body), got, tc.want)
			}
		})
	}
}

func TestIsRetryablePostStatus(t *testing.T) {
	cases := []struct {
		status int
		want   bool
	}{
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusGatewayTimeout, true},
		{http.StatusTooManyRequests, false},
		{http.StatusInternalServerError, false},
		{http.StatusConflict, false},
		{http.StatusBadRequest, false},
		{http.StatusOK, false},
	}
	for _, tc := range cases {
		if got := isRetryablePostStatus(tc.status); got != tc.want {
			t.Errorf("isRetryablePostStatus(%d) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestRemoteDoDeskRetriesIdempotentPostWithCommandIDOn502_503_504(t *testing.T) {
	setFastRemoteRetry(t, 2*time.Millisecond, 3)

	const payload = `{"action":"submit","command_id":"submit-cmd-42","task":"t1"}`
	var (
		hits   atomic.Int32
		mu     sync.Mutex
		bodies []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()

		switch hits.Add(1) {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
		case 2:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"rev":10,"request":77}`))
		}
	}))
	t.Cleanup(srv.Close)

	c, err := NewRemoteClient(RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
	if err != nil {
		t.Fatalf("NewRemoteClient: %v", err)
	}
	defer c.Close()

	res, err := c.DoDesk(t.Context(), http.MethodPost, "/api/action", []byte(payload), "")
	if err != nil {
		t.Fatalf("DoDesk idempotent POST: %v", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if got := hits.Load(); got != 4 {
		t.Fatalf("hits = %d, want 4 (1 initial + 3 retries)", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 4 {
		t.Fatalf("recorded bodies = %d, want 4", len(bodies))
	}
	for i, b := range bodies {
		if b != payload {
			t.Fatalf("attempt %d body = %q, want %q", i+1, b, payload)
		}
	}
}

func TestRemoteDoDeskSkipsNonRetryablePostCases(t *testing.T) {
	setFastRemoteRetry(t, 2*time.Millisecond, 3)

	cases := []struct {
		name   string
		method string
		body   []byte
		status int
	}{
		{name: "POST without command_id on 504", method: http.MethodPost, body: []byte(`{"action":"submit"}`), status: http.StatusGatewayTimeout},
		{name: "POST blank command_id on 503", method: http.MethodPost, body: []byte(`{"command_id":"   "}`), status: http.StatusServiceUnavailable},
		{name: "POST invalid JSON on 502", method: http.MethodPost, body: []byte(`not-json`), status: http.StatusBadGateway},
		{name: "POST with command_id on 429", method: http.MethodPost, body: []byte(`{"command_id":"cmd-429"}`), status: http.StatusTooManyRequests},
		{name: "POST with command_id on 500", method: http.MethodPost, body: []byte(`{"command_id":"cmd-500"}`), status: http.StatusInternalServerError},
		{name: "POST with command_id on 409", method: http.MethodPost, body: []byte(`{"command_id":"cmd-409"}`), status: http.StatusConflict},
		{name: "PUT with command_id on 503", method: http.MethodPut, body: []byte(`{"command_id":"cmd-put"}`), status: http.StatusServiceUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			c, err := NewRemoteClient(RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
			if err != nil {
				t.Fatalf("NewRemoteClient: %v", err)
			}
			defer c.Close()

			res, err := c.DoDesk(t.Context(), tc.method, "/api/action", tc.body, "")
			if err != nil {
				t.Fatalf("DoDesk: %v", err)
			}
			_ = res.Body.Close()

			if res.StatusCode != tc.status || hits.Load() != 1 {
				t.Fatalf("status=%d hits=%d, want status=%d hits=1", res.StatusCode, hits.Load(), tc.status)
			}
		})
	}
}

func TestRemoteDoDeskIdempotentPostRespectsMaxRetriesAndContextCancel(t *testing.T) {
	t.Run("exhausts max retries and returns last 504", func(t *testing.T) {
		setFastRemoteRetry(t, 2*time.Millisecond, 2)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusGatewayTimeout)
		}))
		defer srv.Close()

		c, err := NewRemoteClient(RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
		if err != nil {
			t.Fatalf("NewRemoteClient: %v", err)
		}
		defer c.Close()

		res, err := c.DoDesk(t.Context(), http.MethodPost, "/api/action", []byte(`{"command_id":"cmd-exhaust"}`), "")
		if err != nil {
			t.Fatalf("DoDesk: %v", err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusGatewayTimeout || hits.Load() != 3 {
			t.Fatalf("status=%d hits=%d, want 504 hits=3", res.StatusCode, hits.Load())
		}
	})

	t.Run("stops retrying when context is canceled during backoff", func(t *testing.T) {
		setFastRemoteRetry(t, 200*time.Millisecond, 3)
		var hits atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				cancel()
			}
			w.WriteHeader(http.StatusGatewayTimeout)
		}))
		defer srv.Close()

		c, err := NewRemoteClient(RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
		if err != nil {
			t.Fatalf("NewRemoteClient: %v", err)
		}
		defer c.Close()

		_, err = c.DoDesk(ctx, http.MethodPost, "/api/action", []byte(`{"command_id":"cmd-cancel"}`), "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1", hits.Load())
		}
	})
}

func TestBuildDeskHTTPClientsDefaultTimeout50s(t *testing.T) {
	localHTTP, localStream := BuildDeskHTTPClients("http://127.0.0.1:8791")
	if localHTTP.Timeout != 50*time.Second {
		t.Fatalf("BuildDeskHTTPClients local Timeout = %v, want 50s", localHTTP.Timeout)
	}
	if localStream.Timeout != 0 {
		t.Fatalf("BuildDeskHTTPClients stream Timeout = %v, want 0", localStream.Timeout)
	}

	optLocal, _, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{Origin: "http://127.0.0.1:8791"})
	if err != nil {
		t.Fatalf("BuildDeskHTTPClientsWithOptions(local): %v", err)
	}
	if optLocal.Timeout != 50*time.Second {
		t.Fatalf("local opts Timeout = %v, want 50s", optLocal.Timeout)
	}

	optRemote, _, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{
		Origin: "https://desk.example.com",
		Remote: true,
	})
	if err != nil {
		t.Fatalf("BuildDeskHTTPClientsWithOptions(remote): %v", err)
	}
	if optRemote.Timeout != 50*time.Second {
		t.Fatalf("remote opts Timeout = %v, want 50s", optRemote.Timeout)
	}

	optCustom, _, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{
		Origin:  "http://127.0.0.1:8791",
		Timeout: 12 * time.Second,
	})
	if err != nil {
		t.Fatalf("BuildDeskHTTPClientsWithOptions(custom): %v", err)
	}
	if optCustom.Timeout != 12*time.Second {
		t.Fatalf("custom opts Timeout = %v, want 12s", optCustom.Timeout)
	}
}
