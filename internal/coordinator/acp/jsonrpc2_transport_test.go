package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func newJSONRPC2TestPeer(t *testing.T, opts ...ClientOption) (*Client, net.Conn, *bufio.Scanner) {
	t.Helper()
	local, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := NewClient(local, local, opts...)
	t.Cleanup(func() { _ = client.Close() })
	return client, peer, bufio.NewScanner(peer)
}

func writeJSONRPC2TestFrame(t *testing.T, peer io.Writer, frame string) {
	t.Helper()
	if _, err := io.WriteString(peer, frame); err != nil {
		t.Fatalf("write peer frame: %v", err)
	}
}

type jsonrpc2PromptOutcome struct {
	result PromptResult
	err    error
}

func startJSONRPC2TestPrompt(ctx context.Context, client *Client, id string) <-chan jsonrpc2PromptOutcome {
	outcomes := make(chan jsonrpc2PromptOutcome, 1)
	go func() {
		result, err := client.Prompt(ctx, PromptParams{SessionID: id})
		outcomes <- jsonrpc2PromptOutcome{result: result, err: err}
	}()
	return outcomes
}

func TestJSONRPC2TransportCorrelatesConcurrentCalls(t *testing.T) {
	client, peer, scanner := newJSONRPC2TestPeer(t)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	first := startJSONRPC2TestPrompt(ctx, client, "first")
	firstRequest := readServerMessage(t, scanner)

	second := startJSONRPC2TestPrompt(ctx, client, "second")
	secondRequest := readServerMessage(t, scanner)

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelled := startJSONRPC2TestPrompt(cancelCtx, client, "cancelled")
	cancelledRequest := readServerMessage(t, scanner)
	cancel()
	if reply := <-cancelled; !errors.Is(reply.err, context.Canceled) {
		t.Fatalf("cancelled call error = %v", reply.err)
	}

	sentCancel := make(chan error, 1)
	go func() { sentCancel <- client.Cancel(ctx, "cancelled") }()
	notif := readServerMessage(t, scanner)
	if notif.JSONRPC != JSONRPCVersion || notif.Method != MethodSessionCancel || len(notif.ID) != 0 {
		t.Fatalf("invalid cancel notification: %+v", notif)
	}
	if err := <-sentCancel; err != nil {
		t.Fatal(err)
	}

	writeJSONRPC2TestFrame(t, peer, fmt.Sprintf(
		"{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"stopReason\":\"late\"}}\n"+
			"{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32602,\"message\":\"bad prompt\",\"data\":{\"session\":\"second\"}}}\n"+
			"{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"stopReason\":\"end_turn\"}}\n",
		cancelledRequest.ID, secondRequest.ID, firstRequest.ID))

	reply := <-second
	var rpcErr *RPCError
	if !errors.As(reply.err, &rpcErr) || rpcErr.Code != ErrCodeInvalidParams || string(rpcErr.Data) != `{"session":"second"}` {
		t.Fatalf("second call error = %#v", reply.err)
	}
	if reply := <-first; reply.err != nil || reply.result.StopReason != "end_turn" {
		t.Fatalf("first call result = %+v, error = %v", reply.result, reply.err)
	}
}

func TestJSONRPC2TransportRecoversAtNDJSONBoundary(t *testing.T) {
	updates := make(chan string, 2)
	diagnostics := make(chan error, 8)
	client, peer, scanner := newJSONRPC2TestPeer(t,
		WithOnUpdate(func(update SessionUpdate) { updates <- update.SessionID }),
		WithOnReadError(func(err error) { diagnostics <- err }))
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	outcome := startJSONRPC2TestPrompt(ctx, client, "framing")
	request := readServerMessage(t, scanner)
	if request.JSONRPC != JSONRPCVersion || request.Method != MethodSessionPrompt || !hasNonNullID(request.ID) {
		t.Fatalf("invalid prompt request: %+v", request)
	}

	writeJSONRPC2TestFrame(t, peer, " \r\n"+
		"{broken}\n"+
		"{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"id\":true}\n"+
		"{\"jsonrpc\":\"2.0\",\"id\":null,\"result\":{\"stopReason\":\"wrong\"}}\n"+
		"{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"sessionId\":\"one\"}}\r\n"+
		"{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"sessionId\":\"two\"}}\n")
	writeJSONRPC2TestFrame(t, peer, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, request.ID))
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	if reply := <-outcome; reply.err != nil || reply.result.StopReason != "end_turn" {
		t.Fatalf("final frame result = %+v, error = %v", reply.result, reply.err)
	}

	for _, want := range []string{"one", "two"} {
		select {
		case got := <-updates:
			if got != want {
				t.Fatalf("update = %q, want %q", got, want)
			}
		default:
			t.Fatalf("missing update %q", want)
		}
	}
	for i := 0; i < 3; i++ {
		select {
		case err := <-diagnostics:
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("diagnostic = %v, want ErrProtocol", err)
			}
		default:
			t.Fatal("missing protocol diagnostic")
		}
	}
}

func TestJSONRPC2TransportPermissionRequestsFailClosed(t *testing.T) {
	gk := NewGatekeeper(DefaultGatekeeperPolicy(t.TempDir(), "allowed.txt"))
	client, peer, scanner := newJSONRPC2TestPeer(t)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	prompt := startJSONRPC2TestPrompt(ctx, client, "permission")
	request := readServerMessage(t, scanner)
	params := mustMarshal(t, PermissionRequest{
		SessionID: "permission",
		ToolCall: &PermissionToolCall{
			ToolCallID: "edit",
			Kind:       "edit",
			Locations:  []ToolCallLocation{{Path: "blocked.txt"}},
		},
		Options: stdPermOptions(),
	})

	writeJSONRPC2TestFrame(t, peer, fmt.Sprintf(
		"{\"jsonrpc\":\"2.0\",\"id\":%s,\"method\":\"session/request_permission\",\"params\":%s}\n", request.ID, params))
	if response := readServerMessage(t, scanner); string(response.ID) != string(request.ID) ||
		response.Error == nil || response.Error.Code != ErrCodePermissionDenied {
		t.Fatalf("missing fail-closed error for numeric peer ID: %+v", response)
	}

	client.OnPermission(gk.PermissionHandler())
	writeJSONRPC2TestFrame(t, peer,
		"{\"jsonrpc\":\"2.0\",\"id\":\"null-params\",\"method\":\"session/request_permission\",\"params\":null}\n")
	if response := readServerMessage(t, scanner); string(response.ID) != `"null-params"` ||
		response.Error == nil || response.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("invalid permission params response: %+v", response)
	}

	writeJSONRPC2TestFrame(t, peer, fmt.Sprintf(
		"{\"jsonrpc\":\"2.0\",\"id\":-42,\"method\":\"session/request_permission\",\"params\":%s}\n", params))
	response := readServerMessage(t, scanner)
	var permission PermissionResponse
	if err := json.Unmarshal(response.Result, &permission); err != nil {
		t.Fatalf("decode gatekeeper response: %v, RPC error = %v", err, response.Error)
	}
	if string(response.ID) != "-42" || permission.Outcome.Outcome != PermissionOutcomeSelected ||
		permission.Outcome.OptionID != "opt-reject" {
		t.Fatalf("gatekeeper response id = %s, outcome = %+v", response.ID, permission.Outcome)
	}
	if audit := gk.AuditLog(); len(audit) != 1 || audit[0].Allowed {
		t.Fatalf("gatekeeper audit = %+v", audit)
	}
	writeJSONRPC2TestFrame(t, peer, fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}\n", request.ID))
	if reply := <-prompt; reply.err != nil {
		t.Fatalf("prompt after permission requests: %v", reply.err)
	}
}

func TestJSONRPC2TransportEnforcesFrameLimits(t *testing.T) {
	const limit = 128
	client, peer, scanner := newJSONRPC2TestPeer(t, WithMaxFrameBytes(limit))
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if err := client.Cancel(ctx, strings.Repeat("x", limit)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized outgoing frame: %v", err)
	}

	prompt := startJSONRPC2TestPrompt(ctx, client, "limit")
	request := readServerMessage(t, scanner)
	result := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, request.ID)
	writeJSONRPC2TestFrame(t, peer, result+strings.Repeat(" ", limit-len(result))+"\r\n")
	if reply := <-prompt; reply.err != nil {
		t.Fatalf("frame at byte limit with CRLF: %v", reply.err)
	}

	prompt = startJSONRPC2TestPrompt(ctx, client, "limit")
	request = readServerMessage(t, scanner)
	result = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, request.ID)
	writeJSONRPC2TestFrame(t, peer, result+strings.Repeat(" ", limit+1-len(result))+"\n")
	if reply := <-prompt; !errors.Is(reply.err, ErrFrameTooLarge) {
		t.Fatalf("oversized incoming frame: %v", reply.err)
	}
}
