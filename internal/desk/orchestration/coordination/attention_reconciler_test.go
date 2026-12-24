package coordination_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestAttentionReconcilerCoalescesThread(t *testing.T) {
	f := newCoordinatorFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	task := f.createApprovedTask(t, "Discussion with Chief disabled", []string{"pkg/a.go"})

	var letters []int64
	for i := 0; i < 8; i++ {
		letters = append(letters, sendAttentionMessage(t, f, task))
	}
	execAttentionSQL(t, f, `
UPDATE task_attention a
SET created_at = statement_timestamp() - interval '10.5 seconds' + (s.ord - 1) * interval '1.5 seconds'
FROM unnest($1::bigint[]) WITH ORDINALITY s(letter, ord)
WHERE a.source_letter_id = s.letter`, letters)
	execAttentionSQL(t, f, "UPDATE letter SET private = true WHERE id = $1", letters[1])
	// Simulate an inconsistent queue written before the public-source guard.
	execAttentionSQL(t, f, "ALTER TABLE message_provenance DISABLE TRIGGER immutable")
	execAttentionSQL(t, f, "UPDATE message_provenance SET confidentiality = 'private' WHERE message_id = $1", letters[2])
	execAttentionSQL(t, f, "ALTER TABLE message_provenance ENABLE TRIGGER immutable")

	var number int
	if err := f.app.db.QueryRow(t.Context(), "SELECT number FROM item WHERE task_id = $1", task).Scan(&number); err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("/api/tasks/VRN-%d/attention", number)
	assertAttentionResponse(t, f, endpoint, letters, 6, "pending")

	svc.CoordinatorEngine().Start()
	rows := awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 8 && rows[6].Status == "escalated" && rows[7].Status == "escalated"
	})
	firstCard := rows[0].ActionCardID
	if firstCard == nil || rows[7].ActionCardID == nil || *firstCard == *rows[7].ActionCardID {
		t.Fatalf("the ten-second cap did not cut the group: first=%v, last=%v", firstCard, rows[7].ActionCardID)
	}
	for i, row := range rows[:7] {
		if row.Status != "escalated" || row.AttemptCount != 1 || row.ActionCardID == nil || *row.ActionCardID != *firstCard {
			t.Fatalf("message %d did not share the first effect: %+v", i, row)
		}
	}
	card, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *firstCard)
	wantRationale := fmt.Sprintf(`["vernier://self/this/-/letters/%d", "vernier://self/this/-/letters/%d", "vernier://self/this/-/letters/%d", "vernier://self/this/-/letters/%d", "vernier://self/this/-/letters/%d"]`, letters[0], letters[3], letters[4], letters[5], letters[6])
	if err != nil || card.Confidentiality != "private" || string(card.Rationale) != wantRationale {
		t.Fatalf("unexpected escalation card: rationale=%s, confidentiality=%s, err=%v", card.Rationale, card.Confidentiality, err)
	}

	assertAttentionResponse(t, f, "/api/tasks/"+task+"/attention", letters, 6, "needs_operator")
	f.mustOperatorJSON(t, http.MethodGet, endpoint, nil, nil)
	if rec := f.doOperator(t, http.MethodGet, "/api/tasks/UNKNOWN-123/attention", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown task = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAttentionReconcilerStartupLeaseRecovery(t *testing.T) {
	f := newCoordinatorFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	lockedTask := f.createApprovedTask(t, "Locked task", []string{"pkg/a.go"})
	crashedTask := f.createApprovedTask(t, "Expired routing task", []string{"pkg/b.go"})
	quietTask := f.createApprovedTask(t, "Message awaiting silence", []string{"pkg/c.go"})
	sendAttentionMessage(t, f, lockedTask)
	sendAttentionMessage(t, f, crashedTask)

	q := dbgen.New(f.app.db)
	project := attentionTestProject(t, f)
	claim, err := q.ClaimTaskAttention(t.Context(), dbgen.ClaimTaskAttentionParams{ProjectID: project, LeaseSeconds: 30})
	if err != nil || claim.TaskID != lockedTask {
		t.Fatalf("expected first claim on locked task: %+v, %v", claim, err)
	}
	crashed, err := q.ClaimTaskAttention(t.Context(), dbgen.ClaimTaskAttentionParams{ProjectID: project, LeaseSeconds: 30})
	if err != nil || crashed.TaskID != crashedTask {
		t.Fatalf("expected claim on crashed task: %+v, %v", crashed, err)
	}
	if _, err := q.UpdateTaskAttentionStatus(t.Context(), dbgen.UpdateTaskAttentionStatusParams{
		ProjectID: project, ID: crashed.ID, ClaimToken: *crashed.ClaimToken, ExpectedStatus: "claimed", NextStatus: "routing",
	}); err != nil {
		t.Fatal(err)
	}
	execAttentionSQL(t, f, "UPDATE task_attention SET claim_until = statement_timestamp() - interval '1 second'")
	lock, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(t.Context()) }()
	if _, err := lock.Exec(t.Context(), "SELECT FROM task WHERE id = $1 FOR NO KEY UPDATE", lockedTask); err != nil {
		t.Fatal(err)
	}

	sendAttentionMessage(t, f, quietTask)
	other := &coordination.Services{
		Workspace: svc.Workspace, Actions: svc.Actions, MergeService: svc.MergeService, Host: svc.Host,
	}
	other.SetCoordinatorConfigDir(f.cfgDir)
	other.SetCoordinatorSupervisor(f.sup)
	t.Cleanup(other.StopCoordinator)
	other.CoordinatorEngine().Start()
	svc.CoordinatorEngine().Start()

	awaitAttentionRows(t, f, crashedTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated" && rows[0].AttemptCount == 2
	})
	locked := readAttentionRows(t, f, lockedTask)[0]
	if locked.Status != "claimed" || locked.AttemptCount != 1 {
		t.Fatalf("locked task was processed: %+v", locked)
	}
	if err := lock.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitAttentionRows(t, f, lockedTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated" && rows[0].AttemptCount == 2
	})

	quiet := awaitAttentionRows(t, f, quietTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated"
	})[0]
	if quiet.AttemptCount != 1 || quiet.CompletedAt.Sub(quiet.CreatedAt) < 2*time.Second {
		t.Fatalf("ordinary message did not wait for the quiet window: %+v", quiet)
	}
	var cards int
	if err := f.app.db.QueryRow(t.Context(), "SELECT count(*) FROM coordinator_action_card WHERE dedupe_key LIKE 'task_attention:%'").Scan(&cards); err != nil || cards != 3 {
		t.Fatalf("expected one escalation per group, got %d: %v", cards, err)
	}
}

func attentionTestProject(t *testing.T, f *coordTestFixture) string {
	t.Helper()
	row, err := dbgen.New(f.app.db).GetProjectIdentity(t.Context(), f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	return row.ProjectID
}

func sendAttentionMessage(t *testing.T, f *coordTestFixture, task string) int64 {
	t.Helper()
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role: deskkit.RoleOperator, ID: "test-author", ActorID: "test-author", ProjectRole: deskkit.ProjectRoleMember,
	})
	ctx = transaction.WithInteractiveTaskMessage(ctx, attentionTestProject(t, f), "test-credential-ref")
	res, err := f.app.change(ctx, Command{
		Action: "receive", Task: task, Rev: f.currentRev(t), Title: "Attention test update", Body: "Thread detail for test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Letter
}

func execAttentionSQL(t *testing.T, f *coordTestFixture, sql string, args ...any) {
	t.Helper()
	if _, err := f.app.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func readAttentionRows(t *testing.T, f *coordTestFixture, task string) []dbgen.TaskAttention {
	t.Helper()
	rows, err := dbgen.New(f.app.db).ListTaskAttention(t.Context(), dbgen.ListTaskAttentionParams{
		ProjectID: attentionTestProject(t, f), TaskID: task,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func awaitAttentionRows(t *testing.T, f *coordTestFixture, task string, ready func([]dbgen.TaskAttention) bool) []dbgen.TaskAttention {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows := readAttentionRows(t, f, task)
		if ready(rows) {
			return rows
		}
		select {
		case <-ctx.Done():
			t.Fatalf("attention rows did not settle: %+v", rows)
		case <-ticker.C:
		}
	}
}

func assertAttentionResponse(t *testing.T, f *coordTestFixture, path string, letters []int64, total int, status string) {
	t.Helper()
	var response struct {
		Entries []struct {
			SourceLetterID int64 `json:"source_letter_id"`
		}
		Summary struct {
			Total  int
			Status string
		}
	}
	f.mustOperatorJSON(t, http.MethodGet, path, nil, &response)
	var visible []int64
	for _, row := range response.Entries {
		visible = append(visible, row.SourceLetterID)
	}
	wantVisible := append([]int64{letters[0]}, letters[3:]...)
	if response.Summary.Total != total || response.Summary.Status != status || !reflect.DeepEqual(visible, wantVisible) {
		t.Fatalf("unexpected thread status: visible=%v, summary=%+v", visible, response.Summary)
	}
	raw := f.doOperator(t, http.MethodGet, path, nil).Body.String()
	for _, private := range []string{"Thread detail for test", "test-author", "test-credential-ref", "outcome_ref", "claim_token"} {
		if strings.Contains(raw, private) {
			t.Fatalf("attention response exposes %q", private)
		}
	}
}
