package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck/factsheet"
)

const (
	provenanceHost   = "provenance.example.test"
	provenanceOrigin = "https://" + provenanceHost
)

func runProvenanceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeAndCommitFiles(t *testing.T, repoPath string, files map[string]string, msg string) (string, map[string]string) {
	t.Helper()
	keys := slices.Sorted(maps.Keys(files))
	for _, relPath := range keys {
		full := filepath.Join(repoPath, relPath)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(files[relPath]), 0o600); err != nil {
			t.Fatal(err)
		}
		runProvenanceGit(t, repoPath, "add", relPath)
	}
	runProvenanceGit(t, repoPath, "commit", "-m", msg)
	commitSHA := runProvenanceGit(t, repoPath, "rev-parse", "HEAD")
	oids := make(map[string]string, len(keys))
	for _, relPath := range keys {
		oids[relPath] = runProvenanceGit(t, repoPath, "rev-parse", "HEAD:"+relPath)
	}
	return commitSHA, oids
}

func writeAndCommitFile(t *testing.T, repoPath, relPath, content, msg string) (string, string) {
	t.Helper()
	sha, oids := writeAndCommitFiles(t, repoPath, map[string]string{relPath: content}, msg)
	return sha, oids[relPath]
}

func callProvenanceGET(handler http.Handler, host, baseURL, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, baseURL+path, nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", baseURL)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func seedApprovedPartTask(t *testing.T, app *App, repoKey, title string, paths []string) (string, int64) {
	t.Helper()
	ctx := t.Context()
	curRev, err := dbgen.New(app.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	created, err := applyChange(app, opCtx, Command{Action: "create", Rev: curRev, Title: title, Repo: repoKey})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	planRes, err := applyChange(app, agentCtx, Command{
		Action: "plan", Rev: created.Rev, Task: created.Task,
		Rows: []Criteria{{Text: "Implement part", Paths: paths}},
	})
	if err != nil {
		t.Fatalf("plan task: %v", err)
	}
	appRes, err := applyChange(app, opCtx, Command{Action: "approve", Rev: planRes.Rev, ID: planRes.Request})
	if err != nil {
		t.Fatalf("approve plan: %v", err)
	}
	return created.Task, appRes.Rev
}

func assertProvenanceClassifiedEndpoints(t *testing.T, h http.Handler, opTok, taskID string, prevReq, curReq, runID int64) {
	t.Helper()
	wantLabels := map[string]factsheet.ProvenanceLabel{
		"keep.go":     factsheet.ProvenanceCarriedOver,
		"observed.go": factsheet.ProvenanceAgentObserved,
		"blind.go":    factsheet.ProvenanceBlindEdit,
		"human.go":    factsheet.ProvenanceHumanDirect,
	}
	wantSum := factsheet.ProvenanceSummary{TotalFiles: 4, AgentObserved: 1, BlindEdit: 1, CarriedOver: 1, HumanDirect: 1}

	for _, ep := range []string{
		fmt.Sprintf("/api/reviews/%d/provenance", curReq),
		fmt.Sprintf("/api/tasks/%s/provenance?part=R1", taskID),
		fmt.Sprintf("/api/tasks/%s/provenance?request_id=%d", taskID, curReq),
	} {
		rec := callProvenanceGET(h, testHost, origin, ep, opTok)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s = %d headers=%v body=%s", ep, rec.Code, rec.Header(), rec.Body.String())
		}
		body := rec.Body.String()
		for _, forbidden := range []string{"secret/private-unreferenced.txt", "secret/not-in-diff.txt", "LEAK-ACTOR-SENTINEL", "usr:op-local"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("GET %s leaked private/actor data %q: %s", ep, forbidden, body)
			}
		}
		var got ReviewProvenanceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode %s: %v", ep, err)
		}
		if !got.HasSnapshot || got.RequestID != curReq || got.RunID != runID || got.Part != "R1" {
			t.Fatalf("unexpected header metadata on %s: %+v", ep, got)
		}
		if got.PrevRequestID == nil || *got.PrevRequestID != prevReq {
			t.Fatalf("expected prev_request_id=%d on %s, got %v", prevReq, ep, got.PrevRequestID)
		}
		if got.Provenance.Epistemic != factsheet.EpistemicObservedFact || got.Provenance.Coverage != factsheet.CoverageFull || got.Provenance.HasUnobservedDiff {
			t.Fatalf("unexpected report header on %s: %+v", ep, got.Provenance)
		}
		labels := make(map[string]factsheet.ProvenanceLabel, len(got.Provenance.Files))
		for _, f := range got.Provenance.Files {
			labels[f.Path] = f.Label
		}
		for pathKey, wantLabel := range wantLabels {
			if labels[pathKey] != wantLabel {
				t.Fatalf("%s file %s label=%q, want %q (all=%v)", ep, pathKey, labels[pathKey], wantLabel, labels)
			}
		}
		if got.Provenance.Summary != wantSum {
			t.Fatalf("%s summary=%+v, want %+v", ep, got.Provenance.Summary, wantSum)
		}
	}
}

func TestProvenanceHTTPClassificationAndZeroGitOnReadPG(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "prov-http-"), initTestGitRepo(t), "main")
	repoPath := app.repos[app.project].Path
	ctx := t.Context()
	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})

	runProvenanceGit(t, repoPath, "checkout", "-b", "feat/prov")
	baseSHA := runProvenanceGit(t, repoPath, "rev-parse", "HEAD")

	taskID, rev := seedApprovedPartTask(t, app, app.project, "HunkProvenance projection", []string{
		"keep.go", "observed.go", "blind.go", "human.go",
	})

	// Iteration 1: submit keep.go without telemetry (degraded) and return it to seed prev decision snapshot.
	start1, err := applyChange(app, agentCtx, Command{
		Action: "start", Rev: rev, Task: taskID, Part: "R1",
		Root: repoPath, Branch: "feat/prov", SHA: baseSHA, Holder: "agent-1",
	})
	if err != nil {
		t.Fatalf("start run1: %v", err)
	}
	sha1, _ := writeAndCommitFile(t, repoPath, "keep.go", "package demo\nfunc Keep() int { return 1 }\n", "feat: keep")
	sub1, err := applyChange(app, agentCtx, Command{
		Action: "submit", Rev: start1.Rev, Task: taskID, Part: "R1",
		Run: start1.Run, Root: repoPath, Branch: "feat/prov", SHA: sha1, Holder: "agent-1", Body: "iter 1",
	})
	if err != nil {
		t.Fatalf("submit iter1: %v", err)
	}
	if _, err := applyChange(app, opCtx, Command{Action: "return", Rev: sub1.Rev, ID: sub1.Request, Body: "add remaining files"}); err != nil {
		t.Fatalf("return iter1: %v", err)
	}
	revAfterReturn, err := dbgen.New(app.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Iteration 2: single commit with keep.go (carried_over), observed.go (agent_observed), blind.go (blind_edit), human.go (operator accepted human_direct).
	runProvenanceGit(t, repoPath, "reset", "--hard", baseSHA)
	start2, err := applyChange(app, agentCtx, Command{
		Action: "start", Rev: revAfterReturn, Task: taskID, Part: "R1",
		Root: repoPath, Branch: "feat/prov", SHA: baseSHA, Holder: "agent-2",
	})
	if err != nil {
		t.Fatalf("start run2: %v", err)
	}
	sha2, oids2 := writeAndCommitFiles(t, repoPath, map[string]string{
		"keep.go":     "package demo\nfunc Keep() int { return 1 }\n",
		"observed.go": "package demo\nfunc Obs() int { return 2 }\n",
		"blind.go":    "package demo\nfunc Blind() int { return 3 }\n",
		"human.go":    "package demo\nfunc Human() int { return 4 }\n",
	}, "feat: iter2 all provenance classes")

	ledgerJSON, err := json.Marshal(map[string]any{
		"coverage":         "full",
		"read_files":       []string{"observed.go", "secret/private-unreferenced.txt"},
		"written_files":    []string{"observed.go", "blind.go", "secret/private-unreferenced.txt"},
		"blind_edit_files": []string{"blind.go"},
		"write_blob_snapshots": []map[string]string{
			{"path": "observed.go", "new_blob_oid": oids2["observed.go"]},
			{"path": "blind.go", "new_blob_oid": oids2["blind.go"]},
		},
		"human_direct_edits": []map[string]string{
			{"path": "secret/not-in-diff.txt", "actor_id": "usr:LEAK-ACTOR-SENTINEL"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbgen.New(app.db).ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID: start2.Run, TaskID: taskID, Part: "R1", Model: "test-model",
		Status: "completed", ActorKind: "worker", TelemetryStatus: "complete", Ledger: ledgerJSON,
	}); err != nil {
		t.Fatalf("insert telemetry: %v", err)
	}

	sub2, err := applyChange(app, opCtx, Command{
		Action: "submit", Rev: start2.Rev, Task: taskID, Part: "R1",
		Run: start2.Run, Root: repoPath, Branch: "feat/prov", SHA: sha2, Holder: "agent-2",
		Body: "iter 2", AcceptUnobserved: true, AcceptUnobservedPaths: []string{"human.go"},
	})
	if err != nil {
		t.Fatalf("submit iter2 with accept_unobserved: %v", err)
	}

	// Prove ZERO Git subprocess execution on read: use an App with nil repos AND an empty PATH (no git binary).
	t.Run("zero-git-on-read", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		readApp := &App{db: app.db, project: app.project}
		defer readApp.Close()
		assertProvenanceClassifiedEndpoints(t, readApp.Handler(testHost), readApp.OperatorToken(), taskID, sub1.Request, sub2.Request, start2.Run)
	})
}

func TestProvenanceHTTPDegradedCoverageAndHistoricalFallbackPG(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "prov-degraded-"), initTestGitRepo(t), "main")
	repoPath := app.repos[app.project].Path
	ctx := t.Context()
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})

	runProvenanceGit(t, repoPath, "checkout", "-b", "feat/degraded")
	baseSHA := runProvenanceGit(t, repoPath, "rev-parse", "HEAD")

	// 1. Interrupted telemetry -> honest degradation to not_observed.
	taskID, rev := seedApprovedPartTask(t, app, app.project, "Degraded telemetry", []string{"partial.go"})
	startRes, err := applyChange(app, agentCtx, Command{
		Action: "start", Rev: rev, Task: taskID, Part: "R1",
		Root: repoPath, Branch: "feat/degraded", SHA: baseSHA, Holder: "agent-deg",
	})
	if err != nil {
		t.Fatal(err)
	}
	sha, _ := writeAndCommitFile(t, repoPath, "partial.go", "package demo\nfunc Partial() {}\n", "feat: partial")
	if _, err := dbgen.New(app.db).ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID: startRes.Run, TaskID: taskID, Part: "R1", Model: "test-model",
		Status: "interrupted", ActorKind: "worker", TelemetryStatus: "interrupted",
		Ledger: json.RawMessage(`{"coverage":"full","written_files":["partial.go"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	subRes, err := applyChange(app, agentCtx, Command{
		Action: "submit", Rev: startRes.Rev, Task: taskID, Part: "R1",
		Run: startRes.Run, Root: repoPath, Branch: "feat/degraded", SHA: sha, Holder: "agent-deg", Body: "partial",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Historical / no-snapshot review (repo=none).
	noSnapTask, noSnapRev := seedApprovedPartTask(t, app, "none", "No snapshot task", nil)
	noSnapSub, err := applyChange(app, agentCtx, Command{
		Action: "submit", Rev: noSnapRev, Task: noSnapTask, Part: "R1", Body: "no git snapshot",
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("zero-git-read-degraded-and-fallback", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		readApp := &App{db: app.db, project: app.project}
		defer readApp.Close()
		h, tok := readApp.Handler(testHost), readApp.OperatorToken()

		rec := callProvenanceGET(h, testHost, origin, fmt.Sprintf("/api/reviews/%d/provenance", subRes.Request), tok)
		if rec.Code != http.StatusOK {
			t.Fatalf("degraded provenance = %d body=%s", rec.Code, rec.Body.String())
		}
		var deg ReviewProvenanceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &deg); err != nil {
			t.Fatal(err)
		}
		if deg.Provenance.Coverage != factsheet.CoveragePartial || deg.Provenance.Epistemic != factsheet.EpistemicNotObserved ||
			deg.Provenance.HasUnobservedDiff || len(deg.Provenance.Files) != 1 || deg.Provenance.Files[0].Label != factsheet.ProvenanceNotObserved {
			t.Fatalf("unexpected degraded provenance: %+v", deg.Provenance)
		}

		noSnapRec := callProvenanceGET(h, testHost, origin, fmt.Sprintf("/api/reviews/%d/provenance", noSnapSub.Request), tok)
		if noSnapRec.Code != http.StatusOK {
			t.Fatalf("no-snapshot provenance = %d body=%s", noSnapRec.Code, noSnapRec.Body.String())
		}
		var noSnap ReviewProvenanceResponse
		if err := json.Unmarshal(noSnapRec.Body.Bytes(), &noSnap); err != nil {
			t.Fatal(err)
		}
		if noSnap.HasSnapshot || noSnap.Provenance.Coverage != factsheet.CoverageUnknown ||
			noSnap.Provenance.Epistemic != factsheet.EpistemicNotObserved || len(noSnap.Provenance.Files) != 0 {
			t.Fatalf("unexpected no-snapshot provenance: %+v", noSnap)
		}

		for _, missing := range []string{
			"/api/reviews/999999/provenance",
			"/api/reviews/not-a-number/provenance",
			"/api/tasks/VRN-999999/provenance",
			fmt.Sprintf("/api/tasks/%s/provenance?request_id=999999", taskID),
		} {
			if r := callProvenanceGET(h, testHost, origin, missing, tok); r.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d, want 404 body=%s", missing, r.Code, r.Body.String())
			}
		}
	})
}

func mintProvenanceRemoteUser(t *testing.T, ctx context.Context, store *auth.IdentityStore, project, subID, login, role string) (string, string) {
	t.Helper()
	actor, _, _, err := store.UpsertActorFromGitIdentity(ctx, auth.GitUserProfile{
		Provider: "github", Host: "github.com", ExternalSubjectID: subID,
		Login: login, DisplayName: strings.ToUpper(role), Email: login + "@example.org", EmailVerified: true,
	}, role)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
		ActorID: actor.ID, Prefix: auth.TokenPrefixPAT, Role: role, ProjectIDs: []string{project}, Scopes: []string{"write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return actor.ID, tok.Token
}

func seedProvenancePrivateSentinels(t *testing.T, app *App, adminID, taskID string, reqID, rev int64) []string {
	t.Helper()
	ctx := t.Context()
	sentinels := []string{"PROV-PRIV-HUNK-NOTE-901", "PROV-PRIV-LETTER-902", "PROV-PRIV-ZONE-903", "PROV-PRIV-AUDIT-904", adminID}
	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ActorID: adminID, ProjectRole: deskkit.ProjectRoleAdmin})
	if _, err := app.transactions().CreateOperatorHunkNote(opCtx, transaction.CreateOperatorHunkNoteInput{
		TaskRef: taskID, RequestID: &reqID, FilePath: "secret.go", Body: sentinels[0],
	}); err != nil {
		t.Fatalf("seed private hunk note: %v", err)
	}
	if _, err := applyChange(app, opCtx, Command{
		Action: "receive", Rev: rev, Sender: "Оператор", Title: "Private letter", Body: sentinels[1], Private: true,
	}); err != nil {
		t.Fatalf("seed private letter: %v", err)
	}
	if _, err := dbgen.New(app.db).ZoneUpsertContextZone(ctx, dbgen.ZoneUpsertContextZoneParams{
		Zone: "private", EntityType: "note", EntityKey: "priv-1", Title: "Private zone", Body: sentinels[2], Column7: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("seed private zone: %v", err)
	}
	if _, err := dbgen.New(app.db).IdentityInsertSecurityAuditLog(ctx, dbgen.IdentityInsertSecurityAuditLogParams{
		ActorID: adminID, Action: "secret_admin_action", TargetType: "token", TargetID: "1",
		Outcome: "ok", DetailJson: json.RawMessage(fmt.Sprintf(`{"secret":%q}`, sentinels[3])),
	}); err != nil {
		t.Fatalf("seed audit log: %v", err)
	}
	return sentinels
}

func TestProvenanceHTTPRemoteACLNoOracleAndZeroPrivateLeakPG(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "prov-remote-"), initTestGitRepo(t), "main")
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: provenanceOrigin})
	ctx := t.Context()

	store, project := credentials(app).IdentityStore(), projectIDForIdentity(app)
	adminID, adminTok := mintProvenanceRemoteUser(t, ctx, store, project, "8201", "prov-admin", deskkit.ProjectRoleAdmin)
	_, maintTok := mintProvenanceRemoteUser(t, ctx, store, project, "8202", "prov-maint", deskkit.ProjectRoleMaintainer)
	_, memberTok := mintProvenanceRemoteUser(t, ctx, store, project, "8203", "prov-member", deskkit.ProjectRoleMember)
	_, viewerTok := mintProvenanceRemoteUser(t, ctx, store, project, "8204", "prov-viewer", deskkit.ProjectRoleViewer)
	agentTok, connTok := AgentToken(app), app.ConnectorToken()

	taskID, rev := seedApprovedPartTask(t, app, "none", "Remote provenance privacy test", nil)
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	subRes, err := applyChange(app, agentCtx, Command{Action: "submit", Rev: rev, Task: taskID, Part: "R1", Body: "public body"})
	if err != nil {
		t.Fatal(err)
	}
	sentinels := seedProvenancePrivateSentinels(t, app, adminID, taskID, subRes.Request, subRes.Rev)

	h := app.Handler(provenanceHost)
	reviewEP := fmt.Sprintf("/api/reviews/%d/provenance", subRes.Request)
	taskEP := fmt.Sprintf("/api/tasks/%s/provenance", taskID)

	// 1. Anonymous (401) and connector (403) fail closed with ZERO existence oracle.
	for _, tc := range []struct {
		name, token string
		wantStatus  int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"connector", connTok, http.StatusForbidden},
	} {
		for _, pair := range [][2]string{
			{reviewEP, "/api/reviews/999999/provenance"},
			{taskEP, "/api/tasks/VRN-999999/provenance"},
		} {
			rExist := callProvenanceGET(h, provenanceHost, provenanceOrigin, pair[0], tc.token)
			rMiss := callProvenanceGET(h, provenanceHost, provenanceOrigin, pair[1], tc.token)
			if rExist.Code != tc.wantStatus || rMiss.Code != tc.wantStatus || rExist.Body.String() != rMiss.Body.String() {
				t.Fatalf("%s oracle/status mismatch on %s: exist=(%d %q) miss=(%d %q) want=%d",
					tc.name, pair[0], rExist.Code, rExist.Body.String(), rMiss.Code, rMiss.Body.String(), tc.wantStatus)
			}
		}
	}

	// 2. Unregistered POST is denied (403) even for remote admin.
	postReq := httptest.NewRequest(http.MethodPost, provenanceOrigin+reviewEP, strings.NewReader(`{}`))
	postReq.Host = provenanceHost
	postReq.Header.Set("Origin", provenanceOrigin)
	postReq.Header.Set("Authorization", "Bearer "+adminTok)
	postReq.Header.Set("Content-Type", "application/json")
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusForbidden {
		t.Fatalf("admin POST %s = %d, want 403", reviewEP, postRec.Code)
	}

	// 3. Allowed roles receive 200 with Cache-Control: no-store and ZERO private sentinel leaks.
	for role, tok := range map[string]string{
		"admin": adminTok, "maintainer": maintTok, "member": memberTok, "viewer": viewerTok, "agent": agentTok,
	} {
		for _, ep := range []string{reviewEP, taskEP} {
			rec := callProvenanceGET(h, provenanceHost, provenanceOrigin, ep, tok)
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s GET %s = %d headers=%v body=%s", role, ep, rec.Code, rec.Header(), rec.Body.String())
			}
			for _, s := range sentinels {
				if strings.Contains(rec.Body.String(), s) {
					t.Fatalf("%s GET %s leaked private sentinel %q!", role, ep, s)
				}
			}
		}
	}
}

func TestProvenanceHTTPPairSessionHumanDirectPG(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "prov-pair-"), initTestGitRepo(t), "main")
	repoPath := app.repos[app.project].Path
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: RoleOperator, ID: "operator:local"})

	runProvenanceGit(t, repoPath, "checkout", "-b", "feat/pair-prov")
	head := runProvenanceGit(t, repoPath, "rev-parse", "HEAD")

	startResp, err := app.transactions().PairStart(ctx, transaction.PairStartRequest{
		Repo: app.project, Title: "Pair human direct provenance", Paths: []string{"pair_direct.go"},
		Root: repoPath, Branch: "feat/pair-prov", BaseSHA: head, Holder: "pair-agent",
	})
	if err != nil {
		t.Fatalf("PairStart: %v", err)
	}
	tip, _ := writeAndCommitFile(t, repoPath, "pair_direct.go", "package demo\nfunc PairDirect() int { return 9 }\n", "feat: pair")
	finResp, err := app.transactions().PairFinish(ctx, transaction.PairFinishRequest{
		RunID: startResp.RunID, SHA: tip, Summary: "Pair finished", ChecksPassed: true,
	})
	if err != nil {
		t.Fatalf("PairFinish: %v", err)
	}

	t.Run("zero-git-pair-human-direct", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		readApp := &App{db: app.db, project: app.project}
		defer readApp.Close()
		rec := callProvenanceGET(readApp.Handler(testHost), testHost, origin, fmt.Sprintf("/api/reviews/%d/provenance", finResp.RequestID), readApp.OperatorToken())
		if rec.Code != http.StatusOK {
			t.Fatalf("pair provenance = %d body=%s", rec.Code, rec.Body.String())
		}
		var got ReviewProvenanceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Provenance.Files) != 1 || got.Provenance.Files[0].Path != "pair_direct.go" ||
			got.Provenance.Files[0].Label != factsheet.ProvenanceHumanDirect ||
			got.Provenance.Files[0].Reason != factsheet.ReasonConfirmedHumanDirect {
			t.Fatalf("expected pair_direct.go to be human_direct, got %+v", got.Provenance.Files)
		}
	})
}

func TestProvenanceStoredHunksPreservedWithoutGit(t *testing.T) {
	rec := projectedReviewRecord{
		ID: 77,
		GitSnapshot: &projectedGitSnapshot{
			Repo: "demo", TreeSHA: strings.Repeat("b", 40),
			FileBlobs: map[string]string{"pkg/a.go": strings.Repeat("c", 40)},
		},
		FactSheet: &projectedFactSheetHolder{
			Provenance: &factsheet.ProvenanceReport{
				Files: []factsheet.FileProvenance{{
					Path: "pkg/a.go", Status: "A", NewBlobOID: strings.Repeat("c", 40),
					Hunks: []factsheet.HunkProvenance{{
						Path: "pkg/a.go", HunkHeader: "@@ -0,0 +1,3 @@",
						HunkFingerprint: strings.Repeat("d", 64), Label: factsheet.ProvenanceUnobservedDiff,
					}},
				}},
			},
		},
	}
	diffFiles, storedHunks := extractDiffFilesAndStoredHunks(rec)
	rep := factsheet.ClassifyHunkProvenance(factsheet.ProvenanceInput{
		RunID: 11, Coverage: factsheet.CoverageFull, DiffFiles: diffFiles,
		HumanDirectEdits: []factsheet.HumanDirectEditInput{{Path: "pkg/a.go", NewBlobOID: strings.Repeat("c", 40)}},
	})
	attachStoredHunks(&rep, storedHunks)
	if len(rep.Files) != 1 || rep.Files[0].Status != "A" || len(rep.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	h := rep.Files[0].Hunks[0]
	if h.HunkHeader != "@@ -0,0 +1,3 @@" || h.HunkFingerprint != strings.Repeat("d", 64) ||
		h.Label != factsheet.ProvenanceHumanDirect || h.Reason != factsheet.ReasonConfirmedHumanDirect || h.RunID != 11 {
		t.Fatalf("unexpected attached hunk: %+v", h)
	}
}
