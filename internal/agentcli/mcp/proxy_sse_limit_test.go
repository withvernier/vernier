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

func buildLargeJSONRPCResult(t *testing.T, id int, targetBytes int) string {
	t.Helper()
	prefix := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"`, id)
	suffix := `"}]}}`
	padLen := targetBytes - len(prefix) - len(suffix)
	if padLen < 1 {
		t.Fatalf("targetBytes %d too small", targetBytes)
	}
	payload := prefix + strings.Repeat("x", padLen) + suffix
	if !json.Valid([]byte(payload)) {
		t.Fatal("generated JSON-RPC payload is invalid")
	}
	return payload
}

func TestProxySSEResponseAboveDefaultScannerLimit(t *testing.T) {
	const (
		size80KiB  = 80 << 10
		size256KiB = 256 << 10
	)
	respJSON80 := buildLargeJSONRPCResult(t, 1, size80KiB)
	respSSE80 := buildLargeJSONRPCResult(t, 2, size80KiB)
	respSSE256 := buildLargeJSONRPCResult(t, 3, size256KiB)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)

		switch req.Method {
		case "json_80k":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, respJSON80)
		case "sse_80k":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", respSSE80)
		case "sse_progress_and_256k":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", respSSE256)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"json_80k"}`,
		`{"jsonrpc":"2.0","id":2,"method":"sse_80k"}`,
		`{"jsonrpc":"2.0","id":3,"method":"sse_progress_and_256k"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: srv.Client(),
		ErrOut:     &stderr,
	})
	if err := proxy.Run(t.Context(), strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("proxy.Run: %v (stderr=%q)", err, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 stdout lines (json 80k, sse 80k, progress notification, sse 256k), got %d (stderr=%q)", len(lines), stderr.String())
	}
	if lines[0] != respJSON80 {
		t.Fatalf("line 0 len=%d, want %d", len(lines[0]), len(respJSON80))
	}
	if lines[1] != respSSE80 {
		t.Fatalf("line 1 len=%d, want %d (stderr=%q)", len(lines[1]), len(respSSE80), stderr.String())
	}
	if !strings.Contains(lines[2], `"notifications/progress"`) {
		t.Fatalf("line 2 = %q, want progress notification", lines[2])
	}
	if lines[3] != respSSE256 {
		t.Fatalf("line 3 len=%d, want %d (stderr=%q)", len(lines[3]), len(respSSE256), stderr.String())
	}
}

func TestProxySSEEventExceedingMaxResponseBytesReturnsError(t *testing.T) {
	const oversizedBytes = (16 << 20) + 1024
	oversizedPayload := buildLargeJSONRPCResult(t, 10, oversizedBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)

		switch req.Method {
		case "sse_oversized":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", oversizedPayload)
		case "ping":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":11,"result":{"ok":true}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":10,"method":"sse_oversized"}`,
		`{"jsonrpc":"2.0","id":11,"method":"ping"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: srv.Client(),
		ErrOut:     &stderr,
	})
	if err := proxy.Run(t.Context(), strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("proxy.Run: %v (stderr=%q)", err, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 stdout lines (oversized error + subsequent ping), got %d:\n%s", len(lines), stdout.String())
	}

	var errResp struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &errResp); err != nil {
		t.Fatalf("unmarshal line 0: %v (%s)", err, lines[0])
	}
	if string(errResp.ID) != "10" || errResp.Error == nil || errResp.Error.Code != -32603 {
		t.Fatalf("line 0 = %s, want JSON-RPC -32603 error for id 10", lines[0])
	}
	if !strings.Contains(errResp.Error.Message, "token too long") {
		t.Fatalf("error message = %q, want mention of token too long", errResp.Error.Message)
	}
	if !strings.Contains(lines[1], `"id":11`) || !strings.Contains(lines[1], `"ok":true`) {
		t.Fatalf("line 1 = %s, want healthy subsequent ping response", lines[1])
	}
}
