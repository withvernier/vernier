package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestAttentionDeliveryWakesActiveWorker(t *testing.T) {
	f := newCoordinatorFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	task := f.createApprovedTask(t, "Active worker", []string{"pkg/a.go"})
	runID := insertAttentionRun(t, f, task, "R1")
	svc.CoordinatorEngine().Start()

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	events := make(chan coordination.StreamEvent, 32)
	subscribed := make(chan error, 1)
	go func() {
		subscribed <- svc.Subscribe(ctx, sse.Subscription{
			Client: &coordination.CoordinatorSSEAdapter{Events: events}, Topics: []string{"events:agent"},
		})
	}()
	// The source messages stay queued during the quiet window. The
	// separate notification must carry the revision after assignment.
	source := sendRoutableAttention(t, f, task)
	sendRoutableAttention(t, f, task)
	var wake coordination.StreamEvent
	for wake.Kind != "task_attention" {
		select {
		case wake = <-events:
		case err := <-subscribed:
			t.Fatalf("agent subscription stopped: %v", err)
		case <-ctx.Done():
			t.Fatal("agent subscriber did not see the attention wake")
		}
	}
	rows := readAttentionRows(t, f, task)
	if len(rows) != 2 || wake.Letter == source || wake.Letter == 0 || f.currentRev(t) < wake.Rev {
		t.Fatalf("unexpected wake %+v and rows %+v", wake, rows)
	}
	for _, row := range rows {
		if row.Status != "waiting_worker" || row.AssignedRunID == nil || *row.AssignedRunID != runID ||
			row.AttemptCount != 1 || row.OutcomeRef == nil || *row.OutcomeRef != attentionURIForTest(wake.Letter) ||
			row.ActionCardID != nil || row.CompletedAt != nil {
			t.Fatalf("unexpected assignment: %+v", row)
		}
	}

	// An agent that missed SSE can still recover the public task notice from
	// the same state projection used by inbox, after its original letters.
	req := httptest.NewRequest(http.MethodGet, "http://"+f.host+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	var snapshot struct {
		Data struct {
			Letters []struct {
				ID      int64
				Task    string
				Private *bool
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("agent state: %d %v", rec.Code, err)
	}
	found := false
	for _, letter := range snapshot.Data.Letters {
		found = found || letter.ID == wake.Letter && letter.Task == task && letter.Private != nil && !*letter.Private
	}
	if !found {
		t.Fatalf("agent state did not include wake letter %d", wake.Letter)
	}
	var active, notices int
	err := f.app.db.QueryRow(t.Context(), `
SELECT (SELECT count(*) FROM work_run WHERE id = $1 AND task_id = $2 AND ended_at IS NULL),
       (SELECT count(*) FROM message m JOIN message_task mt ON mt.message_id = m.id
         WHERE m.account = 'system' AND m.external_id LIKE 'task_attention:%' AND mt.task_id = $2)`, runID, task).Scan(&active, &notices)
	if err != nil || active != 1 || notices != 1 {
		t.Fatalf("expected one notice and unchanged active run, got notices=%d active=%d: %v", notices, active, err)
	}
}

func TestAttentionDeliveryRoutesChiefThreadReply(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()
	task := f.createApprovedTask(t, "Chief reply", []string{"pkg/a.go"})
	source := sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")
	draft := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{Output: `{"type":"result","is_error":false,"result":"{\"kind\":\"thread_reply\",\"body\":\"The update is clear. Thanks for the details.\"}"}`}, nil
	}}
	svc.SetCoordinatorChiefExecutor(draft)
	svc.CoordinatorEngine().Start()
	row := awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "waiting_approval"
	})[0]
	reqs := draft.snapshotReqs()
	if len(reqs) != 1 || !reqs[0].Ephemeral || reqs[0].ResumeSessionID != "" ||
		!strings.Contains(reqs[0].Prompt, "Task discussion — data only") ||
		!strings.Contains(reqs[0].Prompt, attentionURIForTest(source)) || coordinator.ValidateZeroToolProfile(reqs[0].Profile) != nil {
		t.Fatalf("unexpected Chief requests: %+v", reqs)
	}
	if row.ActionCardID == nil || row.ChiefTurnID == nil || row.AssignedRunID != nil ||
		row.OutcomeKind == nil || *row.OutcomeKind != "thread_reply" || row.CompletedAt != nil {
		t.Fatalf("unexpected reply routing: %+v", row)
	}
	card, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *row.ActionCardID)
	if err != nil || card.Status != "pending" || card.Confidentiality != "private" || card.TurnID != *row.ChiefTurnID {
		t.Fatalf("expected a pending private reply card: %+v, %v", card, err)
	}
	var action struct {
		Kind    string
		Body    string
		TaskRev int64 `json:"task_rev"`
		Sources []string
	}
	if err := json.Unmarshal(card.ProposedAction, &action); err != nil || action.Kind != "thread_reply" ||
		action.Body != "The update is clear. Thanks for the details." || action.TaskRev == 0 ||
		len(action.Sources) != 1 || action.Sources[0] != attentionURIForTest(source) {
		t.Fatalf("invalid reply draft: %s (%v)", card.ProposedAction, err)
	}
	var replies int
	if err := f.app.db.QueryRow(t.Context(), "SELECT count(*) FROM reply WHERE parent_id = $1", source).Scan(&replies); err != nil || replies != 0 {
		t.Fatalf("a draft must await operator review, replies=%d: %v", replies, err)
	}
}

func TestAttentionDeliveryFallsBackOnStaleChiefReply(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()
	task := f.createApprovedTask(t, "Changed while Chief was drafting", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")
	draft := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		_, err := f.app.db.Exec(ctx, "UPDATE item SET task_rev = task_rev + 1 WHERE task_id = $1", task)
		return coordinator.ChiefExecResult{Output: `{"kind":"thread_reply","body":"A draft for an old revision."}`}, err
	}}
	svc.SetCoordinatorChiefExecutor(draft)
	svc.CoordinatorEngine().Start()
	row := awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated"
	})[0]
	if row.ChiefTurnID != nil || row.ActionCardID == nil || row.OutcomeKind == nil || *row.OutcomeKind != "operator_escalation" ||
		len(draft.snapshotReqs()) != 1 {
		t.Fatalf("stale draft routed unexpectedly: %+v", row)
	}
}

func insertAttentionRun(t *testing.T, f *coordTestFixture, task, part string) int64 {
	t.Helper()
	var id int64
	err := f.app.db.QueryRow(t.Context(), `
INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
SELECT task_id, plan_rev, $2, $3, $4, 'test-base', 'test-worker' FROM current_plan WHERE task_id = $1
RETURNING id`, task, part, t.TempDir(), "attention-"+part).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sendRoutableAttention(t *testing.T, f *coordTestFixture, task string) int64 {
	t.Helper()
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"})
	ctx = transaction.WithInteractiveTaskMessage(ctx, attentionTestProject(t, f), "")
	res, err := f.app.change(ctx, Command{
		Action: "receive", Task: task, Rev: f.currentRev(t), Title: "Thread update", Body: "Please review the latest discussion.",
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Letter
}

func attentionURIForTest(id int64) string {
	return fmt.Sprintf("vernier://self/this/-/letters/%d", id)
}

func TestAttentionDeliveryRequiresUniqueEligibleWorker(t *testing.T) {
	f := newCoordinatorFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	var created, planned transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: "Two active parts", Body: "task body", Repo: f.app.project, Rev: f.currentRev(t),
	}, &created)
	task := created.Task
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "plan", Task: task, Rev: f.currentRev(t), Rows: []Criteria{
			{Text: "part R1", Paths: []string{"pkg/a.go"}},
			{Text: "part R2", Paths: []string{"pkg/b.go"}},
		},
	}, &planned)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "approve", ID: planned.Request, Rev: f.currentRev(t)}, nil)
	insertAttentionRun(t, f, task, "R1")
	secondRun := insertAttentionRun(t, f, task, "R2")
	unscoped := sendRoutableAttention(t, f, task)
	scoped := sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET part_key = 'R2' WHERE source_letter_id = $1", scoped)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE source_letter_id = $1", unscoped)
	svc.CoordinatorEngine().Start()

	rows := awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 2 && rows[0].Status == "escalated" && rows[1].Status == "waiting_worker"
	})
	if rows[0].AssignedRunID != nil || rows[1].AssignedRunID == nil || *rows[1].AssignedRunID != secondRun {
		t.Fatalf("unexpected routing with two active parts: %+v", rows)
	}
}

func TestAttentionDeliveryUsesFastProfileAnd25sTimeout(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()
	svc.CoordinatorEngine().SetRunnerProfile("agy-fast", coordinator.RunnerProfile{
		Label: "Antigravity Fast", Binary: "agy", Args: []string{"-m", "flash", "-p={{prompt}}"},
		Parser: coordinator.ParserClaudeJSONL, PromptMode: coordinator.PromptModeArg,
	})
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true, chief_profile = 'agy' WHERE id = 1")

	task := f.createApprovedTask(t, "Fast profile attention draft", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task)

	draft := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			Output: `{"kind":"thread_reply","body":"Fast profile draft ready."}`,
		}, nil
	}}
	svc.SetCoordinatorChiefExecutor(draft)
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}

	rows := readAttentionRows(t, f, task)
	if len(rows) != 1 || rows[0].Status != "waiting_approval" {
		t.Fatalf("expected waiting_approval, got %+v", rows)
	}
	reqs := draft.snapshotReqs()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 Chief request, got %d", len(reqs))
	}
	if reqs[0].ProfileID != "agy-fast" {
		t.Fatalf("ProfileID = %q, want agy-fast", reqs[0].ProfileID)
	}
	if reqs[0].Timeout != 25*time.Second {
		t.Fatalf("Timeout = %s, want 25s", reqs[0].Timeout)
	}
	if !reqs[0].Ephemeral || coordinator.ValidateZeroToolProfile(reqs[0].Profile) != nil {
		t.Fatalf("expected ephemeral zero-tool profile, got %+v", reqs[0])
	}
}

func TestAttentionDeliverySnoozesWhenChiefTurnBusy(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")

	task := f.createApprovedTask(t, "Busy chief snooze", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task)

	wakeEntered := make(chan struct{})
	releaseWake := make(chan struct{})
	var wakeOnce sync.Once
	var draftCalls int
	var mu sync.Mutex

	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if strings.Contains(req.Prompt, "Task discussion — data only") {
			mu.Lock()
			draftCalls++
			mu.Unlock()
			return coordinator.ChiefExecResult{
				Output: `{"kind":"thread_reply","body":"Drafted after Chief turn finished."}`,
			}, nil
		}
		wakeOnce.Do(func() { close(wakeEntered) })
		select {
		case <-releaseWake:
		case <-ctx.Done():
			return coordinator.ChiefExecResult{}, ctx.Err()
		}
		return coordinator.ChiefExecResult{
			SessionID: "sess-busy-hold",
			Output:    chiefVrnActionsOutput("Held turnMu", true, nil),
		}, nil
	}}
	svc.SetCoordinatorChiefExecutor(exec)

	wakeDone := make(chan error, 1)
	go func() {
		_, err := svc.ChiefEngine().Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
			Instruction: "выполни проверку очереди",
		})
		wakeDone <- err
	}()
	select {
	case <-wakeEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Chief Wake did not acquire turnMu in time")
	}

	// While turnMu is busy, ReconcileOnce must defer (snooze) instead of escalating.
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce while busy: %v", err)
	}
	deferred := readAttentionRows(t, f, task)
	if len(deferred) != 1 || deferred[0].Status != "deferred" ||
		deferred[0].ActionCardID != nil || deferred[0].ChiefTurnID != nil || deferred[0].CompletedAt != nil ||
		deferred[0].ClaimToken != nil || deferred[0].OutcomeKind == nil || *deferred[0].OutcomeKind != "chief_busy" {
		t.Fatalf("expected deferred chief_busy row while turnMu held, got %+v", deferred)
	}
	if !deferred[0].AvailableAt.After(time.Now().Add(500 * time.Millisecond)) {
		t.Fatalf("expected deferred available_at in the future, got %v", deferred[0].AvailableAt)
	}
	mu.Lock()
	gotBeforeRelease := draftCalls
	mu.Unlock()
	if gotBeforeRelease != 0 {
		t.Fatalf("expected 0 attention draft calls while busy, got %d", gotBeforeRelease)
	}

	// Release turnMu and verify the deferred row automatically routes once snooze expires.
	close(releaseWake)
	if err := <-wakeDone; err != nil {
		t.Fatalf("Chief Wake failed: %v", err)
	}
	svc.CoordinatorEngine().Start()
	settled := awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "waiting_approval"
	})[0]
	if settled.ActionCardID == nil || settled.ChiefTurnID == nil ||
		settled.OutcomeKind == nil || *settled.OutcomeKind != "thread_reply" {
		t.Fatalf("expected waiting_approval thread_reply after snooze, got %+v", settled)
	}
}

func TestExecuteCardContour3ThreadReplyClosesTaskAttention(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()

	task := f.createApprovedTask(t, "Thread reply execution", []string{"pkg/a.go"})
	src1 := sendRoutableAttention(t, f, task)
	src2 := sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task)

	draft := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if strings.Contains(req.Prompt, "Task discussion — data only") {
			return coordinator.ChiefExecResult{Output: `{"kind":"thread_reply","body":"Принято, обновим модуль в этой итерации."}`}, nil
		}
		return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("silent", true, nil)}, nil
	}}
	svc.SetCoordinatorChiefExecutor(draft)
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = false WHERE id = 1")

	rows := readAttentionRows(t, f, task)
	if len(rows) != 2 || rows[0].Status != "waiting_approval" || rows[1].Status != "waiting_approval" || rows[0].ActionCardID == nil {
		t.Fatalf("expected 2 waiting_approval rows, got %+v", rows)
	}
	card, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *rows[0].ActionCardID)
	if err != nil {
		t.Fatal(err)
	}
	res := mustAcceptCard(t, f, card.ID, card.StateDigest)
	if !strings.Contains(res.ExecutionNote, "ответ в тред отправлен") || !strings.Contains(res.ExecutionNote, "закрыто task_attention: 2") {
		t.Fatalf("unexpected thread_reply execution note: %+v", res)
	}
	var replyID int64
	var replyBody, authorship string
	if err := f.app.db.QueryRow(t.Context(), `
SELECT l.id, l.body, mp.authorship
FROM reply r JOIN letter l ON l.id = r.letter_id JOIN message_provenance mp ON mp.message_id = l.id
WHERE r.parent_id = $1`, src2).Scan(&replyID, &replyBody, &authorship); err != nil {
		t.Fatalf("expected reply linked to parent %d (src1=%d): %v", src2, src1, err)
	}
	if replyBody != "Принято, обновим модуль в этой итерации." || authorship != "delegated_auto" {
		t.Fatalf("unexpected reply body=%q authorship=%q", replyBody, authorship)
	}
	closedRows := readAttentionRows(t, f, task)
	if len(closedRows) != 2 {
		t.Fatalf("sending thread_reply must not enqueue new task_attention, got %d rows", len(closedRows))
	}
	for _, r := range closedRows {
		if r.Status != "replied" || r.CompletedAt == nil || r.ClaimToken != nil ||
			r.OutcomeKind == nil || *r.OutcomeKind != "thread_reply" ||
			r.OutcomeRef == nil || *r.OutcomeRef != attentionURIForTest(replyID) {
			t.Fatalf("expected closed replied row pointing to letter %d, got %+v", replyID, r)
		}
	}

	// Second message: verify operator edit override_payload (without kind/sources) and empty-body rejection.
	src3 := sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE source_letter_id = $1", src3)
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce #2: %v", err)
	}
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = false WHERE id = 1")
	rows2 := readAttentionRows(t, f, task)
	row3 := rows2[len(rows2)-1]
	card2, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *row3.ActionCardID)
	if err != nil {
		t.Fatal(err)
	}
	badRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", card2.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "edit", ExpectedStateDigest: card2.StateDigest, OverridePayload: json.RawMessage(`{"body":"   "}`),
	})
	if badRec.Code == http.StatusOK {
		t.Fatalf("empty thread_reply body must be rejected, got 200: %s", badRec.Body.String())
	}
	editRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", card2.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "edit", ExpectedStateDigest: card2.StateDigest, OverridePayload: json.RawMessage(`{"body":"Уточнённый ответ оператора."}`),
	})
	if editRec.Code != http.StatusOK {
		t.Fatalf("edit thread_reply failed: %d %s", editRec.Code, editRec.Body.String())
	}
	var editedBody string
	if err := f.app.db.QueryRow(t.Context(), `SELECT l.body FROM reply r JOIN letter l ON l.id = r.letter_id WHERE r.parent_id = $1`, src3).Scan(&editedBody); err != nil || editedBody != "Уточнённый ответ оператора." {
		t.Fatalf("expected edited reply body on parent %d, got %q (%v)", src3, editedBody, err)
	}
	finalRows := readAttentionRows(t, f, task)
	if len(finalRows) != 3 || finalRows[2].Status != "replied" || finalRows[2].CompletedAt == nil {
		t.Fatalf("expected 3rd task_attention row closed as replied, got %+v", finalRows)
	}
}

func TestAttentionDeliveryDraftProfileFallbackOnFastProfileError(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()

	// Case 1: fast profile fails zero-tool validation and no builtin fast binary is on PATH -> falls back to primary chief profile.
	svc.SetCoordinatorLookPath(func(bin string) (string, error) {
		if bin == "custom-chief" {
			return "/usr/local/bin/custom-chief", nil
		}
		return "", errors.New("not found")
	})
	svc.CoordinatorEngine().SetRunnerProfile("custom-fast", coordinator.RunnerProfile{
		Label: "Broken Fast", Binary: "",
	})
	svc.CoordinatorEngine().SetRunnerProfile("custom-chief", coordinator.RunnerProfile{
		Label: "Custom Chief", Binary: "custom-chief", Args: []string{"--mode", "chat"},
		Parser: coordinator.ParserText, PromptMode: coordinator.PromptModeStdin,
	})
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true, chief_profile = 'custom-chief' WHERE id = 1")

	task1 := f.createApprovedTask(t, "Fallback to primary chief profile", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task1)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task1)

	draft := &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{Output: `{"kind":"thread_reply","body":"Fallback chief draft ready."}`}, nil
	}}
	svc.SetCoordinatorChiefExecutor(draft)
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce (fallback): %v", err)
	}

	rows1 := readAttentionRows(t, f, task1)
	if len(rows1) != 1 || rows1[0].Status != "waiting_approval" || rows1[0].OutcomeKind == nil || *rows1[0].OutcomeKind != "thread_reply" {
		t.Fatalf("expected waiting_approval thread_reply, got %+v", rows1)
	}
	reqs1 := draft.snapshotReqs()
	if len(reqs1) != 1 || reqs1[0].ProfileID != "custom-chief" || reqs1[0].Timeout != 25*time.Second ||
		!reqs1[0].Ephemeral || coordinator.ValidateZeroToolProfile(reqs1[0].Profile) != nil {
		t.Fatalf("expected fallback to hardened custom-chief profile, got %+v", reqs1)
	}

	// Case 2: resolveFastChiefProfile returns an error and fallback chief profile also fails validation -> escalates cleanly without invoking executor.
	svc.SetCoordinatorLookPath(func(string) (string, error) {
		return "", errors.New("not found")
	})
	svc.CoordinatorEngine().SetRunnerProfile("broken-chief", coordinator.RunnerProfile{
		Label: "Broken Chief", Binary: "",
	})
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true, chief_profile = 'broken-chief' WHERE id = 1")

	task2 := f.createApprovedTask(t, "Broken profile escalates cleanly", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task2)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task2)

	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce (broken profile): %v", err)
	}
	rows2 := readAttentionRows(t, f, task2)
	if len(rows2) != 1 || rows2[0].Status != "escalated" || rows2[0].ActionCardID == nil ||
		rows2[0].ChiefTurnID != nil || rows2[0].OutcomeKind == nil || *rows2[0].OutcomeKind != "operator_escalation" {
		t.Fatalf("expected operator_escalation when both fast and chief profiles fail validation, got %+v", rows2)
	}
	if reqs2 := draft.snapshotReqs(); len(reqs2) != 1 {
		t.Fatalf("expected no additional Chief executor call when profile validation fails, got %+v", reqs2)
	}
}
