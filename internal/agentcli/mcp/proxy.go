// Package mcp implements the local stdio-to-HTTP JSON-RPC 2.0 proxy for `vrn mcp`.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tmaxmax/go-sse"
)

const (
	// ProtocolVersion is the MCP Streamable HTTP protocol version header sent by `vrn mcp`.
	ProtocolVersion = "2025-03-26"

	headerProtocolVersion = "MCP-Protocol-Version"
	headerSessionID       = "Mcp-Session-Id"
	acceptHeader          = "application/json, text/event-stream"

	defaultMaxLineBytes = 4 << 20
	maxResponseBytes    = 16 << 20
)

// Config configures the stdio-to-HTTP MCP proxy transport.
type Config struct {
	Endpoint     string
	HTTPClient   *http.Client
	ApplyHeaders func(*http.Request)
	UnwrapError  func(error) error
	ErrOut       io.Writer
	MaxLineBytes int
}

// Proxy forwards newline-delimited JSON-RPC 2.0 messages between stdin/stdout
// and a local or remote vrn-desk POST <BaseURL>/mcp endpoint.
type Proxy struct {
	Endpoint     string
	HTTPClient   *http.Client
	ApplyHeaders func(*http.Request)
	UnwrapError  func(error) error
	ErrOut       io.Writer
	SessionID    string
	MaxLineBytes int
}

// NewProxy constructs a stdio MCP proxy from cfg.
func NewProxy(cfg Config) *Proxy {
	maxLine := cfg.MaxLineBytes
	if maxLine <= 0 {
		maxLine = defaultMaxLineBytes
	}
	return &Proxy{
		Endpoint:     strings.TrimSpace(cfg.Endpoint),
		HTTPClient:   cfg.HTTPClient,
		ApplyHeaders: cfg.ApplyHeaders,
		UnwrapError:  cfg.UnwrapError,
		ErrOut:       cfg.ErrOut,
		MaxLineBytes: maxLine,
	}
}

// Run reads JSON-RPC 2.0 messages line-by-line from in, forwards each message to
// POST Endpoint, and writes JSON-RPC responses line-by-line to out.
func (p *Proxy) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("mcp proxy requires non-nil stdin and stdout")
	}
	if p.Endpoint == "" {
		return errors.New("mcp proxy requires non-empty endpoint URL")
	}
	if p.HTTPClient == nil {
		p.HTTPClient = &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				IdleConnTimeout:       45 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
			},
		}
	}

	limit := p.MaxLineBytes
	if limit <= 0 {
		limit = defaultMaxLineBytes
	}
	reader := bufio.NewReaderSize(in, 64<<10)
	for {
		if ctx.Err() != nil {
			return nil
		}
		line, eof, err := readLineBounded(reader, limit)
		if err != nil {
			p.logf("mcp: read error: %v", err)
			if writeErr := writeJSONRPCError(out, nil, -32700, fmt.Sprintf("Parse error: %v", err)); writeErr != nil {
				return writeErr
			}
			if eof {
				return nil
			}
			continue
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if err := p.handleMessage(ctx, trimmed, out); err != nil {
				return err
			}
		}
		if eof {
			return nil
		}
	}
}

func readLineBounded(r *bufio.Reader, limit int) ([]byte, bool, error) {
	var buf bytes.Buffer
	for {
		chunk, err := r.ReadSlice('\n')
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > limit {
				// Drain remainder of oversized line so the stream stays synchronized.
				for errors.Is(err, bufio.ErrBufferFull) {
					_, err = r.ReadSlice('\n')
				}
				return nil, errors.Is(err, io.EOF), fmt.Errorf("message exceeds %d bytes", limit)
			}
			buf.Write(chunk)
		}
		if err == nil {
			return buf.Bytes(), false, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return buf.Bytes(), true, nil
		}
		return nil, true, err
	}
}

func (p *Proxy) handleMessage(ctx context.Context, raw []byte, out io.Writer) error {
	if !json.Valid(raw) {
		return writeJSONRPCError(out, nil, -32700, "Parse error: invalid JSON")
	}
	reqID, hasID := extractJSONRPCID(raw)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Endpoint, bytes.NewReader(raw))
	if err != nil {
		if hasID {
			return writeJSONRPCError(out, reqID, -32603, fmt.Sprintf("Internal error: %v", err))
		}
		p.logf("mcp: build request failed: %v", err)
		return nil
	}
	if p.ApplyHeaders != nil {
		p.ApplyHeaders(req)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", acceptHeader)
	req.Header.Set(headerProtocolVersion, ProtocolVersion)
	if p.SessionID != "" {
		req.Header.Set(headerSessionID, p.SessionID)
	}

	res, err := p.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if p.UnwrapError != nil {
			err = p.UnwrapError(err)
		}
		if hasID {
			return writeJSONRPCError(out, reqID, -32603, fmt.Sprintf("Upstream MCP request failed: %v", err))
		}
		p.logf("mcp: upstream request failed: %v", err)
		return nil
	}
	defer res.Body.Close()

	if sid := strings.TrimSpace(res.Header.Get(headerSessionID)); sid != "" {
		p.SessionID = sid
	}
	return p.writeHTTPResponse(ctx, res, reqID, hasID, out)
}

func (p *Proxy) writeHTTPResponse(ctx context.Context, res *http.Response, reqID json.RawMessage, hasID bool, out io.Writer) error {
	switch res.StatusCode {
	case http.StatusAccepted, http.StatusNoContent:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil
	case http.StatusUnauthorized:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		if hasID {
			return writeJSONRPCError(out, reqID, -32001, "Authentication required (HTTP 401): run `vrn login` or set VRN_TOKEN")
		}
		p.logf("mcp: authentication required (HTTP 401)")
		return nil
	case http.StatusForbidden:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		if hasID {
			return writeJSONRPCError(out, reqID, -32003, "Access forbidden (HTTP 403): check token scopes or server policy")
		}
		p.logf("mcp: access forbidden (HTTP 403)")
		return nil
	}

	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))

	if res.StatusCode == http.StatusOK && media == "text/event-stream" {
		return p.forwardSSEResponse(ctx, res.Body, reqID, hasID, out)
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		if hasID {
			return writeJSONRPCError(out, reqID, -32603, fmt.Sprintf("Failed to read MCP response: %v", err))
		}
		p.logf("mcp: read response failed: %v", err)
		return nil
	}
	if len(body) > maxResponseBytes {
		if hasID {
			return writeJSONRPCError(out, reqID, -32603, "MCP response exceeded size limit")
		}
		return nil
	}
	trimmed := bytes.TrimSpace(body)

	if res.StatusCode != http.StatusOK {
		if hasID && isJSONRPCErrorPayload(trimmed) {
			return writeCompactJSONLine(out, trimmed)
		}
		if hasID {
			detail := strings.TrimSpace(string(trimmed))
			if len(detail) > 256 {
				detail = detail[:256] + "..."
			}
			msg := fmt.Sprintf("MCP server returned HTTP %d", res.StatusCode)
			if detail != "" {
				msg += ": " + detail
			}
			return writeJSONRPCError(out, reqID, -32000, msg)
		}
		p.logf("mcp: server returned HTTP %d", res.StatusCode)
		return nil
	}

	if len(trimmed) == 0 {
		return nil
	}
	return writeCompactJSONLine(out, trimmed)
}

func (p *Proxy) forwardSSEResponse(ctx context.Context, body io.Reader, reqID json.RawMessage, hasID bool, out io.Writer) error {
	responded := false
	for ev, err := range sse.Read(body, &sse.ReadConfig{MaxEventSize: maxResponseBytes}) {
		if err != nil {
			p.logf("mcp: sse stream error: %v", err)
			if ctx.Err() != nil {
				return nil
			}
			if hasID && !responded {
				if p.UnwrapError != nil {
					err = p.UnwrapError(err)
				}
				return writeJSONRPCError(out, reqID, -32603, fmt.Sprintf("MCP SSE stream interrupted: %v", err))
			}
			return nil
		}
		data := bytes.TrimSpace([]byte(ev.Data))
		if len(data) == 0 || !json.Valid(data) {
			continue
		}
		if hasID && isJSONRPCResponseForID(data, reqID) {
			responded = true
		}
		if writeErr := writeCompactJSONLine(out, data); writeErr != nil {
			return writeErr
		}
	}
	return nil
}

func isJSONRPCResponseForID(raw []byte, reqID json.RawMessage) bool {
	var env struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return false
	}
	if len(bytes.TrimSpace(env.Result)) == 0 && len(bytes.TrimSpace(env.Error)) == 0 {
		return false
	}
	return jsonRawEqual(env.ID, reqID)
}

func jsonRawEqual(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	if json.Compact(&ca, bytes.TrimSpace(a)) != nil || json.Compact(&cb, bytes.TrimSpace(b)) != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

func extractJSONRPCID(raw []byte) (json.RawMessage, bool) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false
	}
	id, ok := env["id"]
	if !ok || len(bytes.TrimSpace(id)) == 0 {
		return nil, false
	}
	return id, true
}

func isJSONRPCErrorPayload(raw []byte) bool {
	if len(raw) == 0 || !json.Valid(raw) {
		return false
	}
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return false
	}
	return env.JSONRPC == "2.0" && len(bytes.TrimSpace(env.Error)) > 0
}

func writeCompactJSONLine(out io.Writer, raw []byte) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		buf.Reset()
		buf.Write(raw)
	}
	buf.WriteByte('\n')
	_, err := out.Write(buf.Bytes())
	return err
}

func writeJSONRPCError(out io.Writer, id json.RawMessage, code int, message string) error {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	payload := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
	}
	payload.Error.Code = code
	payload.Error.Message = message
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = out.Write(raw)
	return err
}

func (p *Proxy) logf(format string, args ...any) {
	if p.ErrOut == nil {
		return
	}
	_, _ = fmt.Fprintf(p.ErrOut, format+"\n", args...)
}
