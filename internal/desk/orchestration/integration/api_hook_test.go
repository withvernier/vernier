package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func TestHookBindingEndpoint(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hook Binding"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows: []Criteria{
			{Text: "Implement hook API", Paths: []string{"internal/desk/", "internal/agentcli/hook_events.go"}},
		},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	start := Command{
		Rev:    f.Rev,
		Action: "start",
		Task:   taskID,
		Part:   "R1",
		Root:   repo.Path,
		Branch: "feat/one",
		SHA:    head,
		Holder: "agent-hook",
	}
	runID := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if runID <= 0 {
		t.Fatal("expected positive run ID")
	}

	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)

	// Mark run as tainted so we verify taint fields are projected by /api/hook/binding.
	f.post(t, Command{
		Action:      "taint_run",
		Task:        taskID,
		Run:         runID,
		TaintSource: "mail:untrusted-42.eml",
	}, 200)

	doGet := func(rawQuery string, configure func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		target := origin + "/api/hook/binding"
		if rawQuery != "" {
			target += "?" + rawQuery
		}
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		if configure != nil {
			configure(req)
		}
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated / unknown principal is rejected fail-closed (403).
	if rec := doGet("", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unknown principal, got %d: %s", rec.Code, rec.Body)
	}

	// 2. Connector principal is rejected fail-closed (403).
	if rec := doGet("", func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+f.app.ConnectorToken())
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for connector principal, got %d: %s", rec.Code, rec.Body)
	}

	// 3. Invalid run query parameter returns 400.
	if rec := doGet("run=abc", func(r *http.Request) {
		r.Header.Set("X-VRN-Actor", "agent")
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid run param, got %d: %s", rec.Code, rec.Body)
	}

	// 4. Agent principal gets full active run binding including tainted & allowed_paths.
	assertAgentGetsTaintedRunBinding(t, repo, taskKey, runID, doGet, f, taskID, head)

	// 5. Operator principal can also access /api/hook/binding and filter by task UUID.
	recOp := doGet("task="+url.QueryEscape(taskID), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	})
	if recOp.Code != http.StatusOK {
		t.Fatalf("expected 200 for operator principal, got %d: %s", recOp.Code, recOp.Body)
	}
	var respOp hookBindingResponse
	if err := json.Unmarshal(recOp.Body.Bytes(), &respOp); err != nil {
		t.Fatalf("decode operator response: %v", err)
	}
	if respOp.Binding == nil || respOp.Binding.RunID != runID {
		t.Fatalf("expected run %d for task UUID filter, got %+v", runID, respOp)
	}

	// 6. Non-matching worktree returns empty bindings list (never null) and nil binding.
	outside := t.TempDir()
	recMiss := doGet("worktree="+url.QueryEscape(outside), func(r *http.Request) {
		r.Header.Set("X-VRN-Actor", "agent")
	})
	if recMiss.Code != http.StatusOK {
		t.Fatalf("expected 200 for non-matching worktree, got %d: %s", recMiss.Code, recMiss.Body)
	}
	var respMiss hookBindingResponse
	if err := json.Unmarshal(recMiss.Body.Bytes(), &respMiss); err != nil {
		t.Fatalf("decode miss response: %v", err)
	}
	if respMiss.Binding != nil || len(respMiss.Bindings) != 0 {
		t.Fatalf("expected empty binding for unrelated worktree, got %+v", respMiss)
	}
}

func assertAgentGetsTaintedRunBinding(t *testing.T, repo gitcheck.Repository, taskKey string, runID int64, doGet func(rawQuery string, configure func(*http.Request)) *httptest.ResponseRecorder, f *projectFixture, taskID string, head string) {
	t.Helper()
	subDir := filepath.Join(repo.Path, "internal", "desk")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	q := url.Values{}
	q.Set("task", taskKey)
	q.Set("run", fmt.Sprintf("%d", runID))
	q.Set("worktree", subDir)
	rec := doGet(q.Encode(), func(r *http.Request) {
		r.Header.Set("X-VRN-Actor", "agent")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for agent principal, got %d: %s", rec.Code, rec.Body)
	}

	var resp hookBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, rec.Body)
	}
	if resp.Rev != f.Rev {
		t.Fatalf("rev=%d, want %d", resp.Rev, f.Rev)
	}
	if resp.Project != f.app.project || resp.RepoRoot != repo.Path {
		t.Fatalf("project/repo_root mismatch: got (%q, %q), want (%q, %q)", resp.Project, resp.RepoRoot, f.app.project, repo.Path)
	}
	if resp.Binding == nil || len(resp.Bindings) != 1 {
		t.Fatalf("expected 1 binding, got binding=%v len=%d", resp.Binding, len(resp.Bindings))
	}
	b := resp.Binding
	if b.RunID != runID || b.TaskID != taskID || b.TaskKey != taskKey || b.Part != "R1" || b.Plan != 1 {
		t.Fatalf("unexpected binding identity: %+v", b)
	}
	if b.Phase != "implement" {
		t.Fatalf("phase=%q, want implement", b.Phase)
	}
	if !slices.Equal(b.AllowedPaths, []string{"internal/agentcli/hook_events.go", "internal/desk/"}) {
		t.Fatalf("allowed_paths=%v", b.AllowedPaths)
	}
	if !b.Tainted || b.TaintSource != "mail:untrusted-42.eml" || b.TaintedAt == nil {
		t.Fatalf("expected active taint on binding, got %+v", b)
	}
	if b.WorktreePath != repo.Path || b.Branch != "feat/one" || b.BaseSHA != head || b.Holder != "agent-hook" {
		t.Fatalf("unexpected worktree/branch/holder metadata: %+v", b)
	}
}

func TestHookBindingPendingAttentionProjection(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hook pending attention"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows: []Criteria{
			{Text: "Part R1", Paths: []string{"internal/desk/runtime/"}},
			{Text: "Part R2", Paths: []string{"internal/hook/"}},
		},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	runA := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "worker-r1",
	})).Run
	f.read(t)
	wtB := filepath.Join(t.TempDir(), "wt-r2")
	f.git("worktree", "add", "-b", "feat/r2", wtB, "HEAD")
	if resolved, err := filepath.EvalSymlinks(wtB); err == nil {
		wtB = resolved
	}
	runB := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R2",
		Root: wtB, Branch: "feat/r2", SHA: head, Holder: "worker-r2",
	})).Run
	f.read(t)

	proj, err := dbgen.New(f.app.db).GetProjectIdentity(t.Context(), f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	sendHuman := func(title, body string) int64 {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"})
		ctx = transaction.WithInteractiveTaskMessage(ctx, proj.ProjectID, "")
		res, err := f.app.change(ctx, Command{
			Action: "receive", Task: taskID, Rev: f.Rev, Title: title, Body: body,
		})
		if err != nil {
			t.Fatal(err)
		}
		f.read(t)
		return res.Letter
	}

	fakeSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	letterPublicA := sendHuman("Уточнение\u202e R1", "Учти проверку и сохрани обратную совместимость.")
	letterPrivateA := sendHuman("Секретное письмо", "Приватное содержимое не должно утечь.")
	letterClosedA := sendHuman("Уже закрытое", "Закрыто ранее.")
	letterPublicB := sendHuman("Уточнение R2", "Только для run B.")

	// Assign letters directly to simulate reconciler routing, defense-in-depth redaction, and post-hoc privacy change.
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE letter SET body = $2 WHERE id = $1`, []any{letterPublicA, "Учти проверку " + fakeSecret + " и сохрани обратную совместимость."}},
		{`UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $1 WHERE source_letter_id IN ($2, $3)`, []any{runA, letterPublicA, letterPrivateA}},
		{`UPDATE letter SET private = true WHERE id = $1`, []any{letterPrivateA}},
		{`UPDATE task_attention SET status = 'completed', assigned_run_id = $1, outcome_kind = 'incorporated', outcome_ref = 'commit:abcdef1', completed_at = clock_timestamp() WHERE source_letter_id = $2`, []any{runA, letterClosedA}},
		{`UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $1 WHERE source_letter_id = $2`, []any{runB, letterPublicB}},
	} {
		if _, err := f.app.db.Exec(t.Context(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/hook/binding?run=%d", origin, runA), nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-VRN-Actor", "agent")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hook/binding = %d: %s", rec.Code, rec.Body.String())
	}
	var resp hookBindingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode binding response: %v", err)
	}
	if resp.Binding == nil || len(resp.Binding.PendingAttention) != 1 {
		t.Fatalf("expected 1 pending_attention for runA, got %+v", resp.Binding)
	}
	item := resp.Binding.PendingAttention[0]
	if item.SourceLetterID != letterPublicA || item.SourceURI != fmt.Sprintf("vernier://self/this/-/letters/%d", letterPublicA) {
		t.Fatalf("unexpected pending_attention item: %+v", item)
	}
	if strings.Contains(item.Title, "\u202e") || strings.Contains(item.Excerpt, fakeSecret) {
		t.Fatalf("unsanitized/unredacted content in pending_attention: %+v", item)
	}
	if strings.Contains(rec.Body.String(), "Приватное содержимое") || strings.Contains(rec.Body.String(), "Только для run B") {
		t.Fatalf("private or foreign-run letter leaked into /api/hook/binding: %s", rec.Body.String())
	}
}
