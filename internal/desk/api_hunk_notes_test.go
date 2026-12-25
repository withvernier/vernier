package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
)

const (
	hunkNotesHost   = "hunk-notes.example.test"
	hunkNotesOrigin = "https://" + hunkNotesHost
)

type hunkNotesHTTPFixture struct {
	app       *App
	handler   http.Handler
	project   string
	adminTok  string
	maintTok  string
	memberTok string
	viewerTok string
	agentTok  string
	connTok   string
	taskID    string
	requestID int64
	commitSHA string
}

func newHunkNotesHTTPFixture(t *testing.T) hunkNotesHTTPFixture {
	t.Helper()
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "hunk-notes-http-"), initTestGitRepo(t), "main")
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: hunkNotesOrigin})

	ctx := t.Context()
	store := credentials(app).IdentityStore()
	project := projectIDForIdentity(app)

	mintUser := func(subID, login, role string) (string, string) {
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

	_, adminTok := mintUser("7101", "admin-hn", deskkit.ProjectRoleAdmin)
	_, maintTok := mintUser("7102", "maint-hn", deskkit.ProjectRoleMaintainer)
	_, memberTok := mintUser("7103", "member-hn", deskkit.ProjectRoleMember)
	_, viewerTok := mintUser("7104", "viewer-hn", deskkit.ProjectRoleViewer)

	f := hunkNotesHTTPFixture{
		app:       app,
		handler:   app.Handler(hunkNotesHost),
		project:   project,
		adminTok:  adminTok,
		maintTok:  maintTok,
		memberTok: memberTok,
		viewerTok: viewerTok,
		agentTok:  AgentToken(app),
		connTok:   app.ConnectorToken(),
	}

	// Seed a real task, approved plan, and submitted review_request.
	rev, err := dbgen.New(app.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	localOpCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	created, err := applyChange(app, localOpCtx, Command{Action: "create", Rev: rev, Title: "Private hunk notes HTTP test", Repo: "none"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	planRes, err := applyChange(app, agentCtx, Command{
		Action: "plan", Rev: created.Rev, Task: created.Task,
		Rows: []Criteria{{Text: "Deliver server notes"}},
	})
	if err != nil {
		t.Fatalf("plan task: %v", err)
	}
	appRes, err := applyChange(app, localOpCtx, Command{Action: "approve", Rev: planRes.Rev, ID: planRes.Request})
	if err != nil {
		t.Fatalf("approve plan: %v", err)
	}
	subRes, err := applyChange(app, agentCtx, Command{
		Action: "submit", Rev: appRes.Rev, Task: created.Task, Part: "R1", Body: "Submitted for review",
	})
	if err != nil {
		t.Fatalf("submit R1: %v", err)
	}
	f.taskID = created.Task
	f.requestID = subRes.Request
	f.commitSHA = strings.Repeat("a", 40)
	return f
}

func (f hunkNotesHTTPFixture) call(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, hunkNotesOrigin+path, strings.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", hunkNotesOrigin)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestHunkNotesHTTPIFCNoOracleAndZeroLeakPG(t *testing.T) {
	f := newHunkNotesHTTPFixture(t)
	basePath := fmt.Sprintf("/api/tasks/%s/hunk-notes", f.taskID)
	missingBase := "/api/tasks/VRN-999999/hunk-notes"
	const sentinel = "PRIVATE-HUNK-SENTINEL-NO-LEAK-9812"

	// 1. Admin creates root private note; maintainer replies in team thread.
	createBody := fmt.Sprintf(`{"request_id":%d,"file_path":"internal/app.go","hunk_header":"@@ -1,3 +1,5 @@","line_key":"internal/app.go:4","body":"%s"}`, f.requestID, sentinel)
	createRec := f.call(http.MethodPost, basePath, f.adminTok, createBody)
	if createRec.Code != http.StatusOK || createRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("admin POST %s = %d headers=%v body=%s", basePath, createRec.Code, createRec.Header(), createRec.Body.String())
	}
	var root transaction.OperatorHunkNote
	if err := json.Unmarshal(createRec.Body.Bytes(), &root); err != nil || root.ID <= 0 || root.Confidentiality != "private" {
		t.Fatalf("decode root note: %+v err=%v", root, err)
	}

	replyRec := f.call(http.MethodPost, basePath, f.maintTok, fmt.Sprintf(`{"parent_note_id":%d,"body":"Maintainer reply %s"}`, root.ID, sentinel))
	if replyRec.Code != http.StatusOK {
		t.Fatalf("maintainer reply = %d body=%s", replyRec.Code, replyRec.Body.String())
	}
	var reply transaction.OperatorHunkNote
	if err := json.Unmarshal(replyRec.Body.Bytes(), &reply); err != nil || reply.ParentNoteID == nil || *reply.ParentNoteID != root.ID {
		t.Fatalf("decode reply: %+v err=%v", reply, err)
	}

	// 2. Fail-closed 2D IFC / RBAC with ZERO existence oracle across all 5 endpoints.
	unauthCases := []struct {
		name, token string
		wantStatus  int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"agent", f.agentTok, http.StatusForbidden},
		{"connector", f.connTok, http.StatusForbidden},
		{"viewer", f.viewerTok, http.StatusForbidden},
		{"member", f.memberTok, http.StatusForbidden},
	}
	for _, tc := range unauthCases {
		for _, op := range []struct {
			method, existingPath, missingPath, body string
		}{
			{http.MethodGet, basePath, missingBase, ""},
			{http.MethodPost, basePath, missingBase, `{"file_path":"a.go","body":"x"}`},
			{http.MethodPatch, fmt.Sprintf("%s/%d", basePath, root.ID), missingBase + "/999999", `{"status":"resolved"}`},
			{http.MethodDelete, fmt.Sprintf("%s/%d", basePath, root.ID), missingBase + "/999999", ""},
			{http.MethodPost, fmt.Sprintf("%s/%d/promote", basePath, root.ID), missingBase + "/999999/promote", fmt.Sprintf(`{"request_id":%d,"line_number":4}`, f.requestID)},
		} {
			rExist := f.call(op.method, op.existingPath, tc.token, op.body)
			rMiss := f.call(op.method, op.missingPath, tc.token, op.body)
			if rExist.Code != tc.wantStatus || rMiss.Code != tc.wantStatus || rExist.Body.String() != rMiss.Body.String() {
				t.Fatalf("%s %s %s oracle/status leak: exist=(%d %q) miss=(%d %q) want=%d",
					tc.name, op.method, op.existingPath, rExist.Code, rExist.Body.String(), rMiss.Code, rMiss.Body.String(), tc.wantStatus)
			}
		}
	}

	// 3. Zero leak to agent surfaces: /api/state, /api/tasks/{id}, /api/reviews/{id}.
	for _, path := range []string{
		"/api/state",
		"/api/tasks/" + f.taskID,
		fmt.Sprintf("/api/reviews/%d", f.requestID),
	} {
		rec := f.call(http.MethodGet, path, f.agentTok, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("agent GET %s = %d body=%s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), sentinel) {
			t.Fatalf("agent GET %s leaked private hunk note sentinel!", path)
		}
	}

	// 4. Secret rejected on explicit promote without mutating note status; clean promote succeeds.
	fakeSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	badPromote := f.call(http.MethodPost, fmt.Sprintf("%s/%d/promote", basePath, reply.ID), f.maintTok,
		fmt.Sprintf(`{"request_id":%d,"line_number":4,"commit_sha":%q,"body":"secret=%s"}`, f.requestID, f.commitSHA, fakeSecret))
	if badPromote.Code != http.StatusBadRequest {
		t.Fatalf("promote with secret = %d, want 400 body=%s", badPromote.Code, badPromote.Body.String())
	}

	okPromote := f.call(http.MethodPost, fmt.Sprintf("%s/%d/promote", basePath, reply.ID), f.maintTok,
		fmt.Sprintf(`{"request_id":%d,"line_number":4,"commit_sha":%q,"body":"Public review remark from promote"}`, f.requestID, f.commitSHA))
	if okPromote.Code != http.StatusOK {
		t.Fatalf("maintainer promote = %d body=%s", okPromote.Code, okPromote.Body.String())
	}
	var promoted transaction.PromoteOperatorHunkNoteResponse
	if err := json.Unmarshal(okPromote.Body.Bytes(), &promoted); err != nil ||
		promoted.PromotedCommentID <= 0 || promoted.Note.Status != transaction.HunkNoteStatusPromoted {
		t.Fatalf("unexpected promote response: %+v err=%v", promoted, err)
	}

	// Unpromoted root note remains invisible to agent while promoted remark is in review_diff_comment.
	revRec := f.call(http.MethodGet, fmt.Sprintf("/api/reviews/%d", f.requestID), f.agentTok, "")
	if revRec.Code != http.StatusOK || !strings.Contains(revRec.Body.String(), "Public review remark from promote") ||
		strings.Contains(revRec.Body.String(), sentinel) {
		t.Fatalf("unexpected agent review visibility after promote: %s", revRec.Body.String())
	}

	// 5. Maintainer can resolve and delete root note (cascading child reply, preserving review_diff_comment).
	patchRec := f.call(http.MethodPatch, fmt.Sprintf("%s/%d", basePath, root.ID), f.maintTok, `{"status":"resolved"}`)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH root = %d body=%s", patchRec.Code, patchRec.Body.String())
	}
	delRec := f.call(http.MethodDelete, fmt.Sprintf("%s/%d", basePath, root.ID), f.maintTok, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE root = %d body=%s", delRec.Code, delRec.Body.String())
	}
	listRec := f.call(http.MethodGet, basePath, f.adminTok, "")
	var listResp transaction.OperatorHunkNotesListResponse
	if listRec.Code != http.StatusOK || json.Unmarshal(listRec.Body.Bytes(), &listResp) != nil || len(listResp.Notes) != 0 {
		t.Fatalf("expected empty list after cascade delete, code=%d resp=%+v", listRec.Code, listResp)
	}
}

func TestHunkNotesLocalModeOperatorAllowedAgentDeniedPG(t *testing.T) {
	requireDeskPostgres(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "hunk-notes-local-"), initTestGitRepo(t), "main")
	const localHost = "127.0.0.1:8791"
	h := app.Handler(localHost)

	rev, err := dbgen.New(app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	created, err := applyChange(app, opCtx, Command{Action: "create", Rev: rev, Title: "Local hunk note task", Repo: "none"})
	if err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/api/tasks/%s/hunk-notes", created.Task)
	doLocal := func(method, body string, asAgent bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+localHost+path, strings.NewReader(body))
		req.Host = localHost
		req.Header.Set("Origin", "http://"+localHost)
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Content-Type", "application/json")
		if asAgent {
			req.Header.Set("X-VRN-Actor", "agent")
		} else {
			req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := doLocal(http.MethodPost, `{"file_path":"main.go","body":"Локальная заметка"}`, false); rec.Code != http.StatusOK {
		t.Fatalf("local operator POST = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doLocal(http.MethodGet, "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Локальная заметка") {
		t.Fatalf("local operator GET = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doLocal(http.MethodGet, "", true); rec.Code != http.StatusForbidden {
		t.Fatalf("local agent GET = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if rec := doLocal(http.MethodPost, `{"file_path":"main.go","body":"sneak"}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("local agent POST = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
}
