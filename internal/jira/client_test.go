package jira_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/jira"
)

const token = "synthetic-token"
const issue = "TEST_2-42"
const comment = "  Принято \"как есть\"\nПроверить <&> \\ отдельно.  "

func testClient(t *testing.T, handler http.HandlerFunc) *jira.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("VRN_JIRA_URL", srv.URL)
	t.Setenv("VRN_JIRA_TOKEN", token)
	c, err := jira.FromEnv()
	if err != nil || c == nil {
		t.Fatalf("no client: %v", err)
	}
	return c
}

func TestDisabledByDefault(t *testing.T) {
	t.Setenv("VRN_JIRA_URL", "")
	t.Setenv("VRN_JIRA_TOKEN", "")
	c, err := jira.FromEnv()
	if c != nil || err != nil {
		t.Fatalf("expected no client: %v", err)
	}
	if id, err := c.PostComment(t.Context(), issue, comment); id != "" || err == nil {
		t.Fatal("disabled client reported success")
	}
}

func TestConfiguration(t *testing.T) {
	for _, test := range []struct{ base, secret string }{
		{"", token}, {"https://example.invalid", ""}, {"https://example.invalid", token + "\r\nX-Test: bad"},
		{"http://example.invalid", token}, {"http://127.0.0.1.example.invalid", token},
		{"http://127.0.0.1@other.invalid", token}, {"https://user:" + token + "@example.invalid", token},
		{"https://example.invalid/../new", token}, {"https://example.invalid/jira/./new", token},
		{"https://example.invalid/api?token=" + token, token}, {"https://example.invalid#secret", token},
		{"https://example.invalid/jira%2fother", token}, {"https://example.invalid/jira//other", token},
		{"https://:443", token}, {"file:///test", token},
	} {
		t.Setenv("VRN_JIRA_URL", test.base)
		t.Setenv("VRN_JIRA_TOKEN", test.secret)
		c, err := jira.FromEnv()
		if err == nil || c != nil {
			t.Errorf("configuration accepted: %s", test.base)
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Error("configuration error leaks secret")
		}
	}
	t.Setenv("VRN_JIRA_URL", "https://example.invalid/jira/")
	t.Setenv("VRN_JIRA_TOKEN", token)
	if c, err := jira.FromEnv(); err != nil || c == nil || c.BaseURL() != "https://example.invalid/jira" {
		t.Fatalf("invalid server URL: %v", err)
	}
}

func TestPostOneExactComment(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/jira/rest/api/2/issue/TEST_2-42/comment" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
			t.Error("missing or unexpected headers")
		}
		var payload map[string]string
		err := json.NewDecoder(r.Body).Decode(&payload)
		if err != nil || len(payload) != 1 || payload["body"] != comment {
			t.Errorf("unexpected comment: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"456","other":true}`)
	}))
	defer srv.Close()
	t.Setenv("VRN_JIRA_URL", srv.URL+"/jira/")
	t.Setenv("VRN_JIRA_TOKEN", token)
	c, err := jira.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != srv.URL+"/jira" || calls.Load() != 0 {
		t.Fatal("unexpected preview or eager network request")
	}
	id, err := c.PostComment(t.Context(), issue, comment)
	if err != nil || id != "456" || calls.Load() != 1 {
		t.Fatalf("id=%q, %v, calls=%d", id, err, calls.Load())
	}
}

func TestValidateBeforeSending(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("request for invalid data") })
	for _, key := range []string{"", "FOO", "AB-0", "AB-03", "bad-12", "AA-1\n", "AB-1#x", "AA-1/?test", "AA-1%2F", "A-1", "AA-1/../convert", " AA-1", "12-3", "123", "AB-1?query", "ТЕСТ-1", strings.Repeat("X", 127) + "-1"} {
		if jira.ValidIssue(key) {
			t.Errorf("unexpected valid issue %q", key)
		}
		if id, err := c.PostComment(t.Context(), key, comment); id != "" || err == nil {
			t.Errorf("unexpected success for %q", key)
		}
	}
	for _, s := range []string{"", " \n\t", "abc\x00", "\xff", strings.Repeat("ю", 8193)} {
		if id, err := c.PostComment(t.Context(), issue, s); id != "" || err == nil {
			t.Error("unexpected success for invalid body")
		}
	}
	if err := jira.ValidateComment("AA-1", strings.Repeat("ю", 8192)); err != nil {
		t.Fatal(err)
	}
}

func TestFailureNeverFollowsRedirectOrRetries(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{307, "redirect"}, {302, "redirect"}, {400, "bad request"}, {401, "no auth"}, {403, "denied"}, {404, "missing"}, {500, "failed"}, {200, `{"id":"456"}`},
		{201, ""}, {201, `{"id":"invalid"}`}, {201, `{"id":"0"}`}, {201, `{"id":null}`}, {201, `{"id":"123"}{}`},
		{201, `{"id":"123"}` + strings.Repeat(" ", 128<<10)},
	} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.code >= 300 && tc.code < 400 {
					w.Header().Set("Location", "/moved")
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
				if tc.code >= 300 {
					io.WriteString(w, token)
				}
			})
			id, err := c.PostComment(t.Context(), issue, comment)
			if id != "" || err == nil || calls.Load() != 1 {
				t.Errorf("unexpected result id=%q err=%v calls=%d", id, err, calls.Load())
			}
			if err != nil && (strings.Contains(err.Error(), token) || strings.Contains(err.Error(), issue) || strings.Contains(err.Error(), c.BaseURL())) {
				t.Error("error leaked request or response data")
			}
		})
	}
}

func TestSafeIdempotentRetries(t *testing.T) {
	fastRetry := jira.RetryConfig{
		MaxTries:        3,
		InitialInterval: 10 * time.Millisecond,
		MaxInterval:     30 * time.Millisecond,
		MaxElapsedTime:  2 * time.Second,
	}

	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(fmt.Sprintf("recovers on 2nd attempt after HTTP %d", status), func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var payload map[string]string
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["body"] != comment {
					t.Errorf("attempt %d unexpected body: err=%v payload=%v", n, err, payload)
				}
				if n == 1 {
					w.WriteHeader(status)
					io.WriteString(w, "temporary overload "+token)
					return
				}
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"id":"789"}`)
			})
			c.SetRetryConfig(fastRetry)

			id, err := c.PostComment(t.Context(), issue, comment)
			if err != nil || id != "789" || calls.Load() != 2 {
				t.Fatalf("id=%q err=%v calls=%d, want id=789 nil 2", id, err, calls.Load())
			}
		})
	}

	t.Run("honors bounded numeric Retry-After on HTTP 429", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				io.WriteString(w, "rate limited")
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"999"}`)
		})
		c.SetRetryConfig(jira.RetryConfig{
			MaxTries:        3,
			InitialInterval: 10 * time.Millisecond,
			MaxInterval:     20 * time.Millisecond,
			MaxElapsedTime:  3 * time.Second,
		})

		start := time.Now()
		id, err := c.PostComment(t.Context(), issue, comment)
		elapsed := time.Since(start)
		if err != nil || id != "999" || calls.Load() != 2 {
			t.Fatalf("id=%q err=%v calls=%d", id, err, calls.Load())
		}
		if elapsed < 900*time.Millisecond {
			t.Fatalf("Retry-After: 1 was not respected (elapsed=%v)", elapsed)
		}
	})

	assertJiraRetriesExhaustionAndConnectionRefusal(t, fastRetry)
}

func assertJiraRetriesExhaustionAndConnectionRefusal(t *testing.T, fastRetry jira.RetryConfig) {
	t.Helper()
	t.Run("persistent 503 stops at MaxTries without leaking secrets", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, token+" "+issue+" "+comment)
		})
		c.SetRetryConfig(fastRetry)

		id, err := c.PostComment(t.Context(), issue, comment)
		if id != "" || err == nil || calls.Load() != 3 {
			t.Fatalf("id=%q err=%v calls=%d, want 3 tries", id, err, calls.Load())
		}
		for _, secret := range []string{token, issue, c.BaseURL(), comment} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaked sensitive value %q: %v", secret, err)
			}
		}
	})

	t.Run("context cancellation during backoff stops retries immediately", func(t *testing.T) {
		var calls atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			cancel()
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		c.SetRetryConfig(jira.RetryConfig{
			MaxTries:        3,
			InitialInterval: 500 * time.Millisecond,
			MaxInterval:     1 * time.Second,
			MaxElapsedTime:  5 * time.Second,
		})

		start := time.Now()
		id, err := c.PostComment(ctx, issue, comment)
		if id != "" || !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Fatalf("id=%q err=%v calls=%d", id, err, calls.Load())
		}
		if time.Since(start) > 250*time.Millisecond {
			t.Fatalf("backoff did not abort immediately on context cancel")
		}
	})

	t.Run("pre-write connection refusal retries with backoff without leaking secrets", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := srv.URL
		srv.Close()

		t.Setenv("VRN_JIRA_URL", closedURL)
		t.Setenv("VRN_JIRA_TOKEN", token)
		c, err := jira.FromEnv()
		if err != nil {
			t.Fatal(err)
		}
		c.SetRetryConfig(jira.RetryConfig{
			MaxTries:        3,
			InitialInterval: 30 * time.Millisecond,
			MaxInterval:     60 * time.Millisecond,
			MaxElapsedTime:  2 * time.Second,
		})

		start := time.Now()
		id, err := c.PostComment(t.Context(), issue, comment)
		elapsed := time.Since(start)
		if id != "" || err == nil {
			t.Fatalf("expected error on closed server, got id=%q err=%v", id, err)
		}
		if elapsed < 25*time.Millisecond {
			t.Fatalf("expected pre-write backoff retry delay, elapsed=%v", elapsed)
		}
		for _, secret := range []string{token, issue, closedURL, comment} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("pre-write error leaked sensitive value: %v", err)
			}
		}
	})
}

func TestContextCancellation(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("cancelled request sent") })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if id, err := c.PostComment(ctx, issue, comment); id != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("id=%q, err=%v", id, err)
	}
}

func TestResponseLostAfterRead(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	c.SetRetryConfig(jira.RetryConfig{
		MaxTries:        3,
		InitialInterval: 200 * time.Millisecond,
		MaxInterval:     500 * time.Millisecond,
		MaxElapsedTime:  2 * time.Second,
	})
	start := time.Now()
	id, err := c.PostComment(t.Context(), issue, comment)
	if id != "" || err == nil || calls.Load() != 1 {
		t.Fatalf("id=%q, err=%v, calls=%d", id, err, calls.Load())
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("post-write loss should fail immediately without backoff sleep")
	}
	for _, s := range []string{token, issue, c.BaseURL(), comment} {
		if strings.Contains(err.Error(), s) {
			t.Error("request information in error")
		}
	}
}

func TestPostIDWithNoPrecisionLoss(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":9007199254740993}`)
	})
	if id, err := c.PostComment(t.Context(), issue, comment); err != nil || id != "9007199254740993" {
		t.Fatalf("id=%q, err=%v", id, err)
	}
}

func TestJiraRuntimeProfileSetsTimeoutAndRetryBudget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configDir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := []byte("integrations:\n  jira_timeout: 1s\n  jira_retry_budget: 2s\n")
	if err := os.WriteFile(filepath.Join(configDir, "runtime.yaml"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("request timeout finishes before a late response", func(t *testing.T) {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"id":"123"}`)
			}
		})
		start := time.Now()
		if _, err := c.PostComment(t.Context(), issue, comment); err == nil || time.Since(start) >= 2*time.Second {
			t.Fatalf("expected a 1s request deadline, got %v after %v", err, time.Since(start))
		}
	})
	t.Run("retry-after outside the budget is not attempted", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		if _, err := c.PostComment(t.Context(), issue, comment); err == nil || calls.Load() != 1 {
			t.Fatalf("expected only the first Jira attempt, got %v in %d calls", err, calls.Load())
		}
	})
}
