package transaction_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
)

type closeTaskStateSnapshot struct {
	Data struct {
		Rev   int64 `json:"rev"`
		Tasks []struct {
			ID           string `json:"id"`
			Number       int    `json:"number"`
			Kind         string `json:"kind"`
			Title        string `json:"title"`
			State        string `json:"state"`
			ClosedStatus string `json:"closed_status"`
			ClosedReason string `json:"closed_reason"`
			SupersededBy string `json:"superseded_by"`
			ClosedAt     string `json:"closed_at"`
		} `json:"tasks"`
		Letters []struct {
			ID     int64  `json:"id"`
			Task   string `json:"task"`
			Sender string `json:"sender"`
			Title  string `json:"title"`
			Body   string `json:"body"`
			Status string `json:"status"`
		} `json:"letters"`
	} `json:"data"`
}

func openCloseTaskTestApp(t *testing.T) (*App, http.Handler, string) {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dir, err := os.MkdirTemp("/tmp", "ctx-close-task-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(app.Close)
	const host = "127.0.0.1:8791"
	return app, app.Handler(host), host
}

func doCloseTaskReq(t *testing.T, handler http.Handler, host, method, path, actor string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("marshal: %v", err)
		}
	}
	req := httptest.NewRequest(method, "http://"+host+path, &buf)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", "http://"+host)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor == "" || actor == "operator" {
		attachOperatorSession(req, handler, host)
	} else {
		req.Header.Set("X-VRN-Actor", actor)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func readCloseTaskState(t *testing.T, handler http.Handler, host string) closeTaskStateSnapshot {
	t.Helper()
	rec := doCloseTaskReq(t, handler, host, http.MethodGet, "/api/state", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var snap closeTaskStateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	return snap
}

func TestCloseTaskSupersedeAndAgentForbidden(t *testing.T) {
	_, handler, host := openCloseTaskTestApp(t)

	// Create two open work tasks as operator.
	snap := readCloseTaskState(t, handler, host)
	createMain := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "create",
		"rev":    snap.Data.Rev,
		"title":  "Основная задача обновления знаний",
	})
	if createMain.Code != http.StatusOK {
		t.Fatalf("create main task: got %d body=%s", createMain.Code, createMain.Body.String())
	}
	var mainOut transaction.Result
	if err := json.Unmarshal(createMain.Body.Bytes(), &mainOut); err != nil || mainOut.Task == "" {
		t.Fatalf("decode mainOut: err=%v out=%+v", err, mainOut)
	}

	snap = readCloseTaskState(t, handler, host)
	createDup := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "create",
		"rev":    snap.Data.Rev,
		"title":  "Дубликат задачи обновления знаний",
	})
	if createDup.Code != http.StatusOK {
		t.Fatalf("create dup task: got %d body=%s", createDup.Code, createDup.Body.String())
	}
	var dupOut transaction.Result
	if err := json.Unmarshal(createDup.Body.Bytes(), &dupOut); err != nil || dupOut.Task == "" {
		t.Fatalf("decode dupOut: err=%v out=%+v", err, dupOut)
	}

	snap = readCloseTaskState(t, handler, host)
	var mainNum int
	for _, tk := range snap.Data.Tasks {
		if tk.ID == mainOut.Task {
			mainNum = tk.Number
		}
	}
	if mainNum == 0 {
		t.Fatalf("main task %s not found in state", mainOut.Task)
	}
	mainKey := fmt.Sprintf("VRN-%d", mainNum)

	// Agent attempting close_task MUST receive 403 Forbidden.
	assertAgentCannotCloseTask(t, handler, host, snap, dupOut, mainKey)

	// Operator closes duplicate task as superseded pointing to mainKey.
	closeRec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "operator", map[string]any{
		"action":        "close_task",
		"rev":           snap.Data.Rev,
		"task":          dupOut.Task,
		"status":        "superseded",
		"superseded_by": mainKey,
		"reason":        "Заменена основной задачей",
	})
	if closeRec.Code != http.StatusOK {
		t.Fatalf("operator close_task: expected 200, got %d body=%s", closeRec.Code, closeRec.Body.String())
	}
	var closeOut transaction.Result
	if err := json.Unmarshal(closeRec.Body.Bytes(), &closeOut); err != nil {
		t.Fatalf("decode closeOut: %v", err)
	}
	if closeOut.Task != dupOut.Task || closeOut.Letter == 0 {
		t.Fatalf("unexpected closeOut: %+v", closeOut)
	}

	after := readCloseTaskState(t, handler, host)
	if after.Data.Rev != snap.Data.Rev+1 {
		t.Fatalf("expected rev %d, got %d", snap.Data.Rev+1, after.Data.Rev)
	}

	foundDup := false
	for _, tk := range after.Data.Tasks {
		if tk.ID == dupOut.Task {
			foundDup = true
			if tk.State != "superseded" {
				t.Fatalf("expected state=superseded, got %q", tk.State)
			}
			if tk.ClosedStatus != "superseded" {
				t.Fatalf("expected closed_status=superseded, got %q", tk.ClosedStatus)
			}
			if tk.ClosedReason != "Заменена основной задачей" {
				t.Fatalf("expected closed_reason preserved, got %q", tk.ClosedReason)
			}
			if tk.SupersededBy != mainKey {
				t.Fatalf("expected superseded_by=%q, got %q", mainKey, tk.SupersededBy)
			}
			if tk.ClosedAt == "" {
				t.Fatalf("expected non-empty closed_at")
			}
		}
	}
	if !foundDup {
		t.Fatalf("closed task %s missing from state", dupOut.Task)
	}

	foundLetter := false
	for _, l := range after.Data.Letters {
		if l.ID == closeOut.Letter && l.Task == dupOut.Task {
			foundLetter = true
			if l.Status != "linked" || !strings.Contains(l.Body, mainKey) || !strings.Contains(l.Body, "Заменена основной задачей") {
				t.Fatalf("unexpected system letter: %+v", l)
			}
		}
	}
	if !foundLetter {
		t.Fatalf("expected system letter %d on closed task", closeOut.Letter)
	}
}

func assertAgentCannotCloseTask(t *testing.T, handler http.Handler, host string, snap closeTaskStateSnapshot, dupOut transaction.Result, mainKey string) {
	t.Helper()
	agentRec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "agent", map[string]any{
		"action":        "close_task",
		"rev":           snap.Data.Rev,
		"task":          dupOut.Task,
		"status":        "superseded",
		"superseded_by": mainKey,
		"reason":        "Попытка агента закрыть задачу",
	})
	if agentRec.Code != http.StatusForbidden {
		t.Fatalf("agent close_task: expected 403, got %d body=%s", agentRec.Code, agentRec.Body.String())
	}
	if ct := agentRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Fatalf("agent close_task: expected problem+json, got %q", ct)
	}
}

func TestCloseTaskCancelAndValidationErrors(t *testing.T) {
	app, handler, host := openCloseTaskTestApp(t)

	// Helper to create a task or group.
	createTask := func(title string, group bool) (string, int) {
		t.Helper()
		snap := readCloseTaskState(t, handler, host)
		rec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
			"action": "create",
			"rev":    snap.Data.Rev,
			"title":  title,
			"group":  group,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("create %q: got %d body=%s", title, rec.Code, rec.Body.String())
		}
		var out transaction.Result
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode create: %v", err)
		}
		after := readCloseTaskState(t, handler, host)
		for _, tk := range after.Data.Tasks {
			if tk.ID == out.Task {
				return tk.ID, tk.Number
			}
		}
		t.Fatalf("created task %s not found", out.Task)
		return "", 0
	}

	taskA, numA := createTask("Задача для отмены", false)
	taskB, numB := createTask("Задача для дубликата по UUID", false)
	groupID, _ := createTask("Группа задач", true)
	createCloseTestTask(t, handler, host, "Открытая дочерняя задача группы", groupID, false)

	// 1. Default status with no superseded_by -> cancelled.
	snap := readCloseTaskState(t, handler, host)
	rec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "close_task",
		"rev":    snap.Data.Rev,
		"task":   fmt.Sprintf("VRN-%d", numA),
		"reason": "Больше не актуально",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel task: expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	snap = readCloseTaskState(t, handler, host)
	for _, tk := range snap.Data.Tasks {
		if tk.ID == taskA {
			if tk.State != "cancelled" || tk.ClosedStatus != "cancelled" || tk.ClosedReason != "Больше не актуально" || tk.SupersededBy != "" {
				t.Fatalf("unexpected cancelled task projection: %+v", tk)
			}
		}
	}

	// 2. Closing already-closed task MUST return 400.
	dupClose := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "close_task",
		"rev":    snap.Data.Rev,
		"task":   taskA,
		"status": "cancelled",
	})
	if dupClose.Code != http.StatusBadRequest {
		t.Fatalf("re-closing task: expected 400, got %d body=%s", dupClose.Code, dupClose.Body.String())
	}

	// 3. Closing a group task with an open child MUST return 400.
	groupClose := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "close_task",
		"rev":    snap.Data.Rev,
		"task":   groupID,
		"status": "cancelled",
	})
	if groupClose.Code != http.StatusBadRequest {
		t.Fatalf("closing group with open child: expected 400, got %d body=%s", groupClose.Code, groupClose.Body.String())
	}

	// 4. Invalid status, self superseded_by, missing superseded_by -> 400.
	snap = assertInvalidAndCompletedTaskClosesFail(t, snap, taskB, numB, handler, host, createTask)

	// 6. Closing a task with an active work_run MUST return 400.
	assertActiveRunCannotCloseAndUUIDCanSupersede(t, createTask, snap, handler, host, app, taskB, taskA, numA)
}

func assertInvalidAndCompletedTaskClosesFail(t *testing.T, snap closeTaskStateSnapshot, taskB string, numB int, handler http.Handler, host string, createTask func(title string, group bool) (string, int)) closeTaskStateSnapshot {
	t.Helper()
	for _, bad := range []map[string]any{
		{"action": "close_task", "rev": snap.Data.Rev, "task": taskB, "status": "done"},
		{"action": "close_task", "rev": snap.Data.Rev, "task": taskB, "status": "superseded", "superseded_by": taskB},
		{"action": "close_task", "rev": snap.Data.Rev, "task": taskB, "status": "superseded", "superseded_by": fmt.Sprintf("VRN-%d", numB)},
		{"action": "close_task", "rev": snap.Data.Rev, "task": taskB, "status": "superseded", "superseded_by": "VRN-999999"},
		{"action": "close_task", "rev": snap.Data.Rev, "task": "VRN-999999", "status": "cancelled"},
	} {
		r := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", bad)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("bad close_task %+v: expected 400, got %d body=%s", bad, r.Code, r.Body.String())
		}
	}

	// 5. Closing an evidence_complete task MUST return 400.
	var completedID string
	for _, tk := range snap.Data.Tasks {
		if tk.State == "evidence_complete" {
			completedID = tk.ID
			break
		}
	}
	if completedID == "" {
		// Create and complete a no-repo task cleanly if demo seed didn't include one.
		compID, _ := createTask("Завершённая задача", false)
		snap = readCloseTaskState(t, handler, host)
		planRec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
			"action": "plan",
			"rev":    snap.Data.Rev,
			"task":   compID,
			"rows":   []map[string]any{{"Text": "Выполнить проверку"}},
		})
		if planRec.Code != http.StatusOK {
			t.Fatalf("plan comp task: %d %s", planRec.Code, planRec.Body.String())
		}
		var planOut transaction.Result
		_ = json.Unmarshal(planRec.Body.Bytes(), &planOut)
		snap = readCloseTaskState(t, handler, host)
		if r := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
			"action": "approve",
			"rev":    snap.Data.Rev,
			"id":     planOut.Request,
		}); r.Code != http.StatusOK {
			t.Fatalf("approve plan: %d %s", r.Code, r.Body.String())
		}
		snap = readCloseTaskState(t, handler, host)
		subRec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
			"action": "submit",
			"rev":    snap.Data.Rev,
			"task":   compID,
			"part":   "R1",
			"body":   "Готово",
		})
		if subRec.Code != http.StatusOK {
			t.Fatalf("submit comp task: %d %s", subRec.Code, subRec.Body.String())
		}
		var subOut transaction.Result
		_ = json.Unmarshal(subRec.Body.Bytes(), &subOut)
		snap = readCloseTaskState(t, handler, host)
		if r := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
			"action": "approve",
			"rev":    snap.Data.Rev,
			"id":     subOut.Request,
		}); r.Code != http.StatusOK {
			t.Fatalf("approve result: %d %s", r.Code, r.Body.String())
		}
		completedID = compID
		snap = readCloseTaskState(t, handler, host)
	}
	compClose := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "close_task",
		"rev":    snap.Data.Rev,
		"task":   completedID,
		"status": "cancelled",
	})
	if compClose.Code != http.StatusBadRequest {
		t.Fatalf("closing evidence_complete task: expected 400, got %d body=%s", compClose.Code, compClose.Body.String())
	}
	return snap
}

func assertActiveRunCannotCloseAndUUIDCanSupersede(t *testing.T, createTask func(title string, group bool) (string, int), snap closeTaskStateSnapshot, handler http.Handler, host string, app *App, taskB string, taskA string, numA int) {
	t.Helper()
	runTaskID, _ := createTask("Задача с активным запуском", false)
	snap = readCloseTaskState(t, handler, host)
	planRec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "plan",
		"rev":    snap.Data.Rev,
		"task":   runTaskID,
		"rows":   []map[string]any{{"Text": "Шаг R1"}},
	})
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan runTask: %d %s", planRec.Code, planRec.Body.String())
	}
	var planOut transaction.Result
	_ = json.Unmarshal(planRec.Body.Bytes(), &planOut)
	snap = readCloseTaskState(t, handler, host)
	if r := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "approve",
		"rev":    snap.Data.Rev,
		"id":     planOut.Request,
	}); r.Code != http.StatusOK {
		t.Fatalf("approve runTask plan: %d %s", r.Code, r.Body.String())
	}
	if _, err := app.db.Exec(t.Context(),
		`insert into work_run(task_id, plan_rev, part, root, branch, base_sha, holder) values($1, 1, 'R1', '/tmp/wt', 'feat/run', '', 'worker-1')`,
		runTaskID,
	); err != nil {
		t.Fatalf("insert active work_run: %v", err)
	}
	snap = readCloseTaskState(t, handler, host)
	activeRunClose := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action": "close_task",
		"rev":    snap.Data.Rev,
		"task":   runTaskID,
		"status": "cancelled",
	})
	if activeRunClose.Code != http.StatusBadRequest {
		t.Fatalf("closing task with active work_run: expected 400, got %d body=%s", activeRunClose.Code, activeRunClose.Body.String())
	}

	// 7. Default status with superseded_by set (by UUID) -> superseded, projected as VRN-N.
	recUUID := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", map[string]any{
		"action":        "close_task",
		"rev":           snap.Data.Rev,
		"task":          taskB,
		"superseded_by": taskA,
	})
	if recUUID.Code != http.StatusOK {
		t.Fatalf("supersede by UUID: expected 200, got %d body=%s", recUUID.Code, recUUID.Body.String())
	}
	snap = readCloseTaskState(t, handler, host)
	wantKey := fmt.Sprintf("VRN-%d", numA)
	for _, tk := range snap.Data.Tasks {
		if tk.ID == taskB {
			if tk.State != "superseded" || tk.SupersededBy != wantKey {
				t.Fatalf("expected state=superseded superseded_by=%q, got %+v", wantKey, tk)
			}
		}
	}
}

func postCloseAction(t *testing.T, handler http.Handler, host, label string, payload map[string]any, wantCode int) transaction.Result {
	t.Helper()
	payload["rev"] = readCloseTaskState(t, handler, host).Data.Rev
	rec := doCloseTaskReq(t, handler, host, http.MethodPost, "/api/action", "", payload)
	if rec.Code != wantCode {
		t.Fatalf("%s: expected %d, got %d body=%s", label, wantCode, rec.Code, rec.Body.String())
	}
	var out transaction.Result
	if wantCode == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s decode: %v", label, err)
		}
	}
	return out
}

func createCloseTestTask(t *testing.T, handler http.Handler, host, title, parent string, group bool) (string, int) {
	t.Helper()
	payload := map[string]any{"action": "create", "title": title, "group": group}
	if parent != "" {
		payload["parent"] = parent
	}
	out := postCloseAction(t, handler, host, "create "+title, payload, http.StatusOK)
	for _, tk := range readCloseTaskState(t, handler, host).Data.Tasks {
		if tk.ID == out.Task {
			return tk.ID, tk.Number
		}
	}
	t.Fatalf("created task %s not found", out.Task)
	return "", 0
}

func completeCloseTestTask(t *testing.T, handler http.Handler, host, taskID string) {
	t.Helper()
	plan := postCloseAction(t, handler, host, "plan", map[string]any{"action": "plan", "task": taskID, "rows": []map[string]any{{"Text": "Выполнить проверку"}}}, http.StatusOK)
	postCloseAction(t, handler, host, "approve plan", map[string]any{"action": "approve", "id": plan.Request}, http.StatusOK)
	sub := postCloseAction(t, handler, host, "submit", map[string]any{"action": "submit", "task": taskID, "part": "R1", "body": "Готово"}, http.StatusOK)
	postCloseAction(t, handler, host, "approve result", map[string]any{"action": "approve", "id": sub.Request}, http.StatusOK)
}

func assertGroupArchived(t *testing.T, app *App, handler http.Handler, host, groupID, wantStatus, wantReason, wantSupersededBy string) {
	t.Helper()
	found := false
	for _, tk := range readCloseTaskState(t, handler, host).Data.Tasks {
		if tk.ID != groupID {
			continue
		}
		found = true
		if tk.Kind != "group" || tk.State != wantStatus || tk.ClosedStatus != wantStatus ||
			tk.ClosedReason != wantReason || tk.SupersededBy != wantSupersededBy || tk.ClosedAt == "" {
			t.Fatalf("unexpected closed group projection: %+v", tk)
		}
	}
	if !found {
		t.Fatalf("closed group %s missing from full state", groupID)
	}
	raw, err := dbgen.New(app.db).GetDeskStateSummaryJSON(t.Context(), dbgen.GetDeskStateSummaryJSONParams{Column1: 0, Column2: false})
	if err != nil {
		t.Fatalf("GetDeskStateSummaryJSON(0): %v", err)
	}
	var summary struct {
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("decode summary state: %v", err)
	}
	for _, tk := range summary.Tasks {
		if tk.ID == groupID {
			t.Fatalf("closed group %s must move to archive and be omitted from open summary", groupID)
		}
	}
}

func assertCancelGuard(t *testing.T, app *App, taskID string, rev int64, wantErr error) {
	t.Helper()
	tx, err := app.db.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	req := transaction.ActionRequest{Kind: transaction.ActionCancelTask, TaskID: taskID, Rev: rev}
	principal := transaction.ActionPrincipal{Principal: deskkit.Principal{Role: deskkit.RoleOperator}}
	if _, err := transaction.AuthorizeAndLockAction(t.Context(), tx, req, principal); !errors.Is(err, wantErr) {
		t.Fatalf("AuthorizeAndLockAction(cancel %s): got %v, want %v", taskID, err, wantErr)
	}
}

func TestCloseTaskGroupLifecycle(t *testing.T) {
	app, handler, host := openCloseTaskTestApp(t)
	closeGroup := func(label string, payload map[string]any, wantCode int) transaction.Result {
		t.Helper()
		payload["action"] = "close_task"
		return postCloseAction(t, handler, host, label, payload, wantCode)
	}

	// 1. Empty group closes cleanly as cancelled and moves to archive; re-close returns 400.
	emptyGroup, _ := createCloseTestTask(t, handler, host, "Пустая группа", "", true)
	assertCancelGuard(t, app, emptyGroup, readCloseTaskState(t, handler, host).Data.Rev, nil)
	if out := closeGroup("close empty group", map[string]any{"task": emptyGroup, "status": "cancelled", "reason": "Пустая группа больше не нужна"}, http.StatusOK); out.Letter == 0 {
		t.Fatalf("expected system notice letter for closed empty group, got %+v", out)
	}
	assertGroupArchived(t, app, handler, host, emptyGroup, "cancelled", "Пустая группа больше не нужна", "")
	closeGroup("re-close group", map[string]any{"task": emptyGroup, "status": "cancelled"}, http.StatusBadRequest)

	// 2. Empty group closes as superseded pointing to another group.
	targetGroup, targetNum := createCloseTestTask(t, handler, host, "Основная группа", "", true)
	dupGroup, _ := createCloseTestTask(t, handler, host, "Дубликат группы", "", true)
	closeGroup("supersede group", map[string]any{"task": dupGroup, "status": "superseded", "superseded_by": targetGroup, "reason": "Объединена с основной группой"}, http.StatusOK)
	assertGroupArchived(t, app, handler, host, dupGroup, "superseded", "Объединена с основной группой", fmt.Sprintf("VRN-%d", targetNum))

	// 3. Group with open child/subgroup/grandchild -> 400; once all descendants complete/close -> 200.
	parentGroup, _ := createCloseTestTask(t, handler, host, "Группа с подзадачами", "", true)
	childComplete, _ := createCloseTestTask(t, handler, host, "Завершаемая подзадача", parentGroup, false)
	childCancel, _ := createCloseTestTask(t, handler, host, "Отменяемая подзадача", parentGroup, false)
	subGroup, _ := createCloseTestTask(t, handler, host, "Вложенная подгруппа", parentGroup, true)
	subChild, _ := createCloseTestTask(t, handler, host, "Вложенная подзадача", subGroup, false)

	assertCancelGuard(t, app, parentGroup, readCloseTaskState(t, handler, host).Data.Rev, transaction.ErrActionForbidden)
	closeGroup("close group with open children", map[string]any{"task": parentGroup}, http.StatusBadRequest)
	completeCloseTestTask(t, handler, host, childComplete)
	closeGroup("cancel child task", map[string]any{"task": childCancel, "status": "cancelled"}, http.StatusOK)

	// Open nested subgroup with open grandchild blocks closing both subgroup and parent group.
	assertCancelGuard(t, app, parentGroup, readCloseTaskState(t, handler, host).Data.Rev, transaction.ErrActionForbidden)
	closeGroup("close subgroup with open child", map[string]any{"task": subGroup}, http.StatusBadRequest)
	closeGroup("close group with open subgroup", map[string]any{"task": parentGroup}, http.StatusBadRequest)

	// Completing grandchild allows closing subgroup, which then unblocks closing parentGroup.
	completeCloseTestTask(t, handler, host, subChild)
	closeGroup("close nested subgroup", map[string]any{"task": subGroup, "status": "cancelled"}, http.StatusOK)
	assertCancelGuard(t, app, parentGroup, readCloseTaskState(t, handler, host).Data.Rev, nil)
	closeGroup("close completed group", map[string]any{"task": parentGroup, "status": "cancelled", "reason": "Все подзадачи завершены"}, http.StatusOK)
	assertGroupArchived(t, app, handler, host, parentGroup, "cancelled", "Все подзадачи завершены", "")
}
