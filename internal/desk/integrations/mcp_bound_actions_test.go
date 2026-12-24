package integrations

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
)

func TestMCPBoundActions(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	for _, tt := range []struct {
		name string
		test func(*testing.T, *pgxpool.Pool, *MCPBoundActionStore)
	}{
		{"fail closed", testBoundActionApproval},
		{"concurrent and durable replay", testBoundActionReplay},
		{"uncertain delivery and reconciliation", testBoundActionReconciliation},
		{"interrupted delivery", testBoundActionInterruption},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, pool := suite.Database(t, desktest.Project)
			var version int
			if err := pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer / 10000").Scan(&version); err != nil || version != 17 {
				t.Fatalf("PostgreSQL major version = %d, error = %v, want 17", version, err)
			}
			tt.test(t, pool, NewMCPBoundActionStore(pool))
		})
	}
}

func boundActionTestRequest() PublicationRequest {
	return PublicationRequest{
		TargetSystem: "jira-prod", RecipientRef: "SUP-15", Text: "Verified in release 2.4.",
		ResultRef: "res-1", ResultRevision: 7, PermissionDigest: "current-permissions",
		ToolSchemaSHA256: strings.Repeat("a", 64),
	}
}

func approveBoundAction(t *testing.T, store *MCPBoundActionStore, req PublicationRequest) BoundPublicationApproval {
	t.Helper()
	approval, err := store.Approve(t.Context(), AcceptanceOriginHumanDirect, "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	return approval
}

func testBoundActionApproval(t *testing.T, pool *pgxpool.Pool, store *MCPBoundActionStore) {
	ctx, req := t.Context(), boundActionTestRequest()
	for _, origin := range []AcceptanceOrigin{"", AcceptanceOriginDelegatedAuto, "assistant_relay"} {
		if _, err := store.Approve(ctx, origin, "alice", req); !errors.Is(err, ErrHumanDirectRequired) {
			t.Errorf("approve %q: %v", origin, err)
		}
	}
	for _, field := range []func(*PublicationRequest){
		func(r *PublicationRequest) { r.ToolSchemaSHA256 = "" },
		func(r *PublicationRequest) { r.PermissionDigest = "" },
	} {
		incomplete := req
		field(&incomplete)
		if _, err := store.Approve(ctx, AcceptanceOriginHumanDirect, "alice", incomplete); !errors.Is(err, ErrApprovalInvalidated) {
			t.Errorf("approve incomplete request: %v", err)
		}
	}
	var calls int
	send := func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
		calls++
		return PublicationDeliverResult{ExternalMessageID: "comment-1"}, nil
	}
	local, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", time.Now(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Execute(ctx, local.BindingSHA256, req, send); !errors.Is(err, ErrApprovalInvalidated) {
		t.Fatalf("execute without stored approval: %v", err)
	}
	approved := approveBoundAction(t, store, req)
	same, err := store.Approve(ctx, AcceptanceOriginHumanDirect, "bob", req)
	if err != nil || same != approved {
		t.Fatalf("repeated approval = %+v, %v, want %+v", same, err, approved)
	}
	for name, mutate := range map[string]func(*PublicationRequest){
		"target":      func(r *PublicationRequest) { r.TargetSystem = "jira-dev" },
		"recipient":   func(r *PublicationRequest) { r.RecipientRef = "SUP-16" },
		"whitespace":  func(r *PublicationRequest) { r.RecipientRef += " " },
		"text":        func(r *PublicationRequest) { r.Text += " " },
		"result ref":  func(r *PublicationRequest) { r.ResultRef = "res-2" },
		"revision":    func(r *PublicationRequest) { r.ResultRevision++ },
		"permissions": func(r *PublicationRequest) { r.PermissionDigest += "-changed" },
		"schema pin":  func(r *PublicationRequest) { r.ToolSchemaSHA256 = strings.Repeat("b", 64) },
	} {
		changed := req
		mutate(&changed)
		if _, err := store.Execute(ctx, approved.BindingSHA256, changed, send); !errors.Is(err, ErrApprovalInvalidated) {
			t.Errorf("execute with changed %s: %v", name, err)
		}
	}
	testBoundApprovalTampering(t, pool, store, approved.BindingSHA256, req, send)
	if err := store.Revoke(ctx, approved.BindingSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, AcceptanceOriginHumanDirect, "alice", req); !errors.Is(err, ErrApprovalInvalidated) {
		t.Errorf("reissue revoked approval: %v", err)
	}
	if _, err := store.Execute(ctx, approved.BindingSHA256, req, send); !errors.Is(err, ErrApprovalInvalidated) {
		t.Errorf("execute revoked approval: %v", err)
	}
	if out, found, err := store.Status(ctx, approved.BindingSHA256); found || err != nil || calls != 0 {
		t.Fatalf("invalid requests: outcome = %+v, found = %v, error = %v, sends = %d", out, found, err, calls)
	}
}

func testBoundApprovalTampering(t *testing.T, pool *pgxpool.Pool, store *MCPBoundActionStore, digest string, req PublicationRequest, send MCPBoundActionSender) {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, "UPDATE mcp_bound_publication_approval SET origin = 'delegated_auto' WHERE payload_digest = $1", digest); err == nil {
		t.Fatal("PostgreSQL accepted a nonhuman approval")
	}
	otherDigest := strings.Repeat("a", 64)
	if _, err := pool.Exec(ctx, "UPDATE mcp_bound_publication_approval SET payload_digest = $2 WHERE payload_digest = $1", digest, otherDigest); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Execute(ctx, otherDigest, req, send); !errors.Is(err, ErrApprovalInvalidated) {
		t.Errorf("execute with stored digest mismatch: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE mcp_bound_publication_approval SET payload_digest = $2, recipient_ref = 'SUP-other' WHERE payload_digest = $1", otherDigest, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Execute(ctx, digest, req, send); !errors.Is(err, ErrApprovalInvalidated) {
		t.Errorf("execute with stored tuple mismatch: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE mcp_bound_publication_approval SET recipient_ref = $2 WHERE payload_digest = $1", digest, req.RecipientRef); err != nil {
		t.Fatal(err)
	}
}

func testBoundActionReplay(t *testing.T, pool *pgxpool.Pool, store *MCPBoundActionStore) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req := boundActionTestRequest()
	approved := approveBoundAction(t, store, req)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	send := func(ctx context.Context, approval BoundPublicationApproval, got PublicationRequest) (PublicationDeliverResult, error) {
		if approval != approved || got != req || calls.Add(1) != 1 {
			return PublicationDeliverResult{}, errors.New("unexpected duplicate or modified send")
		}
		close(entered)
		select {
		case <-release:
			return PublicationDeliverResult{ExternalMessageID: "comment-1"}, nil
		case <-ctx.Done():
			return PublicationDeliverResult{}, ctx.Err()
		}
	}
	type execution struct {
		out PublicationOutcome
		err error
	}
	results := make(chan execution, 2)
	run := func(executor *MCPBoundActionStore) {
		out, err := executor.Execute(ctx, approved.BindingSHA256, req, send)
		results <- execution{out, err}
	}
	go run(store)
	select {
	case <-entered:
	case result := <-results:
		t.Fatalf("first action finished before send: %+v", result)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := NewMCPBoundActionStore(pool)
	unknown, found, err := other.Status(ctx, approved.BindingSHA256)
	if err != nil || !found || !unknown.ReconcileRequired || unknown.Attempts != 1 {
		t.Fatalf("action was not durably reserved before send: %+v, %v, %v", unknown, found, err)
	}
	if _, err := other.ReconcileUnknown(ctx, unknown, false, ""); err == nil {
		t.Fatal("reconciled a running send")
	} else {
		var dbErr *pgconn.PgError
		if !errors.As(err, &dbErr) || dbErr.Code != "55P03" {
			t.Fatalf("reconcile during send: %v", err)
		}
	}
	go run(other)
	close(release)
	replays := 0
	for range 2 {
		result := <-results
		if result.err != nil || result.out.Status != PublicationStatusDelivered ||
			result.out.Attempts != 1 || result.out.ExternalMessageID != "comment-1" {
			t.Fatalf("execute = %+v, %v", result.out, result.err)
		}
		if result.out.IdempotentReplay {
			replays++
		}
	}
	if replays != 1 || calls.Load() != 1 {
		t.Fatalf("replays = %d, sends = %d", replays, calls.Load())
	}
	assertBoundActionEcho(t, other, req.TargetSystem, req.RecipientRef, "comment-1", "edited text", true)
	assertBoundActionEcho(t, other, "jira-dev", req.RecipientRef, "comment-1", req.Text, false)
	assertBoundActionEcho(t, other, req.TargetSystem, "SUP-16", "comment-1", req.Text, false)
}

func testBoundActionReconciliation(t *testing.T, pool *pgxpool.Pool, store *MCPBoundActionStore) {
	ctx, req := t.Context(), boundActionTestRequest()
	approval := approveBoundAction(t, store, req)
	var calls int
	send := func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
		calls++
		return PublicationDeliverResult{}, context.DeadlineExceeded
	}
	first, err := store.Execute(ctx, approval.BindingSHA256, req, send)
	if !errors.Is(err, ErrPublicationReconcileRequired) || !errors.Is(err, context.DeadlineExceeded) ||
		first.Status != PublicationStatusUnknown || !first.ReconcileRequired || first.Attempts != 1 {
		t.Fatalf("timeout outcome = %+v, %v", first, err)
	}
	other := NewMCPBoundActionStore(pool)
	replay, err := other.Execute(ctx, approval.BindingSHA256, req, send)
	if !errors.Is(err, ErrPublicationReconcileRequired) || !replay.IdempotentReplay || calls != 1 {
		t.Fatalf("uncertain replay = %+v, %v, sends = %d", replay, err, calls)
	}
	assertBoundActionEcho(t, other, req.TargetSystem, req.RecipientRef, "", req.Text, true)
	assertBoundActionEcho(t, other, req.TargetSystem, req.RecipientRef, "", "different text", false)
	failed, err := other.ReconcileUnknown(ctx, first, false, "")
	if err != nil || failed.Status != PublicationStatusFailed || failed.ReconcileRequired {
		t.Fatalf("reconcile confirmed absence = %+v, %v", failed, err)
	}
	assertBoundActionEcho(t, other, req.TargetSystem, req.RecipientRef, "", req.Text, false)
	second, err := store.Execute(ctx, approval.BindingSHA256, req, send)
	if !errors.Is(err, ErrPublicationReconcileRequired) || second.Attempts != 2 || calls != 2 {
		t.Fatalf("second attempt = %+v, %v, sends = %d", second, err, calls)
	}
	if _, err := other.ReconcileUnknown(ctx, first, false, ""); err == nil {
		t.Fatal("stale reconciliation changed the second attempt")
	}
	if _, err := other.ReconcileUnknown(ctx, second, true, ""); err == nil {
		t.Fatal("confirmed delivery without a message ID")
	}
	delivered, err := other.ReconcileUnknown(ctx, second, true, "comment-2")
	if err != nil || delivered.Status != PublicationStatusDelivered || delivered.ReconcileRequired {
		t.Fatalf("reconcile confirmed delivery = %+v, %v", delivered, err)
	}
	replay, err = store.Execute(ctx, approval.BindingSHA256, req, send)
	if err != nil || !replay.IdempotentReplay || replay.Status != PublicationStatusDelivered ||
		replay.ExternalMessageID != "comment-2" || calls != 2 {
		t.Fatalf("reconciled replay = %+v, %v, sends = %d", replay, err, calls)
	}
	assertBoundActionEcho(t, store, req.TargetSystem, req.RecipientRef, "comment-2", "", true)
}

func testBoundActionInterruption(t *testing.T, pool *pgxpool.Pool, store *MCPBoundActionStore) {
	ctx, req := t.Context(), boundActionTestRequest()
	approval := approveBoundAction(t, store, req)
	func() {
		defer func() {
			if recover() != "sender interrupted" {
				t.Fatal("expected interrupted sender")
			}
		}()
		_, _ = store.Execute(ctx, approval.BindingSHA256, req,
			func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
				panic("sender interrupted")
			})
	}()
	other := NewMCPBoundActionStore(pool)
	out, err := other.Execute(ctx, approval.BindingSHA256, req,
		func(context.Context, BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
			t.Fatal("interrupted publication was sent again")
			return PublicationDeliverResult{}, nil
		})
	if !errors.Is(err, ErrPublicationReconcileRequired) || !out.IdempotentReplay ||
		out.Status != PublicationStatusUnknown || out.Attempts != 1 {
		t.Fatalf("interrupted attempt replay = %+v, %v", out, err)
	}
}

func assertBoundActionEcho(t *testing.T, store *MCPBoundActionStore, target, recipient, messageID, text string, want bool) {
	t.Helper()
	if got, err := store.IsEcho(t.Context(), target, recipient, messageID, text); err != nil || got != want {
		t.Fatalf("IsEcho(%q, %q, %q, %q) = %v, %v, want %v", target, recipient, messageID, text, got, err, want)
	}
}
