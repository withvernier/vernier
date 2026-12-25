package coordination_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/routes"
)

type attentionResolveResponseForTest struct {
	TaskID         string `json:"task_id"`
	AttentionID    int64  `json:"attention_id"`
	SourceLetterID int64  `json:"source_letter_id"`
	SourceURI      string `json:"source_uri"`
	RunID          int64  `json:"run_id"`
	Status         string `json:"status"`
	Outcome        string `json:"outcome"`
	OutcomeRef     string `json:"outcome_ref"`
	ActionCardID   *int64 `json:"action_card_id"`
	ReplyLetterID  *int64 `json:"reply_letter_id"`
	Idempotent     bool   `json:"idempotent"`
	Rev            int64  `json:"rev"`
}

func doAttentionResolveReq(t *testing.T, f *coordTestFixture, task string, attentionID int64, actor, bearer string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/tasks/%s/attention/%d/resolve", task, attentionID)
	req := httptest.NewRequest(http.MethodPost, "http://"+f.host+path, bytes.NewReader(raw))
	req.Host = f.host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", "http://"+f.host)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func seedWaitingWorkerAttention(t *testing.T, f *coordTestFixture, task string, runID int64) (int64, int64) {
	t.Helper()
	letterID := sendRoutableAttention(t, f, task)
	var attentionID int64
	err := f.app.db.QueryRow(t.Context(), `
UPDATE task_attention
SET status = 'waiting_worker', assigned_run_id = $2, attempt_count = 1
WHERE task_id = $1 AND source_letter_id = $3
RETURNING id`, task, runID, letterID).Scan(&attentionID)
	if err != nil {
		t.Fatal(err)
	}
	return attentionID, letterID
}

func insertPublicAgentLetterForTest(t *testing.T, f *coordTestFixture, task string, body string) int64 {
	t.Helper()
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:worker"})
	res, err := f.app.change(ctx, Command{
		Action: "receive", Task: task, Rev: f.currentRev(t), Title: "Ответ агента", Body: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Letter
}

func TestAttentionOutcomeAllFiveAndIdempotency(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.app.coordination().StopCoordinator()
	task := f.createApprovedTask(t, "Five ADR-0058 worker outcomes", []string{"pkg/a.go"})
	runID := insertAttentionRun(t, f, task, "R1")

	attIncorp := assertAttentionAnsweredAndIncorporated(t, f, task, runID)
	assertAttentionClarifyReplanBlocked(t, f, task, runID, attIncorp)
}

func assertAttentionAnsweredAndIncorporated(t *testing.T, f *coordTestFixture, task string, runID int64) int64 {
	t.Helper()
	// 1. answered via body -> creates public agent reply letter and closes as replied; replay is idempotent.
	attAnsweredBody, srcAnsweredBody := seedWaitingWorkerAttention(t, f, task, runID)
	rec := doAttentionResolveReq(t, f, task, attAnsweredBody, "agent", "", map[string]any{
		"run_id":  runID,
		"outcome": coordination.AttentionOutcomeAnswered,
		"body":    "Уточнил реализацию, крайний случай покрыт.",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("answered(body) = %d: %s", rec.Code, rec.Body.String())
	}
	var got attentionResolveResponseForTest
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "replied" || got.Outcome != coordination.AttentionOutcomeAnswered ||
		got.ReplyLetterID == nil || *got.ReplyLetterID == srcAnsweredBody ||
		got.OutcomeRef != attentionURIForTest(*got.ReplyLetterID) || got.Idempotent {
		t.Fatalf("unexpected answered(body) response: %+v", got)
	}
	authorship, err := dbgen.New(f.app.db).GetMessageAuthorship(t.Context(), *got.ReplyLetterID)
	if err != nil || authorship != "agent" {
		t.Fatalf("reply letter authorship = %q, err = %v", authorship, err)
	}
	var replyParent int64
	if err := f.app.db.QueryRow(t.Context(), `SELECT parent_id FROM reply WHERE letter_id = $1`, *got.ReplyLetterID).Scan(&replyParent); err != nil || replyParent != srcAnsweredBody {
		t.Fatalf("reply parent = %d, want %d (err=%v)", replyParent, srcAnsweredBody, err)
	}

	replayRec := doAttentionResolveReq(t, f, task, attAnsweredBody, "agent", "", map[string]any{
		"run_id":  runID,
		"outcome": coordination.AttentionOutcomeAnswered,
		"body":    "Повторный вызов",
	})
	if replayRec.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d: %s", replayRec.Code, replayRec.Body.String())
	}
	var replay attentionResolveResponseForTest
	if err := json.Unmarshal(replayRec.Body.Bytes(), &replay); err != nil || !replay.Idempotent || replay.OutcomeRef != got.OutcomeRef {
		t.Fatalf("unexpected idempotent replay: %+v (%v)", replay, err)
	}

	if conflictRec := doAttentionResolveReq(t, f, task, attAnsweredBody, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeIncorporated, "outcome_ref": "commit:1234567",
	}); conflictRec.Code != http.StatusConflict {
		t.Fatalf("conflicting replay = %d, want 409: %s", conflictRec.Code, conflictRec.Body.String())
	}

	// 2. answered via verified outcome_ref.
	attAnsweredRef, _ := seedWaitingWorkerAttention(t, f, task, runID)
	existingReply := insertPublicAgentLetterForTest(t, f, task, "Явный ответ в треде")
	if rec := doAttentionResolveReq(t, f, task, attAnsweredRef, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeAnswered, "outcome_ref": attentionURIForTest(existingReply),
	}); rec.Code != http.StatusOK {
		t.Fatalf("answered(ref) = %d: %s", rec.Code, rec.Body.String())
	}

	// 3. incorporated via commit:<sha>.
	attIncorp, _ := seedWaitingWorkerAttention(t, f, task, runID)
	rec = doAttentionResolveReq(t, f, task, attIncorp, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeIncorporated, "outcome_ref": "commit:ABCDEF1234",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("incorporated(commit) = %d: %s", rec.Code, rec.Body.String())
	}
	var incResp attentionResolveResponseForTest
	if err := json.Unmarshal(rec.Body.Bytes(), &incResp); err != nil ||
		incResp.Status != "completed" || incResp.OutcomeRef != "commit:abcdef1234" {
		t.Fatalf("unexpected incorporated response: %+v (%v)", incResp, err)
	}
	return attIncorp
}

func assertAttentionClarifyReplanBlocked(t *testing.T, f *coordTestFixture, task string, runID, attIncorp int64) {
	t.Helper()
	// 4. needs_clarification via explicit question letter -> replied; via reason -> escalated card.
	attClarifyLetter, _ := seedWaitingWorkerAttention(t, f, task, runID)
	questionLetter := insertPublicAgentLetterForTest(t, f, task, "Какой таймаут нужен?")
	rec := doAttentionResolveReq(t, f, task, attClarifyLetter, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeNeedsClarification, "outcome_ref": attentionURIForTest(questionLetter),
	})
	var clarifyLetterResp attentionResolveResponseForTest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &clarifyLetterResp) != nil || clarifyLetterResp.Status != "replied" {
		t.Fatalf("unexpected needs_clarification(letter): %d %s", rec.Code, rec.Body.String())
	}

	attClarifyCard, _ := seedWaitingWorkerAttention(t, f, task, runID)
	rec = doAttentionResolveReq(t, f, task, attClarifyCard, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeNeedsClarification, "reason": "Необходимо уточнить формат ответа при пустом списке.",
	})
	var clarifyCardResp attentionResolveResponseForTest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &clarifyCardResp) != nil ||
		clarifyCardResp.Status != "escalated" || clarifyCardResp.ActionCardID == nil {
		t.Fatalf("unexpected needs_clarification(card): %d %s", rec.Code, rec.Body.String())
	}

	// 5. requires_replan -> escalated card, approved plan remains unchanged.
	var planRevBefore int
	if err := f.app.db.QueryRow(t.Context(), `SELECT plan_rev FROM current_plan WHERE task_id = $1`, task).Scan(&planRevBefore); err != nil {
		t.Fatal(err)
	}
	attReplan, _ := seedWaitingWorkerAttention(t, f, task, runID)
	rec = doAttentionResolveReq(t, f, task, attReplan, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeRequiresReplan, "reason": "Уточнение требует правки файла вне allowed_paths.",
	})
	var replanResp attentionResolveResponseForTest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &replanResp) != nil ||
		replanResp.Status != "escalated" || replanResp.ActionCardID == nil ||
		replanResp.OutcomeRef != fmt.Sprintf("card:%d", *replanResp.ActionCardID) {
		t.Fatalf("unexpected requires_replan: %d %s", rec.Code, rec.Body.String())
	}
	var planRevAfter int
	if err := f.app.db.QueryRow(t.Context(), `SELECT plan_rev FROM current_plan WHERE task_id = $1`, task).Scan(&planRevAfter); err != nil || planRevAfter != planRevBefore {
		t.Fatalf("requires_replan must preserve approved plan: before=%d after=%d err=%v", planRevBefore, planRevAfter, err)
	}

	// 6. blocked -> escalated card with visible reason.
	attBlocked, _ := seedWaitingWorkerAttention(t, f, task, runID)
	rec = doAttentionResolveReq(t, f, task, attBlocked, "agent", "", map[string]any{
		"run_id": runID, "outcome": coordination.AttentionOutcomeBlocked, "reason": "Нет доступа к внешнему стенду для проверки.",
	})
	var blockedResp attentionResolveResponseForTest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &blockedResp) != nil ||
		blockedResp.Status != "escalated" || blockedResp.ActionCardID == nil {
		t.Fatalf("unexpected blocked response: %d %s", rec.Code, rec.Body.String())
	}
	card, err := dbgen.New(f.app.db).CoordinatorCardGetByID(t.Context(), *blockedResp.ActionCardID)
	if err != nil || card.Confidentiality != "private" || !strings.Contains(card.Summary, "внешнему стенду") {
		t.Fatalf("unexpected blocked card: %+v (%v)", card, err)
	}

	// 7. GET /api/tasks/{id}/attention supports run_id and status filters without leaking private fields.
	var listResp struct {
		Entries []struct {
			ID            int64  `json:"id"`
			Status        string `json:"status"`
			AssignedRunID *int64 `json:"assigned_run_id"`
			OutcomeKind   string `json:"outcome_kind"`
		} `json:"entries"`
		Summary struct {
			Total int `json:"total"`
		} `json:"summary"`
	}
	f.mustOperatorJSON(t, http.MethodGet, fmt.Sprintf("/api/tasks/%s/attention?run_id=%d&status=completed", task, runID), nil, &listResp)
	if listResp.Summary.Total != 1 || len(listResp.Entries) != 1 ||
		listResp.Entries[0].ID != attIncorp || listResp.Entries[0].OutcomeKind != coordination.AttentionOutcomeIncorporated ||
		listResp.Entries[0].AssignedRunID == nil || *listResp.Entries[0].AssignedRunID != runID {
		t.Fatalf("filtered GET attention = %+v", listResp)
	}
	if bad := f.doOperator(t, http.MethodGet, fmt.Sprintf("/api/tasks/%s/attention?status=bogus", task), nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid status filter = %d, want 400", bad.Code)
	}
}

func TestAttentionOutcomeGuardsAndACLIsolation(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.app.coordination().StopCoordinator()
	task := f.createApprovedTask(t, "Attention outcome security guards", []string{"pkg/a.go"})
	otherTask := f.createApprovedTask(t, "Other task", []string{"pkg/b.go"})
	runID := insertAttentionRun(t, f, task, "R1")
	attID, srcLetterID := seedWaitingWorkerAttention(t, f, task, runID)

	// 1. Declarative ACL rule isolation.
	reg := routes.DefaultACLRegistry()
	probe := fmt.Sprintf("/api/tasks/%s/attention/%d/resolve", task, attID)
	for _, tc := range []struct {
		role deskkit.PrincipalRole
		want bool
	}{
		{deskkit.RoleOperator, true},
		{deskkit.RoleAgent, true},
		{deskkit.RoleConnector, false},
		{deskkit.RoleUnknown, false},
	} {
		allowed, matched := reg.Authorize(tc.role, http.MethodPost, probe)
		if !matched || allowed != tc.want {
			t.Fatalf("ACL role=%s: matched=%v allowed=%v, want %v", tc.role, matched, allowed, tc.want)
		}
	}

	// 2. HTTP ACL: unauthenticated and connector are rejected (403).
	validPayload := map[string]any{
		"run_id":  runID,
		"outcome": coordination.AttentionOutcomeBlocked,
		"reason":  "ACL check",
	}
	if rec := doAttentionResolveReq(t, f, task, attID, "", "", validPayload); rec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated resolve = %d, want 403", rec.Code)
	}
	if rec := doAttentionResolveReq(t, f, task, attID, "", f.app.ConnectorToken(), validPayload); rec.Code != http.StatusForbidden {
		t.Fatalf("connector resolve = %d, want 403", rec.Code)
	}

	// 3. Wrong run_id -> 403 Forbidden.
	if rec := doAttentionResolveReq(t, f, task, attID, "agent", "", map[string]any{
		"run_id":  runID + 999,
		"outcome": coordination.AttentionOutcomeBlocked,
		"reason":  "Wrong run",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong run_id = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 4. Invalid artifact refs and missing required inputs -> 400 Bad Request.
	otherTaskLetter := insertPublicAgentLetterForTest(t, f, otherTask, "Чужое письмо")
	for _, payload := range []map[string]any{
		{"run_id": runID, "outcome": coordination.AttentionOutcomeAnswered},
		{"run_id": runID, "outcome": coordination.AttentionOutcomeAnswered, "outcome_ref": attentionURIForTest(srcLetterID)},
		{"run_id": runID, "outcome": coordination.AttentionOutcomeAnswered, "outcome_ref": attentionURIForTest(otherTaskLetter)},
		{"run_id": runID, "outcome": coordination.AttentionOutcomeIncorporated, "outcome_ref": "not-a-valid-ref"},
		{"run_id": runID, "outcome": coordination.AttentionOutcomeBlocked},
		{"run_id": runID, "outcome": coordination.AttentionOutcomeRequiresReplan},
	} {
		if rec := doAttentionResolveReq(t, f, task, attID, "agent", "", payload); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid payload %+v = %d, want 400: %s", payload, rec.Code, rec.Body.String())
		}
	}

	// 5. Tainted run cannot post public reply letter (403), while private escalation (blocked) stays allowed.
	execAttentionSQL(t, f, `UPDATE work_run SET tainted = true WHERE id = $1`, runID)
	if rec := doAttentionResolveReq(t, f, task, attID, "agent", "", map[string]any{
		"run_id":  runID,
		"outcome": coordination.AttentionOutcomeAnswered,
		"body":    "Попытка ответить из tainted-запуска",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("tainted answered(body) = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	execAttentionSQL(t, f, `UPDATE work_run SET tainted = false WHERE id = $1`, runID)

	// 6. Ended/superseded run loses the right to record outcome (409 Conflict).
	execAttentionSQL(t, f, `UPDATE work_run SET ended_at = clock_timestamp(), outcome = 'stopped' WHERE id = $1`, runID)
	if rec := doAttentionResolveReq(t, f, task, attID, "agent", "", validPayload); rec.Code != http.StatusConflict {
		t.Fatalf("stopped run resolve = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// 7. Pending (unassigned) obligation cannot be resolved directly (409 Conflict).
	pendingLetter := sendRoutableAttention(t, f, task)
	var pendingID int64
	if err := f.app.db.QueryRow(t.Context(), `SELECT id FROM task_attention WHERE source_letter_id = $1`, pendingLetter).Scan(&pendingID); err != nil {
		t.Fatal(err)
	}
	if rec := doAttentionResolveReq(t, f, task, pendingID, "agent", "", validPayload); rec.Code != http.StatusConflict {
		t.Fatalf("pending attention resolve = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// 8. Source letter turned private -> neutral 404 Not Found.
	runActive := insertAttentionRun(t, f, task, "R1")
	privAttID, privLetterID := seedWaitingWorkerAttention(t, f, task, runActive)
	execAttentionSQL(t, f, `UPDATE letter SET private = true WHERE id = $1`, privLetterID)
	if rec := doAttentionResolveReq(t, f, task, privAttID, "agent", "", map[string]any{
		"run_id":  runActive,
		"outcome": coordination.AttentionOutcomeBlocked,
		"reason":  "Private check",
	}); rec.Code != http.StatusNotFound {
		t.Fatalf("private source letter resolve = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}
