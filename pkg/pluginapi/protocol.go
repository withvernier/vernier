// Package pluginapi defines the zero-dependency Go standard library wire protocol,
// Manifest v1 contract, strict config_schema validation, verified FileRef exchange,
// and stdio JSON-RPC 2.0 server runtime for out-of-process Vernier plugins.
package pluginapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// JSONRPCVersion is the required JSON-RPC wire protocol version.
	JSONRPCVersion = "2.0"

	// ProtocolVersion is the current Vernier plugin protocol major version.
	ProtocolVersion = 1

	// DefaultMaxFrameBytes bounds a single NDJSON frame to protect against OOM (4 MiB).
	DefaultMaxFrameBytes = 4 << 20

	// Built-in lifecycle JSON-RPC method names.
	MethodManifest   = "plugin/manifest"
	MethodInitialize = "plugin/initialize"
	MethodHealth     = "plugin/health"
	MethodShutdown   = "plugin/shutdown"
	MethodCancel     = "plugin/cancel"

	// Standard JSON-RPC 2.0 error codes.
	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603

	// Vernier plugin application error codes (-32000..-32099).
	ErrCodeNotInitialized   = -32002
	ErrCodeCapabilityDenied = -32004
	ErrCodeTimeout          = -32005
	ErrCodeUnavailable      = -32006
	ErrCodePayloadTooLarge  = -32007

	// HealthStatus values reported by plugin/health.
	HealthStatusOK        = "ok"
	HealthStatusDegraded  = "degraded"
	HealthStatusUnhealthy = "unhealthy"
)

var (
	// ErrFrameTooLarge indicates an NDJSON frame exceeded the configured byte limit.
	ErrFrameTooLarge = errors.New("pluginapi: frame exceeds max size")
	// ErrInvalidFrame indicates malformed NDJSON framing or unexpected trailing data.
	ErrInvalidFrame = errors.New("pluginapi: invalid NDJSON frame")
	// ErrInvalidManifest indicates a Manifest v1 contract violation.
	ErrInvalidManifest = errors.New("pluginapi: invalid manifest")
	// ErrInvalidConfigSchema indicates an invalid config_schema declaration.
	ErrInvalidConfigSchema = errors.New("pluginapi: invalid config schema")
	// ErrInvalidConfig indicates plugin configuration failed strict config_schema validation.
	ErrInvalidConfig = errors.New("pluginapi: invalid plugin config")
	// ErrInvalidCapability indicates an empty or malformed capability identifier.
	ErrInvalidCapability = errors.New("pluginapi: invalid capability")
	// ErrInvalidFileRef indicates a malformed, out-of-root, oversized, or corrupted FileRef.
	ErrInvalidFileRef = errors.New("pluginapi: invalid file ref")
)

// Request represents a JSON-RPC 2.0 request or notification frame.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the frame has no JSON-RPC id and expects no response.
func (r Request) IsNotification() bool {
	return len(bytes.TrimSpace(r.ID)) == 0
}

// Validate checks JSON-RPC 2.0 structural invariants on an inbound request frame.
func (r Request) Validate() *RPCError {
	if r.JSONRPC != JSONRPCVersion {
		return NewRPCError(ErrCodeInvalidRequest, "jsonrpc must be \"2.0\"")
	}
	if strings.TrimSpace(r.Method) == "" || strings.ContainsAny(r.Method, "\r\n\x00") {
		return NewRPCError(ErrCodeInvalidRequest, "method must be a non-empty string")
	}
	if !r.IsNotification() && !isValidRPCID(r.ID) {
		return NewRPCError(ErrCodeInvalidRequest, "id must be a string, number, or null")
	}
	return nil
}

// Notification represents an outbound JSON-RPC 2.0 notification frame (no id).
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents a JSON-RPC 2.0 response frame.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the standard error interface.
func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("plugin rpc error %d: %s", e.Code, e.Message)
}

// NewRPCError builds an RPCError without attached data.
func NewRPCError(code int, message string) *RPCError {
	return &RPCError{Code: code, Message: message}
}

// NewRPCErrorWithData builds an RPCError with JSON-encoded diagnostic data.
func NewRPCErrorWithData(code int, message string, data any) *RPCError {
	e := &RPCError{Code: code, Message: message}
	if data != nil {
		if raw, err := json.Marshal(data); err == nil {
			e.Data = raw
		}
	}
	return e
}

// NewResultResponse constructs a JSON-RPC 2.0 success response for id.
func NewResultResponse(id json.RawMessage, result any) (Response, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return Response{}, fmt.Errorf("marshal rpc result: %w", err)
	}
	return Response{
		JSONRPC: JSONRPCVersion,
		ID:      normalizeResponseID(id),
		Result:  raw,
	}, nil
}

// NewErrorResponse constructs a JSON-RPC 2.0 error response for id.
func NewErrorResponse(id json.RawMessage, rpcErr *RPCError) Response {
	if rpcErr == nil {
		rpcErr = NewRPCError(ErrCodeInternal, "internal plugin error")
	}
	return Response{
		JSONRPC: JSONRPCVersion,
		ID:      normalizeResponseID(id),
		Error:   rpcErr,
	}
}

// HostInfo identifies the Vernier host process initializing a plugin.
type HostInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// InitializeParams carries parameters for plugin/initialize.
type InitializeParams struct {
	ProtocolVersion int               `json:"protocol_version"`
	PluginID        string            `json:"plugin_id,omitempty"`
	Config          map[string]any    `json:"config,omitempty"`
	Secrets         map[string]string `json:"secrets,omitempty"`
	WorkspaceDir    string            `json:"workspace_dir,omitempty"`
	TempDir         string            `json:"temp_dir,omitempty"`
	HostInfo        *HostInfo         `json:"host_info,omitempty"`
}

// InitializeResult is returned by plugin/initialize on successful handshake.
type InitializeResult struct {
	ProtocolVersion int      `json:"protocol_version"`
	Manifest        Manifest `json:"manifest"`
}

// HealthResult is returned by plugin/health.
type HealthResult struct {
	Status  string         `json:"status"`
	Message string         `json:"message,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// ShutdownResult is returned by plugin/shutdown before the server exits.
type ShutdownResult struct {
	OK bool `json:"ok"`
}

// CancelParams carries the JSON-RPC request ID to cancel via plugin/cancel.
type CancelParams struct {
	ID json.RawMessage `json:"id"`
}

// ReadFrame reads one newline-delimited JSON frame from r without buffering
// more than maxBytes in memory. Blank lines are skipped. If a line exceeds
// maxBytes, the remainder of that line is drained and ErrFrameTooLarge is returned.
func ReadFrame(r *bufio.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	for {
		line, err := readBoundedLine(r, maxBytes)
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		return trimmed, nil
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	oversized := false
	for {
		frag, err := r.ReadSlice('\n')
		if !oversized {
			if len(buf)+len(frag) > maxBytes+1 {
				oversized = true
				buf = nil
			} else {
				buf = append(buf, frag...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) == 0 && !oversized {
				return nil, io.EOF
			}
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
		}
		if oversized {
			return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
		}
		buf = bytes.TrimSuffix(buf, []byte("\n"))
		buf = bytes.TrimSuffix(buf, []byte("\r"))
		if len(buf) > maxBytes {
			return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(buf), maxBytes)
		}
		return buf, nil
	}
}

// WriteFrame encodes v as a single-line NDJSON frame bounded by maxBytes and writes it to w.
func WriteFrame(w io.Writer, v any, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal NDJSON frame: %w", err)
	}
	if len(raw) > maxBytes {
		return fmt.Errorf("%w: outbound %d > %d bytes", ErrFrameTooLarge, len(raw), maxBytes)
	}
	frame := make([]byte, len(raw)+1)
	copy(frame, raw)
	frame[len(raw)] = '\n'
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return err
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return ErrInvalidFrame
	}
	return nil
}

func isValidRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '"':
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	case 'n':
		return string(trimmed) == "null"
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var num json.Number
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		return dec.Decode(&num) == nil
	default:
		return false
	}
}

func normalizeResponseID(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 || !isValidRPCID(trimmed) {
		return json.RawMessage("null")
	}
	return bytes.Clone(trimmed)
}
