package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

// UpdateHandler receives streaming session/update notifications in arrival order.
type UpdateHandler func(SessionUpdate)

// PermissionHandler handles server-initiated session/request_permission calls.
type PermissionHandler func(context.Context, PermissionRequest) (PermissionResponse, error)

// ClientOption configures a Client instance.
type ClientOption func(*clientOptions)

type clientOptions struct {
	maxFrameBytes     int
	onUpdate          UpdateHandler
	onPermission      PermissionHandler
	onReadError       func(error)
	trustedMCPOrigins []string
	hasTrustedOrigins bool
}

// WithMaxFrameBytes overrides the maximum allowed NDJSON frame size in bytes.
func WithMaxFrameBytes(limit int) ClientOption {
	return func(o *clientOptions) {
		if limit > 0 {
			o.maxFrameBytes = limit
		}
	}
}

// WithOnUpdate registers a handler for inbound session/update notifications.
func WithOnUpdate(fn UpdateHandler) ClientOption {
	return func(o *clientOptions) {
		o.onUpdate = fn
	}
}

// WithOnPermission registers a handler for inbound session/request_permission calls.
// If unset, permission requests fail closed and are never auto-approved.
func WithOnPermission(fn PermissionHandler) ClientOption {
	return func(o *clientOptions) {
		o.onPermission = fn
	}
}

// WithGatekeeper wires a Gatekeeper policy evaluator as the client permission handler.
// Passing nil leaves permission handling fail-closed.
func WithGatekeeper(gk *Gatekeeper) ClientOption {
	return func(o *clientOptions) {
		if gk == nil {
			o.onPermission = nil
			return
		}
		o.onPermission = gk.PermissionHandler()
	}
}

// WithOnReadError registers a diagnostic hook for framing and protocol errors.
func WithOnReadError(fn func(error)) ClientOption {
	return func(o *clientOptions) {
		o.onReadError = fn
	}
}

// WithTrustedMCPOrigins configures explicit trusted non-loopback HTTPS MCP origins for session/new.
func WithTrustedMCPOrigins(origins []string) ClientOption {
	return func(o *clientOptions) {
		o.trustedMCPOrigins = append([]string(nil), origins...)
		o.hasTrustedOrigins = true
	}
}

// Client is a high-level Agent Client Protocol client over stdio JSON-RPC 2.0.
type Client struct {
	transport *transport
	proc      *managedProcess

	cbMu              sync.RWMutex
	onUpdate          UpdateHandler
	onPermission      PermissionHandler
	onReadError       func(error)
	trustedMCPOrigins []string
	hasTrustedOrigins bool
}

// NewClient constructs an ACP Client over arbitrary streams (e.g., in-memory pipes).
// Closing the client closes r and w when they implement io.Closer.
func NewClient(r io.Reader, w io.Writer, opts ...ClientOption) *Client {
	cfg := applyClientOptions(opts)
	c := &Client{
		onUpdate:          cfg.onUpdate,
		onPermission:      cfg.onPermission,
		onReadError:       cfg.onReadError,
		trustedMCPOrigins: cfg.trustedMCPOrigins,
		hasTrustedOrigins: cfg.hasTrustedOrigins,
	}
	closer := func() error {
		var errs []error
		if wc, ok := w.(io.Closer); ok {
			errs = append(errs, wc.Close())
		}
		if rc, ok := r.(io.Closer); ok {
			errs = append(errs, rc.Close())
		}
		return errors.Join(errs...)
	}
	c.transport = newTransport(r, w, c.buildTransportConfig(cfg.maxFrameBytes, closer))
	return c
}

// Spawn launches an ACP agent subprocess with isolated process group and sanitized
// environment, returning a connected Client.
func Spawn(ctx context.Context, spawnCfg SpawnConfig, opts ...ClientOption) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proc, err := startManagedProcess(spawnCfg)
	if err != nil {
		return nil, err
	}

	cfg := applyClientOptions(opts)
	c := &Client{
		proc:         proc,
		onUpdate:     cfg.onUpdate,
		onPermission: cfg.onPermission,
		onReadError:  cfg.onReadError,
	}
	c.transport = newTransport(proc.stdout, proc.stdin, c.buildTransportConfig(cfg.maxFrameBytes, proc.stop))
	proc.startAwait(ctx, c.Done())
	return c, nil
}

func applyClientOptions(opts []ClientOption) clientOptions {
	cfg := clientOptions{maxFrameBytes: DefaultMaxFrameBytes}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func (c *Client) buildTransportConfig(maxFrameBytes int, closer func() error) transportConfig {
	return transportConfig{
		maxFrameBytes:  maxFrameBytes,
		onNotification: c.handleNotification,
		onRequest:      c.handleRequest,
		onReadError:    c.handleReadError,
		closer:         closer,
	}
}

// OnUpdate replaces the handler for inbound session/update notifications.
func (c *Client) OnUpdate(fn UpdateHandler) {
	c.cbMu.Lock()
	c.onUpdate = fn
	c.cbMu.Unlock()
}

// OnPermission replaces the handler for inbound session/request_permission calls.
// Passing nil restores fail-closed denial.
func (c *Client) OnPermission(fn PermissionHandler) {
	c.cbMu.Lock()
	c.onPermission = fn
	c.cbMu.Unlock()
}

// SetPermissionHandler replaces the handler for inbound session/request_permission calls.
// Passing nil restores fail-closed denial.
func (c *Client) SetPermissionHandler(fn PermissionHandler) {
	c.OnPermission(fn)
}

// Initialize performs the ACP initialize handshake.
func (c *Client) Initialize(ctx context.Context, params InitializeParams) (InitializeResult, error) {
	if params.ProtocolVersion == 0 {
		params.ProtocolVersion = ProtocolVersion
	}
	var res InitializeResult
	if err := c.transport.call(ctx, MethodInitialize, params, &res); err != nil {
		return InitializeResult{}, err
	}
	return res, nil
}

// NewSession opens a new ACP session in the target working directory.
// Any configured MCPServers are validated against read-only and loopback/allowlisted HTTPS rules before sending.
func (c *Client) NewSession(ctx context.Context, params NewSessionParams) (NewSessionResult, error) {
	if len(params.MCPServers) > 0 {
		var err error
		if c.hasTrustedOrigins {
			err = ValidateReadOnlyMCPServersWithOptions(params.MCPServers, MCPValidationOptions{
				TrustedOrigins: c.trustedMCPOrigins,
			})
		} else {
			err = ValidateReadOnlyMCPServers(params.MCPServers)
		}
		if err != nil {
			return NewSessionResult{}, err
		}
	}
	if params.MCPServers == nil {
		params.MCPServers = []MCPServer{}
	}
	var res NewSessionResult
	if err := c.transport.call(ctx, MethodSessionNew, params, &res); err != nil {
		return NewSessionResult{}, err
	}
	return res, nil
}

// Prompt sends a prompt turn to an active ACP session and waits for its completion.
func (c *Client) Prompt(ctx context.Context, params PromptParams) (PromptResult, error) {
	if strings.TrimSpace(params.SessionID) == "" {
		return PromptResult{}, errors.New("acp prompt: sessionId is required")
	}
	if params.Prompt == nil {
		params.Prompt = []ContentBlock{}
	}
	var res PromptResult
	if err := c.transport.call(ctx, MethodSessionPrompt, params, &res); err != nil {
		return PromptResult{}, err
	}
	return res, nil
}

// Cancel sends a session/cancel notification to abort an in-flight turn.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("acp cancel: sessionId is required")
	}
	return c.transport.notify(ctx, MethodSessionCancel, CancelParams{SessionID: sessionID})
}

// Close shuts down the transport, terminates any spawned process group, and waits
// for all background goroutines to exit.
func (c *Client) Close() error {
	if c == nil || c.transport == nil {
		return nil
	}
	return c.transport.close()
}

// Done returns a channel closed when the underlying transport reader terminates.
func (c *Client) Done() <-chan struct{} {
	return c.transport.stream.readDone
}

// PID returns the spawned subprocess PID, or 0 for stream-only clients.
func (c *Client) PID() int {
	if c == nil || c.proc == nil {
		return 0
	}
	return c.proc.pid
}

// PGID returns the spawned subprocess group ID, or 0 for stream-only clients.
func (c *Client) PGID() int {
	if c == nil || c.proc == nil {
		return 0
	}
	return c.proc.pgid
}

// StderrTail returns the bounded trailing stderr output of a spawned subprocess.
func (c *Client) StderrTail() string {
	if c == nil || c.proc == nil {
		return ""
	}
	return c.proc.stderrTail()
}

func (c *Client) handleNotification(method string, params json.RawMessage) {
	if method != MethodSessionUpdate {
		return
	}
	c.cbMu.RLock()
	fn := c.onUpdate
	c.cbMu.RUnlock()
	if fn == nil {
		return
	}
	var upd SessionUpdate
	if err := json.Unmarshal(params, &upd); err != nil {
		c.handleReadError(err)
		return
	}
	fn(upd)
}

func (c *Client) handleRequest(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	if method != MethodSessionRequestPermission {
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "unsupported method: " + method}
	}
	var req *PermissionRequest
	if err := json.Unmarshal(params, &req); err != nil || req == nil {
		return nil, &RPCError{Code: ErrCodeInvalidParams, Message: "permission request params must be an object"}
	}

	c.cbMu.RLock()
	fn := c.onPermission
	c.cbMu.RUnlock()

	if fn == nil {
		return nil, &RPCError{
			Code:    ErrCodePermissionDenied,
			Message: "permission denied: fail-closed default without handler",
		}
	}

	resp, err := fn(ctx, *req)
	if err != nil {
		return nil, &RPCError{
			Code:    ErrCodePermissionDenied,
			Message: err.Error(),
		}
	}
	if strings.TrimSpace(resp.Outcome.Outcome) == "" {
		return CancelledPermission(), nil
	}
	return resp, nil
}

func (c *Client) handleReadError(err error) {
	c.cbMu.RLock()
	fn := c.onReadError
	c.cbMu.RUnlock()
	if fn != nil {
		fn(err)
	}
}
