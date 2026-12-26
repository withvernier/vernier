package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"vernier/pkg/pluginapi"
)

var (
	// ErrTransportClosed indicates the plugin stdio JSON-RPC transport is closed.
	ErrTransportClosed = errors.New("plugins: transport closed")
	// ErrProtocol indicates malformed NDJSON or JSON-RPC 2.0 framing from a plugin.
	ErrProtocol = errors.New("plugins: protocol error")
)

// ClientOptions configures frame limits and lifecycle callbacks for Client.
type ClientOptions struct {
	MaxFrameBytes  int
	OnNotification func(method string, params json.RawMessage)
	OnReadError    func(err error)
	Closer         func() error
	PostClose      func()
}

type rpcOutcome struct {
	result json.RawMessage
	rpcErr *pluginapi.RPCError
	err    error
}

// Client speaks bounded NDJSON JSON-RPC 2.0 over a plugin's stdin/stdout streams.
type Client struct {
	writer        io.Writer
	maxFrameBytes int
	opts          ClientOptions

	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[string]chan rpcOutcome
	closed    bool
	termErr   error

	done      chan struct{}
	closeOnce sync.Once
}

// NewClient constructs a bounded NDJSON JSON-RPC 2.0 client over r (plugin stdout)
// and w (plugin stdin) and starts its background reader goroutine.
func NewClient(r io.Reader, w io.Writer, opts ...ClientOptions) *Client {
	var cfg ClientOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = pluginapi.DefaultMaxFrameBytes
	}
	c := &Client{
		writer:        w,
		maxFrameBytes: cfg.MaxFrameBytes,
		opts:          cfg,
		pending:       make(map[string]chan rpcOutcome),
		done:          make(chan struct{}),
	}
	go c.readLoop(r)
	return c
}

// NewProcessClient attaches a JSON-RPC Client to proc's stdio pipes and wires
// Close() to terminate the child process group before releasing stdout.
func NewProcessClient(proc *ChildProcess, opts ...ClientOptions) *Client {
	var cfg ClientOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	userCloser, userPost := cfg.Closer, cfg.PostClose
	cfg.Closer = func() error {
		var firstErr error
		if userCloser != nil {
			firstErr = userCloser()
		}
		if err := proc.Terminate(0); err != nil && firstErr == nil {
			firstErr = err
		}
		return firstErr
	}
	cfg.PostClose = func() {
		proc.CloseStdout()
		if userPost != nil {
			userPost()
		}
	}
	return NewClient(proc.Stdout(), proc.Stdin(), cfg)
}

// Done is closed when the client's read loop terminates.
func (c *Client) Done() <-chan struct{} { return c.done }

// Initialize executes the plugin/initialize handshake.
func (c *Client) Initialize(ctx context.Context, params pluginapi.InitializeParams) (pluginapi.InitializeResult, error) {
	if params.ProtocolVersion == 0 {
		params.ProtocolVersion = pluginapi.ProtocolVersion
	}
	var out pluginapi.InitializeResult
	err := c.Call(ctx, pluginapi.MethodInitialize, params, &out)
	return out, err
}

// Health invokes plugin/health on the worker.
func (c *Client) Health(ctx context.Context) (pluginapi.HealthResult, error) {
	var out pluginapi.HealthResult
	err := c.Call(ctx, pluginapi.MethodHealth, nil, &out)
	return out, err
}

// Shutdown requests graceful termination via plugin/shutdown.
func (c *Client) Shutdown(ctx context.Context) (pluginapi.ShutdownResult, error) {
	var out pluginapi.ShutdownResult
	err := c.Call(ctx, pluginapi.MethodShutdown, nil, &out)
	return out, err
}

// Notify sends a JSON-RPC 2.0 notification (no response expected).
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rawParams, err := marshalOptionalParams(params)
	if err != nil {
		return err
	}
	return c.writeFrame(pluginapi.Notification{JSONRPC: pluginapi.JSONRPCVersion, Method: method, Params: rawParams})
}

// Call invokes a JSON-RPC 2.0 method and decodes the result into out (if non-nil).
// When ctx is canceled, a best-effort plugin/cancel notification is sent to the worker.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(method) == "" {
		return fmt.Errorf("%w: empty method", ErrProtocol)
	}
	rawParams, err := marshalOptionalParams(params)
	if err != nil {
		return err
	}

	idKey := strconv.FormatInt(c.nextID.Add(1), 10)
	idRaw := json.RawMessage(idKey)
	ch := make(chan rpcOutcome, 1)
	if err := c.registerPending(idKey, ch); err != nil {
		return err
	}
	if err := c.writeFrame(pluginapi.Request{
		JSONRPC: pluginapi.JSONRPCVersion, ID: idRaw, Method: method, Params: rawParams,
	}); err != nil {
		c.deletePending(idKey)
		return err
	}

	select {
	case outcome := <-ch:
		return decodeCallOutcome(method, outcome, out)
	case <-ctx.Done():
		c.deletePending(idKey)
		c.sendCancelBestEffort(idRaw)
		return ctx.Err()
	case <-c.done:
		c.deletePending(idKey)
		return c.terminalError()
	}
}

// Close stops the client, runs configured Closer hooks, waits for the reader
// goroutine to exit, and invokes PostClose cleanup.
func (c *Client) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.pendingMu.Lock()
		c.closed = true
		if c.termErr == nil {
			c.termErr = ErrTransportClosed
		}
		c.pendingMu.Unlock()
		if c.opts.Closer != nil {
			closeErr = c.opts.Closer()
		}
		<-c.done
		if c.opts.PostClose != nil {
			c.opts.PostClose()
		}
	})
	return closeErr
}

func (c *Client) readLoop(r io.Reader) {
	defer close(c.done)
	if r == nil {
		c.finishAllPending(ErrTransportClosed)
		return
	}
	br := bufio.NewReaderSize(r, min(64<<10, c.maxFrameBytes)+2)
	for {
		frame, err := pluginapi.ReadFrame(br, c.maxFrameBytes)
		if err != nil {
			termErr := classifyReadError(err)
			if !errors.Is(err, io.EOF) && c.opts.OnReadError != nil {
				c.opts.OnReadError(termErr)
			}
			c.finishAllPending(termErr)
			return
		}
		if err := c.handleFrame(frame); err != nil {
			if c.opts.OnReadError != nil {
				c.opts.OnReadError(err)
			}
			c.finishAllPending(err)
			return
		}
	}
}

func classifyReadError(err error) error {
	if errors.Is(err, io.EOF) {
		return ErrTransportClosed
	}
	if errors.Is(err, pluginapi.ErrFrameTooLarge) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrTransportClosed, err)
}

func (c *Client) handleFrame(frame []byte) error {
	var probe struct {
		JSONRPC string              `json:"jsonrpc"`
		ID      json.RawMessage     `json:"id"`
		Method  string              `json:"method"`
		Params  json.RawMessage     `json:"params"`
		Result  json.RawMessage     `json:"result"`
		Error   *pluginapi.RPCError `json:"error"`
	}
	if err := json.Unmarshal(frame, &probe); err != nil {
		return fmt.Errorf("%w: invalid JSON frame: %w", ErrProtocol, err)
	}
	if probe.JSONRPC != pluginapi.JSONRPCVersion {
		return fmt.Errorf("%w: expected jsonrpc 2.0, got %q", ErrProtocol, probe.JSONRPC)
	}
	if probe.Method != "" && len(bytes.TrimSpace(probe.ID)) == 0 {
		if c.opts.OnNotification != nil {
			c.opts.OnNotification(probe.Method, bytes.Clone(probe.Params))
		}
		return nil
	}
	idKey := strings.TrimSpace(string(probe.ID))
	if idKey == "" || idKey == "null" {
		return fmt.Errorf("%w: response missing valid id", ErrProtocol)
	}
	c.pendingMu.Lock()
	ch := c.pending[idKey]
	delete(c.pending, idKey)
	c.pendingMu.Unlock()
	if ch != nil {
		ch <- rpcOutcome{result: bytes.Clone(probe.Result), rpcErr: probe.Error}
	}
	return nil
}

func (c *Client) sendCancelBestEffort(idRaw json.RawMessage) {
	if rawParams, err := json.Marshal(pluginapi.CancelParams{ID: idRaw}); err == nil {
		_ = c.writeFrame(pluginapi.Notification{
			JSONRPC: pluginapi.JSONRPCVersion, Method: pluginapi.MethodCancel, Params: rawParams,
		})
	}
}

func (c *Client) writeFrame(v any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.checkOpen(); err != nil {
		return err
	}
	if c.writer == nil {
		return ErrTransportClosed
	}
	if err := pluginapi.WriteFrame(c.writer, v, c.maxFrameBytes); err != nil {
		if errors.Is(err, pluginapi.ErrFrameTooLarge) {
			return err
		}
		return fmt.Errorf("%w: write: %w", ErrTransportClosed, err)
	}
	return nil
}

func (c *Client) registerPending(idKey string, ch chan rpcOutcome) error {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if c.closed {
		return c.lockedTerminalError()
	}
	c.pending[idKey] = ch
	return nil
}

func (c *Client) deletePending(idKey string) {
	c.pendingMu.Lock()
	delete(c.pending, idKey)
	c.pendingMu.Unlock()
}

func (c *Client) finishAllPending(err error) {
	c.pendingMu.Lock()
	c.closed = true
	if c.termErr == nil {
		c.termErr = err
	}
	term := c.lockedTerminalError()
	pending := c.pending
	c.pending = make(map[string]chan rpcOutcome)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		ch <- rpcOutcome{err: term}
	}
}

func (c *Client) checkOpen() error {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if c.closed {
		return c.lockedTerminalError()
	}
	return nil
}

func (c *Client) terminalError() error {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	return c.lockedTerminalError()
}

func (c *Client) lockedTerminalError() error {
	if c.termErr != nil {
		return c.termErr
	}
	return ErrTransportClosed
}

func marshalOptionalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal rpc params: %w", err)
	}
	return raw, nil
}

func decodeCallOutcome(method string, outcome rpcOutcome, out any) error {
	if outcome.err != nil {
		return outcome.err
	}
	if outcome.rpcErr != nil {
		return outcome.rpcErr
	}
	if out != nil && len(outcome.result) > 0 && string(bytes.TrimSpace(outcome.result)) != "null" {
		if err := json.Unmarshal(outcome.result, out); err != nil {
			return fmt.Errorf("%w: decode %s result: %w", ErrProtocol, method, err)
		}
	}
	return nil
}
