package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/sourcegraph/jsonrpc2"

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

// Client speaks bounded NDJSON JSON-RPC 2.0 over a plugin's stdin/stdout streams
// using sourcegraph/jsonrpc2 for request/response correlation and dispatch.
type Client struct {
	conn   *jsonrpc2.Conn
	stream *ndjsonStream
	opts   ClientOptions

	nextID    atomic.Uint64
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
	stream := &ndjsonStream{
		writer:        w,
		maxFrameBytes: cfg.MaxFrameBytes,
		onReadError:   cfg.OnReadError,
		readDone:      make(chan struct{}),
	}
	if r != nil {
		stream.reader = bufio.NewReaderSize(r, min(64<<10, cfg.MaxFrameBytes)+2)
	}
	c := &Client{stream: stream, opts: cfg}
	// Diagnostics are delivered through OnReadError. Late responses to canceled
	// calls have no matching pending entry and are ignored quietly.
	c.conn = jsonrpc2.NewConn(context.Background(), stream, c,
		jsonrpc2.SetLogger(log.New(io.Discard, "", 0)))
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
func (c *Client) Done() <-chan struct{} { return c.conn.DisconnectNotify() }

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
	if strings.TrimSpace(method) == "" {
		return fmt.Errorf("%w: empty method", ErrProtocol)
	}
	if err := c.stream.checkOpen(); err != nil {
		return err
	}
	return c.connectionError(c.conn.Notify(ctx, method, params))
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
	if err := c.stream.checkOpen(); err != nil {
		return err
	}

	id := c.nextID.Add(1)
	var raw json.RawMessage
	err := c.conn.Call(ctx, method, params, &raw, jsonrpc2.PickID(jsonrpc2.ID{Num: id}))
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			c.sendCancelBestEffort(id)
			return err
		}
		var rpcErr *jsonrpc2.Error
		if errors.As(err, &rpcErr) {
			return &pluginapi.RPCError{
				Code:    int(rpcErr.Code),
				Message: rpcErr.Message,
				Data:    rawValue(rpcErr.Data),
			}
		}
		return c.connectionError(err)
	}
	if out != nil && len(raw) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%w: decode %s result: %w", ErrProtocol, method, err)
		}
	}
	return nil
}

// Handle dispatches inbound JSON-RPC notifications from the plugin.
func (c *Client) Handle(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if !req.Notif {
		return
	}
	if c.opts.OnNotification != nil {
		c.opts.OnNotification(req.Method, rawValue(req.Params))
	}
}

// Close stops the client, runs configured Closer hooks, waits for the reader
// goroutine to exit, and invokes PostClose cleanup.
func (c *Client) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.stream.markClosed(ErrTransportClosed)
		_ = c.conn.Close()
		if c.opts.Closer != nil {
			closeErr = c.opts.Closer()
		}
		<-c.stream.readDone
		<-c.conn.DisconnectNotify()
		if c.opts.PostClose != nil {
			c.opts.PostClose()
		}
	})
	return closeErr
}

func (c *Client) sendCancelBestEffort(id uint64) {
	idRaw := json.RawMessage(strconv.FormatUint(id, 10))
	_ = c.conn.Notify(context.Background(), pluginapi.MethodCancel, pluginapi.CancelParams{ID: idRaw})
}

func (c *Client) connectionError(err error) error {
	if errors.Is(err, jsonrpc2.ErrClosed) {
		return c.stream.terminalError()
	}
	return err
}

// ndjsonStream adapts bounded pluginapi NDJSON framing to jsonrpc2.ObjectStream.
// Any frame limit violation or protocol error terminates the stream and fails
// all pending calls with the recorded terminal error.
type ndjsonStream struct {
	reader        *bufio.Reader
	writer        io.Writer
	maxFrameBytes int
	onReadError   func(error)

	writeMu      sync.Mutex
	mu           sync.Mutex
	closed       bool
	termErr      error
	readDone     chan struct{}
	readDoneOnce sync.Once
}

func (s *ndjsonStream) WriteObject(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.checkOpen(); err != nil {
		return err
	}
	if s.writer == nil {
		return ErrTransportClosed
	}
	if err := pluginapi.WriteFrame(s.writer, v, s.maxFrameBytes); err != nil {
		if errors.Is(err, pluginapi.ErrFrameTooLarge) {
			return err
		}
		return fmt.Errorf("%w: write: %w", ErrTransportClosed, err)
	}
	return nil
}

func (s *ndjsonStream) ReadObject(v any) error {
	err := s.readObject(v)
	if err != nil {
		termErr := classifyReadError(err)
		alreadyClosed := s.markClosed(termErr)
		if !alreadyClosed && !errors.Is(err, io.EOF) && s.onReadError != nil {
			s.onReadError(termErr)
		}
		s.readDoneOnce.Do(func() { close(s.readDone) })
	}
	return err
}

func (s *ndjsonStream) readObject(v any) error {
	if s.reader == nil || s.isClosed() {
		return io.EOF
	}
	frame, err := pluginapi.ReadFrame(s.reader, s.maxFrameBytes)
	if err != nil {
		return err
	}
	return decodePluginFrame(frame, v)
}

func (s *ndjsonStream) Close() error {
	s.markClosed(ErrTransportClosed)
	return nil
}

func (s *ndjsonStream) markClosed(err error) (alreadyClosed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alreadyClosed = s.closed
	s.closed = true
	if s.termErr == nil {
		s.termErr = err
	}
	return alreadyClosed
}

func (s *ndjsonStream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *ndjsonStream) checkOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.lockedTerminalError()
	}
	return nil
}

func (s *ndjsonStream) terminalError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lockedTerminalError()
}

func (s *ndjsonStream) lockedTerminalError() error {
	if s.termErr != nil {
		return s.termErr
	}
	return ErrTransportClosed
}

func classifyReadError(err error) error {
	if errors.Is(err, io.EOF) {
		return ErrTransportClosed
	}
	if errors.Is(err, pluginapi.ErrFrameTooLarge) || errors.Is(err, ErrProtocol) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrTransportClosed, err)
}

func decodePluginFrame(frame []byte, v any) error {
	var probe struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	if err := json.Unmarshal(frame, &probe); err != nil {
		return fmt.Errorf("%w: invalid JSON frame: %w", ErrProtocol, err)
	}
	if probe.JSONRPC != pluginapi.JSONRPCVersion {
		return fmt.Errorf("%w: expected jsonrpc 2.0, got %q", ErrProtocol, probe.JSONRPC)
	}
	idKey := strings.TrimSpace(string(probe.ID))
	if probe.Method == "" {
		if idKey == "" || idKey == "null" {
			return fmt.Errorf("%w: response missing valid id", ErrProtocol)
		}
	} else if idKey == "null" {
		return fmt.Errorf("%w: request missing valid id", ErrProtocol)
	}
	if err := json.Unmarshal(frame, v); err != nil {
		return fmt.Errorf("%w: invalid JSON-RPC message: %w", ErrProtocol, err)
	}
	return nil
}

func rawValue(value *json.RawMessage) json.RawMessage {
	if value == nil {
		return nil
	}
	return bytes.Clone(*value)
}
