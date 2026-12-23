package integrations

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func mustProjectResult(t *testing.T, in PublishedResultInput) PublishedResult {
	t.Helper()
	res, err := ProjectPublishedResult(in)
	if err != nil {
		t.Fatalf("ProjectPublishedResult: %v", err)
	}
	return res
}

func TestExternalConsumerToolFilteringAndInternalDenial(t *testing.T) {
	allToolNames := []string{
		"sdd_get_spec",
		"sdd_get_adr",
		"sdd_list_adrs",
		"sdd_get_context_pack",
		"sdd_search_context",
		"sdd_propose_note",
		"sdd_propose_signal",
		MCPToolGetResult,
		MCPToolListChanges,
	}
	allMCPTools := make([]*mcp.Tool, 0, len(allToolNames))
	for _, name := range allToolNames {
		allMCPTools = append(allMCPTools, &mcp.Tool{Name: name})
	}

	for _, kind := range []ConsumerKind{ConsumerKindHuman, ConsumerKindService} {
		policy := ExternalConsumerPolicy{
			ProjectID:              "proj-1",
			AudienceID:             "support",
			ConsumerKind:           kind,
			RequireHumanAcceptance: true,
		}
		filteredNames := policy.FilterToolNames(allToolNames)
		if len(filteredNames) != 2 || filteredNames[0] != MCPToolGetResult || filteredNames[1] != MCPToolListChanges {
			t.Fatalf("%s FilterToolNames = %v; want [sdd_get_result sdd_list_changes]", kind, filteredNames)
		}
		filteredTools := policy.FilterMCPTools(allMCPTools)
		if len(filteredTools) != 2 || filteredTools[0].Name != MCPToolGetResult || filteredTools[1].Name != MCPToolListChanges {
			t.Fatalf("%s FilterMCPTools = %+v", kind, filteredTools)
		}
		for _, forbidden := range allToolNames[:7] {
			if err := policy.AuthorizeToolCall(forbidden); !errors.Is(err, ErrExternalConsumerForbidden) {
				t.Fatalf("%s AuthorizeToolCall(%q) = %v; want ErrExternalConsumerForbidden", kind, forbidden, err)
			}
		}
	}

	// Narrow single-scope policy exposes only the granted tool.
	readOnly := ExternalConsumerPolicy{
		ProjectID:    "proj-1",
		AudienceID:   "support",
		ConsumerKind: ConsumerKindHuman,
		Scopes:       []ConsumerScope{ScopeResultRead},
	}
	if got := readOnly.FilterToolNames(allToolNames); len(got) != 1 || got[0] != MCPToolGetResult {
		t.Fatalf("narrow scope tools = %v; want [sdd_get_result]", got)
	}
	if err := readOnly.AuthorizeToolCall(MCPToolListChanges); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("missing changes:read allowed list_changes: %v", err)
	}

	// Unknown elevated scope MUST be rejected.
	elevated := ExternalConsumerPolicy{
		ProjectID:    "proj-1",
		AudienceID:   "support",
		ConsumerKind: ConsumerKindService,
		Scopes:       []ConsumerScope{"mcp:write"},
	}
	if err := elevated.Validate(); err == nil || len(elevated.FilterToolNames(allToolNames)) != 0 {
		t.Fatalf("elevated scope accepted: err=%v tools=%v", err, elevated.FilterToolNames(allToolNames))
	}

	// Revoked policy immediately hides all tools and denies calls.
	revoked := readOnly
	revoked.Revoked = true
	if len(revoked.FilterMCPTools(allMCPTools)) != 0 {
		t.Fatal("revoked consumer still saw tools")
	}
	if err := revoked.AuthorizeToolCall(MCPToolGetResult); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("revoked consumer allowed get_result: %v", err)
	}
}

func TestExternalConsumerNeutralAntiOracleAndScopedLookup(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	policy := ExternalConsumerPolicy{
		ProjectID:              "proj-alpha",
		AudienceID:             "support-eu",
		ConnectionID:           "jira-eu",
		ConsumerKind:           ConsumerKindHuman,
		RequireHumanAcceptance: true,
		FreshnessWindow:        12 * time.Hour,
	}

	humanOK := mustProjectResult(t, basePublishedResultInput(t0))
	autoIn := basePublishedResultInput(t0)
	autoIn.ResultRef = "QA-AUTO"
	autoIn.AcceptanceOrigin = AcceptanceOriginDelegatedAuto
	autoRes := mustProjectResult(t, autoIn)

	withdrawnIn := basePublishedResultInput(t0)
	withdrawnIn.ResultRef = "QA-WITHDRAWN"
	withdrawnIn.Withdrawn = true
	withdrawnRes := mustProjectResult(t, withdrawnIn)

	otherAudienceIn := basePublishedResultInput(t0)
	otherAudienceIn.ResultRef = "QA-OTHER"
	otherAudienceIn.ExternalKey = "BILL-42"
	otherAudienceIn.Summary = "Other organization billing note"
	otherAudienceRes := mustProjectResult(t, otherAudienceIn)

	records := []PublishedResultRecord{
		{Scope: PublishedResultScope{ProjectID: "proj-alpha", AudienceID: "support-eu", ConnectionID: "jira-eu"}, Result: humanOK},
		{Scope: PublishedResultScope{ProjectID: "proj-alpha", AudienceID: "support-eu", ConnectionID: "jira-eu"}, Result: autoRes},
		{Scope: PublishedResultScope{ProjectID: "proj-alpha", AudienceID: "support-eu", ConnectionID: "jira-eu"}, Result: withdrawnRes},
		{Scope: PublishedResultScope{ProjectID: "proj-alpha", AudienceID: "support-us", ConnectionID: "jira-us"}, Result: otherAudienceRes},
		{Scope: PublishedResultScope{ProjectID: "proj-beta", AudienceID: "support-eu", ConnectionID: "jira-eu"}, Result: otherAudienceRes},
	}

	// Unknown, cross-audience, cross-project, delegated_auto under strict policy, and withdrawn MUST return identical JSON.
	unknownResp, err := LookupPublishedResult(policy, records, PublishedResultQuery{ResultRef: "QA-DOES-NOT-EXIST"}, t0)
	if err != nil || unknownResp.Available {
		t.Fatalf("unknown lookup = %+v, %v", unknownResp, err)
	}
	wantRaw, _ := json.Marshal(unknownResp)

	for name, q := range map[string]PublishedResultQuery{
		"other audience":         {ResultRef: "QA-OTHER"},
		"delegated auto blocked": {ResultRef: "QA-AUTO"},
		"withdrawn":              {ResultRef: "QA-WITHDRAWN"},
		"empty query":            {},
	} {
		gotResp, err := LookupPublishedResult(policy, records, q, t0)
		if err != nil {
			t.Fatalf("%s unexpected error: %v", name, err)
		}
		gotRaw, _ := json.Marshal(gotResp)
		if !bytes.Equal(gotRaw, wantRaw) {
			t.Fatalf("%s leaked existence: got %s, want identical %s", name, gotRaw, wantRaw)
		}
	}

	// Scoped lookup by external key BILL-42 resolves ONLY proj-alpha/support-eu/jira-eu, never support-us or proj-beta, and computes aging dynamically.
	found, err := LookupPublishedResult(policy, records, PublishedResultQuery{ExternalKey: "BILL-42"}, t0.Add(20*time.Hour))
	if err != nil || !found.Available || found.Result == nil {
		t.Fatalf("scoped BILL-42 lookup = %+v, %v", found, err)
	}
	if found.Result.ResultRef != "QA-17" || !found.Result.Aging || found.Result.FreshnessWindow != "12h0m0s" {
		t.Fatalf("unexpected scoped result: %+v", found.Result)
	}

	// Revoked consumer is blocked immediately.
	policy.Revoked = true
	if _, err := LookupPublishedResult(policy, records, PublishedResultQuery{ResultRef: "QA-17"}, t0); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("revoked lookup err = %v; want ErrExternalConsumerForbidden", err)
	}
}

func TestExternalConsumerChangeFeedSnapshotCursorAndReset(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	scopeA := PublishedResultScope{ProjectID: "proj-1", AudienceID: "release-bot"}
	scopeB := PublishedResultScope{ProjectID: "proj-1", AudienceID: "other-team"}

	policy := ExternalConsumerPolicy{
		ProjectID:              "proj-1",
		AudienceID:             "release-bot",
		ConsumerKind:           ConsumerKindService,
		RequireHumanAcceptance: true,
		PolicyEpoch:            "v1",
	}

	var feed PublishedChangeFeed
	r1 := mustProjectResult(t, basePublishedResultInput(t0))
	in2 := basePublishedResultInput(t0)
	in2.ResultRef = "QA-18"
	in2.Summary = "Second verified item"
	r2 := mustProjectResult(t, in2)

	autoIn := basePublishedResultInput(t0)
	autoIn.ResultRef = "QA-AUTO"
	autoIn.AcceptanceOrigin = AcceptanceOriginDelegatedAuto
	rAuto := mustProjectResult(t, autoIn)

	otherIn := basePublishedResultInput(t0)
	otherIn.ResultRef = "QA-SECRET"
	rOther := mustProjectResult(t, otherIn)

	feed.Append(scopeA, ChangeOpUpsert, r1)
	feed.Append(scopeA, ChangeOpUpsert, r2)
	feed.Append(scopeA, ChangeOpUpsert, rAuto)
	feed.Append(scopeB, ChangeOpUpsert, rOther)

	// Paginated initial snapshot returns only active human_direct items in scopeA.
	p1, err := feed.ListChanges(policy, "", 1, t0)
	if err != nil || p1.Mode != "snapshot" || p1.ResetRequired || !p1.HasMore || len(p1.Entries) != 1 || p1.Entries[0].ResultRef != "QA-17" {
		t.Fatalf("snapshot page 1 = %+v, %v", p1, err)
	}
	p2, err := feed.ListChanges(policy, p1.NextCursor, 1, t0)
	if err != nil || p2.Mode != "snapshot" || p2.ResetRequired || p2.HasMore || len(p2.Entries) != 1 || p2.Entries[0].ResultRef != "QA-18" {
		t.Fatalf("snapshot page 2 = %+v, %v", p2, err)
	}

	// Append duplicate upsert + withdrawal of QA-17 (tombstone MUST have nil Result and no text).
	r1v2 := r1.ApplyStaleInput(t0.Add(time.Hour))
	r1v2.Revision = 2
	feed.Append(scopeA, ChangeOpUpsert, r1v2)
	feed.Append(scopeA, ChangeOpUpsert, r1v2) // duplicate (QA-17, rev 2, upsert) -> deduplicated
	feed.Append(scopeA, ChangeOpWithdraw, r2.WithdrawnCopy(2, t0.Add(2*time.Hour)))
	feed.Append(scopeA, ChangeOpWithdraw, rAuto.WithdrawnCopy(2, t0.Add(2*time.Hour))) // hidden delegated_auto withdrawal not leaked

	delta, err := feed.ListChanges(policy, p2.NextCursor, 10, t0.Add(2*time.Hour))
	if err != nil || delta.Mode != "delta" || delta.ResetRequired || len(delta.Entries) != 2 {
		t.Fatalf("delta = %+v, %v", delta, err)
	}
	if delta.Entries[0].ResultRef != "QA-17" || delta.Entries[0].Op != ChangeOpUpsert || delta.Entries[0].Result == nil || delta.Entries[0].Result.Acceptance != AcceptanceNeedsRecheck {
		t.Fatalf("delta[0] = %+v", delta.Entries[0])
	}
	if delta.Entries[1].ResultRef != "QA-18" || delta.Entries[1].Op != ChangeOpWithdraw || delta.Entries[1].Result != nil {
		t.Fatalf("withdrawal tombstone must omit result text: %+v", delta.Entries[1])
	}

	// Permission change MUST trigger reset_required (permissions_changed).
	changedPolicy := policy
	changedPolicy.PolicyEpoch = "v2"
	resetPerm, err := feed.ListChanges(changedPolicy, delta.NextCursor, 10, t0)
	if err != nil || !resetPerm.ResetRequired || resetPerm.Mode != "reset_required" || resetPerm.ResetReason != "permissions_changed" {
		t.Fatalf("permission change reset = %+v, %v", resetPerm, err)
	}

	// Expired cursor MUST trigger reset_required (cursor_expired).
	seqLatest := feed.Append(scopeA, ChangeOpUpsert, r1v2)
	feed.TrimBefore(seqLatest)
	resetExpired, err := feed.ListChanges(policy, p2.NextCursor, 10, t0)
	if err != nil || !resetExpired.ResetRequired || resetExpired.ResetReason != "cursor_expired" {
		t.Fatalf("expired cursor reset = %+v, %v", resetExpired, err)
	}

	// Malformed cursor MUST trigger reset_required (invalid_cursor).
	resetBad, err := feed.ListChanges(policy, "not-a-valid-cursor", 10, t0)
	if err != nil || !resetBad.ResetRequired || resetBad.ResetReason != "invalid_cursor" {
		t.Fatalf("invalid cursor reset = %+v, %v", resetBad, err)
	}

	// Revoked policy MUST fail with ErrExternalConsumerForbidden.
	revoked := policy
	revoked.Revoked = true
	if _, err := feed.ListChanges(revoked, delta.NextCursor, 10, t0); !errors.Is(err, ErrExternalConsumerForbidden) {
		t.Fatalf("revoked feed err = %v; want ErrExternalConsumerForbidden", err)
	}
}

func TestBoundPublicationApprovalHumanDirectAndBinding(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	schemaPin := strings.Repeat("a", 64)
	req := PublicationRequest{
		TargetSystem:     "jira",
		RecipientRef:     "BILL-42",
		Text:             "QA-17 rev 3 verified and ready for release review.",
		ResultRef:        "QA-17",
		ResultRevision:   3,
		PermissionDigest: "perm-v1",
		ToolSchemaSHA256: schemaPin,
	}

	// delegated_auto and empty origin MUST be rejected.
	for _, origin := range []AcceptanceOrigin{AcceptanceOriginDelegatedAuto, ""} {
		if _, err := NewBoundPublicationApproval(origin, "alice", t0, req); !errors.Is(err, ErrHumanDirectRequired) {
			t.Fatalf("origin %q err = %v; want ErrHumanDirectRequired", origin, err)
		}
	}

	// Invalid schema pin MUST be rejected.
	badPin := req
	badPin.ToolSchemaSHA256 = "not-sha256"
	if _, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", t0, badPin); err == nil {
		t.Fatal("expected error for invalid tool_schema_sha256")
	}

	approval, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", t0, req)
	if err != nil {
		t.Fatalf("NewBoundPublicationApproval: %v", err)
	}
	if approval.Origin != AcceptanceOriginHumanDirect || approval.TextSHA256 != PublicationTextSHA256(req.Text) || approval.BindingSHA256 == "" {
		t.Fatalf("unexpected approval: %+v", approval)
	}
	if err := approval.Verify(req); err != nil {
		t.Fatalf("Verify exact match: %v", err)
	}

	// Mutating ANY bound tuple field MUST immediately invalidate the approval.
	mutations := map[string]func(*PublicationRequest){
		"target_system":      func(r *PublicationRequest) { r.TargetSystem = "slack" },
		"recipient_ref":      func(r *PublicationRequest) { r.RecipientRef = "BILL-99" },
		"text":               func(r *PublicationRequest) { r.Text += "!" },
		"result_ref":         func(r *PublicationRequest) { r.ResultRef = "QA-18" },
		"result_revision":    func(r *PublicationRequest) { r.ResultRevision = 4 },
		"permission_digest":  func(r *PublicationRequest) { r.PermissionDigest = "perm-v2" },
		"tool_schema_sha256": func(r *PublicationRequest) { r.ToolSchemaSHA256 = strings.Repeat("b", 64) },
	}
	for name, mutate := range mutations {
		mutated := req
		mutate(&mutated)
		if err := approval.Verify(mutated); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("mutating %s: err = %v; want ErrApprovalInvalidated", name, err)
		}
	}

	if err := approval.Revoke().Verify(req); !errors.Is(err, ErrApprovalInvalidated) {
		t.Fatalf("revoked approval verify = %v; want ErrApprovalInvalidated", err)
	}
}

func TestBoundPublicationIdempotencyUnknownAndAntiEcho(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	req := PublicationRequest{
		TargetSystem:   "jira",
		RecipientRef:   "BILL-42",
		Text:           "Published QA-17 rev 1: checks passed, deployment unconfirmed.",
		ResultRef:      "QA-17",
		ResultRevision: 1,
	}
	approval, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", t0, req)
	if err != nil {
		t.Fatalf("NewBoundPublicationApproval: %v", err)
	}

	var tracker BoundPublicationTracker
	var calls atomic.Int32
	sendOnce := func(_ BoundPublicationApproval, _ PublicationRequest) (PublicationDeliverResult, error) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return PublicationDeliverResult{ExternalMessageID: "comment-777"}, nil
	}

	// Concurrent execution of the same bound approval MUST send only once.
	var wg sync.WaitGroup
	outcomes := make([]PublicationOutcome, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			outcomes[idx], errs[idx] = tracker.Execute(approval, req, t0, sendOnce)
		}(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent send calls = %d; want 1", calls.Load())
	}
	for i := range 4 {
		if errs[i] != nil || outcomes[i].Status != PublicationStatusDelivered || outcomes[i].ExternalMessageID != "comment-777" {
			t.Fatalf("outcome[%d] = %+v, %v", i, outcomes[i], errs[i])
		}
	}

	// Sequential replay returns idempotent_replay=true without calling send again.
	replay, err := tracker.Execute(approval, req, t0.Add(time.Minute), sendOnce)
	if err != nil || !replay.IdempotentReplay || calls.Load() != 1 {
		t.Fatalf("replay = %+v, err=%v, calls=%d", replay, err, calls.Load())
	}

	// Anti-echo correlates both by external_message_id and by (target, recipient, text_sha256).
	if !tracker.IsEcho("jira", "BILL-42", "comment-777", "different body") {
		t.Fatal("expected echo match by external_message_id")
	}
	if !tracker.IsEcho("jira", "BILL-42", "", req.Text) {
		t.Fatal("expected echo match by text_sha256")
	}
	if tracker.IsEcho("jira", "BILL-99", "comment-777", req.Text) || tracker.IsEcho("slack", "BILL-42", "comment-777", req.Text) {
		t.Fatal("anti-echo false positive across recipient or system")
	}

	// Uncertain transport response MUST transition to unknown and refuse blind auto-retry.
	reqTimeout := req
	reqTimeout.ResultRevision = 2
	reqTimeout.Text = "Published QA-17 rev 2: awaiting release attestation."
	approvalTimeout, err := NewBoundPublicationApproval(AcceptanceOriginHumanDirect, "alice", t0, reqTimeout)
	if err != nil {
		t.Fatalf("approvalTimeout: %v", err)
	}
	var timeoutCalls atomic.Int32
	timeoutErr := errors.New("context deadline exceeded")
	outUnknown, err := tracker.Execute(approvalTimeout, reqTimeout, t0, func(BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
		timeoutCalls.Add(1)
		return PublicationDeliverResult{Uncertain: true}, timeoutErr
	})
	if !errors.Is(err, timeoutErr) || outUnknown.Status != PublicationStatusUnknown || !outUnknown.ReconcileRequired {
		t.Fatalf("unknown outcome = %+v, %v", outUnknown, err)
	}
	// Blind retry MUST be blocked without invoking send again.
	blockedRetry, err := tracker.Execute(approvalTimeout, reqTimeout, t0.Add(time.Second), func(BoundPublicationApproval, PublicationRequest) (PublicationDeliverResult, error) {
		timeoutCalls.Add(1)
		return PublicationDeliverResult{ExternalMessageID: "dup"}, nil
	})
	if !errors.Is(err, ErrPublicationReconcileRequired) || blockedRetry.Status != PublicationStatusUnknown || timeoutCalls.Load() != 1 {
		t.Fatalf("blind retry on unknown was not blocked: %+v, %v, calls=%d", blockedRetry, err, timeoutCalls.Load())
	}
	// Anti-echo also protects during unknown window via text_sha256.
	if !tracker.IsEcho("jira", "BILL-42", "", reqTimeout.Text) {
		t.Fatal("expected anti-echo protection while attempt is unknown")
	}
	// Operator reconciliation confirms delivery and records external_message_id.
	reconciled, err := tracker.ReconcileUnknown(approvalTimeout.BindingSHA256, true, "comment-888", t0.Add(2*time.Minute))
	if err != nil || reconciled.Status != PublicationStatusDelivered || reconciled.ReconcileRequired || reconciled.ExternalMessageID != "comment-888" {
		t.Fatalf("reconcile = %+v, %v", reconciled, err)
	}
	if !tracker.IsEcho("jira", "BILL-42", "comment-888", "") {
		t.Fatal("expected echo correlation for reconciled external_message_id")
	}
	if st, ok := tracker.Status(approvalTimeout.BindingSHA256); !ok || st.Status != PublicationStatusDelivered {
		t.Fatalf("Status = %+v, %t", st, ok)
	}
}
