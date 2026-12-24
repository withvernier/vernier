package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
