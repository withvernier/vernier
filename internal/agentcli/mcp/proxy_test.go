package mcp_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/agentcli/mcp"
)

func TestProxyRoundTripTLSProjectPrefixAuthAndSSE(t *testing.T) {
	var seenPaths, seenAuth, seenProto, seenAccept, seenSessions []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		seenPaths = append(seenPaths, r.URL.Path)
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		seenProto = append(seenProto, r.Header.Get("MCP-Protocol-Version"))
		seenAccept = append(seenAccept, r.Header.Get("Accept"))
		seenSessions = append(seenSessions, r.Header.Get("Mcp-Session-Id"))

		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)

		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-abc")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"%s"}}`, req.ID, mcp.ProtocolVersion)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[\"sdd_get_spec\"]}}\n\n", req.ID)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:   srv.URL + "/p/proj-1/mcp",
		HTTPClient: srv.Client(),
		ApplyHeaders: func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer vrn_agt_mcp_secret")
			req.Header.Set("Origin", srv.URL)
		},
		ErrOut: &stderr,
	})
	if err := proxy.Run(t.Context(), strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("proxy.Run: %v (stderr=%s)", err, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 stdout JSON-RPC lines (notification produces none), got %d:\n%s", len(lines), stdout.String())
	}
	if !strings.Contains(lines[0], `"id":1`) || !strings.Contains(lines[0], `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("unexpected initialize response: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"id":2`) || !strings.Contains(lines[1], `"sdd_get_spec"`) {
		t.Fatalf("unexpected tools/list SSE response: %s", lines[1])
	}

	if len(seenPaths) != 3 {
		t.Fatalf("expected 3 HTTP calls, got %d", len(seenPaths))
	}
	for i := range seenPaths {
		if seenPaths[i] != "/p/proj-1/mcp" {
			t.Fatalf("path[%d] = %q, want /p/proj-1/mcp", i, seenPaths[i])
		}
		if seenAuth[i] != "Bearer vrn_agt_mcp_secret" {
			t.Fatalf("auth[%d] = %q", i, seenAuth[i])
		}
		if seenProto[i] != mcp.ProtocolVersion {
			t.Fatalf("proto[%d] = %q", i, seenProto[i])
		}
		if seenAccept[i] != "application/json, text/event-stream" {
			t.Fatalf("accept[%d] = %q", i, seenAccept[i])
		}
	}
	if seenSessions[0] != "" || seenSessions[1] != "sess-abc" || seenSessions[2] != "sess-abc" {
		t.Fatalf("unexpected session propagation: %#v", seenSessions)
	}
}

func TestProxyHandles204And401And403AndInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "notifications/ping":
			w.WriteHeader(http.StatusNoContent)
		case "unauth":
			w.WriteHeader(http.StatusUnauthorized)
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "ping":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":9,"result":{}}`))
		}
	}))
	t.Cleanup(srv.Close)

	input := strings.Join([]string{
		`not-valid-json`,
		`{"jsonrpc":"2.0","method":"notifications/ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"unauth"}`,
		`{"jsonrpc":"2.0","id":"req-8","method":"forbidden"}`,
		`{"jsonrpc":"2.0","id":9,"method":"ping"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: srv.Client(),
		ErrOut:     &stderr,
	})
	if err := proxy.Run(t.Context(), strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("proxy.Run: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 stdout lines (parse error, 401, 403, ping; 204 omitted), got %d:\n%s", len(lines), stdout.String())
	}

	type rpcErrResp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	var r0, r1, r2 rpcErrResp
	_ = json.Unmarshal([]byte(lines[0]), &r0)
	_ = json.Unmarshal([]byte(lines[1]), &r1)
	_ = json.Unmarshal([]byte(lines[2]), &r2)

	if r0.Error == nil || r0.Error.Code != -32700 {
		t.Fatalf("line 0 = %s, want parse error -32700", lines[0])
	}
	if r1.Error == nil || r1.Error.Code != -32001 || string(r1.ID) != "7" || !strings.Contains(r1.Error.Message, "401") {
		t.Fatalf("line 1 = %s, want 401 JSON-RPC error for id 7", lines[1])
	}
	if r2.Error == nil || r2.Error.Code != -32003 || string(r2.ID) != `"req-8"` {
		t.Fatalf("line 2 = %s, want 403 JSON-RPC error for id req-8", lines[2])
	}
	if !strings.Contains(lines[3], `"id":9`) {
		t.Fatalf("line 3 = %s, want ping success", lines[3])
	}
}

func TestProxySSEReadErrorBeforeResponseWritesJSONRPCError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)

		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("ResponseWriter does not implement http.Hijacker")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		defer conn.Close()

		writeChunk := func(s string) {
			_, _ = fmt.Fprintf(rw, "%x\r\n%s\r\n", len(s), s)
		}
		_, _ = io.WriteString(rw, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
		switch req.Method {
		case "drop_before_response":
			writeChunk("event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
			_ = rw.Flush()
			// Close without terminating chunked stream -> forces io.ErrUnexpectedEOF in sse.Read.
		case "drop_after_response":
			writeChunk(fmt.Sprintf("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"done\":true}}\n\n", req.ID))
			_ = rw.Flush()
		case "notify_drop":
			_ = rw.Flush()
		}
	}))
	t.Cleanup(srv.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":42,"method":"drop_before_response"}`,
		`{"jsonrpc":"2.0","id":43,"method":"drop_after_response"}`,
		`{"jsonrpc":"2.0","method":"notify_drop"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: srv.Client(),
		ErrOut:     &stderr,
	})
	if err := proxy.Run(t.Context(), strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("proxy.Run: %v (stderr=%s)", err, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 stdout lines (progress notification, -32603 for id 42, response for id 43; no error for id 43 or notification), got %d:\n%s", len(lines), stdout.String())
	}
	if !strings.Contains(lines[0], `"notifications/progress"`) {
		t.Fatalf("line 0 = %s, want progress notification", lines[0])
	}
	var errResp struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &errResp); err != nil {
		t.Fatalf("unmarshal line 1: %v (%s)", err, lines[1])
	}
	if string(errResp.ID) != "42" || errResp.Error == nil || errResp.Error.Code != -32603 {
		t.Fatalf("line 1 = %s, want JSON-RPC -32603 error for id 42", lines[1])
	}
	if !strings.Contains(lines[2], `"id":43`) || !strings.Contains(lines[2], `"done":true`) {
		t.Fatalf("line 2 = %s, want response for id 43", lines[2])
	}
}
