package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"reflect"
	"strconv"
	"sync"

	"github.com/sourcegraph/jsonrpc2"
)

// DefaultMaxFrameBytes bounds a single NDJSON frame to protect against OOM.
const DefaultMaxFrameBytes = 4 << 20

var (
	// ErrTransportClosed indicates the stdio transport has been closed or reached EOF.
	ErrTransportClosed = errors.New("acp transport closed")
	// ErrFrameTooLarge indicates a frame exceeded the configured byte limit.
	ErrFrameTooLarge = errors.New("acp frame exceeds max size")
	// ErrProtocol indicates malformed JSON-RPC 2.0 framing or message semantics.
	ErrProtocol = errors.New("acp protocol error")
)

type transportConfig struct {
	maxFrameBytes  int
	onNotification func(method string, params json.RawMessage)
	onRequest      func(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)
	onReadError    func(err error)
	closer         func() error
}

type transport struct {
	conn   *jsonrpc2.Conn
	stream *ndjsonStream
	cfg    transportConfig

	requests  sync.WaitGroup
	closeOnce sync.Once
}

func newTransport(r io.Reader, w io.Writer, cfg transportConfig) *transport {
	limit := cfg.maxFrameBytes
	if limit <= 0 {
		limit = DefaultMaxFrameBytes
	}
	stream := &ndjsonStream{
		writer:        w,
		maxFrameBytes: limit,
		onReadError:   cfg.onReadError,
		closed:        make(chan struct{}),
		readDone:      make(chan struct{}),
	}
	if r != nil {
		stream.reader = bufio.NewReaderSize(r, min(64<<10, limit)+2)
	}
	t := &transport{stream: stream, cfg: cfg}
	// The stream reports diagnostics through onReadError. Unmatched responses,
	// including late responses to cancelled calls, are ignored.
	t.conn = jsonrpc2.NewConn(context.Background(), stream, t,
		jsonrpc2.SetLogger(log.New(io.Discard, "", 0)))
	return t
}

func (t *transport) call(ctx context.Context, method string, params any, resultOut any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.stream.terminalError(); err != nil {
		return err
	}

	var raw json.RawMessage
	if err := t.conn.Call(ctx, method, params, &raw); err != nil {
		var rpcErr *jsonrpc2.Error
		if errors.As(err, &rpcErr) {
			return &RPCError{Code: int(rpcErr.Code), Message: rpcErr.Message, Data: rawValue(rpcErr.Data)}
		}
		return t.connectionError(err)
	}
	if resultOut != nil && len(raw) != 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, resultOut); err != nil {
			return fmt.Errorf("%w: decode %s result: %v", ErrProtocol, method, err)
		}
	}
	return nil
}

func (t *transport) notify(ctx context.Context, method string, params any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.stream.terminalError(); err != nil {
		return err
	}
	return t.connectionError(t.conn.Notify(ctx, method, params))
}

func (t *transport) connectionError(err error) error {
	if errors.Is(err, jsonrpc2.ErrClosed) {
		if cause := t.stream.terminalError(); cause != nil {
			return cause
		}
		return ErrTransportClosed
	}
	return err
}

func (t *transport) Handle(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if ctx.Err() != nil {
		return
	}
	params := rawValue(req.Params)
	if req.Notif {
		if t.cfg.onNotification != nil {
			t.cfg.onNotification(req.Method, params)
		}
		return
	}

	t.requests.Go(func() {
		result, rpcErr := t.handleRequest(ctx, req.Method, params)
		if ctx.Err() != nil {
			return
		}
		if err := t.reply(ctx, conn, req.ID, result, rpcErr); err != nil && t.cfg.onReadError != nil {
			t.cfg.onReadError(t.connectionError(err))
		}
	})
}

func (t *transport) handleRequest(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	if t.cfg.onRequest == nil {
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "method not supported"}
	}
	return t.cfg.onRequest(ctx, method, params)
}

func (t *transport) reply(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, result any, rpcErr *RPCError) error {
	response := &jsonrpc2.Response{ID: id}
	if rpcErr == nil {
		if err := response.SetResult(result); err != nil {
			rpcErr = &RPCError{Code: ErrCodeInternal, Message: err.Error()}
		}
	}

	// jsonrpc2 decodes negative request IDs into uint64 and emits them unsigned.
	// Keep the signed ID on the wire when echoing a peer's negative ID.
	if !id.IsString && id.Num > math.MaxInt64 {
		return t.stream.WriteObject(Response{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage(strconv.FormatInt(int64(id.Num), 10)),
			Result:  rawValue(response.Result),
			Error:   rpcErr,
		})
	}
	if rpcErr != nil {
		response.Error = &jsonrpc2.Error{Code: int64(rpcErr.Code), Message: rpcErr.Message}
		if len(rpcErr.Data) > 0 {
			response.Error.Data = &rpcErr.Data
		}
	}
	return conn.SendResponse(ctx, response)
}

func (t *transport) close() error {
	var closeErr error
	t.closeOnce.Do(func() {
		_ = t.conn.Close()
		if t.cfg.closer != nil {
			closeErr = t.cfg.closer()
		}
		<-t.stream.readDone
		t.requests.Wait()
	})
	return closeErr
}

// ndjsonStream bounds ACP frames while jsonrpc2 handles JSON-RPC message decoding,
// dispatch and correlation. A decoding error can be reported and skipped at the
// next newline without disconnecting the session.
type ndjsonStream struct {
	reader        *bufio.Reader
	writer        io.Writer
	maxFrameBytes int
	onReadError   func(error)

	writeMu  sync.Mutex
	closed   chan struct{}
	readDone chan struct{}
	readErr  error // published by closing readDone
}

func (s *ndjsonStream) WriteObject(v any) error {
	var frame bytes.Buffer
	if err := (jsonrpc2.PlainObjectCodec{}).WriteObject(&frame, v); err != nil {
		return fmt.Errorf("acp marshal frame: %w", err)
	}
	if size := frame.Len() - 1; size > s.maxFrameBytes {
		return fmt.Errorf("%w: outbound %d > %d bytes", ErrFrameTooLarge, size, s.maxFrameBytes)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.closed:
		return jsonrpc2.ErrClosed
	default:
	}
	if s.writer == nil {
		return ErrTransportClosed
	}
	n, err := s.writer.Write(frame.Bytes())
	if err == nil && n != frame.Len() {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("%w: write: %v", ErrTransportClosed, err)
	}
	return nil
}

func (s *ndjsonStream) ReadObject(v any) error {
	err := s.readObject(v)
	if err != nil {
		s.readErr = ErrTransportClosed
		if !errors.Is(err, io.EOF) {
			s.readErr = err
			if s.onReadError != nil {
				s.onReadError(err)
			}
		}
		close(s.readDone)
	}
	return err
}

func (s *ndjsonStream) readObject(v any) error {
	for s.reader != nil {
		select {
		case <-s.closed:
			return io.EOF
		default:
		}
		line, err := readLineBounded(s.reader, s.maxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, ErrFrameTooLarge) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrTransportClosed, err)
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if err := decodeFrame(line, v); err != nil {
			// A failed library decode can leave a partially populated message.
			reflect.ValueOf(v).Elem().SetZero()
			if s.onReadError != nil {
				s.onReadError(err)
			}
			continue
		}
		return nil
	}
	return io.EOF
}

func decodeFrame(line []byte, v any) error {
	var envelope struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return fmt.Errorf("%w: invalid JSON frame: %v", ErrProtocol, err)
	}
	// Outbound calls use numeric IDs. In particular, jsonrpc2 maps a missing
	// or null response ID to zero, which would otherwise match the first call.
	if envelope.Method == "" {
		if _, err := strconv.ParseInt(string(envelope.ID), 10, 64); err != nil {
			return fmt.Errorf("%w: unexpected response id %q", ErrProtocol, envelope.ID)
		}
	}
	if err := json.Unmarshal(line, v); err != nil {
		return fmt.Errorf("%w: invalid JSON-RPC message: %v", ErrProtocol, err)
	}
	return nil
}

// Close signals the reader to stop between frames. Client.Close owns the actual
// streams and process because process teardown may wait for readDone.
func (s *ndjsonStream) Close() error {
	close(s.closed)
	return nil
}

func (s *ndjsonStream) terminalError() error {
	select {
	case <-s.readDone:
		return s.readErr
	default:
		return nil
	}
}

func readLineBounded(br *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, more, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(frag) > limit-len(line) {
			return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, limit)
		}
		if !more && len(line) == 0 {
			return frag, nil
		}
		line = append(line, frag...)
		if !more {
			return line, nil
		}
	}
}

func rawValue(value *json.RawMessage) json.RawMessage {
	if value == nil {
		return nil
	}
	return *value
}

func hasNonNullID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}
