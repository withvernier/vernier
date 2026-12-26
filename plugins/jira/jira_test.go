package jira_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
	jira "vernier/plugins/jira"
)

const (
	testToken   = "synthetic-pat-token-xyz"
	testIssue   = "TEST_2-42"
	testComment = "  Принято \"как есть\"\nПроверить <&> \\ отдельно.  "
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *jira.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := jira.NewClient(jira.ClientConfig{
		BaseURL:  srv.URL,
		APIToken: testToken,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestManifestAndModuleIsolation(t *testing.T) {
	diskBytes, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	mDisk, err := pluginapi.ParseManifest(diskBytes)
	if err != nil {
		t.Fatalf("ParseManifest(disk): %v", err)
	}
	mEmbed, err := jira.LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if mDisk.ID != "vrn-plugin-jira" || mEmbed.ID != mDisk.ID || mDisk.Version != "1.0.0" {
		t.Fatalf("unexpected manifest identity: disk=%+v embed=%+v", mDisk, mEmbed)
	}
	if keys := mDisk.SecretKeys(); len(keys) != 1 || keys[0] != "api_token" {
		t.Fatalf("SecretKeys = %v, want [api_token]", keys)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(
		map[string]any{"base_url": "https://jira.example.invalid", "api_token": testToken}, nil,
	); !errors.Is(err, pluginapi.ErrInvalidConfig) {
		t.Fatalf("plaintext secret in config must be rejected, got %v", err)
	}
	if err := mDisk.ConfigSchema.ValidateConfig(
		map[string]any{"base_url": "https://jira.example.invalid"},
		map[string]string{"api_token": testToken},
	); err != nil {
		t.Fatalf("valid config+secrets rejected: %v", err)
	}

	// Guard: standalone plugin module must never import vernier/internal/*.
	fset := token.NewFileSet()
	for _, dir := range []string{".", filepath.Join("cmd", "vrn-plugin-jira")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(p, "vernier/internal/") {
					t.Fatalf("%s imports forbidden internal package %q", entry.Name(), p)
				}
			}
		}
	}
}

func TestClientConfiguration(t *testing.T) {
	badCases := []struct{ base, secret string }{
		{"", testToken}, {"https://example.invalid", ""}, {"https://example.invalid", testToken + "\r\nX-Test: bad"},
		{"http://example.invalid", testToken}, {"http://127.0.0.1.example.invalid", testToken},
		{"http://127.0.0.1@other.invalid", testToken}, {"https://user:" + testToken + "@example.invalid", testToken},
		{"https://example.invalid/../new", testToken}, {"https://example.invalid/jira/./new", testToken},
		{"https://example.invalid/api?token=" + testToken, testToken}, {"https://example.invalid#secret", testToken},
		{"https://example.invalid/jira%2fother", testToken}, {"https://example.invalid/jira//other", testToken},
		{"https://:443", testToken}, {"file:///test", testToken},
	}
	for _, tc := range badCases {
		c, err := jira.NewClient(jira.ClientConfig{BaseURL: tc.base, APIToken: tc.secret})
		if err == nil || c != nil {
			t.Errorf("configuration accepted: base=%q", tc.base)
		}
		if err != nil && strings.Contains(err.Error(), testToken) {
			t.Error("configuration error leaks secret")
		}
	}
	c, err := jira.NewClient(jira.ClientConfig{BaseURL: "https://example.invalid/jira/", APIToken: testToken})
	if err != nil || c == nil || c.BaseURL() != "https://example.invalid/jira" || c.BasePath() != "/jira" {
		t.Fatalf("valid URL rejected: c=%v err=%v", c, err)
	}
}

func TestPostOneExactCommentAndBigIntID(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/jira/rest/api/2/issue/TEST_2-42/comment" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
			t.Error("missing or unexpected headers")
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 1 || payload["body"] != testComment {
			t.Errorf("unexpected comment payload: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		if n == 1 {
			fmt.Fprint(w, `{"id":"456","other":true}`)
		} else {
			fmt.Fprint(w, `{"id":9007199254740993}`)
		}
	}))
	defer srv.Close()

	c, err := jira.NewClient(jira.ClientConfig{BaseURL: srv.URL + "/jira/", APIToken: testToken})
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != srv.URL+"/jira" || calls.Load() != 0 {
		t.Fatal("unexpected base URL or eager network request")
	}
	if id, err := c.PostComment(t.Context(), testIssue, testComment); err != nil || id != "456" || calls.Load() != 1 {
		t.Fatalf("id=%q err=%v calls=%d", id, err, calls.Load())
	}
	if id, err := c.PostComment(t.Context(), testIssue, testComment); err != nil || id != "9007199254740993" || calls.Load() != 2 {
		t.Fatalf("big int id=%q err=%v calls=%d", id, err, calls.Load())
	}
}

func TestValidateBeforeSending(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("request sent for invalid data") })
	badKeys := []string{
		"", "FOO", "AB-0", "AB-03", "bad-12", "AA-1\n", "AB-1#x", "AA-1/?test",
		"AA-1%2F", "A-1", "AA-1/../convert", " AA-1", "12-3", "123", "AB-1?query",
		"ТЕСТ-1", strings.Repeat("X", 127) + "-1",
	}
	for _, key := range badKeys {
		if jira.ValidIssue(key) {
			t.Errorf("unexpected valid issue %q", key)
		}
		if id, err := c.PostComment(t.Context(), key, testComment); id != "" || err == nil || jira.IsUncertain(err) {
			t.Errorf("unexpected result for %q: id=%q err=%v", key, id, err)
		}
	}
	for _, body := range []string{"", " \n\t", "abc\x00", "\xff", strings.Repeat("ю", 8193)} {
		if id, err := c.PostComment(t.Context(), testIssue, body); id != "" || err == nil {
			t.Error("unexpected success for invalid body")
		}
	}
	if err := jira.ValidateComment("AA-1", strings.Repeat("ю", 8192)); err != nil {
		t.Fatalf("16 KiB UTF-8 comment should be valid: %v", err)
	}
}

func TestFailureNeverFollowsRedirectOrRetries(t *testing.T) {
	cases := []struct {
		code      int
		body      string
		uncertain bool
	}{
		{307, "redirect", false}, {302, "redirect", false}, {400, "bad request", false},
		{401, "no auth", false}, {403, "denied", false}, {404, "missing", false},
		{500, "failed", false}, {200, `{"id":"456"}`, false},
		{201, "", true}, {201, `{"id":"invalid"}`, true}, {201, `{"id":"0"}`, true},
		{201, `{"id":null}`, true}, {201, `{"id":"123"}{}`, true},
		{201, `{"id":"123"}` + strings.Repeat(" ", 128<<10), true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("HTTP_%d_%t", tc.code, tc.uncertain), func(t *testing.T) {
			var calls atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.code >= 300 && tc.code < 400 {
					w.Header().Set("Location", "/moved")
				}
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
				if tc.code >= 300 {
					_, _ = io.WriteString(w, testToken)
				}
			})
			id, err := c.PostComment(t.Context(), testIssue, testComment)
			if id != "" || err == nil || calls.Load() != 1 {
				t.Fatalf("unexpected result id=%q err=%v calls=%d", id, err, calls.Load())
			}
			if jira.IsUncertain(err) != tc.uncertain {
				t.Fatalf("IsUncertain=%v, want %v (err=%v)", jira.IsUncertain(err), tc.uncertain, err)
			}
			for _, sensitive := range []string{testToken, testIssue, c.BaseURL()} {
				if strings.Contains(err.Error(), sensitive) {
					t.Errorf("error leaked sensitive data: %v", err)
				}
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
		t.Run(fmt.Sprintf("recover_after_%d", status), func(t *testing.T) {
			var calls atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(status)
					_, _ = io.WriteString(w, "overload "+testToken)
					return
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprint(w, `{"id":"789"}`)
			})
			c.SetRetryConfig(fastRetry)
			id, err := c.PostComment(t.Context(), testIssue, testComment)
			if err != nil || id != "789" || calls.Load() != 2 {
				t.Fatalf("id=%q err=%v calls=%d", id, err, calls.Load())
			}
		})
	}

	t.Run("honors_retry_after_on_429", func(t *testing.T) {
		var calls atomic.Int32
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, `{"id":"999"}`)
		})
		c.SetRetryConfig(jira.RetryConfig{
			MaxTries:        3,
			InitialInterval: 10 * time.Millisecond,
			MaxInterval:     20 * time.Millisecond,
			MaxElapsedTime:  3 * time.Second,
		})
		start := time.Now()
		id, err := c.PostComment(t.Context(), testIssue, testComment)
		if err != nil || id != "999" || calls.Load() != 2 || time.Since(start) < 900*time.Millisecond {
			t.Fatalf("id=%q err=%v calls=%d elapsed=%v", id, err, calls.Load(), time.Since(start))
		}
	})

	t.Run("exhausted_503_and_prewrite_refusal_not_uncertain", func(t *testing.T) {
		var calls atomic.Int32
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, testToken+" "+testIssue)
		})
		c.SetRetryConfig(fastRetry)
		_, err := c.PostComment(t.Context(), testIssue, testComment)
		if err == nil || calls.Load() != 3 || jira.IsUncertain(err) {
			t.Fatalf("err=%v calls=%d uncertain=%v", err, calls.Load(), jira.IsUncertain(err))
		}

		closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := closedSrv.URL
		closedSrv.Close()
		closedClient, err := jira.NewClient(jira.ClientConfig{BaseURL: closedURL, APIToken: testToken})
		if err != nil {
			t.Fatal(err)
		}
		closedClient.SetRetryConfig(jira.RetryConfig{
			MaxTries:        3,
			InitialInterval: 25 * time.Millisecond,
			MaxInterval:     50 * time.Millisecond,
			MaxElapsedTime:  2 * time.Second,
		})
		start := time.Now()
		_, err = closedClient.PostComment(t.Context(), testIssue, testComment)
		if err == nil || jira.IsUncertain(err) || time.Since(start) < 20*time.Millisecond {
			t.Fatalf("pre-write refusal: err=%v uncertain=%v elapsed=%v", err, jira.IsUncertain(err), time.Since(start))
		}
		for _, s := range []string{testToken, testIssue, closedURL, testComment} {
			if strings.Contains(err.Error(), s) {
				t.Errorf("pre-write error leaked %q: %v", s, err)
			}
		}
	})
	t.Run("context_cancel_during_backoff_stops_immediately", func(t *testing.T) {
		var calls atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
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
		if id, err := c.PostComment(ctx, testIssue, testComment); id != "" || !errors.Is(err, context.Canceled) || calls.Load() != 1 || time.Since(start) > 250*time.Millisecond {
			t.Fatalf("cancel during backoff: id=%q err=%v calls=%d elapsed=%v", id, err, calls.Load(), time.Since(start))
		}
	})
}

func TestPostWriteDropIsUncertainAndNeverRetried(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	})
	c.SetRetryConfig(jira.RetryConfig{
		MaxTries:        3,
		InitialInterval: 200 * time.Millisecond,
		MaxInterval:     500 * time.Millisecond,
		MaxElapsedTime:  2 * time.Second,
	})

	start := time.Now()
	id, err := c.PostComment(t.Context(), testIssue, testComment)
	if id != "" || err == nil || calls.Load() != 1 {
		t.Fatalf("id=%q err=%v calls=%d", id, err, calls.Load())
	}
	if !jira.IsUncertain(err) {
		t.Fatalf("expected uncertain error on post-write drop, got %v", err)
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("post-write drop should not sleep in backoff (elapsed=%v)", time.Since(start))
	}
	rpcErr := jira.ToRPCError(err)
	var data map[string]any
	if err := json.Unmarshal(rpcErr.Data, &data); err != nil || data["uncertain"] != true {
		t.Fatalf("unexpected RPC error data: %s (%v)", string(rpcErr.Data), err)
	}
	for _, s := range []string{testToken, testIssue, c.BaseURL(), testComment} {
		if strings.Contains(err.Error(), s) || strings.Contains(rpcErr.Message, s) {
			t.Errorf("post-write error leaked sensitive value")
		}
	}
}

func TestSignalV1MappingWithdrawAndAntiEcho(t *testing.T) {
	longBody := "<p>h2. Heading</p><!-- hidden --><script>alert(1)</script>" +
		"{code:go}a < b{code} [Docs|https://example.invalid/doc] &lt;b&gt;bold&lt;/b&gt; " +
		strings.Repeat("ж", 4500)

	sig, err := jira.MapJiraCommentToSignalV1(jira.JiraCommentInput{
		IssueKey:     testIssue,
		IssueSummary: "<b>Fix</b> " + strings.Repeat("S", 250),
		CommentID:    "12345",
		Body:         longBody,
		AuthorLabel:  "<i>Alice</i>",
		AuthorKind:   "human",
		UpdatedAt:    "2026-12-26T10:00:00Z",
		BasePath:     "/jira",
	})
	if err != nil {
		t.Fatalf("MapJiraCommentToSignalV1: %v", err)
	}
	if sig.Schema != jira.SignalV1Schema || sig.Op != jira.SignalV1Observe {
		t.Fatalf("unexpected schema/op: %+v", sig)
	}
	if sig.Item != "jira:TEST_2-42:comment:12345" || sig.Thread != "jira:TEST_2-42" {
		t.Fatalf("unexpected item/thread: %+v", sig)
	}
	if sig.Path != "jira/browse/TEST_2-42" || strings.ContainsAny(sig.Path, "?#") {
		t.Fatalf("unexpected relative path: %q", sig.Path)
	}
	if sig.Author.Label != "Alice" || sig.Author.Kind != "human" {
		t.Fatalf("unexpected author: %+v", sig.Author)
	}
	if utf8.RuneCountInString(sig.Title) > 180 || utf8.RuneCountInString(sig.Text) > 4000 {
		t.Fatalf("clamping failed: title=%d text=%d", utf8.RuneCountInString(sig.Title), utf8.RuneCountInString(sig.Text))
	}
	if !strings.Contains(sig.Text, "a < b") || strings.Contains(sig.Text, "script") || strings.Contains(sig.Text, "hidden") || strings.Contains(sig.Text, "<p>") || strings.Contains(sig.Text, "<b>") {
		t.Fatalf("sanitization failed: %q", sig.Text[:min(200, len(sig.Text))])
	}
	raw, err := json.Marshal(sig)
	if err != nil || !strings.Contains(string(raw), `"replaces":""`) {
		t.Fatalf("replaces must always be serialized in JSON: %s (%v)", string(raw), err)
	}

	wd, err := jira.MapJiraWithdrawToSignalV1(jira.JiraWithdrawInput{
		IssueKey:  testIssue,
		CommentID: "12345",
		Replaces:  sig.Revision,
		UpdatedAt: "2026-12-26T10:05:00Z",
	})
	if err != nil {
		t.Fatalf("MapJiraWithdrawToSignalV1: %v", err)
	}
	if wd.Op != jira.SignalV1Withdraw || wd.Replaces != sig.Revision || wd.Revision == sig.Revision || wd.Item != sig.Item {
		t.Fatalf("unexpected withdraw signal: %+v", wd)
	}
	wdRaw, _ := json.Marshal(wd)
	if strings.Contains(string(wdRaw), `"author"`) || strings.Contains(string(wdRaw), `"text"`) {
		t.Fatalf("withdraw must omit empty author/text: %s", string(wdRaw))
	}

	if !jira.ShouldSkipEcho("12345", []string{"99", " 12345 "}) {
		t.Fatal("ShouldSkipEcho missed published comment ID")
	}
	if jira.ShouldSkipEcho("67890", []string{"12345"}) || jira.ShouldSkipEcho("", []string{""}) {
		t.Fatal("ShouldSkipEcho false positive")
	}

	sec, err := jira.ReadSecretsFromReader(strings.NewReader(`{"api_token":"tok-1"}`))
	if err != nil || sec["api_token"] != "tok-1" {
		t.Fatalf("ReadSecretsFromReader = (%v, %v)", sec, err)
	}
}

func TestServerNDJSONRoundTrip(t *testing.T) {
	var failDrop atomic.Bool
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if failDrop.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(w, `{"id":"555"}`)
	}))
	defer jiraSrv.Close()

	plugin, err := jira.NewPlugin(nil)
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- plugin.Server().Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	reader := bufio.NewReader(outR)

	call := func(line string) pluginapi.Response {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write rpc: %v", err)
		}
		frame, err := pluginapi.ReadFrame(reader, 1<<20)
		if err != nil {
			t.Fatalf("read rpc: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(frame, &resp); err != nil {
			t.Fatalf("unmarshal rpc: %v", err)
		}
		return resp
	}

	if r := call(`{"jsonrpc":"2.0","id":1,"method":"plugin/health"}`); r.Error != nil || !strings.Contains(string(r.Result), `"degraded"`) {
		t.Fatalf("pre-init health = %+v", r)
	}
	if r := call(`{"jsonrpc":"2.0","id":2,"method":"comment/publish","params":{"issue_key":"TEST_2-42","body":"hi"}}`); r.Error == nil || r.Error.Code != pluginapi.ErrCodeNotInitialized {
		t.Fatalf("pre-init publish = %+v", r)
	}

	initReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-jira","config":{"base_url":%q,"timeout_seconds":5,"retry_budget_seconds":3},"secrets":{"api_token":%q}}}`, jiraSrv.URL, testToken)
	if r := call(initReq); r.Error != nil {
		t.Fatalf("initialize error: %+v", r.Error)
	}
	if r := call(`{"jsonrpc":"2.0","id":4,"method":"plugin/health"}`); r.Error != nil || !strings.Contains(string(r.Result), `"ok"`) {
		t.Fatalf("post-init health = %+v", r)
	}

	pubResp := call(`{"jsonrpc":"2.0","id":5,"method":"comment/publish","params":{"issue_key":"TEST_2-42","body":"Approved review"}}`)
	if pubResp.Error != nil {
		t.Fatalf("comment/publish error: %+v", pubResp.Error)
	}
	var pubRes pluginapi.CommentPublishResult
	if err := json.Unmarshal(pubResp.Result, &pubRes); err != nil || pubRes.CommentID != "555" || !strings.Contains(pubRes.URL, "focusedCommentId=555") {
		t.Fatalf("unexpected publish result: %+v (%v)", pubRes, err)
	}

	// Simulate post-write drop over RPC -> must surface {"uncertain": true} without leaking token.
	failDrop.Store(true)
	dropResp := call(`{"jsonrpc":"2.0","id":6,"method":"comment/publish","params":{"issue_key":"TEST_2-42","body":"Uncertain write"}}`)
	if dropResp.Error == nil || !strings.Contains(string(dropResp.Error.Data), `"uncertain":true`) || strings.Contains(dropResp.Error.Message, testToken) {
		t.Fatalf("expected uncertain RPC error without secret leak, got %+v", dropResp.Error)
	}

	// Signal mapping + anti-echo over RPC.
	echoResp := call(`{"jsonrpc":"2.0","id":7,"method":"signal/map_jira","params":{"comment":{"issue_key":"TEST_2-42","comment_id":"555","body":"Approved review"},"published_comment_ids":["555"]}}`)
	if echoResp.Error != nil || !strings.Contains(string(echoResp.Result), `"skipped":true`) {
		t.Fatalf("expected echo skip, got %+v", echoResp)
	}
	sigResp := call(`{"jsonrpc":"2.0","id":8,"method":"signal/map_jira","params":{"comment":{"issue_key":"TEST_2-42","comment_id":"556","body":"<p>External feedback</p>","author_label":"Bob","author_kind":"human"},"published_comment_ids":["555"]}}`)
	if sigResp.Error != nil || !strings.Contains(string(sigResp.Result), `"schema":"signal.v1"`) || !strings.Contains(string(sigResp.Result), `"External feedback"`) {
		t.Fatalf("unexpected signal/map_jira resp: %+v", sigResp)
	}

	if r := call(`{"jsonrpc":"2.0","id":9,"method":"plugin/shutdown"}`); r.Error != nil || !strings.Contains(string(r.Result), `"ok":true`) {
		t.Fatalf("shutdown resp = %+v", r)
	}
	_ = inW.Close()
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after shutdown")
	}
}

func TestServerNDJSONInitializeFromFDSecrets(t *testing.T) {
	plugin, err := jira.NewPlugin(map[string]string{"api_token": testToken})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() { serveErr <- plugin.Server().Serve(context.Background(), inR, outW); _ = outW.Close() }()
	reader := bufio.NewReader(outR)
	call := func(line string) pluginapi.Response {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write: %v", err)
		}
		frame, err := pluginapi.ReadFrame(reader, 1<<20)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(frame, &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}
	if r := call(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-jira","config":{"base_url":"https://jira.example.invalid"}}}`); r.Error != nil {
		t.Fatalf("initialize with fd secrets failed: %+v", r.Error)
	}
	if r := call(`{"jsonrpc":"2.0","id":2,"method":"plugin/health"}`); r.Error != nil || !strings.Contains(string(r.Result), `"ok"`) {
		t.Fatalf("health after fd init = %+v", r)
	}
	_ = call(`{"jsonrpc":"2.0","id":3,"method":"plugin/shutdown"}`)
	_ = inW.Close()
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}
