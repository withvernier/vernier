package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

const (
	// DefaultMaxFrameBytes bounds a single NDJSON frame to protect against OOM.
	DefaultMaxFrameBytes = 4 << 20
)

var (
	// ErrTransportClosed indicates the stdio transport has been closed or reached EOF.
	ErrTransportClosed = errors.New("acp transport closed")
	// ErrFrameTooLarge indicates a frame exceeded the configured byte limit.
	ErrFrameTooLarge = errors.New("acp frame exceeds max size")
	// ErrProtocol indicates malformed JSON-RPC 2.0 framing or message semantics.
	ErrProtocol = errors.New("acp protocol error")
)

type callResult struct {
	raw json.RawMessage
	err error
}

type transportConfig struct {
	maxFrameBytes  int
	onNotification func(method string, params json.RawMessage)
	onRequest      func(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)
	onReadError    func(err error)
	closer         func() error
}

type transport struct {
	r             io.Reader
	w             io.Writer
	maxFrameBytes int
	cfg           transportConfig

	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]chan callResult
	closed    bool
	closeErr  error

	nextID atomic.Int64

	ctx       context.Context
	cancel    context.CancelFunc
	readDone  chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	beginOnce sync.Once
}

func newTransport(r io.Reader, w io.Writer, cfg transportConfig) *transport {
	limit := cfg.maxFrameBytes
	if limit <= 0 {
		limit = DefaultMaxFrameBytes
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &transport{
		r:             r,
		w:             w,
		maxFrameBytes: limit,
		cfg:           cfg,
		pending:       make(map[int64]chan callResult),
		ctx:           ctx,
		cancel:        cancel,
		readDone:      make(chan struct{}),
	}
	t.wg.Add(1)
	go t.readLoop()
	return t
}

func (t *transport) call(ctx context.Context, method string, params any, resultOut any) error {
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

	id := t.nextID.Add(1)
	ch := make(chan callResult, 1)

	t.pendingMu.Lock()
	if t.closed {
		cerr := t.closeErr
		t.pendingMu.Unlock()
		if cerr != nil {
			return cerr
		}
		return ErrTransportClosed
	}
	t.pending[id] = ch
	t.pendingMu.Unlock()

	frame := Request{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  method,
		Params:  rawParams,
	}
	if err := t.writeFrame(frame); err != nil {
		t.removePending(id)
		return err
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if resultOut != nil && len(res.raw) > 0 && string(bytes.TrimSpace(res.raw)) != "null" {
			if err := json.Unmarshal(res.raw, resultOut); err != nil {
				return fmt.Errorf("%w: decode %s result: %v", ErrProtocol, method, err)
			}
		}
		return nil
	case <-ctx.Done():
		t.removePending(id)
		return ctx.Err()
	}
}

func (t *transport) notify(ctx context.Context, method string, params any) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	t.pendingMu.Lock()
	closed, cerr := t.closed, t.closeErr
	t.pendingMu.Unlock()
	if closed {
		if cerr != nil {
			return cerr
		}
		return ErrTransportClosed
	}

	rawParams, err := marshalOptionalParams(params)
	if err != nil {
		return err
	}
	return t.writeFrame(Notification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
		Params:  rawParams,
	})
}

func (t *transport) writeFrame(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("acp marshal frame: %w", err)
	}
	if len(data) > t.maxFrameBytes {
		return fmt.Errorf("%w: outbound %d > %d bytes", ErrFrameTooLarge, len(data), t.maxFrameBytes)
	}
	data = append(data, '\n')

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if t.w == nil {
		return ErrTransportClosed
	}
	if _, err := t.w.Write(data); err != nil {
		return fmt.Errorf("%w: write: %v", ErrTransportClosed, err)
	}
	return nil
}

func (t *transport) readLoop() {
	defer t.wg.Done()
	defer close(t.readDone)

	if t.r == nil {
		t.failPending(ErrTransportClosed)
		return
	}

	br := bufio.NewReaderSize(t.r, min(64<<10, t.maxFrameBytes+1))
	for {
		line, err := readLineBounded(br, t.maxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				t.failPending(ErrTransportClosed)
				return
			}
			if errors.Is(err, ErrFrameTooLarge) {
				t.reportReadError(err)
				t.failPending(err)
				return
			}
			wrapped := fmt.Errorf("%w: %v", ErrTransportClosed, err)
			t.reportReadError(wrapped)
			t.failPending(wrapped)
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		t.dispatchLine(trimmed)
	}
}

func (t *transport) dispatchLine(line []byte) {
	var msg rawMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		t.reportReadError(fmt.Errorf("%w: invalid json: %v", ErrProtocol, err))
		return
	}
	hasID := hasNonNullID(msg.ID)
	switch {
	case msg.Method != "" && hasID:
		t.handleIncomingRequest(msg)
	case msg.Method != "":
		if t.cfg.onNotification != nil {
			t.cfg.onNotification(msg.Method, msg.Params)
		}
	case hasID:
		t.handleIncomingResponse(msg)
	default:
		t.reportReadError(fmt.Errorf("%w: message has neither method nor id", ErrProtocol))
	}
}

func (t *transport) handleIncomingResponse(msg rawMessage) {
	id, ok := parseInt64ID(msg.ID)
	if !ok {
		t.reportReadError(fmt.Errorf("%w: unexpected response id %s", ErrProtocol, string(msg.ID)))
		return
	}
	ch := t.removePending(id)
	if ch == nil {
		return
	}
	if msg.Error != nil {
		ch <- callResult{err: msg.Error}
		return
	}
	ch <- callResult{raw: msg.Result}
}

func (t *transport) handleIncomingRequest(msg rawMessage) {
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		var (
			result any
			rpcErr *RPCError
		)
		if t.cfg.onRequest == nil {
			rpcErr = &RPCError{Code: ErrCodeMethodNotFound, Message: "method not supported"}
		} else {
			result, rpcErr = t.cfg.onRequest(t.ctx, msg.Method, msg.Params)
		}
		if t.ctx.Err() != nil {
			return
		}
		resp := Response{
			JSONRPC: JSONRPCVersion,
			ID:      msg.ID,
			Error:   rpcErr,
		}
		if rpcErr == nil {
			raw, err := json.Marshal(result)
			if err != nil {
				resp.Error = &RPCError{Code: ErrCodeInternal, Message: err.Error()}
			} else {
				resp.Result = raw
			}
		}
		if err := t.writeFrame(resp); err != nil {
			t.reportReadError(err)
		}
	}()
}

func (t *transport) removePending(id int64) chan callResult {
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	ch, ok := t.pending[id]
	if ok {
		delete(t.pending, id)
	}
	return ch
}

func (t *transport) failPending(err error) {
	if err == nil {
		err = ErrTransportClosed
	}
	t.pendingMu.Lock()
	if !t.closed {
		t.closed = true
		t.closeErr = err
	}
	pending := t.pending
	t.pending = make(map[int64]chan callResult)
	t.pendingMu.Unlock()

	t.cancel()
	for _, ch := range pending {
		ch <- callResult{err: err}
	}
}

func (t *transport) reportReadError(err error) {
	if err != nil && t.cfg.onReadError != nil {
		t.cfg.onReadError(err)
	}
}

func (t *transport) beginClose() {
	t.beginOnce.Do(func() {
		t.failPending(ErrTransportClosed)
	})
}

func (t *transport) wait() {
	t.wg.Wait()
}

func (t *transport) close() error {
	var closeErr error
	t.closeOnce.Do(func() {
		t.beginClose()
		if t.cfg.closer != nil {
			closeErr = t.cfg.closer()
		}
		t.wait()
	})
	return closeErr
}

func readLineBounded(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > limit+1 {
			return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, limit)
		}
		buf = append(buf, frag...)
		if err == nil {
			buf = bytes.TrimSuffix(buf, []byte{'\n'})
			buf = bytes.TrimSuffix(buf, []byte{'\r'})
			if len(buf) > limit {
				return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(buf), limit)
			}
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf) > limit {
				return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, limit)
			}
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			buf = bytes.TrimSuffix(buf, []byte{'\r'})
			if len(buf) > limit {
				return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(buf), limit)
			}
			return buf, nil
		}
		return nil, err
	}
}

func marshalOptionalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("acp marshal params: %w", err)
	}
	return raw, nil
}

func hasNonNullID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func parseInt64ID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}
