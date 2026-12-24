package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/projection"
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
