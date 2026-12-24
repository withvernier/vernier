package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/transaction"
	"vernier/internal/rag"
)

const (
	pillarsOperator  = "release-operator"
	pillarsWorker    = "release-worker"
	pillarsResultRef = "release-verification"
)

type fivePillarsFixture struct {
	app       *App
	server    *httptest.Server
	signal    signalPipelineFixture
	operator  string
	agent     string
	connector string
	consumer  string
	sentMu    sync.Mutex
	sent      []integrations.PublicationRequest
}

// TestE2EFivePillars follows a reviewed release task through Desk's HTTPS routes,
// signal propagation, audience-scoped publication, and worker cost reporting.
func TestE2EFivePillars(t *testing.T) {
	f := newFivePillarsFixture(t)
	task := f.checkActionability(t)

	f.app.StartCoordinator()
	waitRiverRuntimeSchema(t, f.app.db)
	f.deliverSignal(t, knowledge.SignalV1Observe, "v1", "", knowledge.SignalV1Accepted)
	f.signal.retainSummary(t, "v1")
	f.signal.assertRecall(t, 1)
	f.checkPinnedBrief(t)

	cursor := f.checkPublication(t, task, f.approveLaunchResult(t, task))
	f.deliverSignal(t, knowledge.SignalV1Observe, "v2", "v1", knowledge.SignalV1Accepted)
	f.signal.assertRecall(t, 0)
	cursor = f.checkChanges(t, cursor, 2, integrations.ChangeOpUpsert, integrations.AcceptanceNeedsRecheck)

	f.signal.retainSummary(t, "v2")
	f.signal.assertRecall(t, 1)
	f.deliverSignal(t, knowledge.SignalV1Withdraw, "withdrawn", "v2", knowledge.SignalV1WithdrawalRecorded)
	f.signal.assertRecall(t, 0)
	f.checkChanges(t, cursor, 3, integrations.ChangeOpWithdraw, "")
	if lookup := f.getPublishedResult(t); lookup.Available || lookup.Result != nil {
		t.Fatalf("withdrawn result is still available: %+v", lookup)
	}

	f.checkTelemetry(t, task)
}

func newFivePillarsFixture(t *testing.T) *fivePillarsFixture {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	app := openSharedProjectApp(t, newTempDeskDir(t, "five-pillars-"), initTestGitRepo(t), "main")
	ctx := t.Context()
	if _, err := pgops.VerifyPGMajorVersion(ctx, app.db, 17); err != nil {
		t.Fatal(err)
	}
	scope := integrations.PublishedResultScope{
		ProjectID: projectIDForIdentity(app), AudienceID: "release-readers", ConnectionID: "tracker",
	}
	signal := signalPipelineFixture{key: knowledge.SignalV1ItemKey{
		Project: scope.ProjectID, Connection: scope.ConnectionID, Item: "milestones/launch",
	}}
	signal.attach(app.db)
	if err := signal.signals.PutConnection(ctx, knowledge.Connection{
		Project: scope.ProjectID, ID: scope.ConnectionID, State: knowledge.ConnectionEnabled,
		Mode: knowledge.ConnectionWatch, DefaultConfidentiality: "private",
	}); err != nil {
		t.Fatal(err)
	}
	channel, err := signal.publications.EnsureChannel(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	signal.channel = channel
	signal.policy = integrations.ExternalConsumerPolicy{
		ProjectID: scope.ProjectID, AudienceID: scope.AudienceID, ConnectionID: scope.ConnectionID,
		ConsumerKind: integrations.ConsumerKindService, RequireHumanAcceptance: true,
	}

	desktest.MustExec(t, ctx, app.db, `
		INSERT INTO actor (id, kind, display_name)
		VALUES ($1, 'human', 'Release Operator'), ($2, 'agent', 'Release Worker')
	`, pillarsOperator, pillarsWorker)
	desktest.MustExec(t, ctx, app.db, "INSERT INTO project_member (project_id, actor_id, role) VALUES ($1, $2, 'admin')",
		scope.ProjectID, pillarsOperator)
	identity := credentials(app).IdentityStore()
	mint := func(actor, prefix, role string, scopes ...string) string {
		t.Helper()
		token, err := identity.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor, Prefix: prefix, Role: role, ProjectIDs: []string{scope.ProjectID}, Scopes: scopes,
		})
		if err != nil {
			t.Fatal(err)
		}
		return token.Token
	}
	f := &fivePillarsFixture{
		app: app, signal: signal, consumer: auth.RandomHexToken(32),
		operator:  mint(pillarsOperator, auth.TokenPrefixPAT, deskkit.ProjectRoleAdmin, "read", "write"),
		agent:     mint(pillarsWorker, auth.TokenPrefixAgent, "", "read", "mcp:read"),
		connector: mint("local", auth.TokenPrefixConnector, "", signalConnectionScope+scope.ConnectionID),
	}
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	host := server.Listener.Addr().String()
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: "https://" + host})
	server.Config.Handler = app.HandlerWithMCP(host, f.mcpConfig())
	server.StartTLS()
	server.Client().Timeout = 10 * time.Second
	f.server = server
	return f
}

func (f *fivePillarsFixture) action(t *testing.T, command Command) transaction.Result {
	t.Helper()
	decodePillarsJSON(t, f.request(t, http.MethodGet, "/api/revision", f.operator, nil, http.StatusOK), &command.Rev)
	var result transaction.Result
	decodePillarsJSON(t, f.request(t, http.MethodPost, "/api/action", f.operator, command, http.StatusOK), &result)
	return result
}

func (f *fivePillarsFixture) checkActionability(t *testing.T) string {
	t.Helper()
	task := f.action(t, Command{Action: "create", Repo: f.app.project, Title: "Verify launch"}).Task
	other := (actionabilityHTTPFixture{app: f.app}).addTask(t, f.app.project, pillarsWorker)
	past := f.action(t, Command{Action: "create", Repo: f.app.project, Title: "Obsolete launch plan"}).Task
	f.action(t, Command{Action: "close_task", Task: past, Status: "cancelled", Reason: "Replaced by launch verification"})

	list := func(query string) actionabilityResponse {
		t.Helper()
		var page actionabilityResponse
		path := "/api/actionability?repo=" + url.QueryEscape(f.app.project) + query
		decodePillarsJSON(t, f.request(t, http.MethodGet, path, f.operator, nil, http.StatusOK), &page)
		if page.Counts != (projection.ActionabilityCounts{Mine: 1, Other: 1, Past: 1}) {
			t.Fatalf("actionability counts for %q: %+v", query, page.Counts)
		}
		return page
	}
	if page := list(""); len(page.Items) != 2 {
		t.Fatalf("open actionability items: %+v", page.Items)
	}
	for _, want := range []struct {
		id     string
		group  projection.ActionabilityGroup
		action projection.ActionabilityAction
	}{
		{task, projection.GroupMine, projection.ActionPlan},
		{other, projection.GroupOther, projection.ActionPlan},
		{past, projection.GroupPast, ""},
	} {
		page := list("&group=" + string(want.group))
		if len(page.Items) != 1 || page.Items[0].TaskID != want.id ||
			page.Items[0].Group != want.group || page.Items[0].PrimaryAction != want.action {
			t.Fatalf("actionability group %q: %+v, want task %s with action %q", want.group, page.Items, want.id, want.action)
		}
		if want.group == projection.GroupPast && page.Items[0].Lifecycle != projection.LifecycleCancelled {
			t.Fatalf("closed task lifecycle: %+v", page.Items[0])
		}
	}
	plan := f.action(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Verify launch checks"}, {Text: "Prepare release notes", Depends: []string{"R1"}},
	}})
	if plan.Request <= 0 {
		t.Fatalf("plan did not produce a review request: %+v", plan)
	}
	f.action(t, Command{Action: "approve", ID: plan.Request})
	page := list("&group=mine")
	if len(page.Items) != 1 {
		t.Fatalf("multipart actionability items: %+v", page.Items)
	}
	step := page.Items[0]
	if step.TaskID != task || step.PrimaryPart != "R1" || step.PrimaryAction != projection.ActionStart ||
		len(step.SecondaryParts) != 1 || step.SecondaryParts[0].Part != "R2" || step.SecondaryParts[0].Reason != "dependency_due" {
		t.Fatalf("multipart actionability: %+v", step)
	}
	return task
}

func (f *fivePillarsFixture) approveLaunchResult(t *testing.T, task string) int64 {
	t.Helper()
	ctx := t.Context()
	sha, err := f.app.repos[f.app.project].Head(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	var review int64
	if err := f.app.db.QueryRow(ctx, `
		WITH review AS (
			INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
			SELECT task_id, plan_rev, 'R1', $4, $4, 'launch-result', jsonb_build_object($2::text, $3::text)
			FROM approved_plan WHERE task_id = $1
			RETURNING id
		)
		INSERT INTO submission (request_id, body)
		SELECT id, 'Launch checks completed.' FROM review RETURNING request_id
	`, task, f.app.project, sha, pillarsOperator).Scan(&review); err != nil {
		t.Fatal(err)
	}
	f.action(t, Command{Action: "approve", ID: review})
	return review
}

func (f *fivePillarsFixture) deliverSignal(t *testing.T, op knowledge.SignalV1Op, revision, replaces string, want knowledge.SignalV1Status) {
	t.Helper()
	signal := knowledge.SignalV1{
		Schema: knowledge.SignalV1Schema, Op: op, Item: f.signal.key.Item, Revision: revision, Replaces: replaces,
	}
	if op == knowledge.SignalV1Observe {
		signal.Title, signal.Text = "Launch update", "Private observation from the tracker"
		signal.Author = knowledge.SignalV1Author{Label: "Tracker user", Kind: "human"}
	}
	var receipt knowledge.SignalV1Receipt
	decodePillarsJSON(t, f.request(t, http.MethodPost, signalsPath, f.connector, signal, http.StatusOK), &receipt)
	if receipt.Status != want || receipt.Head != revision {
		t.Fatalf("signal %s receipt = %+v, want status %q", revision, receipt, want)
	}
	waitSignalRiverJob(t, &f.signal, revision, "completed")
	f.signal.assertOutbox(t, revision, "processed", 1, false)
}

func (f *fivePillarsFixture) checkPinnedBrief(t *testing.T) {
	t.Helper()
	const path = "/api/shared-context/brief"
	const body = "Verify launch checks before publishing."
	zero := int64(0)
	update := pinnedBriefUpdate{Scope: knowledge.SharedContextWorker, ExpectedRevision: &zero, Body: body}
	var receipt pinnedBriefReceipt
	decodePillarsJSON(t, f.request(t, http.MethodPut, path, f.operator, update, http.StatusOK), &receipt)
	if receipt.Revision != 1 || receipt.Scope != update.Scope {
		t.Fatalf("pinned brief receipt: %+v", receipt)
	}
	f.request(t, http.MethodPut, path, f.operator, map[string]any{
		"scope": update.Scope, "expected_revision": 1, "body": "Import the tracker observation",
		"provenance": rag.Provenance{TrustLevel: rag.TrustUntrustedExternal},
	}, http.StatusBadRequest)
	f.request(t, http.MethodPut, path, f.connector, update, http.StatusUnauthorized)

	read := func() knowledge.PinnedBrief {
		t.Helper()
		var response pinnedBriefResponse
		decodePillarsJSON(t, f.request(t, http.MethodGet, path+"?scope=worker", f.operator, nil, http.StatusOK), &response)
		if len(response.Briefs) != 1 {
			t.Fatalf("pinned brief response: %+v", response)
		}
		return response.Briefs[0]
	}
	brief := read()
	candidate := brief
	candidate.Revision, candidate.Anchor.Revision = 2, "2"
	candidate.Body = "Import the tracker observation"
	untrusted := rag.Provenance{TrustLevel: rag.TrustUntrustedExternal, Confidentiality: rag.ConfidentialityPrivate}
	candidate.Provenance = untrusted
	if err := f.signal.memory.Retain(signalPipelineOperator(t), knowledge.SharedContextWrite{
		Brief: &candidate, SessionProvenance: untrusted,
	}); !errors.Is(err, rag.ErrProvenanceDenied) {
		t.Fatalf("untrusted pinned brief write: got %v, want provenance denied", err)
	}
	brief = read()
	if brief.Revision != 1 || brief.Body != body || brief.Status != knowledge.SharedContextActive ||
		brief.Provenance.Origin != rag.OriginHumanDirect || brief.Provenance.TrustLevel != rag.TrustTrustedLocal {
		t.Fatalf("stored pinned brief: %+v", brief)
	}
}

func (f *fivePillarsFixture) mcpConfig() MCPConfig {
	return MCPConfig{
		AuthenticateConsumer: func(r *http.Request) (MCPConsumerBinding, bool) {
			return MCPConsumerBinding{
				ID: "release-reader", ChannelID: f.signal.channel, Policy: f.signal.policy,
			}, r.Header.Get("Authorization") == "Bearer "+f.consumer
		},
		ResolvePublication: func(ctx context.Context, req integrations.PublicationRequest) (integrations.ExternalConsumerPolicy, string, error) {
			if principalFromContext(ctx).ActorID != pillarsWorker || req.TargetSystem != f.signal.key.Connection || req.RecipientRef != "LAUNCH-1" {
				return integrations.ExternalConsumerPolicy{}, "", integrations.ErrApprovalInvalidated
			}
			return f.signal.policy, strings.Repeat("a", 64), nil
		},
		SendPublication: func(_ context.Context, approval integrations.BoundPublicationApproval, req integrations.PublicationRequest) (integrations.PublicationDeliverResult, error) {
			if err := approval.Verify(req); err != nil {
				return integrations.PublicationDeliverResult{}, err
			}
			f.sentMu.Lock()
			f.sent = append(f.sent, req)
			f.sentMu.Unlock()
			return integrations.PublicationDeliverResult{ExternalMessageID: "LAUNCH-1-comment"}, nil
		},
	}
}

func (f *fivePillarsFixture) checkPublication(t *testing.T, task string, review int64) string {
	t.Helper()
	ctx := t.Context()
	if err := f.signal.signals.AddBasisLink(ctx, f.signal.key, "v1", "task", task); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	input := integrations.PublishedResultInput{
		ResultRef: pillarsResultRef, Revision: 1, Summary: "Launch checks completed.",
		Checks: integrations.ChecksPassed, ObservedAt: now, LastVerifiedAt: now,
		Basis: []integrations.PublishedBasisInput{
			{Ref: "checks", Kind: "verification", Tier: integrations.TrustTierT0, Allowed: true},
			{Ref: "private-tracker", Kind: "signal", Tier: integrations.TrustTierT5, Private: true},
		},
	}
	if _, err := f.signal.pipeline.Publish(ctx, f.signal.key, "v1", f.signal.channel, review, input); err != nil {
		t.Fatal(err)
	}
	lookup := f.getPublishedResult(t)
	if !lookup.Available || lookup.Result == nil {
		t.Fatalf("published result unavailable: %+v", lookup)
	}
	got := lookup.Result
	if got.ResultRef != pillarsResultRef || got.Revision != 1 || got.Summary != input.Summary ||
		got.AcceptanceOrigin != integrations.AcceptanceOriginHumanDirect || len(got.Basis) != 1 || got.Basis[0].Ref != "checks" {
		t.Fatalf("external published result: %+v", got)
	}
	cursor := f.checkChanges(t, "", 1, integrations.ChangeOpUpsert, integrations.AcceptanceAccepted)
	for _, name := range []string{"sdd_get_context_pack", integrations.MCPToolPublishAction} {
		f.callTool(t, f.consumer, name, nil, http.StatusForbidden)
	}

	req := integrations.PublicationRequest{
		TargetSystem: f.signal.key.Connection, RecipientRef: "LAUNCH-1", Text: input.Summary,
		ResultRef: got.ResultRef, ResultRevision: got.Revision,
		PermissionDigest: f.signal.policy.PermissionFingerprint(), ToolSchemaSHA256: strings.Repeat("a", 64),
	}
	call := func(digest string) pillarsToolResult {
		t.Helper()
		return f.callTool(t, f.agent, integrations.MCPToolPublishAction, map[string]any{
			"payload_digest": digest, "text": req.Text, "target_system": req.TargetSystem, "recipient_ref": req.RecipientRef,
			"result_ref": req.ResultRef, "result_revision": req.ResultRevision,
		}, http.StatusOK)
	}
	store := integrations.NewMCPBoundActionStore(f.app.db)
	if _, err := store.Approve(ctx, integrations.AcceptanceOriginDelegatedAuto, "local", req); !errors.Is(err, integrations.ErrHumanDirectRequired) {
		t.Fatalf("delegated publish approval: got %v, want human_direct required", err)
	}
	var denied struct{ Code string }
	response := call(strings.Repeat("b", 64))
	decodePillarsJSON(t, response.StructuredContent, &denied)
	if !response.IsError || denied.Code != "approval_unavailable" {
		t.Fatalf("publication without human approval: %+v", denied)
	}
	f.checkDeliveries(t)
	approval, err := store.Approve(ctx, integrations.AcceptanceOriginHumanDirect, "local", req)
	if err != nil {
		t.Fatal(err)
	}
	for _, replay := range []bool{false, true} {
		var outcome integrations.PublicationOutcome
		call(approval.BindingSHA256).decode(t, &outcome)
		if outcome.Status != integrations.PublicationStatusDelivered || outcome.ExternalMessageID != "LAUNCH-1-comment" ||
			outcome.Attempts != 1 || outcome.IdempotentReplay != replay {
			t.Fatalf("bound publication (replay=%t): %+v", replay, outcome)
		}
	}
	f.checkDeliveries(t, req)
	return cursor
}

func (f *fivePillarsFixture) checkDeliveries(t *testing.T, want ...integrations.PublicationRequest) {
	t.Helper()
	f.sentMu.Lock()
	defer f.sentMu.Unlock()
	if !slices.Equal(f.sent, want) {
		t.Fatalf("publication deliveries: %+v, want %+v", f.sent, want)
	}
}

func (f *fivePillarsFixture) getPublishedResult(t *testing.T) integrations.ResultLookupResponse {
	t.Helper()
	var result integrations.ResultLookupResponse
	f.callTool(t, f.consumer, integrations.MCPToolGetResult,
		integrations.PublishedResultQuery{ResultRef: pillarsResultRef}, http.StatusOK).decode(t, &result)
	return result
}

func (f *fivePillarsFixture) checkChanges(t *testing.T, cursor string, revision int64, op integrations.ChangeFeedOp, acceptance integrations.AcceptanceStatus) string {
	t.Helper()
	var page integrations.ChangeFeedPage
	f.callTool(t, f.consumer, integrations.MCPToolListChanges, map[string]string{"cursor": cursor}, http.StatusOK).decode(t, &page)
	if page.ResetRequired || page.HasMore || len(page.Entries) != 1 || page.NextCursor == "" || page.NextCursor == cursor {
		t.Fatalf("change feed for revision %d: %+v", revision, page)
	}
	entry := page.Entries[0]
	if entry.ResultRef != pillarsResultRef || entry.Revision != revision || entry.Op != op {
		t.Fatalf("change feed entry: %+v, want %s at revision %d", entry, op, revision)
	}
	if op == integrations.ChangeOpWithdraw {
		if entry.Result != nil {
			t.Fatalf("withdrawal disclosed the publication: %+v", entry.Result)
		}
	} else if entry.Result == nil || entry.Result.Acceptance != acceptance {
		t.Fatalf("published projection at revision %d: %+v, want %q", revision, entry.Result, acceptance)
	}
	return page.NextCursor
}

func (f *fivePillarsFixture) checkTelemetry(t *testing.T, task string) {
	t.Helper()
	const model = "gpt-6.2-sol"
	const dispatchID = 1
	sup := NewDeskCoordinatorSupervisor(f.app)
	profile := coordinator.RunnerProfile{Binary: "codex", Parser: coordinator.ParserCodexJSONL, Args: []string{"--model", model}}
	dispatch := sup.TrackDispatch(coordination.CoordinatorDispatch{
		ID: dispatchID, TaskKey: task, PartKey: "R1", ProfileID: "codex",
	}, profile, 0)
	parser := coordinator.NewLineParser(profile.Parser)
	var sessionRecorded atomic.Bool
	event := parser.ParseLine(coordinator.StreamStdout,
		`{"type":"turn.completed","turn_id":"launch-checks","usage":{"input_tokens":10000,"cached_input_tokens":4000,"output_tokens":2000}}`)
	sup.HandleDispatchEvent(dispatch, dispatchID, "", &sessionRecorded, event)
	sup.FinalizeDispatchTelemetry(dispatch, coordinator.RunResult{}, coordinator.DispatchCompleted, "")

	var result knowledge.TelemetryListResponse
	path := "/api/telemetry?task_id=" + url.QueryEscape(task)
	decodePillarsJSON(t, f.request(t, http.MethodGet, path, f.operator, nil, http.StatusOK), &result)
	// 6,000 uncached input tokens at $2/M, 4,000 cached at $0.10/M, and 2,000 output at $10/M.
	const wantCost = 0.0324
	if len(result.Records) != 1 || result.Totals.Records != 1 || result.Totals.CostUSD != wantCost {
		t.Fatalf("telemetry for release task: %+v, want one record costing $%.4f", result, wantCost)
	}
	row := result.Records[0]
	if row.TaskID != task || row.Model != model || row.Part != "R1" || row.Status != coordinator.DispatchCompleted ||
		row.TokensIn != 10000 || row.CachedTokens != 4000 || row.TokensOut != 2000 || row.CostUSD != wantCost {
		t.Fatalf("persisted telemetry: %+v, want %s at $%.4f", row, model, wantCost)
	}
}

type pillarsToolResult struct {
	IsError           bool
	StructuredContent json.RawMessage
}

func (r pillarsToolResult) decode(t *testing.T, out any) {
	t.Helper()
	if r.IsError {
		t.Fatalf("MCP tool returned an error: %s", r.StructuredContent)
	}
	decodePillarsJSON(t, r.StructuredContent, out)
}

func (f *fivePillarsFixture) callTool(t *testing.T, token, name string, args any, status int) pillarsToolResult {
	t.Helper()
	if args == nil {
		args = map[string]string{}
	}
	raw := f.request(t, http.MethodPost, "/mcp", token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	}, status)
	if status != http.StatusOK {
		return pillarsToolResult{}
	}
	var envelope struct {
		Result *pillarsToolResult
		Error  json.RawMessage
	}
	decodePillarsJSON(t, raw, &envelope)
	if envelope.Result == nil || len(envelope.Error) != 0 {
		t.Fatalf("MCP %s response: %s", name, raw)
	}
	return *envelope.Result
}

func (f *fivePillarsFixture) request(t *testing.T, method, path, token string, body any, status int) []byte {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), method, f.server.URL+path, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.server.URL)
	req.Header.Set("X-VRN-Desk", "1")
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		t.Fatalf("%s %s: HTTP %d, want %d, body %s, error %v", method, path, res.StatusCode, status, raw, err)
	}
	return raw
}

func decodePillarsJSON(t *testing.T, raw []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %T: %v, body %s", out, err, raw)
	}
}
