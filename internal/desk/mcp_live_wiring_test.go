package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/projection"
)

const mcpLiveHost = "mcp.example.test"

type mcpLiveFixture struct {
	app       *App
	handler   http.Handler
	agent     string
	consumer  string
	task      string
	channel   string
	policy    integrations.ExternalConsumerPolicy
	published integrations.PublishedResultInput
	request   integrations.PublicationRequest
	sent      []integrations.PublicationRequest
}

func TestMCPLiveWiring(t *testing.T) {
	f := newMCPLiveFixture(t)
	t.Run("agent actionability", f.checkActionability)
	t.Run("external consumer", f.checkConsumer)
	t.Run("bound publication", f.checkPublication)
}

func newMCPLiveFixture(t *testing.T) *mcpLiveFixture {
	t.Helper()
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "mcp-live-"), initTestGitRepo(t), "main")
	ctx := t.Context()
	var version int
	if err := app.db.QueryRow(ctx, "SELECT current_setting('server_version_num')::integer / 10000").Scan(&version); err != nil || version != 17 {
		t.Fatalf("PostgreSQL major version = %d, error = %v, want 17", version, err)
	}
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: "https://" + mcpLiveHost})
	project := projectIDForIdentity(app)
	desktest.MustExec(t, ctx, app.db, "INSERT INTO actor (id, kind, display_name) VALUES ('mcp-worker', 'agent', 'MCP Worker')")
	agent, err := credentials(app).IdentityStore().CreateAPIToken(ctx, auth.CreateAPITokenInput{
		ActorID: "mcp-worker", Prefix: auth.TokenPrefixAgent, ProjectIDs: []string{project}, Scopes: []string{"mcp:read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &mcpLiveFixture{
		app:      app,
		agent:    agent.Token,
		consumer: "Bearer " + auth.RandomHexToken(32),
		task:     (actionabilityHTTPFixture{app: app}).addTask(t, app.project, "mcp-worker"),
		policy: integrations.ExternalConsumerPolicy{
			ProjectID: project, AudienceID: "support", ConnectionID: "tracker",
			ConsumerKind: integrations.ConsumerKindService, RequireHumanAcceptance: true,
		},
	}
	store := integrations.NewMCPExternalStore(app.db)
	f.channel, err = store.EnsureChannel(ctx, integrations.PublishedResultScope{
		ProjectID: project, AudienceID: f.policy.AudienceID, ConnectionID: f.policy.ConnectionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	f.published = integrations.PublishedResultInput{
		ResultRef: "QA-17", Revision: 1, Summary: "Verified billing fix",
		Checks: integrations.ChecksPassed, Acceptance: integrations.AcceptanceAccepted,
		AcceptanceOrigin: integrations.AcceptanceOriginHumanDirect, ObservedAt: now, LastVerifiedAt: now,
	}
	if _, err := store.Publish(ctx, f.channel, f.published); err != nil {
		t.Fatal(err)
	}
	hiddenChannel, err := store.EnsureChannel(ctx, integrations.PublishedResultScope{ProjectID: project, AudienceID: "private"})
	if err != nil {
		t.Fatal(err)
	}
	hidden := f.published
	hidden.ResultRef, hidden.Summary = "QA-hidden", "Private result"
	if _, err := store.Publish(ctx, hiddenChannel, hidden); err != nil {
		t.Fatal(err)
	}
	f.request = integrations.PublicationRequest{
		TargetSystem: "tracker", RecipientRef: "BILL-42", Text: "The billing fix is ready.",
		ResultRef: f.published.ResultRef, ResultRevision: f.published.Revision,
		PermissionDigest: f.policy.PermissionFingerprint(), ToolSchemaSHA256: strings.Repeat("a", 64),
	}
	f.handler = app.HandlerWithMCP(mcpLiveHost, MCPConfig{
		AuthenticateConsumer: func(r *http.Request) (MCPConsumerBinding, bool) {
			valid := r.Header.Get("Authorization") == f.consumer
			return MCPConsumerBinding{ID: "support-reader", ChannelID: f.channel, Policy: f.policy}, valid
		},
		ResolvePublication: func(ctx context.Context, req integrations.PublicationRequest) (integrations.ExternalConsumerPolicy, string, error) {
			if principalFromContext(ctx).ActorID != "mcp-worker" || req.TargetSystem != f.request.TargetSystem || req.RecipientRef != f.request.RecipientRef {
				return integrations.ExternalConsumerPolicy{}, "", integrations.ErrApprovalInvalidated
			}
			return f.policy, f.request.ToolSchemaSHA256, nil
		},
		SendPublication: func(_ context.Context, approval integrations.BoundPublicationApproval, req integrations.PublicationRequest) (integrations.PublicationDeliverResult, error) {
			if err := approval.Verify(req); err != nil {
				return integrations.PublicationDeliverResult{}, err
			}
			f.sent = append(f.sent, req)
			return integrations.PublicationDeliverResult{ExternalMessageID: "BILL-42-comment-1"}, nil
		},
	})
	return f
}

func (f *mcpLiveFixture) checkActionability(t *testing.T) {
	authz := "Bearer " + f.agent
	for _, handler := range []http.Handler{f.app.Handler(mcpLiveHost), f.handler} {
		rec := mcpLiveCall(t, handler, authz, "sdd_get_context_pack", map[string]string{"task": f.task})
		pack := mcpLiveToolResult[struct {
			Tasks []integrations.MCPTaskSummary  `json:"tasks"`
			Steps []projection.TaskActionability `json:"actionability"`
		}](t, rec)
		if len(pack.Tasks) != 1 || pack.Tasks[0].ID != f.task || len(pack.Steps) != 1 ||
			pack.Steps[0].TaskID != f.task || pack.Steps[0].Group != projection.GroupMine ||
			pack.Steps[0].PrimaryAction != projection.ActionPlan {
			t.Fatalf("unexpected context pack for the authenticated agent: %+v", pack)
		}
	}
	rec := mcpLiveRPC(t, f.handler, authz, "tools/list", nil)
	names := mcpLiveToolNames(t, rec)
	if !slices.Contains(names, integrations.MCPToolPublishAction) || slices.Contains(names, integrations.MCPToolGetResult) {
		t.Fatalf("unexpected agent tools: %v", names)
	}
}

func (f *mcpLiveFixture) checkConsumer(t *testing.T) {
	rec := mcpLiveRPC(t, f.handler, f.consumer, "tools/list", nil)
	if names := mcpLiveToolNames(t, rec); !slices.Equal(names, []string{integrations.MCPToolGetResult, integrations.MCPToolListChanges}) {
		t.Fatalf("unexpected external tools: %v", names)
	}
	if rec.Header().Get("X-VRN-Project-ID") != "" || rec.Header().Get("X-VRN-Repo-Hash") != "" {
		t.Fatalf("external response disclosed project identity: %v", rec.Header())
	}
	for _, name := range []string{"sdd_get_context_pack", integrations.MCPToolPublishAction} {
		rec := mcpLiveCall(t, f.handler, f.consumer, name, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("external %s = HTTP %d: %s", name, rec.Code, rec.Body)
		}
	}
	get := func(ref string) integrations.ResultLookupResponse {
		rec := mcpLiveCall(t, f.handler, f.consumer, integrations.MCPToolGetResult, integrations.PublishedResultQuery{ResultRef: ref})
		return mcpLiveToolResult[integrations.ResultLookupResponse](t, rec)
	}
	if got := get(f.published.ResultRef); !got.Available || got.Result == nil || got.Result.Summary != f.published.Summary {
		t.Fatalf("published result = %+v", got)
	}
	if hidden, missing := get("QA-hidden"), get("QA-missing"); hidden.Available || !reflect.DeepEqual(hidden, missing) {
		t.Fatalf("external result responses differ: hidden=%+v missing=%+v", hidden, missing)
	}
	rec = mcpLiveCall(t, f.handler, f.consumer, integrations.MCPToolListChanges, nil)
	feed := mcpLiveToolResult[integrations.ChangeFeedPage](t, rec)
	if len(feed.Entries) != 1 || feed.Entries[0].ResultRef != f.published.ResultRef || feed.NextCursor == "" {
		t.Fatalf("unexpected external feed: %+v", feed)
	}
	base := "vernier://c-" + f.channel + "/-/results/"
	rec = mcpLiveRPC(t, f.handler, f.consumer, "resources/templates/list", nil)
	templates := mcpLiveResult[struct {
		Templates []struct{ URITemplate string } `json:"resourceTemplates"`
	}](t, rec).Templates
	if len(templates) != 2 || templates[0].URITemplate != base+"{result_ref}" ||
		templates[1].URITemplate != base+"{result_ref}/revisions/{revision}" {
		t.Fatalf("unexpected external resource templates: %+v", templates)
	}
	uri := base + f.published.ResultRef + "/revisions/1"
	rec = mcpLiveRPC(t, f.handler, f.consumer, "resources/read", map[string]string{"uri": uri})
	resource := mcpLiveResult[struct{ Contents []struct{ URI, Text string } }](t, rec)
	var result integrations.PublishedResult
	if len(resource.Contents) != 1 || resource.Contents[0].URI != uri ||
		json.Unmarshal([]byte(resource.Contents[0].Text), &result) != nil ||
		result.ResultRef != f.published.ResultRef || result.Revision != 1 {
		t.Fatalf("unexpected revision resource: %+v", resource)
	}
}

func (f *mcpLiveFixture) checkPublication(t *testing.T) {
	ctx := t.Context()
	store := integrations.NewMCPBoundActionStore(f.app.db)
	req := f.request
	call := func(digest, text string) *httptest.ResponseRecorder {
		t.Helper()
		return mcpLiveCall(t, f.handler, "Bearer "+f.agent, integrations.MCPToolPublishAction, map[string]any{
			"payload_digest": digest, "text": text, "target_system": req.TargetSystem, "recipient_ref": req.RecipientRef,
			"result_ref": req.ResultRef, "result_revision": req.ResultRevision,
		})
	}
	if _, err := store.Approve(ctx, integrations.AcceptanceOriginDelegatedAuto, "local", req); !errors.Is(err, integrations.ErrHumanDirectRequired) {
		t.Fatalf("delegated approval error = %v", err)
	}
	mcpLiveAssertDenied(t, call(strings.Repeat("b", 64), req.Text))
	approval, err := store.Approve(ctx, integrations.AcceptanceOriginHumanDirect, "local", req)
	if err != nil {
		t.Fatal(err)
	}
	mcpLiveAssertDenied(t, call(approval.BindingSHA256, "Different text"))
	if len(f.sent) != 0 {
		t.Fatalf("unauthorized publication reached delivery: %v", f.sent)
	}

	for _, replay := range []bool{false, true} {
		out := mcpLiveToolResult[integrations.PublicationOutcome](t, call(approval.BindingSHA256, req.Text))
		if out.Status != integrations.PublicationStatusDelivered || out.Attempts != 1 ||
			out.IdempotentReplay != replay || out.ExternalMessageID != "BILL-42-comment-1" {
			t.Fatalf("publication replay=%t: %+v", replay, out)
		}
	}
	if len(f.sent) != 1 || f.sent[0] != req {
		t.Fatalf("sender received %+v, want exactly %+v", f.sent, req)
	}

	next := f.published
	next.Revision++
	if _, err := integrations.NewMCPExternalStore(f.app.db).Publish(ctx, f.channel, next); err != nil {
		t.Fatal(err)
	}
	mcpLiveAssertDenied(t, call(approval.BindingSHA256, req.Text))
}

func mcpLiveAssertDenied(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	out := mcpLiveResult[struct {
		IsError           bool
		StructuredContent struct{ Code string }
	}](t, rec)
	if !out.IsError || out.StructuredContent.Code != "approval_unavailable" {
		t.Fatalf("expected approval_unavailable: %s", rec.Body)
	}
}

func mcpLiveToolNames(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	list := mcpLiveResult[struct{ Tools []struct{ Name string } }](t, rec)
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func mcpLiveCall(t *testing.T, h http.Handler, authz, name string, args any) *httptest.ResponseRecorder {
	t.Helper()
	if args == nil {
		args = map[string]string{}
	}
	return mcpLiveRPC(t, h, authz, "tools/call", map[string]any{"name": name, "arguments": args})
}

func mcpLiveRPC(t *testing.T, h http.Handler, authz, method string, params any) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		body["params"] = params
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+mcpLiveHost+"/mcp", bytes.NewReader(raw))
	req.Header.Set("Authorization", authz)
	req.Header.Set("X-VRN-Actor", "local")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func mcpLiveResult[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var response struct {
		Result *T
		Error  json.RawMessage
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Result == nil || len(response.Error) != 0 {
		t.Fatalf("unexpected MCP response HTTP %d: %s", rec.Code, rec.Body)
	}
	return *response.Result
}

func mcpLiveToolResult[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	out := mcpLiveResult[struct {
		IsError           bool
		StructuredContent *T
	}](t, rec)
	if out.IsError || out.StructuredContent == nil {
		t.Fatalf("unexpected MCP tool response: %s", rec.Body)
	}
	return *out.StructuredContent
}
