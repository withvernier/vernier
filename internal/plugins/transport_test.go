package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/pkg/pluginapi"
)

type transportPipeHarness struct {
	client    *Client
	srvIn     *io.PipeReader
	srvOut    *io.PipeWriter
	clientIn  *io.PipeReader
	clientOut *io.PipeWriter
	writeMu   sync.Mutex
}

func newTransportPipeHarness(opts ...ClientOptions) *transportPipeHarness {
	srvIn, clientOut := io.Pipe()
	clientIn, srvOut := io.Pipe()
	var cfg ClientOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	userCloser := cfg.Closer
	cfg.Closer = func() error {
		var firstErr error
		if userCloser != nil {
			firstErr = userCloser()
		}
		_ = srvOut.Close()
		_ = clientOut.Close()
		_ = srvIn.Close()
		_ = clientIn.Close()
		return firstErr
	}
	return &transportPipeHarness{
		client:    NewClient(clientIn, clientOut, cfg),
		srvIn:     srvIn,
		srvOut:    srvOut,
		clientIn:  clientIn,
		clientOut: clientOut,
	}
}

func (h *transportPipeHarness) writeRaw(t *testing.T, line string) {
	t.Helper()
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if _, err := io.WriteString(h.srvOut, line); err != nil {
		t.Fatalf("write server frame: %v", err)
	}
}

func (h *transportPipeHarness) writeFrame(t *testing.T, v any) {
	t.Helper()
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if err := pluginapi.WriteFrame(h.srvOut, v, pluginapi.DefaultMaxFrameBytes); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
}

func readClientRequest(t *testing.T, br *bufio.Reader) pluginapi.Request {
	t.Helper()
	frame, err := pluginapi.ReadFrame(br, pluginapi.DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	var req pluginapi.Request
	if err := json.Unmarshal(frame, &req); err != nil {
		t.Fatalf("unmarshal client request %q: %v", string(frame), err)
	}
	return req
}

func TestTransportClientConcurrentCallsOutOfOrderAndNotifications(t *testing.T) {
	defer goleak.VerifyNone(t)

	var (
		notifMu sync.Mutex
		notifs  []string
		notifCh = make(chan struct{}, 2)
	)
	h := newTransportPipeHarness(ClientOptions{
		OnNotification: func(method string, params json.RawMessage) {
			notifMu.Lock()
			notifs = append(notifs, method+":"+strings.TrimSpace(string(params)))
			notifMu.Unlock()
			notifCh <- struct{}{}
		},
	})
	defer func() { _ = h.client.Close() }()

	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		br := bufio.NewReader(h.srvIn)
		var (
			reqs    []pluginapi.Request
			gotPing bool
		)
		for range 3 {
			msg := readClientRequest(t, br)
			if msg.IsNotification() {
				if msg.Method != "test/ping" {
					t.Errorf("unexpected notification method %q", msg.Method)
				}
				gotPing = true
				continue
			}
			reqs = append(reqs, msg)
		}
		if !gotPing || len(reqs) != 2 {
			t.Errorf("expected 2 requests and 1 ping notification, got reqs=%d ping=%v", len(reqs), gotPing)
			return
		}

		// Emit server notification before responding in reverse order.
		h.writeFrame(t, pluginapi.Notification{
			JSONRPC: pluginapi.JSONRPCVersion,
			Method:  "plugin/progress",
			Params:  json.RawMessage(`{"step":1}`),
		})
		for i := len(reqs) - 1; i >= 0; i-- {
			resp, _ := pluginapi.NewResultResponse(reqs[i].ID, map[string]string{"method": reqs[i].Method})
			h.writeFrame(t, resp)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var (
		wg   sync.WaitGroup
		out1 map[string]string
		out2 map[string]string
		err1 error
		err2 error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		err1 = h.client.Call(ctx, "test/one", map[string]int{"n": 1}, &out1)
	}()
	go func() {
		defer wg.Done()
		err2 = h.client.Call(ctx, "test/two", nil, &out2)
	}()

	if err := h.client.Notify(ctx, "test/ping", map[string]bool{"ok": true}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	wg.Wait()
	<-doneSrv

	if err1 != nil || err2 != nil {
		t.Fatalf("concurrent calls failed: err1=%v err2=%v", err1, err2)
	}
	if out1["method"] != "test/one" || out2["method"] != "test/two" {
		t.Fatalf("miscorrelated results: out1=%+v out2=%+v", out1, out2)
	}

	select {
	case <-notifCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for inbound notification")
	}
	notifMu.Lock()
	defer notifMu.Unlock()
	if len(notifs) != 1 || notifs[0] != `plugin/progress:{"step":1}` {
		t.Fatalf("unexpected notifications: %v", notifs)
	}
}

func TestTransportClientRPCErrorNullResultAndDecodeError(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newTransportPipeHarness()
	defer func() { _ = h.client.Close() }()

	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		br := bufio.NewReader(h.srvIn)

		req1 := readClientRequest(t, br)
		rpcErr := pluginapi.NewRPCErrorWithData(pluginapi.ErrCodeUnavailable, "backend down", map[string]int{"retry_ms": 50})
		h.writeFrame(t, pluginapi.NewErrorResponse(req1.ID, rpcErr))

		req2 := readClientRequest(t, br)
		h.writeFrame(t, pluginapi.Response{
			JSONRPC: pluginapi.JSONRPCVersion,
			ID:      req2.ID,
			Result:  json.RawMessage("null"),
		})

		req3 := readClientRequest(t, br)
		resp3, _ := pluginapi.NewResultResponse(req3.ID, "not-an-object")
		h.writeFrame(t, resp3)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := h.client.Call(ctx, "test/fail", nil, nil)
	var gotRPC *pluginapi.RPCError
	if !errors.As(err, &gotRPC) || gotRPC.Code != pluginapi.ErrCodeUnavailable || gotRPC.Message != "backend down" || !strings.Contains(string(gotRPC.Data), "retry_ms") {
		t.Fatalf("expected *pluginapi.RPCError with data, got %T %v", err, err)
	}

	out := map[string]string{"keep": "yes"}
	if err := h.client.Call(ctx, "test/null", nil, &out); err != nil {
		t.Fatalf("null result call failed: %v", err)
	}
	if out["keep"] != "yes" {
		t.Fatalf("null result should leave out untouched, got %+v", out)
	}

	var obj struct {
		Count int `json:"count"`
	}
	if err := h.client.Call(ctx, "test/bad-decode", nil, &obj); !errors.Is(err, ErrProtocol) {
		t.Fatalf("decode mismatch err = %v, want ErrProtocol", err)
	}

	if err := h.client.Call(ctx, "   ", nil, nil); !errors.Is(err, ErrProtocol) {
		t.Fatalf("empty method err = %v, want ErrProtocol", err)
	}
	if err := h.client.Notify(ctx, "", nil); !errors.Is(err, ErrProtocol) {
		t.Fatalf("empty notify method err = %v, want ErrProtocol", err)
	}

	<-doneSrv
}

func TestTransportClientCancelSendsCancelNotificationAndIgnoresLateResponse(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newTransportPipeHarness()
	defer func() { _ = h.client.Close() }()

	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		br := bufio.NewReader(h.srvIn)

		slowReq := readClientRequest(t, br)
		cancelReq := readClientRequest(t, br)
		if !cancelReq.IsNotification() || cancelReq.Method != pluginapi.MethodCancel {
			t.Errorf("expected plugin/cancel notification, got %+v", cancelReq)
		}
		var cp pluginapi.CancelParams
		if err := json.Unmarshal(cancelReq.Params, &cp); err != nil {
			t.Errorf("unmarshal cancel params: %v", err)
		}
		if strings.TrimSpace(string(cp.ID)) != strings.TrimSpace(string(slowReq.ID)) {
			t.Errorf("cancel id = %s, want %s", string(cp.ID), string(slowReq.ID))
		}

		// Send late response to the canceled request; transport must stay healthy.
		lateResp, _ := pluginapi.NewResultResponse(slowReq.ID, map[string]bool{"late": true})
		h.writeFrame(t, lateResp)

		okReq := readClientRequest(t, br)
		okResp, _ := pluginapi.NewResultResponse(okReq.ID, map[string]bool{"ok": true})
		h.writeFrame(t, okResp)
	}()

	slowCtx, slowCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	err := h.client.Call(slowCtx, "test/slow", nil, nil)
	slowCancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled call err = %v, want DeadlineExceeded", err)
	}

	var res map[string]bool
	if err := h.client.Call(context.Background(), "test/after-cancel", nil, &res); err != nil || !res["ok"] {
		t.Fatalf("subsequent call after cancel failed: res=%+v err=%v", res, err)
	}
	<-doneSrv
}

func TestTransportClientProtocolErrorsTerminatePendingCalls(t *testing.T) {
	cases := []struct {
		name  string
		frame string
	}{
		{name: "invalid_json", frame: "{broken\n"},
		{name: "wrong_jsonrpc_version", frame: `{"jsonrpc":"1.0","id":1,"result":{}}` + "\n"},
		{name: "missing_response_id", frame: `{"jsonrpc":"2.0","result":{}}` + "\n"},
		{name: "null_response_id", frame: `{"jsonrpc":"2.0","id":null,"result":{}}` + "\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer goleak.VerifyNone(t)

			readErrCh := make(chan error, 1)
			h := newTransportPipeHarness(ClientOptions{
				OnReadError: func(err error) { readErrCh <- err },
			})
			defer func() { _ = h.client.Close() }()

			go func() {
				br := bufio.NewReader(h.srvIn)
				_ = readClientRequest(t, br)
				h.writeRaw(t, tc.frame)
			}()

			err := h.client.Call(context.Background(), "test/op", nil, nil)
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("Call err = %v, want ErrProtocol", err)
			}
			select {
			case rerr := <-readErrCh:
				if !errors.Is(rerr, ErrProtocol) {
					t.Fatalf("OnReadError = %v, want ErrProtocol", rerr)
				}
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for OnReadError")
			}
			select {
			case <-h.client.Done():
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for Done()")
			}
			// Subsequent calls must also report the recorded terminal error.
			if err := h.client.Call(context.Background(), "test/after", nil, nil); !errors.Is(err, ErrProtocol) {
				t.Fatalf("post-protocol-error Call = %v, want ErrProtocol", err)
			}
		})
	}
}

func TestTransportClientFrameSizeLimits(t *testing.T) {
	defer goleak.VerifyNone(t)

	readErrCh := make(chan error, 1)
	h := newTransportPipeHarness(ClientOptions{
		MaxFrameBytes: 128,
		OnReadError:   func(err error) { readErrCh <- err },
	})
	defer func() { _ = h.client.Close() }()

	// Outbound frame exceeding MaxFrameBytes fails without closing the transport.
	bigPayload := map[string]string{"data": strings.Repeat("x", 256)}
	if err := h.client.Call(context.Background(), "test/oversized-out", bigPayload, nil); !errors.Is(err, pluginapi.ErrFrameTooLarge) {
		t.Fatalf("outbound oversized err = %v, want ErrFrameTooLarge", err)
	}

	// Transport is still open; send a valid request and reply with an oversized frame.
	go func() {
		br := bufio.NewReader(h.srvIn)
		req := readClientRequest(t, br)
		h.writeRaw(t, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":"`+strings.Repeat("y", 256)+`"}`+"\n")
	}()

	if err := h.client.Call(context.Background(), "test/oversized-in", nil, nil); !errors.Is(err, pluginapi.ErrFrameTooLarge) {
		t.Fatalf("inbound oversized err = %v, want ErrFrameTooLarge", err)
	}
	select {
	case rerr := <-readErrCh:
		if !errors.Is(rerr, pluginapi.ErrFrameTooLarge) {
			t.Fatalf("OnReadError = %v, want ErrFrameTooLarge", rerr)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for OnReadError on oversized frame")
	}
}

func TestTransportClientEOFCloseOrderAndNilStreams(t *testing.T) {
	defer goleak.VerifyNone(t)

	var (
		orderMu    sync.Mutex
		order      []string
		readErrHit bool
	)
	h := newTransportPipeHarness(ClientOptions{
		OnReadError: func(_ error) {
			orderMu.Lock()
			readErrHit = true
			orderMu.Unlock()
		},
		Closer: func() error {
			orderMu.Lock()
			order = append(order, "closer")
			orderMu.Unlock()
			return nil
		},
		PostClose: func() {
			orderMu.Lock()
			order = append(order, "post_close")
			orderMu.Unlock()
		},
	})

	go func() {
		br := bufio.NewReader(h.srvIn)
		_ = readClientRequest(t, br)
		_ = h.srvOut.Close()
	}()

	if err := h.client.Call(context.Background(), "test/eof", nil, nil); !errors.Is(err, ErrTransportClosed) {
		t.Fatalf("EOF Call err = %v, want ErrTransportClosed", err)
	}
	select {
	case <-h.client.Done():
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Done() on EOF")
	}
	if err := h.client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close must be idempotent.
	if err := h.client.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	orderMu.Lock()
	gotOrder := append([]string(nil), order...)
	gotReadErr := readErrHit
	orderMu.Unlock()
	if gotReadErr {
		t.Fatal("clean EOF should not invoke OnReadError")
	}
	if len(gotOrder) != 2 || gotOrder[0] != "closer" || gotOrder[1] != "post_close" {
		t.Fatalf("unexpected close hook order: %v", gotOrder)
	}

	nilClient := NewClient(nil, nil)
	select {
	case <-nilClient.Done():
	case <-time.After(time.Second):
		t.Fatal("nil reader client did not terminate")
	}
	if err := nilClient.Call(context.Background(), "test/nil", nil, nil); !errors.Is(err, ErrTransportClosed) {
		t.Fatalf("nil client Call err = %v, want ErrTransportClosed", err)
	}
	if err := nilClient.Close(); err != nil {
		t.Fatalf("nil client Close: %v", err)
	}
}
