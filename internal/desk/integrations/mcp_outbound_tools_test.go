package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
)

func TestMCPOutboundTools(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	for _, tc := range []struct {
		name string
		test func(*testing.T, *pgxpool.Pool)
	}{
		{"discovery and fail closed", testMCPPublishApproval},
		{"concurrent and durable replay", testMCPPublishReplay},
		{"uncertain delivery", testMCPPublishUnknown},
		{"live binding changes before send", testMCPPublishBindingChange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pool := suite.Database(t, desktest.Project)
			var version int
			if err := pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer / 10000").Scan(&version); err != nil || version != 17 {
				t.Fatalf("PostgreSQL major version = %d, error = %v, want 17", version, err)
			}
			tc.test(t, pool)
		})
	}
}

func testMCPPublishApproval(t *testing.T, pool *pgxpool.Pool) {
	store, req := NewMCPBoundActionStore(pool), boundActionTestRequest()
	state := mcpPublishTestState(req)
	var sends atomic.Int32
	actions := MCPOutboundActions{
		Store: store,
		Resolve: func(ctx context.Context, _ PublicationRequest) (MCPPublicationState, error) {
			if !deskkit.PrincipalFromContext(ctx).IsOperator() {
				return MCPPublicationState{}, errors.New("caller may not publish")
			}
			return state, nil
		},
		Send: func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
			sends.Add(1)
			return PublicationDeliverResult{ExternalMessageID: "unexpected"}, nil
		},
	}
	h := (MCP[struct{}]{OutboundActions: &actions}).Handler()
	testMCPPublishDiscovery(t, h, actions)

	if _, err := store.Approve(t.Context(), AcceptanceOriginDelegatedAuto, "automation", req); !errors.Is(err, ErrHumanDirectRequired) {
		t.Fatalf("automated approval returned %v", err)
	}
	approval, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", time.Now(), req)
	if err != nil {
		t.Fatal(err)
	}
	in := mcpPublishTestInput(approval.BindingSHA256, req)
	forged := mcpPublishTestCall(t, struct {
		mcpPublishActionInput
		Origin     string `json:"origin"`
		ApprovedBy string `json:"approved_by"`
	}{in, "human_direct", "alice"})
	result := mcpPublishTestResponse(t, mcpPublishTestPost(t.Context(), h, forged))
	if !result.IsError {
		t.Fatal("client-supplied approval enabled publication")
	}
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	approveBoundAction(t, store, req)
	assertMCPPublishError(t, mcpPublishTestResponse(t, mcpPublishTestPost(context.Background(), h, mcpPublishTestCall(t, in))), "approval_unavailable")
	testMCPPublishMismatches(t, h, in, &state)

	// Bypass the database constraint in this isolated test database to verify
	// that the runtime also rejects a stored approval with nonhuman provenance.
	if _, err := pool.Exec(t.Context(), `ALTER TABLE mcp_bound_publication_approval
		DROP CONSTRAINT mcp_bound_publication_approval_origin_check`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE mcp_bound_publication_approval SET origin = 'delegated_auto' WHERE payload_digest = $1`, in.PayloadDigest); err != nil {
		t.Fatal(err)
	}
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	if _, err := pool.Exec(t.Context(), `UPDATE mcp_bound_publication_approval SET origin = 'human_direct' WHERE payload_digest = $1`, in.PayloadDigest); err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(t.Context(), in.PayloadDigest); err != nil {
		t.Fatal(err)
	}
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	if out, found, err := store.Status(t.Context(), in.PayloadDigest); err != nil || found || sends.Load() != 0 {
		t.Fatalf("rejected requests recorded an attempt or sent: %+v, found %t, sends %d, error %v", out, found, sends.Load(), err)
	}
}

func testMCPPublishDiscovery(t *testing.T, h http.Handler, actions MCPOutboundActions) {
	t.Helper()
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	tools := mcpTestDecodeResult[mcp.ListToolsResult](t, mcpPublishTestPost(t.Context(), h, list))
	index := slices.IndexFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == MCPToolPublishAction })
	if index < 0 {
		t.Fatal("configured publication tool missing from tools/list")
	}
	annotations := tools.Tools[index].Annotations
	if annotations == nil || annotations.ReadOnlyHint || !annotations.IdempotentHint || annotations.OpenWorldHint == nil || !*annotations.OpenWorldHint {
		t.Fatalf("unexpected publication annotations: %+v", annotations)
	}
	actions.Resolve = nil
	disabled := (MCP[struct{}]{OutboundActions: &actions}).Handler()
	for _, response := range []*httptest.ResponseRecorder{
		mcpPublishTestPost(t.Context(), disabled, list),
		mcpTestExternalRequest(t, h, mcpTestExternalPolicy(), list),
	} {
		tools := mcpTestDecodeResult[mcp.ListToolsResult](t, response)
		if slices.ContainsFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == MCPToolPublishAction }) {
			t.Fatalf("publication tool visible without access: %s", response.Body)
		}
	}
	call := mcpPublishTestCall(t, mcpPublishActionInput{})
	if w := mcpTestExternalRequest(t, h, mcpTestExternalPolicy(), call); w.Code != http.StatusForbidden {
		t.Fatalf("external publication returned HTTP %d: %s", w.Code, w.Body)
	}
}

func testMCPPublishMismatches(t *testing.T, h http.Handler, in mcpPublishActionInput, state *MCPPublicationState) {
	t.Helper()
	for _, tc := range []struct {
		name   string
		change func(*mcpPublishActionInput)
		code   string
	}{
		{"malformed digest", func(in *mcpPublishActionInput) { in.PayloadDigest = "invalid" }, "invalid_payload_digest"},
		{"other digest", func(in *mcpPublishActionInput) { in.PayloadDigest = strings.Repeat("f", 64) }, "approval_unavailable"},
		{"target", func(in *mcpPublishActionInput) { in.TargetSystem += "-test" }, "approval_unavailable"},
		{"recipient", func(in *mcpPublishActionInput) { in.RecipientRef += " " }, "approval_unavailable"},
		{"text", func(in *mcpPublishActionInput) { in.Text += "\n" }, "approval_unavailable"},
		{"result", func(in *mcpPublishActionInput) { in.ResultRef += "-other" }, "approval_unavailable"},
		{"revision", func(in *mcpPublishActionInput) { in.ResultRevision++ }, "approval_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := in
			tc.change(&changed)
			assertMCPPublishError(t, mcpPublishTestInvoke(t, h, changed), tc.code)
		})
	}
	original := *state
	state.ResultRevision++
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	*state = original
	state.PermissionDigest = "changed-permissions"
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	*state = original
	state.ToolSchemaSHA256 = strings.Repeat("b", 64)
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
	*state = original
}

func testMCPPublishReplay(t *testing.T, pool *pgxpool.Pool) {
	store, req := NewMCPBoundActionStore(pool), boundActionTestRequest()
	approval := approveBoundAction(t, store, req)
	in := mcpPublishTestInput(approval.BindingSHA256, req)
	var sends atomic.Int32
	send := func(_ context.Context, gotApproval BoundPublicationApproval, gotReq PublicationRequest) (PublicationDeliverResult, error) {
		sends.Add(1)
		if gotApproval != approval || gotReq != req {
			t.Errorf("adapter received altered approval or payload: %+v, %+v", gotApproval, gotReq)
		}
		return PublicationDeliverResult{ExternalMessageID: "external-15"}, nil
	}
	h := mcpPublishTestHandler(store, req, send)
	other := mcpPublishTestHandler(NewMCPBoundActionStore(pool), req, send)
	body := mcpPublishTestCall(t, in)
	var wg sync.WaitGroup
	var responses [6]*httptest.ResponseRecorder
	start := make(chan struct{})
	for i := range responses {
		wg.Go(func() {
			<-start
			handler := h
			if i%2 == 0 {
				handler = other
			}
			responses[i] = mcpPublishTestPost(t.Context(), handler, body)
		})
	}
	close(start)
	wg.Wait()
	firstDeliveries := 0
	for _, response := range responses {
		out := mcpPublishTestOutcome(t, mcpPublishTestResponse(t, response))
		if out.Attempts != 1 || out.BindingSHA256 != approval.BindingSHA256 {
			t.Fatalf("bad concurrent result: %+v", out)
		}
		switch out.Status {
		case PublicationStatusDelivered:
			if out.ExternalMessageID != "external-15" || out.ReconcileRequired {
				t.Fatalf("bad delivery result: %+v", out)
			}
			if !out.IdempotentReplay {
				firstDeliveries++
			}
		case PublicationStatusUnknown:
			if !out.ReconcileRequired || !out.IdempotentReplay || out.ExternalMessageID != "" {
				t.Fatalf("bad concurrent reservation result: %+v", out)
			}
		default:
			t.Fatalf("unexpected concurrent result: %+v", out)
		}
	}
	restarted := mcpPublishTestHandler(NewMCPBoundActionStore(pool), req, send)
	out := mcpPublishTestOutcome(t, mcpPublishTestInvoke(t, restarted, in))
	if firstDeliveries != 1 || sends.Load() != 1 || !out.IdempotentReplay || out.Attempts != 1 || out.Status != PublicationStatusDelivered || out.ExternalMessageID != "external-15" {
		t.Fatalf("replay = %+v, first deliveries = %d, sends = %d", out, firstDeliveries, sends.Load())
	}
	in.Text += " changed"
	assertMCPPublishError(t, mcpPublishTestInvoke(t, restarted, in), "approval_unavailable")
}

func testMCPPublishUnknown(t *testing.T, pool *pgxpool.Pool) {
	store, req := NewMCPBoundActionStore(pool), boundActionTestRequest()
	approval := approveBoundAction(t, store, req)
	in := mcpPublishTestInput(approval.BindingSHA256, req)
	var sends atomic.Int32
	send := func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
		sends.Add(1)
		return PublicationDeliverResult{}, errors.New("connector details should stay private")
	}
	for i := range 2 {
		h := mcpPublishTestHandler(NewMCPBoundActionStore(pool), req, send)
		response := mcpPublishTestPost(t.Context(), h, mcpPublishTestCall(t, in))
		if strings.Contains(response.Body.String(), "connector details") {
			t.Fatal("publication response leaked adapter error")
		}
		out := mcpPublishTestOutcome(t, mcpPublishTestResponse(t, response))
		if out.Status != PublicationStatusUnknown || !out.ReconcileRequired || out.IdempotentReplay != (i == 1) ||
			out.Attempts != 1 || out.ExternalMessageID != "" || sends.Load() != 1 {
			t.Fatalf("call %d: result %+v, sends %d", i+1, out, sends.Load())
		}
	}
}

func testMCPPublishBindingChange(t *testing.T, pool *pgxpool.Pool) {
	store, req := NewMCPBoundActionStore(pool), boundActionTestRequest()
	approval := approveBoundAction(t, store, req)
	state := mcpPublishTestState(req)
	var checks atomic.Int32
	actions := MCPOutboundActions{
		Store: store,
		Resolve: func(context.Context, PublicationRequest) (MCPPublicationState, error) {
			current := state
			if checks.Add(1) > 1 {
				current.PermissionDigest = "changed-permissions"
			}
			return current, nil
		},
		Send: func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
			t.Error("delivery used a stale binding")
			return PublicationDeliverResult{ExternalMessageID: "unexpected"}, nil
		},
	}
	h := (MCP[struct{}]{OutboundActions: &actions}).Handler()
	in := mcpPublishTestInput(approval.BindingSHA256, req)
	out := mcpPublishTestOutcome(t, mcpPublishTestInvoke(t, h, in))
	if out.Status != PublicationStatusUnknown || !out.ReconcileRequired || out.Attempts != 1 || checks.Load() != 2 {
		t.Fatalf("changed binding outcome: %+v, checks %d", out, checks.Load())
	}
	assertMCPPublishError(t, mcpPublishTestInvoke(t, h, in), "approval_unavailable")
}

func mcpPublishTestState(req PublicationRequest) MCPPublicationState {
	return MCPPublicationState{
		ResultRevision: req.ResultRevision, PermissionDigest: req.PermissionDigest, ToolSchemaSHA256: req.ToolSchemaSHA256,
	}
}

func mcpPublishTestHandler(store *MCPBoundActionStore, req PublicationRequest, send MCPBoundActionSender) http.Handler {
	actions := &MCPOutboundActions{
		Store: store,
		Resolve: func(context.Context, PublicationRequest) (MCPPublicationState, error) {
			return mcpPublishTestState(req), nil
		},
		Send: send,
	}
	return (MCP[struct{}]{OutboundActions: actions}).Handler()
}

func mcpPublishTestInput(digest string, req PublicationRequest) mcpPublishActionInput {
	return mcpPublishActionInput{
		PayloadDigest: digest, TargetSystem: req.TargetSystem, RecipientRef: req.RecipientRef,
		Text: req.Text, ResultRef: req.ResultRef, ResultRevision: req.ResultRevision,
	}
}

func mcpPublishTestCall(t *testing.T, input any) string {
	t.Helper()
	args, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + MCPToolPublishAction + `","arguments":` + string(args) + `}}`
}

func mcpPublishTestPost(ctx context.Context, h http.Handler, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

type mcpPublishTestResult struct {
	IsError           bool            `json:"isError"`
	StructuredContent json.RawMessage `json:"structuredContent"`
}

func mcpPublishTestResponse(t *testing.T, w *httptest.ResponseRecorder) mcpPublishTestResult {
	t.Helper()
	return mcpTestDecodeResult[mcpPublishTestResult](t, w)
}

func mcpPublishTestInvoke(t *testing.T, h http.Handler, in mcpPublishActionInput) mcpPublishTestResult {
	t.Helper()
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator-1"})
	return mcpPublishTestResponse(t, mcpPublishTestPost(ctx, h, mcpPublishTestCall(t, in)))
}

func assertMCPPublishError(t *testing.T, result mcpPublishTestResult, code string) {
	t.Helper()
	var got struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(result.StructuredContent, &got); !result.IsError || err != nil || got.Code != code {
		t.Fatalf("expected tool error %q, got %+v (%s)", code, result, result.StructuredContent)
	}
}

func mcpPublishTestOutcome(t *testing.T, result mcpPublishTestResult) PublicationOutcome {
	t.Helper()
	var out PublicationOutcome
	if err := json.Unmarshal(result.StructuredContent, &out); result.IsError || err != nil {
		t.Fatalf("expected publication outcome, got %+v (%s)", result, result.StructuredContent)
	}
	return out
}
