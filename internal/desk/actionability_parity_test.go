package desk

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/transaction"
)

const (
	parityOperatorID = "parity-operator"
	parityWorkerID   = "parity-worker"
	parityViewerID   = "parity-viewer"
)

type actionabilityParityTask struct{ id, code string }

type actionabilityParityFixture struct {
	app                                                  *App
	server                                               *httptest.Server
	repoPath, project, vrnBin, caCertPath, configDir     string
	operator, agent, viewer, nonAgent, foreign, consumer string
	mixed, cancelled, superseded                         actionabilityParityTask
}

type cliNextParityResponse struct {
	Rev           int64                        `json:"rev"`
	Next          string                       `json:"next"`
	Actionability projection.TaskActionability `json:"actionability"`
}

// TestActionabilityParity verifies end-to-end parity on PostgreSQL 17 across
// Desk (/api/actionability), CLI (vrn agent next, vrn status), and internal MCP
// (sdd_get_context_pack) on shared fixtures.
func TestActionabilityParity(t *testing.T) {
	f := newActionabilityParityFixture(t)
	revBefore, err := dbgen.New(f.app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("actor switch and lifecycle parity", f.testActorSwitchAndLifecycle)
	t.Run("scope switch and access boundaries", f.testScopeSwitch)

	revAfter, err := dbgen.New(f.app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if revAfter != revBefore {
		t.Fatalf("read-only parity checks mutated Desk rev from %d to %d", revBefore, revAfter)
	}
}

func newActionabilityParityFixture(t *testing.T) *actionabilityParityFixture {
	t.Helper()
	requireDeskPostgres(t)
	repoPath := initTestGitRepo(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "actionability-parity-"), repoPath, "main")
	ctx := t.Context()
	if _, err := pgops.VerifyPGMajorVersion(ctx, app.db, 17); err != nil {
		t.Fatal(err)
	}
	project := projectIDForIdentity(app)

	desktest.MustExec(t, ctx, app.db, `
		INSERT INTO actor (id, kind, display_name)
		VALUES ($1, 'human', 'Parity Operator'),
		       ($2, 'agent', 'Parity Worker'),
		       ($3, 'human', 'Parity Viewer')
	`, parityOperatorID, parityWorkerID, parityViewerID)
	desktest.MustExec(t, ctx, app.db, `
		INSERT INTO project_member (project_id, actor_id, role)
		VALUES ($1, $2, 'admin'), ($1, $3, 'viewer')
	`, project, parityOperatorID, parityViewerID)

	identity := credentials(app).IdentityStore()
	mint := func(actor, prefix, role, proj string, scopes ...string) string {
		t.Helper()
		tok, err := identity.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor, Prefix: prefix, Role: role, ProjectIDs: []string{proj}, Scopes: scopes,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok.Token
	}

	policy := integrations.ExternalConsumerPolicy{
		ProjectID: project, AudienceID: "parity-external", ConnectionID: "tracker",
		ConsumerKind: integrations.ConsumerKindService, RequireHumanAcceptance: true,
	}
	channel, err := integrations.NewMCPExternalStore(app.db).EnsureChannel(ctx, integrations.PublishedResultScope{
		ProjectID: project, AudienceID: policy.AudienceID, ConnectionID: policy.ConnectionID,
	})
	if err != nil {
		t.Fatal(err)
	}

	f := &actionabilityParityFixture{
		app: app, repoPath: repoPath, project: project, configDir: filepath.Join(t.TempDir(), "vrn-config"),
		operator: mint(parityOperatorID, auth.TokenPrefixPAT, deskkit.ProjectRoleAdmin, project, "read", "write", "mcp:read"),
		agent:    mint(parityWorkerID, auth.TokenPrefixAgent, "", project, "read", "mcp:read"),
		viewer:   mint(parityViewerID, auth.TokenPrefixPAT, deskkit.ProjectRoleViewer, project, "read", "mcp:read"),
		nonAgent: mint(parityOperatorID, auth.TokenPrefixAgent, "", project, "read", "mcp:read"),
		foreign:  mint(parityWorkerID, auth.TokenPrefixAgent, "", "foreign-project", "read", "mcp:read"),
		consumer: "Bearer " + auth.RandomHexToken(32),
	}

	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	host := server.Listener.Addr().String()
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: "https://" + host})
	server.Config.Handler = app.HandlerWithMCP(host, MCPConfig{
		AuthenticateConsumer: func(r *http.Request) (MCPConsumerBinding, bool) {
			valid := r.Header.Get("Authorization") == f.consumer
			return MCPConsumerBinding{ID: "external-reader", ChannelID: channel, Policy: policy}, valid
		},
	})
	server.StartTLS()
	server.Client().Timeout = 10 * time.Second
	f.server = server
	f.caCertPath = writeParityCACert(t, server)
	f.vrnBin = buildParityVRNBinary(t)

	f.seedSharedTasks(t)
	return f
}

func (f *actionabilityParityFixture) seedSharedTasks(t *testing.T) {
	t.Helper()
	ctx := t.Context()

	// 1. Mixed-parts task (R1 accepted, R2 in review for operator, R3 active run for agent).
	mixedID := f.action(t, Command{Action: "create", Repo: f.app.project, Title: "Mixed parts parity task"}).Task
	planRes := f.action(t, Command{Action: "plan", Task: mixedID, Rows: []Criteria{
		{Text: "Accepted part R1"},
		{Text: "Review part R2"},
		{Text: "Active run part R3"},
	}})
	f.action(t, Command{Action: "approve", ID: planRes.Request})

	sha, err := f.app.repos[f.app.project].Head(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	var r1Review int64
	if err := f.app.db.QueryRow(ctx, `
		WITH review AS (
			INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
			SELECT task_id, plan_rev, 'R1', $4, $5, 'r1-result', jsonb_build_object($2::text, $3::text)
			FROM approved_plan WHERE task_id = $1
			RETURNING id
		)
		INSERT INTO submission (request_id, body)
		SELECT id, 'R1 completed.' FROM review RETURNING request_id
	`, mixedID, f.app.project, sha, parityOperatorID, parityWorkerID).Scan(&r1Review); err != nil {
		t.Fatal(err)
	}
	f.action(t, Command{Action: "approve", ID: r1Review})

	desktest.MustExec(t, ctx, f.app.db, `
		WITH review AS (
			INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
			SELECT task_id, plan_rev, 'R2', $4, $5, 'r2-result', jsonb_build_object($2::text, $3::text)
			FROM approved_plan WHERE task_id = $1
			RETURNING id
		)
		INSERT INTO submission (request_id, body)
		SELECT id, 'R2 ready for review.' FROM review
	`, mixedID, f.app.project, sha, parityOperatorID, parityWorkerID)

	desktest.MustExec(t, ctx, f.app.db, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
		SELECT task_id, plan_rev, 'R3', 'parity-root', 'coord/parity-r3', $2, $3
		FROM approved_plan WHERE task_id = $1
	`, mixedID, sha, parityWorkerID)

	// 2. Cancelled task.
	cancelledID := f.action(t, Command{Action: "create", Repo: f.app.project, Title: "Cancelled parity task"}).Task
	f.action(t, Command{Action: "close_task", Task: cancelledID, Status: "cancelled", Reason: "No longer needed"})

	// 3. Superseded task pointing to the mixed task.
	supersededID := f.action(t, Command{Action: "create", Repo: f.app.project, Title: "Superseded parity task"}).Task
	f.action(t, Command{Action: "close_task", Task: supersededID, Status: "superseded", SupersededBy: mixedID, Reason: "Replaced by mixed task"})

	f.mixed = f.lookupTaskCode(t, mixedID)
	f.cancelled = f.lookupTaskCode(t, cancelledID)
	f.superseded = f.lookupTaskCode(t, supersededID)
}

func (f *actionabilityParityFixture) testActorSwitchAndLifecycle(t *testing.T) {
	cases := []struct {
		name, token, primaryPart, mixedNext string
		primaryPhase                        projection.ActionabilityPhase
		primaryAction                       projection.ActionabilityAction
		secondaryParts                      []string
	}{
		{"operator", f.operator, "R2", "wait_result", projection.PhaseReview, projection.ActionReviewResult, []string{"R3", "R1"}},
		{"agent", f.agent, "R3", "locate_checkout", projection.PhaseRunning, projection.ActionSubmit, []string{"R2", "R1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := f.deskActionability(t, tc.token)
			wantCounts := projection.ActionabilityCounts{Mine: 1, Other: 0, Past: 2}
			if page.Counts != wantCounts {
				t.Fatalf("Desk counts = %+v, want %+v", page.Counts, wantCounts)
			}

			mixed := findActionabilityItem(t, page.Items, f.mixed.id)
			if mixed.PrimaryPart != tc.primaryPart || mixed.Group != projection.GroupMine ||
				mixed.Phase != tc.primaryPhase || mixed.PrimaryAction != tc.primaryAction {
				t.Fatalf("Desk mixed step = %+v, want part=%s mine phase=%s action=%s",
					mixed, tc.primaryPart, tc.primaryPhase, tc.primaryAction)
			}
			gotSecondary := make([]string, 0, len(mixed.SecondaryParts))
			var foundAcceptedR1 bool
			for _, part := range mixed.SecondaryParts {
				gotSecondary = append(gotSecondary, part.Part)
				if part.Part == "R1" && part.Completion.Accepted && part.Reason == "task_not_ready_to_merge" {
					foundAcceptedR1 = true
				}
			}
			if !slices.Equal(gotSecondary, tc.secondaryParts) || !foundAcceptedR1 {
				t.Fatalf("Desk secondary parts = %+v, want order %v with accepted R1", mixed.SecondaryParts, tc.secondaryParts)
			}

			cancelled := findActionabilityItem(t, page.Items, f.cancelled.id)
			if cancelled.Lifecycle != projection.LifecycleCancelled || cancelled.Group != projection.GroupPast ||
				cancelled.Phase != projection.PhaseDone || cancelled.Reason != "cancelled" {
				t.Fatalf("Desk cancelled step = %+v", cancelled)
			}
			superseded := findActionabilityItem(t, page.Items, f.superseded.id)
			if superseded.Lifecycle != projection.LifecycleSuperseded || superseded.Group != projection.GroupPast ||
				superseded.Phase != projection.PhaseDone || superseded.Reason != "superseded" {
				t.Fatalf("Desk superseded step = %+v", superseded)
			}

			for _, check := range []struct {
				task actionabilityParityTask
				want projection.TaskActionability
				next string
			}{
				{f.mixed, mixed, tc.mixedNext},
				{f.cancelled, cancelled, "done"},
				{f.superseded, superseded, "done"},
			} {
				mcpStep := f.mcpContextPackStep(t, tc.token, check.task.id)
				if !reflect.DeepEqual(mcpStep, check.want) {
					t.Fatalf("MCP step for %s differs from Desk:\nMCP:  %+v\nDesk: %+v", check.task.code, mcpStep, check.want)
				}
				cliNext := f.cliAgentNext(t, tc.token, check.task.code)
				if cliNext.Rev != page.Rev || cliNext.Next != check.next || !reflect.DeepEqual(cliNext.Actionability, check.want) {
					t.Fatalf("CLI vrn agent next %s differs from Desk:\nCLI:  %+v\nDesk: rev=%d next=%s step=%+v",
						check.task.code, cliNext, page.Rev, check.next, check.want)
				}
			}

			statusOut := f.cliStatus(t, tc.token)
			assertStatusContains(t, statusOut,
				fmt.Sprintf("(rev %d)", page.Rev),
				"Ваше решение: 1",
				fmt.Sprintf("- %s %s [%s]", f.mixed.code, mixed.PrimaryPart, mixed.Phase),
				"Без вашего участия: 0",
				"История: 2",
				fmt.Sprintf("- %s [done]", f.cancelled.code),
				fmt.Sprintf("- %s [done]", f.superseded.code),
			)
		})
	}
}

func (f *actionabilityParityFixture) testScopeSwitch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"viewer", f.viewer},
		{"non-agent", f.nonAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := f.deskActionability(t, tc.token)
			wantCounts := projection.ActionabilityCounts{Mine: 0, Other: 1, Past: 2}
			if page.Counts != wantCounts {
				t.Fatalf("Desk counts for %s = %+v, want %+v", tc.name, page.Counts, wantCounts)
			}
			mixed := findActionabilityItem(t, page.Items, f.mixed.id)
			if mixed.Group != projection.GroupOther || mixed.PrimaryPart != "R2" ||
				mixed.PrimaryAction != "" || len(mixed.AvailableActions) != 0 {
				t.Fatalf("read-only scope %s received actionable step: %+v", tc.name, mixed)
			}
			for _, part := range mixed.SecondaryParts {
				if len(part.AvailableActions) != 0 || part.Group == projection.GroupMine {
					t.Fatalf("read-only scope %s received actionable secondary part: %+v", tc.name, part)
				}
			}
			mcpStep := f.mcpContextPackStep(t, tc.token, f.mixed.id)
			if !reflect.DeepEqual(mcpStep, mixed) {
				t.Fatalf("MCP step for %s differs from Desk:\nMCP:  %+v\nDesk: %+v", tc.name, mcpStep, mixed)
			}
			cliNext := f.cliAgentNext(t, tc.token, f.mixed.code)
			if cliNext.Rev != page.Rev || cliNext.Next != "wait_result" || !reflect.DeepEqual(cliNext.Actionability, mixed) {
				t.Fatalf("CLI next for %s differs from Desk: %+v", tc.name, cliNext)
			}
			statusOut := f.cliStatus(t, tc.token)
			assertStatusContains(t, statusOut,
				fmt.Sprintf("(rev %d)", page.Rev),
				"Ваше решение: 0",
				"Без вашего участия: 1",
				fmt.Sprintf("- %s R2 [review]", f.mixed.code),
				"История: 2",
			)
		})
	}

	t.Run("external MCP", func(t *testing.T) {
		status, body := f.mcpRawCall(t, "/mcp", f.consumer, "sdd_get_context_pack", map[string]string{"task": f.mixed.id})
		if status != http.StatusForbidden || strings.Contains(body, f.mixed.id) || strings.Contains(body, f.mixed.code) {
			t.Fatalf("external MCP context-pack response: HTTP %d %s", status, body)
		}
		deskStatus, _ := f.httpRequest(t, http.MethodGet, "/p/"+f.project+"/api/actionability", f.consumer, nil)
		if deskStatus != http.StatusUnauthorized {
			t.Fatalf("external MCP credential on Desk /api/actionability = HTTP %d, want 401", deskStatus)
		}
	})

	t.Run("foreign project", func(t *testing.T) {
		deskStatus, _ := f.httpRequest(t, http.MethodGet, "/p/"+f.project+"/api/actionability", "Bearer "+f.foreign, nil)
		if deskStatus != http.StatusUnauthorized {
			t.Fatalf("foreign token on Desk /api/actionability = HTTP %d, want 401", deskStatus)
		}
		mcpStatus, _ := f.mcpRawCall(t, "/p/"+f.project+"/mcp", "Bearer "+f.foreign, "sdd_get_context_pack", map[string]string{"task": f.mixed.id})
		if mcpStatus != http.StatusUnauthorized {
			t.Fatalf("foreign token on project /mcp = HTTP %d, want 401", mcpStatus)
		}
		for _, args := range [][]string{{"agent", "next", f.mixed.code}, {"status"}} {
			if out, err := f.runVRN(t, f.foreign, args...); err == nil {
				t.Fatalf("vrn %v succeeded with foreign project token: %s", args, out)
			}
		}
	})
}

func (f *actionabilityParityFixture) action(t *testing.T, command Command) transaction.Result {
	t.Helper()
	status, revBody := f.httpRequest(t, http.MethodGet, "/p/"+f.project+"/api/revision", "Bearer "+f.operator, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/revision = %d: %s", status, revBody)
	}
	if err := json.Unmarshal(revBody, &command.Rev); err != nil {
		t.Fatal(err)
	}
	status, body := f.httpRequest(t, http.MethodPost, "/p/"+f.project+"/api/action", "Bearer "+f.operator, command)
	if status != http.StatusOK {
		t.Fatalf("POST /api/action (%s) = %d: %s", command.Action, status, body)
	}
	var res transaction.Result
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *actionabilityParityFixture) lookupTaskCode(t *testing.T, taskID string) actionabilityParityTask {
	t.Helper()
	var num int
	if err := f.app.db.QueryRow(t.Context(), `SELECT number FROM item WHERE task_id = $1::uuid`, taskID).Scan(&num); err != nil {
		t.Fatal(err)
	}
	return actionabilityParityTask{id: taskID, code: fmt.Sprintf("VRN-%d", num)}
}

func (f *actionabilityParityFixture) deskActionability(t *testing.T, token string) actionabilityResponse {
	t.Helper()
	path := "/p/" + f.project + "/api/actionability?repo=" + url.QueryEscape(f.app.project) + "&include_closed=true"
	status, body := f.httpRequest(t, http.MethodGet, path, "Bearer "+token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, status, body)
	}
	var page actionabilityResponse
	if err := json.Unmarshal(body, &page); err != nil || page.Items == nil {
		t.Fatalf("decode actionability response: %v (%s)", err, body)
	}
	return page
}

func (f *actionabilityParityFixture) mcpContextPackStep(t *testing.T, token, taskID string) projection.TaskActionability {
	t.Helper()
	status, raw := f.mcpRawCall(t, "/mcp", "Bearer "+token, "sdd_get_context_pack", map[string]string{"task": taskID})
	if status != http.StatusOK {
		t.Fatalf("MCP sdd_get_context_pack = HTTP %d: %s", status, raw)
	}
	var rpc struct {
		Result *struct {
			IsError           bool `json:"isError"`
			StructuredContent *struct {
				Tasks []integrations.MCPTaskSummary  `json:"tasks"`
				Steps []projection.TaskActionability `json:"actionability"`
			} `json:"structuredContent"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &rpc); err != nil || rpc.Result == nil || len(rpc.Error) != 0 ||
		rpc.Result.IsError || rpc.Result.StructuredContent == nil {
		t.Fatalf("unexpected MCP response: %s", raw)
	}
	pack := rpc.Result.StructuredContent
	if len(pack.Tasks) != 1 || pack.Tasks[0].ID != taskID || len(pack.Steps) != 1 || pack.Steps[0].TaskID != taskID {
		t.Fatalf("unexpected MCP context pack for %s: %+v", taskID, pack)
	}
	return pack.Steps[0]
}

func (f *actionabilityParityFixture) mcpRawCall(t *testing.T, path, authz, name string, args any) (int, string) {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}
	status, body := f.httpRequest(t, http.MethodPost, path, authz, payload)
	return status, string(body)
}

func (f *actionabilityParityFixture) httpRequest(t *testing.T, method, path, authz string, payload any) (int, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, f.server.URL+path, bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", f.server.URL)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "spoofed-actor")
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func (f *actionabilityParityFixture) cliAgentNext(t *testing.T, token, taskCode string) cliNextParityResponse {
	t.Helper()
	out, err := f.runVRN(t, token, "agent", "next", taskCode)
	if err != nil {
		t.Fatalf("vrn agent next %s failed: %v\noutput: %s", taskCode, err, out)
	}
	var res cliNextParityResponse
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode vrn agent next %s: %v\noutput: %s", taskCode, err, out)
	}
	return res
}

func (f *actionabilityParityFixture) cliStatus(t *testing.T, token string) string {
	t.Helper()
	out, err := f.runVRN(t, token, "status")
	if err != nil {
		t.Fatalf("vrn status failed: %v\noutput: %s", err, out)
	}
	return out
}

func (f *actionabilityParityFixture) runVRN(t *testing.T, token string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), f.vrnBin, args...)
	cmd.Dir = f.repoPath
	cmd.Env = append(filteredParityEnv(),
		"VRN_CONFIG_DIR="+f.configDir, "VRN_SERVER_URL="+f.server.URL, "VRN_PROJECT="+f.project,
		"VRN_TOKEN="+token, "VRN_CA_CERT="+f.caCertPath, "VRN_LANG=ru",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func filteredParityEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "VRN_") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func writeParityCACert(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func buildParityVRNBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vrn")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/vrn")
	cmd.Dir = filepath.Clean(filepath.Join("..", ".."))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build ./cmd/vrn failed: %v\n%s", err, out)
	}
	return bin
}

func findActionabilityItem(t *testing.T, items []projection.TaskActionability, taskID string) projection.TaskActionability {
	t.Helper()
	idx := slices.IndexFunc(items, func(item projection.TaskActionability) bool { return item.TaskID == taskID })
	if idx < 0 {
		t.Fatalf("task %s not found in actionability items: %+v", taskID, items)
	}
	return items[idx]
}

func assertStatusContains(t *testing.T, output string, substrings ...string) {
	t.Helper()
	for _, sub := range substrings {
		if !strings.Contains(output, sub) {
			t.Fatalf("vrn status output missing %q:\n%s", sub, output)
		}
	}
}
