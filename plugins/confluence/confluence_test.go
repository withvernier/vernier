package confluence

import (
	"bufio"
	"context"
	"encoding/json"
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
	if m.ID != "vrn-plugin-confluence" {
		t.Fatalf("manifest.ID = %q, want vrn-plugin-confluence", m.ID)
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
		t.Fatalf("non-deterministic tool schema pin: %q vs %q (%v)", sha1, sha2, err)
	}
}

func TestStorageXHTMLToMarkdownAndParsers(t *testing.T) {
	xhtml := `<h2>Architecture</h2><p>Read <a href="https://docs.example/spec">Spec</a> with <strong>strict</strong> rules.</p><ul><li>First</li><li>Second</li></ul><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[go test ./...]]></ac:plain-text-body></ac:structured-macro><script>alert(1)</script>`
	md := StorageXHTMLToMarkdown(xhtml)
	for _, want := range []string{"## Architecture", "[Spec](https://docs.example/spec)", "**strict**", "- First", "- Second", "go test ./..."} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "alert(1)") || strings.Contains(md, "<script") {
		t.Fatalf("script leaked into markdown:\n%s", md)
	}

	if got := TextToStorageXHTML("a < b\nline2\n\nnext"); got != "<p>a &lt; b<br/>line2</p><p>next</p>" {
		t.Fatalf("TextToStorageXHTML = %q", got)
	}
	sk, pid, err := ParseSourceURI("confluence://ARCH/12345")
	if err != nil || sk != "ARCH" || pid != "12345" {
		t.Fatalf("ParseSourceURI = (%q,%q,%v)", sk, pid, err)
	}
	if _, _, err := ParseSourceURI("confluence://../12345"); err == nil {
		t.Fatal("ParseSourceURI must reject traversal")
	}
}

func TestPostCommentRetryUncertainAndNoRedirect(t *testing.T) {
	const secret = "pat-confluence-secret-998877"
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/confluence/rest/api/content" {
			n := attempts.Add(1)
			switch n {
			case 1:
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
			case 2:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 3:
				_, _ = w.Write([]byte(`{"id":"8001","type":"comment"}`))
			case 4:
				w.Header().Set("Location", "https://evil.example/redirect")
				w.WriteHeader(http.StatusFound)
			case 5:
				_, _ = w.Write([]byte(`{"id":"not-numeric"}`))
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{BaseURL: srv.URL + "/confluence", SpaceKeys: []string{"ARCH"}, APIToken: secret, Timeout: 5 * time.Second, RetryBudget: 4 * time.Second})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.SetRetryConfig(RetryConfig{MaxTries: 3, InitialInterval: 10 * time.Millisecond, MaxInterval: 20 * time.Millisecond, MaxElapsedTime: 4 * time.Second})

	cm, err := c.PostComment(context.Background(), "1001", "Approved")
	if err != nil || cm.ID != "8001" || attempts.Load() != 3 {
		t.Fatalf("PostComment retry = (%+v, %v, attempts=%d)", cm, err, attempts.Load())
	}
	_, err = c.PostComment(context.Background(), "1001", "Redirect test")
	if err == nil || strings.Contains(err.Error(), secret) || IsUncertain(err) {
		t.Fatalf("redirect error = %v", err)
	}
	_, err = c.PostComment(context.Background(), "1001", "Bad body")
	if !IsUncertain(err) {
		t.Fatalf("malformed 200 comment must be uncertain, got %v", err)
	}
}

func TestPostWriteDropMarksUncertainWithoutRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.ReadAll(r.Body)
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{BaseURL: srv.URL, APIToken: "pat_tok"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.SetRetryConfig(RetryConfig{MaxTries: 3, InitialInterval: 10 * time.Millisecond, MaxElapsedTime: 2 * time.Second})
	if _, err := c.PostComment(context.Background(), "1001", "Drop"); !IsUncertain(err) || hits.Load() != 1 {
		t.Fatalf("expected uncertain without retry, err=%v hits=%d", err, hits.Load())
	}
}

func TestSignalMappingAndEchoSuppression(t *testing.T) {
	res, err := MapConfluenceSignalRPC(SignalMapConfluenceParams{
		Comment:             &ConfluenceCommentSignalInput{SpaceKey: "ARCH", PageID: "1001", CommentID: "9001", Body: "<p>echo</p>"},
		PublishedCommentIDs: []string{"9001"},
	}, "/confluence")
	if err != nil || !res.Skipped || res.SkipReason != "echo" {
		t.Fatalf("echo suppression failed: %+v, err=%v", res, err)
	}
	res, err = MapConfluenceSignalRPC(SignalMapConfluenceParams{
		Page: &ConfluencePageSignalInput{SpaceKey: "ARCH", PageID: "1001", Title: "ADR-0064", Body: "<script>bad()</script><p>Safe body</p>", Version: 3, AuthorLabel: "Alice", AuthorKind: "known", UpdatedAt: "2026-12-27T11:00:00Z"},
	}, "/confluence")
	if err != nil || res.Signal == nil || res.Signal.Item != "confluence:ARCH:page:1001" || res.Signal.Path != "confluence/pages/1001" {
		t.Fatalf("page signal = (%+v, %v)", res, err)
	}
	if strings.Contains(res.Signal.Text, "bad()") || !strings.Contains(res.Signal.Text, "Safe body") {
		t.Fatalf("unsanitized signal text: %q", res.Signal.Text)
	}
}

func newMockConfluenceServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content":
			_, _ = w.Write([]byte(`{"results":[{"id":"1001","type":"page","title":"Design Doc","space":{"key":"ARCH"},"version":{"number":2,"when":"2026-12-27T10:00:00Z","by":{"displayName":"Alice"}}}],"start":0,"limit":30,"size":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content/search":
			_, _ = w.Write([]byte(`{"results":[{"id":"1001","type":"page","title":"Design Doc","space":{"key":"ARCH"},"version":{"number":2,"when":"2026-12-27T10:00:00Z","by":{"displayName":"Alice"}},"body":{"storage":{"value":"<p>Core design</p>","representation":"storage"}}}],"start":0,"limit":25,"size":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content/1001":
			_, _ = w.Write([]byte(`{"id":"1001","type":"page","title":"Design Doc","space":{"key":"ARCH"},"version":{"number":2,"when":"2026-12-27T10:00:00Z","by":{"displayName":"Alice"}},"body":{"storage":{"value":"<h1>Overview</h1><p>Core design</p>","representation":"storage"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content/1001/child/page":
			_, _ = w.Write([]byte(`{"results":[{"id":"1002","type":"page","title":"Subpage","space":{"key":"ARCH"}}],"start":0,"limit":50,"size":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content/1001/child/comment":
			_, _ = w.Write([]byte(`{"results":[{"id":"5001","type":"comment","version":{"number":1,"when":"2026-12-27T10:10:00Z","by":{"displayName":"Bob"}},"body":{"storage":{"value":"<p>Reviewer note</p>","representation":"storage"}}},{"id":"5002","type":"comment","version":{"number":1,"when":"2026-12-27T10:15:00Z","by":{"displayName":"Vernier"}},"body":{"storage":{"value":"<p>Echoed</p>","representation":"storage"}}}],"start":0,"limit":50,"size":2}`))
		case r.Method == http.MethodPost && r.URL.Path == "/wiki/rest/api/content":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["type"] == "comment" {
				_, _ = w.Write([]byte(`{"id":"5003","type":"comment"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"1003","type":"page","title":"Created Page","space":{"key":"ARCH"},"version":{"number":1}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/wiki/rest/api/content/1001":
			_, _ = w.Write([]byte(`{"id":"1001","type":"page","title":"Design Doc","space":{"key":"ARCH"},"version":{"number":3}}`))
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
			t.Fatalf("write req %v: %v", r["id"], err)
		}
		if !scanner.Scan() {
			t.Fatalf("missing resp %v: %v", r["id"], scanner.Err())
		}
		var resp rpcResp
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal resp %q: %v", scanner.Text(), err)
		}
		byID[resp.ID] = resp
	}
	_ = inW.Close()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return byID
}

func TestPluginEndToEndRPCSourcesToolsCommentAndPoll(t *testing.T) {
	const token = "pat-confluence-e2e-123"
	srv := newMockConfluenceServer(t, token)
	defer srv.Close()

	plugin, err := NewPlugin(map[string]string{"api_token": token})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	approvalDigest := strings.Repeat("c", 64)
	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": pluginapi.MethodInitialize, "params": map[string]any{
			"protocol_version": 1,
			"config":           map[string]any{"base_url": srv.URL + "/wiki", "space_keys": []string{"ARCH"}},
		}},
		{"jsonrpc": "2.0", "id": 2, "method": pluginapi.MethodToolsList, "params": map[string]any{}},
		{"jsonrpc": "2.0", "id": 3, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "confluence.search_cql", "caller_role": "agent", "arguments": map[string]any{"cql": "space = ARCH"}}},
		{"jsonrpc": "2.0", "id": 4, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "confluence.create_page", "caller_role": "agent", "arguments": map[string]any{"space_key": "ARCH", "title": "Blocked", "body": "x"}}},
		{"jsonrpc": "2.0", "id": 5, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "confluence.create_page", "caller_role": "agent", "bound_approval_digest": approvalDigest, "arguments": map[string]any{"space_key": "ARCH", "title": "Created Page", "body": "Hello"}}},
		{"jsonrpc": "2.0", "id": 6, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "confluence.update_page", "caller_role": "operator", "arguments": map[string]any{"page_id": "1001", "body": "Updated"}}},
		{"jsonrpc": "2.0", "id": 7, "method": pluginapi.MethodToolsCall, "params": map[string]any{"name": "confluence.list_children", "caller_role": "agent", "arguments": map[string]any{"page_id": "1001"}}},
		{"jsonrpc": "2.0", "id": 8, "method": pluginapi.MethodSourceList, "params": map[string]any{"prefix": "confluence://ARCH/"}},
		{"jsonrpc": "2.0", "id": 9, "method": pluginapi.MethodSourceFetch, "params": map[string]any{"uri": "confluence://ARCH/1001"}},
		{"jsonrpc": "2.0", "id": 10, "method": pluginapi.MethodCommentPublish, "params": map[string]any{"issue_key": "ARCH/1001", "body": "Reviewed"}},
		{"jsonrpc": "2.0", "id": 11, "method": MethodConfluencePollUpdates, "params": map[string]any{"space_keys": []string{"ARCH"}, "published_comment_ids": []string{"5002"}}},
		{"jsonrpc": "2.0", "id": 12, "method": pluginapi.MethodShutdown, "params": map[string]any{}},
	}

	byID := runRPCSequence(t, plugin, reqs)
	assertRPCResult(t, byID[1], "initialize")
	assertRPCResult(t, byID[2], "tools/list")
	if out := decodeResult[pluginapi.ToolCallResult](t, byID[3]); !strings.Contains(out.Content, "Design Doc") {
		t.Fatalf("search_cql = %q", out.Content)
	}
	if byID[4].Error == nil || byID[4].Error.Code != pluginapi.ErrCodeCapabilityDenied {
		t.Fatalf("agent write without approval must be denied: %+v", byID[4])
	}
	if out := decodeResult[pluginapi.ToolCallResult](t, byID[5]); !strings.Contains(out.Content, "#1003") {
		t.Fatalf("create_page = %q", out.Content)
	}
	if out := decodeResult[pluginapi.ToolCallResult](t, byID[6]); !strings.Contains(out.Content, "v3") {
		t.Fatalf("update_page = %q", out.Content)
	}
	if out := decodeResult[pluginapi.ToolCallResult](t, byID[7]); !strings.Contains(out.Content, "Subpage") {
		t.Fatalf("list_children = %q", out.Content)
	}
	srcList := decodeResult[pluginapi.SourceListResult](t, byID[8])
	if len(srcList.Items) != 1 || srcList.Items[0].URI != "confluence://ARCH/1001" {
		t.Fatalf("source/list = %+v", srcList)
	}
	srcFetch := decodeResult[pluginapi.SourceFetchResult](t, byID[9])
	if !strings.Contains(srcFetch.Content, "# Overview") || !strings.Contains(srcFetch.Content, "Reviewer note") {
		t.Fatalf("source/fetch = %q", srcFetch.Content)
	}
	if pub := decodeResult[pluginapi.CommentPublishResult](t, byID[10]); pub.CommentID != "5003" {
		t.Fatalf("comment/publish = %+v", pub)
	}
	poll := decodeResult[PollUpdatesResult](t, byID[11])
	if len(poll.Signals) != 2 || poll.Skipped != 1 || poll.NextSince != "2026-12-27T10:15:00Z" {
		t.Fatalf("confluence/poll_updates = %+v", poll)
	}
	assertRPCResult(t, byID[12], "shutdown")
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
		t.Fatalf("decode id=%d: %v", r.ID, err)
	}
	return out
}
