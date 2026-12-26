package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/transaction"
	"vernier/internal/schedule"
)

const actionabilityTestOrigin = "https://actionability.example.test"

func TestActionabilityHTTP(t *testing.T) {
	requireDeskPostgres(t)
	repoPath := initTestGitRepo(t)
	desktest.WriteAndCommit(t, repoPath, ".vernier/policy.yaml", "version: 1\nproject:\n  task_prefix: app\n", "Configure task prefix")
	app := openSharedProjectApp(t, newTempDeskDir(t, "actionability-http-"), repoPath, "main")
	var version int
	if err := app.db.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", version, err)
	}
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: actionabilityTestOrigin})
	f := actionabilityHTTPFixture{app: app, handler: app.Handler("actionability.example.test"), project: projectIDForIdentity(app)}
	f.operator = f.mint(t, "local", auth.TokenPrefixPAT, deskkit.ProjectRoleAdmin, f.project)
	t.Run("task identity in history", f.testTaskIdentity)
	t.Run("pagination and exact counts", f.testPagination)
	t.Run("route access and authenticated viewer", f.testAccess)
	t.Run("revision and projection share a snapshot", f.testSnapshot)
}

type actionabilityHTTPFixture struct {
	app      *App
	handler  http.Handler
	project  string
	operator string
}

func (f actionabilityHTTPFixture) testTaskIdentity(t *testing.T) {
	type identity struct {
		TaskID string `json:"task_id"`
		Number int32  `json:"number"`
		Code   string `json:"code"`
		Title  string `json:"title"`
	}
	want := make(map[string]identity)
	for _, tc := range []struct{ repo, prefix, title string }{
		{f.app.project, "APP", "Cancelled project task"},
		{"unregistered", "VRN", "Cancelled task from another repository"},
		{"", "APP", "Cancelled task from before repository assignment"},
	} {
		task := identity{Title: tc.title}
		err := f.app.db.QueryRow(t.Context(), `
			WITH inserted AS (
			    INSERT INTO task (id, kind, title, owner_id, closed_status)
			    VALUES (gen_random_uuid(), 'work', $2, 'local', 'cancelled') RETURNING id
			)
			INSERT INTO item (task_id, repo)
			SELECT id, $1 FROM inserted RETURNING task_id::text, number
		`, tc.repo, tc.title).Scan(&task.TaskID, &task.Number)
		if err != nil {
			t.Fatal(err)
		}
		task.Code = fmt.Sprintf("%s-%d", tc.prefix, task.Number)
		want[task.TaskID] = task
	}
	rec := f.request(t.Context(), "/api/actionability?group=past", f.operator)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Items []identity `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for _, got := range response.Items {
		if task, ok := want[got.TaskID]; ok {
			if got != task {
				t.Errorf("history task = %+v, want %+v", got, task)
			}
			delete(want, got.TaskID)
		}
	}
	if len(want) > 0 {
		t.Fatalf("tasks missing from history: %+v", want)
	}
}

func (f actionabilityHTTPFixture) testPagination(t *testing.T) {
	desktest.MustExec(t, t.Context(), f.app.db, `
		WITH tasks AS (
		    INSERT INTO task (id, kind, title, owner_id, closed_status)
		    SELECT gen_random_uuid(), 'work', 'Actionability task',
		           CASE WHEN n = 52 THEN 'someone-else' ELSE 'local' END,
		           CASE WHEN n > 52 THEN 'cancelled' END
		    FROM generate_series(1, 102) n
		    RETURNING id, owner_id, closed_status
		)
		INSERT INTO item (task_id, repo, updated_rev)
		SELECT id, 'pagination', CASE WHEN closed_status IS NOT NULL THEN 3 WHEN owner_id <> 'local' THEN 2 ELSE 1 END
		FROM tasks
	`)
	f.addTask(t, "unrelated", "local")
	rev, err := dbgen.New(f.app.db).BumpDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	counts := projection.ActionabilityCounts{Mine: 51, Other: 1, Past: 50}
	for _, tc := range []struct {
		query string
		size  int
		first projection.ActionabilityGroup
	}{
		{"", 50, projection.GroupOther},
		{"&group=mine", 50, projection.GroupMine},
		{"&group=mine&offset=50&limit=1", 1, projection.GroupMine},
		{"&group=mine&offset=51", 0, ""},
		{"&group=past&limit=1", 1, projection.GroupPast},
		{"&include_closed=true&limit=1", 1, projection.GroupPast},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page := f.page(t, t.Context(), "/api/actionability?repo=pagination"+tc.query, f.operator)
			if page.Rev != rev || page.Counts != counts || len(page.Items) != tc.size {
				t.Fatalf("rev=%d counts=%+v items=%d, want rev=%d counts=%+v items=%d", page.Rev, page.Counts, len(page.Items), rev, counts, tc.size)
			}
			if tc.size > 0 && page.Items[0].Group != tc.first {
				t.Fatalf("first item = %+v, want group %q", page.Items[0], tc.first)
			}
		})
	}
	for _, query := range []string{"?group=unknown", "?offset=-1", "?limit=-1", "?include_closed=x"} {
		rec := f.request(t.Context(), "/api/actionability"+query, f.operator)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("query %q returned %d, want 422: %s", query, rec.Code, rec.Body.String())
		}
	}
}

func (f actionabilityHTTPFixture) testAccess(t *testing.T) {
	desktest.MustExec(t, t.Context(), f.app.db, "INSERT INTO actor (id, kind, display_name) VALUES ('worker', 'agent', 'Worker')")
	mine := f.addTask(t, "acl", "worker")
	other := f.addTask(t, "acl", "local")
	agent := f.mint(t, "worker", auth.TokenPrefixAgent, "", f.project)
	connector := f.mint(t, "local", auth.TokenPrefixConnector, "", f.project)
	foreign := f.mint(t, "worker", auth.TokenPrefixAgent, "", "other-project")
	path := "/p/" + f.project + "/api/actionability?repo=acl&group=mine"
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"connector", connector, http.StatusForbidden},
		{"foreign project credential", foreign, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.request(t.Context(), path, tc.token)
			if rec.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
	for _, tc := range []struct{ token, task string }{{agent, mine}, {f.operator, other}} {
		page := f.page(t, t.Context(), path+"&viewer=someone-else", tc.token)
		if page.Counts != (projection.ActionabilityCounts{Mine: 1, Other: 1}) || len(page.Items) != 1 ||
			page.Items[0].TaskID != tc.task || page.Items[0].PrimaryAction != projection.ActionPlan {
			t.Fatalf("page = %+v, want one actionable task %s for the authenticated viewer", page, tc.task)
		}
	}
	viewer := f.mint(t, "local", auth.TokenPrefixPAT, deskkit.ProjectRoleViewer, f.project)
	nonAgent := f.mint(t, "local", auth.TokenPrefixAgent, "", f.project)
	for _, token := range []string{viewer, nonAgent} {
		page := f.page(t, t.Context(), path, token)
		if page.Counts != (projection.ActionabilityCounts{Other: 2}) || len(page.Items) != 0 {
			t.Fatalf("read-only projection = %+v, want both tasks in other", page)
		}
	}
}

func (f actionabilityHTTPFixture) testSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	q := dbgen.New(f.app.db)
	oldRev, err := q.GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(t.Context())

	// Let the handler read rev, then block its projection query until the writer commits.
	if _, err := writer.Exec(ctx, "LOCK TABLE task IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `
		WITH inserted AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    VALUES (gen_random_uuid(), 'work', 'Concurrent task', 'local') RETURNING id
		)
		INSERT INTO item (task_id, repo) SELECT id, 'snapshot' FROM inserted
	`); err != nil {
		t.Fatal(err)
	}
	newRev, err := q.WithTx(writer).BumpDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/actionability?repo=snapshot"
	response := make(chan *httptest.ResponseRecorder, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		response <- f.request(ctx, path, f.operator)
	}()
	defer func() {
		cancel()
		<-done
	}()
	f.waitForProjectionLock(t, ctx)
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-response:
		page := decodeActionabilityPage(t, rec)
		if page.Rev != oldRev || page.Counts != (projection.ActionabilityCounts{}) || len(page.Items) != 0 {
			t.Fatalf("in-flight page = %+v, want empty snapshot at rev %d", page, oldRev)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	page := f.page(t, ctx, path, f.operator)
	if page.Rev != newRev || page.Counts != (projection.ActionabilityCounts{Mine: 1}) || len(page.Items) != 1 {
		t.Fatalf("fresh page = %+v, want one mine item at rev %d", page, newRev)
	}
}

func (f actionabilityHTTPFixture) waitForProjectionLock(t *testing.T, ctx context.Context) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		err := f.app.db.QueryRow(ctx, `
			SELECT EXISTS (
			    SELECT FROM pg_locks WHERE relation = 'task'::regclass AND NOT granted
			      AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			)
		`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("projection did not reach the locked task table: %v", ctx.Err())
		}
	}
}

func (f actionabilityHTTPFixture) addTask(t *testing.T, repo, owner string) string {
	t.Helper()
	var id string
	err := f.app.db.QueryRow(t.Context(), `
		WITH inserted AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    VALUES (gen_random_uuid(), 'work', 'Actionability task', $2) RETURNING id
		)
		INSERT INTO item (task_id, repo) SELECT id, $1 FROM inserted RETURNING task_id::text
	`, repo, owner).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f actionabilityHTTPFixture) mint(t *testing.T, actor, prefix, role, project string) string {
	t.Helper()
	token, err := credentials(f.app).IdentityStore().CreateAPIToken(t.Context(), auth.CreateAPITokenInput{
		ActorID: actor, Prefix: prefix, Role: role, ProjectIDs: []string{project}, Scopes: []string{"read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return token.Token
}

func (f actionabilityHTTPFixture) request(ctx context.Context, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, actionabilityTestOrigin+path, nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", actionabilityTestOrigin)
	req.Header.Set("X-VRN-Actor", "someone-else")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f actionabilityHTTPFixture) page(t *testing.T, ctx context.Context, path, token string) actionabilityResponse {
	t.Helper()
	return decodeActionabilityPage(t, f.request(ctx, path, token))
}

func decodeActionabilityPage(t *testing.T, rec *httptest.ResponseRecorder) actionabilityResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var page actionabilityResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Items == nil {
		t.Fatalf("invalid actionability response %s: %v", rec.Body.String(), err)
	}
	return page
}

func TestActionabilityAPIScheduleWaitingOverlay(t *testing.T) {
	requireDeskPostgres(t)
	repoPath, sha1, sha2 := prepareOverlayGitRepo(t)
	app := openSharedProjectApp(t, newTempDeskDir(t, "actionability-overlay-"), repoPath, "main")
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: actionabilityTestOrigin})
	f := actionabilityHTTPFixture{app: app, handler: app.Handler("actionability.example.test"), project: projectIDForIdentity(app)}
	desktest.MustExec(t, t.Context(), app.db, `
		INSERT INTO actor (id, kind, display_name)
		VALUES ('overlay-operator', 'human', 'Overlay Operator') ON CONFLICT DO NOTHING
	`)
	desktest.MustExec(t, t.Context(), app.db, `
		INSERT INTO project_member (project_id, actor_id, role)
		VALUES ($1, 'overlay-operator', 'admin') ON CONFLICT DO NOTHING
	`, f.project)
	writerTok, err := credentials(app).IdentityStore().CreateAPIToken(t.Context(), auth.CreateAPITokenInput{
		ActorID: "overlay-operator", Prefix: auth.TokenPrefixPAT, Role: deskkit.ProjectRoleAdmin,
		ProjectIDs: []string{f.project}, Scopes: []string{"read", "write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.operator = writerTok.Token

	t1Code, t2Code, t3Code := seedScheduleOverlayTasks(t, f, sha1, sha2)

	_, report, err := app.coordination().CoordinatorEngine().BuildScheduleSnapshot(t.Context())
	if err != nil {
		t.Fatalf("BuildScheduleSnapshot failed: %v", err)
	}
	if cached := app.coordination().CoordinatorEngine().CachedScheduleWaiting(); len(cached) != len(report.Waiting) || len(cached) < 3 {
		t.Fatalf("unexpected cached waiting entries: cached=%d report=%d (%+v)", len(cached), len(report.Waiting), report.Waiting)
	}
	var sawDeadlock bool
	for _, w := range report.Waiting {
		if len(w.Reasons) > 0 && w.Reasons[0].Code == schedule.ReasonPendingResultDeadlock {
			sawDeadlock = true
		}
	}
	if !sawDeadlock {
		t.Fatalf("expected %s in schedule report.Waiting: %+v", schedule.ReasonPendingResultDeadlock, report.Waiting)
	}

	page := f.page(t, t.Context(), "/p/"+f.project+"/api/actionability?repo="+app.project, f.operator)
	byCode := make(map[string]projection.TaskActionability, len(page.Items))
	for _, item := range page.Items {
		byCode[item.Code] = item
	}

	for _, tc := range []struct {
		code, wantReason, wantByTask, wantByPart, hintSubstr string
	}{
		{t1Code, projection.ReasonScheduleDeadlock, t2Code, "R1", "Циклическая блокировка"},
		{t2Code, projection.ReasonScheduleDeadlock, t1Code, "R1", "Циклическая блокировка"},
		{t3Code, projection.ReasonSchedulePendingResult, t1Code, "R1", t1Code},
	} {
		item, ok := byCode[tc.code]
		if !ok {
			t.Fatalf("task %s missing from /api/actionability response: %+v", tc.code, page.Items)
		}
		if item.Phase != projection.PhaseBlocked || item.Reason != tc.wantReason {
			t.Fatalf("task %s phase=%q reason=%q, want phase=blocked reason=%q (item=%+v)", tc.code, item.Phase, item.Reason, tc.wantReason, item)
		}
		if item.PrimaryAction != "" || item.ActionScope != "" || len(item.AvailableActions) != 0 {
			t.Fatalf("task %s unexpected action fields: %+v", tc.code, item)
		}
		if item.BlockedByTask != tc.wantByTask || item.BlockedByPart != tc.wantByPart {
			t.Fatalf("task %s blocked_by=%s:%s, want %s:%s", tc.code, item.BlockedByTask, item.BlockedByPart, tc.wantByTask, tc.wantByPart)
		}
		if !strings.Contains(item.BlockedHint, tc.hintSubstr) {
			t.Fatalf("task %s blocked_hint=%q, want substring %q", tc.code, item.BlockedHint, tc.hintSubstr)
		}
	}
	if wantCounts := projection.SummarizeActionabilityCounts(page.Items); page.Counts != wantCounts {
		t.Fatalf("counts=%+v inconsistent with items=%+v", page.Counts, wantCounts)
	}
}

func prepareOverlayGitRepo(t *testing.T) (repoPath, sha1, sha2 string) {
	t.Helper()
	repoPath = initTestGitRepo(t)
	desktest.WriteAndCommit(t, repoPath, "a.go", "package main\n", "Add a.go")
	desktest.WriteAndCommit(t, repoPath, "b.go", "package main\n", "Add b.go")
	mainSHA := strings.TrimSpace(desktest.RunGit(t, repoPath, "rev-parse", "HEAD"))

	desktest.RunGit(t, repoPath, "checkout", "-b", "feat/overlay-t1-r1", mainSHA)
	desktest.WriteAndCommit(t, repoPath, "a.go", "package main\n// task1\n", "Task 1 R1")
	sha1 = strings.TrimSpace(desktest.RunGit(t, repoPath, "rev-parse", "HEAD"))

	desktest.RunGit(t, repoPath, "checkout", "-b", "feat/overlay-t2-r1", mainSHA)
	desktest.WriteAndCommit(t, repoPath, "b.go", "package main\n// task2\n", "Task 2 R1")
	sha2 = strings.TrimSpace(desktest.RunGit(t, repoPath, "rev-parse", "HEAD"))
	desktest.RunGit(t, repoPath, "checkout", "main")
	return repoPath, sha1, sha2
}

func seedScheduleOverlayTasks(t *testing.T, f actionabilityHTTPFixture, sha1, sha2 string) (string, string, string) {
	t.Helper()
	t1ID := f.postAction(t, Command{Action: "create", Repo: f.app.project, Title: "Deadlock task 1"}).Task
	p1 := f.postAction(t, Command{Action: "plan", Task: t1ID, Rows: []Criteria{
		{Text: "R1 modifies a.go", Paths: []string{"a.go"}},
		{Text: "R2 modifies b.go", Paths: []string{"b.go"}},
	}})
	f.postAction(t, Command{Action: "approve", ID: p1.Request})
	f.approvePartR1(t, t1ID, sha1)

	t2ID := f.postAction(t, Command{Action: "create", Repo: f.app.project, Title: "Deadlock task 2"}).Task
	p2 := f.postAction(t, Command{Action: "plan", Task: t2ID, Rows: []Criteria{
		{Text: "R1 modifies b.go", Paths: []string{"b.go"}},
		{Text: "R2 modifies a.go", Paths: []string{"a.go"}},
	}})
	f.postAction(t, Command{Action: "approve", ID: p2.Request})
	f.approvePartR1(t, t2ID, sha2)

	t3ID := f.postAction(t, Command{Action: "create", Repo: f.app.project, Title: "Pending waiter task 3"}).Task
	p3 := f.postAction(t, Command{Action: "plan", Task: t3ID, Rows: []Criteria{
		{Text: "R1 modifies a.go", Paths: []string{"a.go"}},
	}})
	f.postAction(t, Command{Action: "approve", ID: p3.Request})

	return f.lookupTaskCode(t, t1ID), f.lookupTaskCode(t, t2ID), f.lookupTaskCode(t, t3ID)
}

func (f actionabilityHTTPFixture) postAction(t *testing.T, cmd Command) transaction.Result {
	t.Helper()
	rev, err := dbgen.New(f.app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cmd.Rev = rev
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, actionabilityTestOrigin+"/p/"+f.project+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", actionabilityTestOrigin)
	req.Header.Set("Authorization", "Bearer "+f.operator)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/action (%s) = %d: %s", cmd.Action, rec.Code, rec.Body.String())
	}
	var res transaction.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func (f actionabilityHTTPFixture) approvePartR1(t *testing.T, taskID, sha string) {
	t.Helper()
	var reviewID int64
	if err := f.app.db.QueryRow(t.Context(), `
		WITH review AS (
			INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
			SELECT task_id, plan_rev, 'R1', 'overlay-operator', 'worker', 'r1-result', jsonb_build_object($2::text, $3::text)
			FROM approved_plan WHERE task_id = $1
			RETURNING id
		)
		INSERT INTO submission (request_id, body)
		SELECT id, 'R1 completed.' FROM review RETURNING request_id
	`, taskID, f.app.project, sha).Scan(&reviewID); err != nil {
		t.Fatal(err)
	}
	f.postAction(t, Command{Action: "approve", ID: reviewID})
}

func (f actionabilityHTTPFixture) lookupTaskCode(t *testing.T, taskID string) string {
	t.Helper()
	var num int
	if err := f.app.db.QueryRow(t.Context(), `SELECT number FROM item WHERE task_id = $1::uuid`, taskID).Scan(&num); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("VRN-%d", num)
}
