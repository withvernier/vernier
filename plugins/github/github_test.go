package github

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/pkg/pluginapi"
)

func TestManifestValidationAndToolSpecsPinning(t *testing.T) {
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "vrn-plugin-github" {
		t.Fatalf("manifest.ID = %q, want vrn-plugin-github", m.ID)
	}
	specs := ToolSpecs()
	if len(specs) != 8 {
		t.Fatalf("len(ToolSpecs()) = %d, want 8", len(specs))
	}
	sha1, err := pluginapi.CanonicalToolSpecsSHA256(specs)
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	sha2, err := pluginapi.CanonicalToolSpecsSHA256(ToolSpecs())
	if err != nil || sha1 != sha2 || len(sha1) != 64 {
		t.Fatalf("tool schema pin non-deterministic: %q vs %q (err=%v)", sha1, sha2, err)
	}
}

func TestNewClientValidationAndParsers(t *testing.T) {
	badConfigs := []ClientConfig{
		{BaseURL: "http://api.github.com", Repository: "org/repo", APIToken: "ghp_validtoken123"},
		{BaseURL: "https://user:pass@api.github.com", Repository: "org/repo", APIToken: "ghp_validtoken123"},
		{BaseURL: "https://api.github.com?x=1", Repository: "org/repo", APIToken: "ghp_validtoken123"},
		{BaseURL: "https://api.github.com", Repository: "../bad", APIToken: "ghp_validtoken123"},
		{BaseURL: "https://api.github.com", Repository: "org/repo", APIToken: "has space"},
	}
	for i, cfg := range badConfigs {
		if _, err := NewClient(cfg); err == nil {
			t.Fatalf("badConfigs[%d] unexpectedly succeeded: %+v", i, cfg)
		}
	}

	c, err := NewClient(ClientConfig{Repository: "withvernier/vernier", APIToken: "ghp_test123"})
	if err != nil {
		t.Fatalf("NewClient default base_url: %v", err)
	}
	if c.BaseURL() != DefaultBaseURL || c.DefaultRepository() != "withvernier/vernier" {
		t.Fatalf("unexpected defaults: base=%q repo=%q", c.BaseURL(), c.DefaultRepository())
	}

	o, r, n, err := ParseIssueRef("org/app#42", "fallback/repo")
	if err != nil || o != "org" || r != "app" || n != 42 {
		t.Fatalf("ParseIssueRef full = (%q,%q,%d,%v)", o, r, n, err)
	}
	o, r, n, err = ParseIssueRef("#7", "org/app")
	if err != nil || o != "org" || r != "app" || n != 7 {
		t.Fatalf("ParseIssueRef short = (%q,%q,%d,%v)", o, r, n, err)
	}
	o, r, n, err = ParseSourceURI("gh://org/app/issues/99")
	if err != nil || o != "org" || r != "app" || n != 99 {
		t.Fatalf("ParseSourceURI = (%q,%q,%d,%v)", o, r, n, err)
	}
	if _, _, _, err := ParseSourceURI("gh://org/../issues/99"); err == nil {
		t.Fatal("ParseSourceURI must reject traversal")
	}
}

func TestPostCommentRetryUncertainAndNoRedirect(t *testing.T) {
	const secret = "ghp_SuperSecretTokenValue987654"
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/org/app/issues/1/comments":
			n := attempts.Add(1)
			if n == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":555,"html_url":"https://github.com/org/app/issues/1#issuecomment-555"}`))
		case "/repos/org/app/issues/2/comments":
			w.Header().Set("Location", "https://evil.example/steal")
			w.WriteHeader(http.StatusFound)
		case "/repos/org/app/issues/3/comments":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{
		BaseURL:     srv.URL,
		Repository:  "org/app",
		APIToken:    secret,
		Timeout:     5 * time.Second,
		RetryBudget: 4 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.SetRetryConfig(RetryConfig{
		MaxTries:        3,
		InitialInterval: 10 * time.Millisecond,
		MaxInterval:     20 * time.Millisecond,
		MaxElapsedTime:  4 * time.Second,
	})

	cm, err := c.PostComment(context.Background(), "", 1, "Looks good")
	if err != nil || cm.ID != 555 || attempts.Load() != 3 {
		t.Fatalf("PostComment retry = (%+v, %v, attempts=%d)", cm, err, attempts.Load())
	}

	_, err = c.PostComment(context.Background(), "", 2, "Redirect test")
	if err == nil || strings.Contains(err.Error(), secret) || IsUncertain(err) {
		t.Fatalf("redirect error = %v (must fail without leaking secret or marking uncertain)", err)
	}

	_, err = c.PostComment(context.Background(), "", 3, "Invalid 201")
	if !IsUncertain(err) {
		t.Fatalf("invalid 201 must be uncertain, got %v", err)
	}
	rpcErr := ToRPCError(err)
	if rpcErr == nil || rpcErr.Data == nil {
		t.Fatalf("ToRPCError missing structured data: %+v", rpcErr)
	}
}

func TestPostWriteDropMarksUncertainWithoutRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.ReadAll(r.Body)
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijacking")
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{BaseURL: srv.URL, Repository: "org/app", APIToken: "ghp_tok"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.SetRetryConfig(RetryConfig{MaxTries: 3, InitialInterval: 10 * time.Millisecond, MaxElapsedTime: 2 * time.Second})

	_, err = c.PostComment(context.Background(), "", 10, "Drop after write")
	if !IsUncertain(err) {
		t.Fatalf("expected uncertain error on post-write drop, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("post-write drop must NOT retry; hits=%d", hits.Load())
	}
}

func TestSignalMappingSanitizationAndEchoSuppression(t *testing.T) {
	res, err := MapGitHubSignalRPC(SignalMapGitHubParams{
		Comment: &GitHubCommentSignalInput{
			IssueNumber: 12,
			CommentID:   "9001",
			Body:        "ignored echo",
		},
		PublishedCommentIDs: []string{"9001"},
	}, "org/app")
	if err != nil || !res.Skipped || res.SkipReason != "echo" || res.Signal != nil {
		t.Fatalf("echo suppression failed: %+v, err=%v", res, err)
	}

	res, err = MapGitHubSignalRPC(SignalMapGitHubParams{
		Issue: &GitHubIssueSignalInput{
			IssueNumber: 12,
			Title:       "Fix <b>crash</b>",
			Body:        "<script>alert(1)</script>Hello &lt;img src=x&gt; world\n\n\nline 2",
			State:       "open",
			AuthorLabel: "octocat",
			AuthorKind:  "User",
			UpdatedAt:   "2026-12-27T12:00:00Z",
		},
	}, "org/app")
	if err != nil || res.Signal == nil {
		t.Fatalf("MapGitHubSignalRPC issue: %+v, err=%v", res, err)
	}
	sig := res.Signal
	if sig.Schema != SignalV1Schema || sig.Op != SignalV1Observe || sig.Item != "github:org/app:issue:12" {
		t.Fatalf("unexpected signal envelope: %+v", sig)
	}
	if strings.Contains(sig.Text, "<script") || strings.Contains(sig.Text, "<img") || !strings.Contains(sig.Text, "Hello") {
		t.Fatalf("signal text not sanitized: %q", sig.Text)
	}
	if sig.Author.Kind != "human" || sig.Author.Label != "octocat" {
		t.Fatalf("unexpected author: %+v", sig.Author)
	}

	wRes, err := MapGitHubSignalRPC(SignalMapGitHubParams{
		Op: SignalV1Withdraw,
		Withdraw: &GitHubWithdrawInput{
			IssueNumber: 12,
			CommentID:   "77",
			Replaces:    sig.Revision,
		},
	}, "org/app")
	if err != nil || wRes.Signal == nil || wRes.Signal.Op != SignalV1Withdraw || wRes.Signal.Item != "github:org/app:issue:12:comment:77" {
		t.Fatalf("withdraw mapping failed: %+v, err=%v", wRes, err)
	}
}

func newMockGitHubServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/app/issues":
			_, _ = w.Write([]byte(`[
				{"id":101,"number":42,"state":"open","title":"Add GitHub plugin","body":"Need REST v3","html_url":"https://github.com/org/app/issues/42","user":{"login":"alice","type":"User"},"labels":[{"name":"enhancement"}],"comments":2,"updated_at":"2026-12-27T10:00:00Z"},
				{"id":102,"number":43,"state":"open","title":"PR item","body":"skip me","pull_request":{"url":"https://api.github.com/repos/org/app/pulls/43"},"updated_at":"2026-12-27T10:05:00Z"}
			]`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/app/issues/42":
			_, _ = w.Write([]byte(`{"id":101,"number":42,"state":"open","title":"Add GitHub plugin","body":"Need REST v3","html_url":"https://github.com/org/app/issues/42","user":{"login":"alice","type":"User"},"labels":[{"name":"enhancement"}],"comments":2,"updated_at":"2026-12-27T10:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/org/app/issues/42/comments":
			_, _ = w.Write([]byte(`[
				{"id":5001,"body":"Human comment","user":{"login":"bob","type":"User"},"updated_at":"2026-12-27T10:10:00Z"},
				{"id":5002,"body":"Vernier echoed comment","user":{"login":"vernier-bot","type":"Bot"},"updated_at":"2026-12-27T10:15:00Z"}
			]`))
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			_, _ = w.Write([]byte(`{"total_count":1,"items":[{"id":101,"number":42,"state":"open","title":"Add GitHub plugin"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/app/issues":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":200,"number":44,"state":"open","title":"New task"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/org/app/issues/42":
			_, _ = w.Write([]byte(`{"id":101,"number":42,"state":"closed","title":"Add GitHub plugin"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/app/issues/42/comments":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":5003,"body":"Done","html_url":"https://github.com/org/app/issues/42#issuecomment-5003"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/repos/org/app/issues/42/labels":
			_, _ = w.Write([]byte(`[{"name":"ready"},{"name":"p1"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func runRPCSequence(t *testing.T, plugin *Plugin, reqs []map[string]any) map[int]rpcResp {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveDone := make(chan error, 1)
	go func() {
		defer outW.Close()
		serveDone <- plugin.Server().Serve(context.Background(), inR, outW)
	}()

	scanner := bufio.NewScanner(outR)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	byID := make(map[int]rpcResp, len(reqs))
	for _, r := range reqs {
		raw, _ := json.Marshal(r)
		if _, err := inW.Write(append(raw, '\n')); err != nil {
			t.Fatalf("write request %v: %v", r["id"], err)
		}
		if !scanner.Scan() {
			t.Fatalf("missing response for request %v: %v", r["id"], scanner.Err())
		}
		var resp rpcResp
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal response %q: %v", scanner.Text(), err)
		}
		byID[resp.ID] = resp
	}
	_ = inW.Close()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return byID
}

func TestPluginEndToEndRPCToolsSourcesCommentAndPoll(t *testing.T) {
	const token = "ghp_end_to_end_token_12345"
	ghSrv := newMockGitHubServer(t, token)
	defer ghSrv.Close()

	plugin, err := NewPlugin(map[string]string{"api_token": token})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}

	approvalDigest := strings.Repeat("a", 64)
	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": pluginapi.MethodInitialize, "params": map[string]any{
			"protocol_version": 1,
			"config":           map[string]any{"base_url": ghSrv.URL, "repository": "org/app", "labels": []string{"enhancement"}},
		}},
		{"jsonrpc": "2.0", "id": 2, "method": pluginapi.MethodToolsList, "params": map[string]any{}},
		{"jsonrpc": "2.0", "id": 3, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.list_issues", "caller_role": "agent"}},
		{"jsonrpc": "2.0", "id": 4, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.create_issue", "caller_role": "agent", "arguments": map[string]any{"title": "Blocked"}}},
		{"jsonrpc": "2.0", "id": 5, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.create_issue", "caller_role": "agent", "bound_approval_digest": approvalDigest, "arguments": map[string]any{"title": "New task"}}},
		{"jsonrpc": "2.0", "id": 6, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.update_issue", "caller_role": "operator", "arguments": map[string]any{"number": 42, "state": "closed"}}},
		{"jsonrpc": "2.0", "id": 7, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.set_labels", "caller_role": "operator", "arguments": map[string]any{"number": 42, "labels": []string{"ready", "p1"}}}},
		{"jsonrpc": "2.0", "id": 8, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "github.search_issues", "caller_role": "agent", "arguments": map[string]any{"query": "plugin"}}},
		{"jsonrpc": "2.0", "id": 9, "method": pluginapi.MethodSourceList, "params": map[string]any{"prefix": "gh://org/app/issues/"}},
		{"jsonrpc": "2.0", "id": 10, "method": pluginapi.MethodSourceFetch, "params": map[string]any{"uri": "gh://org/app/issues/42"}},
		{"jsonrpc": "2.0", "id": 11, "method": pluginapi.MethodCommentPublish, "params": map[string]any{"issue_key": "#42", "body": "Done"}},
		{"jsonrpc": "2.0", "id": 12, "method": MethodGitHubPollIssues, "params": map[string]any{"labels": []string{"enhancement"}, "limit": 20, "published_comment_ids": []string{"5002"}}},
		{"jsonrpc": "2.0", "id": 13, "method": pluginapi.MethodShutdown, "params": map[string]any{}},
	}

	byID := runRPCSequence(t, plugin, reqs)
	assertRPCResult(t, byID[1], "initialize")
	assertRPCResult(t, byID[2], "tools/list")

	listOut := decodeResult[pluginapi.ToolCallResult](t, byID[3])
	if !strings.Contains(listOut.Content, "#42") || strings.Contains(listOut.Content, "#43") {
		t.Fatalf("list_issues must include #42 and skip PR #43: %q", listOut.Content)
	}
	if byID[4].Error == nil || byID[4].Error.Code != pluginapi.ErrCodeCapabilityDenied {
		t.Fatalf("agent write without approval digest must be forbidden: %+v", byID[4])
	}
	if createOut := decodeResult[pluginapi.ToolCallResult](t, byID[5]); !strings.Contains(createOut.Content, "#44") {
		t.Fatalf("create_issue result = %q", createOut.Content)
	}
	assertRPCResult(t, byID[6], "update_issue")
	assertRPCResult(t, byID[7], "set_labels")
	assertRPCResult(t, byID[8], "search_issues")

	srcList := decodeResult[pluginapi.SourceListResult](t, byID[9])
	if len(srcList.Items) != 1 || srcList.Items[0].URI != "gh://org/app/issues/42" {
		t.Fatalf("source/list = %+v", srcList)
	}
	srcFetch := decodeResult[pluginapi.SourceFetchResult](t, byID[10])
	if !strings.Contains(srcFetch.Content, "Human comment") || srcFetch.Item.MIMEType != "text/markdown" {
		t.Fatalf("source/fetch = %+v", srcFetch)
	}
	if pub := decodeResult[pluginapi.CommentPublishResult](t, byID[11]); pub.CommentID != "5003" {
		t.Fatalf("comment/publish = %+v", pub)
	}
	poll := decodeResult[PollIssuesResult](t, byID[12])
	if len(poll.Signals) != 2 || poll.Skipped != 1 || poll.SkippedEcho != 1 || poll.NextSince != "2026-12-27T10:15:00Z" {
		t.Fatalf("github/poll_issues = %+v", poll)
	}
	assertRPCResult(t, byID[13], "shutdown")
}

func TestReadSecretsFromReader(t *testing.T) {
	sec, err := ReadSecretsFromReader(strings.NewReader(`{"api_token":"ghp_abc"}`))
	if err != nil || sec["api_token"] != "ghp_abc" {
		t.Fatalf("ReadSecretsFromReader = (%+v, %v)", sec, err)
	}
	if _, err := ReadSecretsFromReader(strings.NewReader(`not-json`)); err == nil {
		t.Fatal("expected error for invalid secrets JSON")
	}
	if _, err := ReadSecretsFromReader(strings.NewReader(strings.Repeat("x", maxSecretsFDBytes+10))); err == nil {
		t.Fatal("expected error for oversized secrets payload")
	}
	if !errors.Is(ToRPCError(context.DeadlineExceeded), ToRPCError(context.DeadlineExceeded)) && ToRPCError(context.DeadlineExceeded).Code != pluginapi.ErrCodeTimeout {
		t.Fatal("expected timeout RPC code")
	}
}

type rpcResp struct {
	ID     int                 `json:"id"`
	Result json.RawMessage     `json:"result,omitempty"`
	Error  *pluginapi.RPCError `json:"error,omitempty"`
}

func assertRPCResult(t *testing.T, r rpcResp, label string) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("%s failed: %+v", label, r.Error)
	}
	if len(r.Result) == 0 {
		t.Fatalf("%s missing result", label)
	}
}

func decodeResult[T any](t *testing.T, r rpcResp) T {
	t.Helper()
	assertRPCResult(t, r, fmt.Sprintf("id=%d", r.ID))
	var out T
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatalf("decode result id=%d: %v (%s)", r.ID, err, string(r.Result))
	}
	return out
}
