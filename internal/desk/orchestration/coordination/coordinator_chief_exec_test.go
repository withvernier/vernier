package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestCoordinatorChiefIsCardActionExecutable(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		payload string
		want    bool
	}{
		{"dispatch_ids", coordinator.CardKindDispatchBatch, `{"dispatch_ids":[1]}`, true},
		{"dispatch_parts", coordinator.CardKindDispatchBatch, `{"parts":[{"task_key":"VRN-1","part_key":"R1"}]}`, true},
		{"dispatch_empty", coordinator.CardKindDispatchBatch, `{}`, false},
		{"recovery_reset", coordinator.CardKindRecoveryAction, `{"action":"reset_breaker"}`, true},
		{"recovery_retry", coordinator.CardKindRecoveryAction, `{"action":"retry","dispatch_id":7}`, true},
		{"recovery_resume_no_id", coordinator.CardKindRecoveryAction, `{"action":"resume"}`, false},
		{"recovery_unknown", coordinator.CardKindRecoveryAction, `{"action":"noop"}`, false},
		{"unblock_merge_task", coordinator.CardKindUnblockConflict, `{"action":"merge_result","task_key":"VRN-1","part":"R1"}`, true},
		{"unblock_merge_req", coordinator.CardKindUnblockConflict, `{"action":"merge_result","review_request_id":42}`, true},
		{"unblock_merge_no_target", coordinator.CardKindUnblockConflict, `{"action":"merge_result"}`, false},
		{"unblock_replan", coordinator.CardKindUnblockConflict, `{"action":"replan"}`, true},
		{"unblock_create_replan", coordinator.CardKindUnblockConflict, `{"action":"create_replan_proposal"}`, true},
		{"unblock_advisory", coordinator.CardKindUnblockConflict, `{"reason":"conflict on pkg/a.go"}`, false},
		{"triage_link", coordinator.CardKindTriageIntake, `{"action":"link_task","letter_id":5,"task_key":"VRN-1"}`, true},
		{"triage_dismiss", coordinator.CardKindTriageIntake, `{"action":"dismiss","letter_id":5}`, true},
		{"triage_dismiss_empty", coordinator.CardKindTriageIntake, `{"action":"dismiss"}`, false},
		{"triage_promote", coordinator.CardKindTriageIntake, `{"action":"promote"}`, true},
		{"triage_create_proposal", coordinator.CardKindTriageIntake, `{"action":"create_proposal"}`, true},
		{"triage_advisory", coordinator.CardKindTriageIntake, `{"source_ref":"eml:pub"}`, false},
		{"plan_l1_title_body", coordinator.CardKindPlanProposal, `{"title":"Новая задача","body":"Описание"}`, true},
		{"plan_l2_rows", coordinator.CardKindPlanProposal, `{"task_key":"VRN-1","rows":[{"text":"Шаг 1","paths":["pkg/a.go"]}]}`, true},
		{"plan_action_empty_rows", coordinator.CardKindPlanProposal, `{"action":"plan","rows":[]}`, false},
		{"plan_advisory_paths", coordinator.CardKindPlanProposal, `{"paths":["pkg/a.go"]}`, false},
		{"plan_advisory_draft", coordinator.CardKindPlanProposal, `{"action":"draft"}`, false},
		{"harness_title_body", coordinator.CardKindHarnessImprovement, `{"title":"Улучшить CLI","body":"Добавить примеры"}`, true},
		{"harness_empty_fallback", coordinator.CardKindHarnessImprovement, `{}`, true},
		{"harness_invalid_json", coordinator.CardKindHarnessImprovement, `{`, false},
		{"escalation_l3_never", coordinator.CardKindEscalationL3, `{"action":"merge_result","task_key":"VRN-1"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := coordination.MapCoordinatorCardRow(dbgen.CoordinatorActionCard{Kind: tc.kind, ProposedAction: json.RawMessage(tc.payload)})
			if got := view.Executable; got != tc.want {
				t.Fatalf("Executable(%q, %s) = %v, want %v", tc.kind, tc.payload, got, tc.want)
			}
		})
	}
}

func TestCoordinatorChiefExecPlanProposalAndEscalationL3(t *testing.T) {
	f := newChiefFixture(t)
	taskID, taskKey := createUnplannedTask(t, f, "Задача без плана для L2")

	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-plan-exec",
			Output: chiefVrnActionsOutput("Карточки плана и эскалации", false, []coordinator.ActionCardDraft{
				{Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "plan:l1-new", Title: "Новое L1-предложение", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{"title":"Усилить мониторинг очереди","body":"Добавить метрику задержки обработки карточек."}`)},
				{Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "plan:l2-" + taskKey, TaskKey: taskKey, Title: "Подать L2-план", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"task_key":%q,"rows":[{"text":"Реализовать модуль A","paths":["pkg/a.go"]}]}`, taskKey))},
				{Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh, DedupeKey: "esc:" + taskKey, TaskKey: taskKey, Title: "Требуется ручное решение L3", Rationale: []string{taskKey}, Foil: "Продолжить без ревью: риск регрессии контракта", ProposedAction: json.RawMessage(`{"note":"advisory"}`)},
			}),
		}, nil
	}})

	wakeResp := mustWakeChief(t, f, "подготовь plan_proposal и escalation_l3")
	if len(wakeResp.Cards) != 3 {
		t.Fatalf("expected 3 cards, got %d (rejected=%v)", len(wakeResp.Cards), wakeResp.RejectedCards)
	}
	listRec := f.doOperator(t, http.MethodGet, "/api/coordinator/cards?status=pending", nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"executable":false`) {
		t.Fatalf("GET /api/coordinator/cards must include explicit executable=false: %d %s", listRec.Code, listRec.Body.String())
	}
	var listed coordination.CoordinatorCardsListResponse
	_ = json.Unmarshal(listRec.Body.Bytes(), &listed)
	l1Card := findCardByDedupe(t, listed.Cards, "plan:l1-new")
	l2Card := findCardByDedupe(t, listed.Cards, "plan:l2-"+taskKey)
	escCard := findCardByDedupe(t, listed.Cards, "esc:"+taskKey)
	if !l1Card.Executable || !l2Card.Executable || escCard.Executable {
		t.Fatalf("unexpected executable flags: l1=%v l2=%v esc=%v", l1Card.Executable, l2Card.Executable, escCard.Executable)
	}

	// Accept L1 plan_proposal -> creates pending proposal letter on desk (L1 gate preserved).
	l1Res := mustAcceptCard(t, f, l1Card.ID, wakeResp.StateDigest)
	if !l1Res.Card.Executable || !strings.Contains(l1Res.ExecutionNote, "A1-предложение") {
		t.Fatalf("unexpected L1 decide response: %+v", l1Res)
	}
	snap := readDeskStateJSON(t, f)
	if !hasLetterWithTitleAndStatus(snap, "Усилить мониторинг очереди", "pending") {
		t.Fatalf("expected pending L1 proposal letter on desk, got letters=%+v", snap.Letters)
	}

	// Card freshness is card-scoped (rev bumps do not invalidate unrelated pending cards):
	// reload pending cards and accept the existing L2 plan card directly.
	pending2 := mustListPendingCards(t, f)
	l2Card = findCardByDedupe(t, pending2.Cards, "plan:l2-"+taskKey)
	l2Res := mustAcceptCard(t, f, l2Card.ID, l2Card.StateDigest)
	if !strings.Contains(l2Res.ExecutionNote, "A2") {
		t.Fatalf("unexpected L2 decide response: %+v", l2Res)
	}
	snap = readDeskStateJSON(t, f)
	if st := taskStateByID(snap, taskID); st != "plan_review" {
		t.Fatalf("expected task %s in plan_review (L2 gate preserved), got %q", taskKey, st)
	}

	// Accept escalation_l3 -> remains advisory (executable=false).
	pending3 := mustListPendingCards(t, f)
	escCard = findCardByDedupe(t, pending3.Cards, "esc:"+taskKey)
	escRes := mustAcceptCard(t, f, escCard.ID, escCard.StateDigest)
	if escRes.Card.Executable || !strings.Contains(escRes.ExecutionNote, "консультативная") {
		t.Fatalf("expected advisory escalation_l3 response, got %+v", escRes)
	}
}

func TestCoordinatorChiefExecTriageIntake(t *testing.T) {
	f := newChiefFixture(t)
	taskID, taskKey := createUnplannedTask(t, f, "Целевая задача для triage_intake")

	linkLetterID := createPendingLetter(t, f, "Входящее письмо для привязки", "Детали внешнего отчёта.")
	dismissLetterID := createPendingLetter(t, f, "Шумное входящее письмо", "Неактуальное уведомление.")
	intakeJob := enqueueCompletedPublicIntake(t, f, "eml:triage-1", "Запрос новой функции от клиента")

	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-triage",
			Output: chiefVrnActionsOutput("Карточки разбора intake", false, []coordinator.ActionCardDraft{
				{Kind: coordinator.CardKindTriageIntake, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "triage:link", TaskKey: taskKey, Title: "Привязать письмо к задаче", Rationale: []string{fmt.Sprintf("%s letter:%d", taskKey, linkLetterID)}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"link_task","letter_id":%d,"task_key":%q}`, linkLetterID, taskKey))},
				{Kind: coordinator.CardKindTriageIntake, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "triage:dismiss", Title: "Отклонить шумное письмо", Rationale: []string{fmt.Sprintf("letter:%d", dismissLetterID)}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"dismiss","letter_id":%d}`, dismissLetterID))},
				{Kind: coordinator.CardKindTriageIntake, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "triage:proposal", Title: "Создать предложение из intake", Rationale: []string{fmt.Sprintf("intake:%d", intakeJob.ID)}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"create_proposal","intake_job_id":%d,"title":"Предложение по intake"}`, intakeJob.ID))},
				{Kind: coordinator.CardKindTriageIntake, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "triage:advisory", Title: "Только к сведению", Rationale: []string{fmt.Sprintf("intake:%d", intakeJob.ID)}, ProposedAction: json.RawMessage(`{"source_ref":"eml:triage-1"}`)},
			}),
		}, nil
	}})

	w1 := mustWakeChief(t, f, "разбор 1")
	advCard := findCardByDedupe(t, w1.Cards, "triage:advisory")
	if advCard.Executable {
		t.Fatalf("advisory triage_intake must have executable=false")
	}
	linkCard := findCardByDedupe(t, w1.Cards, "triage:link")
	if !linkCard.Executable {
		t.Fatalf("link_task triage_intake must have executable=true")
	}
	mustAcceptCard(t, f, linkCard.ID, w1.StateDigest)
	snap := readDeskStateJSON(t, f)
	if !hasLetterStatusAndTask(snap, linkLetterID, "linked", taskID) {
		t.Fatalf("expected letter #%d linked to %s, letters=%+v", linkLetterID, taskID, snap.Letters)
	}

	pending2 := mustListPendingCards(t, f)
	dismissCard := findCardByDedupe(t, pending2.Cards, "triage:dismiss")
	mustAcceptCard(t, f, dismissCard.ID, dismissCard.StateDigest)
	snap = readDeskStateJSON(t, f)
	if !hasLetterStatusAndTask(snap, dismissLetterID, "dismissed", "") {
		t.Fatalf("expected letter #%d dismissed, letters=%+v", dismissLetterID, snap.Letters)
	}

	pending3 := mustListPendingCards(t, f)
	propCard := findCardByDedupe(t, pending3.Cards, "triage:proposal")
	propRes := mustAcceptCard(t, f, propCard.ID, propCard.StateDigest)
	if !strings.Contains(propRes.ExecutionNote, "A1-предложение") {
		t.Fatalf("unexpected create_proposal execution note: %+v", propRes)
	}
	snap = readDeskStateJSON(t, f)
	if !hasLetterWithTitleAndStatus(snap, "Предложение по intake", "pending") {
		t.Fatalf("expected pending L1 proposal created from intake, letters=%+v", snap.Letters)
	}
}

func TestCoordinatorChiefExecUnblockConflictMergeAndReplan(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	f := newChiefFixture(t)
	repoDir := f.app.repos[f.app.project].Path
	taskID, taskKey, submittedSHA := prepareMergeDueResult(t, f, repoDir, "feat/r2-unblock-merge", "pkg/a.go")

	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-unblock",
			Output: chiefVrnActionsOutput("Карточки разблокировки", false, []coordinator.ActionCardDraft{
				{Kind: coordinator.CardKindUnblockConflict, Priority: 0, RiskLevel: coordinator.RiskHigh, DedupeKey: "unblock:merge:" + taskKey, TaskKey: taskKey, PartKey: "R1", Title: "Влить принятый результат через L4", Rationale: []string{fmt.Sprintf("%s commit:%s", taskKey, submittedSHA)}, Foil: "Отложить слияние: зависимые части останутся в waiting", ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"merge_result","task_key":%q,"part":"R1"}`, taskKey))},
				{Kind: coordinator.CardKindUnblockConflict, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "unblock:replan:" + taskKey, TaskKey: taskKey, Title: "Предложить перепланирование границ", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"create_replan_proposal","task_key":%q,"title":"Сузить границы R1","body":"Разделить изменения на независимые файлы."}`, taskKey))},
				{Kind: coordinator.CardKindUnblockConflict, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "unblock:advisory:" + taskKey, TaskKey: taskKey, Title: "Консультативная заметка по конфликту", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{"reason":"пересечение путей"}`)},
			}),
		}, nil
	}})

	// Dirty main worktree must block L4 merge_result via existing gitcheck guards.
	dirtyFile := filepath.Join(repoDir, "pkg/a.go")
	origContent, err := os.ReadFile(dirtyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dirtyFile, append(origContent, []byte("// dirty\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	wDirty := mustWakeChief(t, f, "проверка dirty-tree L4")
	mergeCard := findCardByDedupe(t, wDirty.Cards, "unblock:merge:"+taskKey)
	advCard := findCardByDedupe(t, wDirty.Cards, "unblock:advisory:"+taskKey)
	if !mergeCard.Executable || advCard.Executable {
		t.Fatalf("unexpected executable flags: merge=%v advisory=%v", mergeCard.Executable, advCard.Executable)
	}
	dirtyDecide := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", mergeCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wDirty.StateDigest,
	})
	if dirtyDecide.Code == http.StatusOK {
		t.Fatalf("dirty tree must block L4 merge_result, got 200: %s", dirtyDecide.Body.String())
	}

	// Clean working tree -> retrying accept on the same pending unblock_conflict(merge_result) merges via L4 gate!
	if err := os.WriteFile(dirtyFile, origContent, 0o644); err != nil {
		t.Fatal(err)
	}
	mergeRes := mustAcceptCard(t, f, mergeCard.ID, wDirty.StateDigest)
	if !strings.Contains(mergeRes.ExecutionNote, "A4-гейт") {
		t.Fatalf("unexpected merge_result note: %+v", mergeRes)
	}
	if mainHead := runExecGit(t, repoDir, "rev-parse", "main"); mainHead != submittedSHA {
		t.Fatalf("expected main=%s after L4 merge_result, got %s", submittedSHA, mainHead)
	}

	// Accept create_replan_proposal -> creates linked replan letter on task.
	pendingReplan := mustListPendingCards(t, f)
	replanCard := findCardByDedupe(t, pendingReplan.Cards, "unblock:replan:"+taskKey)
	replanRes := mustAcceptCard(t, f, replanCard.ID, replanCard.StateDigest)
	if !strings.Contains(replanRes.ExecutionNote, "перепланирования") {
		t.Fatalf("unexpected replan note: %+v", replanRes)
	}
	snap := readDeskStateJSON(t, f)
	if !hasLetterWithTitleAndTask(snap, "Сузить границы R1", taskID) {
		t.Fatalf("expected replan letter linked to %s, letters=%+v", taskID, snap.Letters)
	}

	// Accept advisory-only unblock_conflict -> no Git action claimed, executable=false.
	pendingAdv := mustListPendingCards(t, f)
	advCard = findCardByDedupe(t, pendingAdv.Cards, "unblock:advisory:"+taskKey)
	advRes := mustAcceptCard(t, f, advCard.ID, advCard.StateDigest)
	if advRes.Card.Executable || !strings.Contains(advRes.ExecutionNote, "Git-операций не выполнялось") {
		t.Fatalf("unexpected advisory unblock response: %+v", advRes)
	}
}

func TestCoordinatorChiefExecProposalsAndHarnessWhilePaused(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_, taskKey := createUnplannedTask(t, f, "Контекст для паузы")
	cur, _ := q.CoordinatorGetSettings(t.Context())
	if _, err := q.CoordinatorUpdateSettings(t.Context(), dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModePaused, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: cur.DefaultProfile, PauseReason: "manual pause", PausedByBreaker: false,
	}); err != nil {
		t.Fatalf("set paused mode: %v", err)
	}
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-paused-proposals",
			Output: chiefVrnActionsOutput("Предложения при паузе", false, []coordinator.ActionCardDraft{
				{Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "paused:plan:1", Title: "План при паузе", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{"title":"Новое предложение при паузе","body":"Создаётся в Desk даже при ModePaused."}`)},
				{Kind: coordinator.CardKindHarnessImprovement, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "paused:harness:1", Title: "Улучшить harness при паузе", Summary: "Автофоллбек на заголовок и summary карточки.", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{}`)},
			}),
		}, nil
	}})

	wakeResp := mustWakeChief(t, f, "сформируй предложения при паузе")
	if len(wakeResp.Cards) != 2 {
		t.Fatalf("expected 2 cards, got %d (rejected=%v)", len(wakeResp.Cards), wakeResp.RejectedCards)
	}
	listed := mustListPendingCards(t, f)
	planCard := findCardByDedupe(t, listed.Cards, "paused:plan:1")
	harnessCard := findCardByDedupe(t, listed.Cards, "paused:harness:1")
	if !planCard.Executable || !harnessCard.Executable {
		t.Fatalf("GET /api/coordinator/cards must mark plan_proposal and harness_improvement executable: plan=%v harness=%v", planCard.Executable, harnessCard.Executable)
	}

	planRes := mustAcceptCard(t, f, planCard.ID, planCard.StateDigest)
	harnessRes := mustAcceptCard(t, f, harnessCard.ID, harnessCard.StateDigest)
	if !strings.Contains(planRes.ExecutionNote, "A1-предложение") || !strings.Contains(harnessRes.ExecutionNote, "A1-предложение") {
		t.Fatalf("unexpected execution notes: plan=%q harness=%q", planRes.ExecutionNote, harnessRes.ExecutionNote)
	}
	snap := readDeskStateJSON(t, f)
	if !hasLetterWithTitleAndStatus(snap, "Новое предложение при паузе", "pending") ||
		!hasLetterWithTitleAndStatus(snap, "Улучшить harness при паузе", "pending") {
		t.Fatalf("expected both proposal letters created while paused, got %+v", snap.Letters)
	}
	// Verify executeCardContour3 routes harness_improvement directly too.
	_, note, err := f.app.coordination().ChiefEngine().ExecuteCardContour3(t.Context(), q, dbgen.CoordinatorActionCard{
		ID: harnessCard.ID, Kind: coordinator.CardKindHarnessImprovement, Title: "Прямой вызов Contour3", Summary: "Тело через Contour3",
	}, json.RawMessage(`{}`))
	if err != nil || !strings.Contains(note, "A1-предложение") {
		t.Fatalf("executeCardContour3(harness_improvement) = (%q, %v)", note, err)
	}
}

func TestExecuteCardContour3ThreadReplyDirect(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	task := f.createApprovedTask(t, "Direct Contour3 thread_reply", []string{"pkg/a.go"})
	src := sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task)
	svc.SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{Output: `{"kind":"thread_reply","body":"Прямой ответ через Contour3."}`}, nil
	}})
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = true WHERE id = 1")
	if err := svc.CoordinatorEngine().ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = false WHERE id = 1")
	q := dbgen.New(f.app.db)
	card, err := q.CoordinatorCardGetByID(t.Context(), *readAttentionRows(t, f, task)[0].ActionCardID)
	if err != nil {
		t.Fatal(err)
	}
	_, note, err := svc.ChiefEngine().ExecuteCardContour3(t.Context(), q, card, card.ProposedAction)
	if err != nil || !strings.Contains(note, "ответ в тред отправлен") || !strings.Contains(note, "закрыто task_attention: 1") {
		t.Fatalf("ExecuteCardContour3(thread_reply) = (%q, %v)", note, err)
	}
	if closed := readAttentionRows(t, f, task)[0]; closed.Status != "replied" || closed.CompletedAt == nil || closed.OutcomeRef == nil {
		t.Fatalf("expected closed replied attention row for source %d, got %+v", src, closed)
	}
}

func TestDispatchBatchValidationRejectsInvalidProposedActionBeforePersist(t *testing.T) {
	f := newChiefFixture(t)
	taskID := f.createApprovedTask(t, "P1 · Valid target", []string{"pkg/a.go"})
	taskKey := taskKeyByID(t, f, taskID)
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{SessionID: "sess-db-validate", Output: chiefVrnActionsOutput("Проверка валидации dispatch_batch", false, []coordinator.ActionCardDraft{
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:empty", TaskKey: taskKey, PartKey: "R1", Title: "Пустой payload", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{}`)},
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:bad-part", TaskKey: taskKey, PartKey: "R1", Title: "Пустой part_key", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"parts":[{"task_key":%q,"part_key":""}]}`, taskKey))},
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:incompat", TaskKey: "VRN-999", PartKey: "R1", Title: "Несовместимая часть", Rationale: []string{"VRN-999"}, ProposedAction: json.RawMessage(`{"parts":[{"task_key":"VRN-999","part_key":"R1"}]}`)},
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:bad-id", TaskKey: taskKey, PartKey: "R1", Title: "Несуществующий dispatch_id", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{"dispatch_ids":[99999]}`)},
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:valid-parts", TaskKey: taskKey, PartKey: "R1", Title: "Валидная часть без pending_confirm", Rationale: []string{taskKey}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"parts":[{"task_key":%q,"part_key":"R1"}],"profile_id":"claude"}`, taskKey))},
		})}, nil
	}})
	wakeResp := mustWakeChief(t, f, "проверь валидацию карточек dispatch_batch")
	if len(wakeResp.Cards) != 1 || wakeResp.Cards[0].DedupeKey != "db:valid-parts" || len(wakeResp.RejectedCards) != 4 {
		t.Fatalf("expected 1 valid card and 4 rejected, got cards=%+v rejected=%v", wakeResp.Cards, wakeResp.RejectedCards)
	}
	if listed := mustListPendingCards(t, f); len(listed.Cards) != 1 || listed.Cards[0].DedupeKey != "db:valid-parts" {
		t.Fatalf("expected only valid dispatch_batch card persisted, got %+v", listed.Cards)
	}
}
func TestDispatchBatchPartsMaterializesOrExpiresOnConflict(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskA, taskB := taskKeyByID(t, f, f.createApprovedTask(t, "P1 · Parts materialize A", []string{"pkg/a.go"})), taskKeyByID(t, f, f.createApprovedTask(t, "P1 · Parts conflict B", []string{"pkg/b.go"}))
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{SessionID: "sess-db-parts", Output: chiefVrnActionsOutput("Запуск по parts", false, []coordinator.ActionCardDraft{
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:parts:" + taskA, TaskKey: taskA, PartKey: "R1", Title: "Запустить " + taskA, Rationale: []string{taskA}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"parts":[{"task_key":%q,"part_key":"R1"}],"profile_id":"claude"}`, taskA))},
			{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:parts:" + taskB, TaskKey: taskB, PartKey: "R1", Title: "Запустить " + taskB, Rationale: []string{taskB}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"parts":[{"task_key":%q,"part_key":"R1"}],"profile_id":"claude"}`, taskB))},
		})}, nil
	}})
	wakeResp := mustWakeChief(t, f, "подготовь карточки по parts")
	cardA, cardB := findCardByDedupe(t, wakeResp.Cards, "db:parts:"+taskA), findCardByDedupe(t, wakeResp.Cards, "db:parts:"+taskB)
	if !cardA.Executable || !cardB.Executable {
		t.Fatalf("expected parts cards executable: A=%v B=%v", cardA.Executable, cardB.Executable)
	}
	resA := mustAcceptCard(t, f, cardA.ID, cardA.StateDigest)
	if len(resA.Dispatches) != 1 || resA.Dispatches[0].TaskKey != taskA || f.sup.startedCount() != 1 {
		t.Fatalf("expected cardA to materialize and launch %s, got dispatches=%+v started=%d", taskA, resA.Dispatches, f.sup.startedCount())
	}
	var dispatchB int64
	for _, d := range f.getStatus(t).Dispatches {
		if d.TaskKey == taskB && d.Status == coordinator.DispatchPendingConfirm {
			dispatchB = d.ID
		}
	}
	if dispatchB == 0 {
		t.Fatalf("expected pending dispatch for %s after refresh", taskB)
	}
	if _, err := q.CoordinatorSkipDispatch(t.Context(), dispatchB); err != nil {
		t.Fatalf("skip dispatchB: %v", err)
	}
	recB := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardB.ID), coordination.CoordinatorCardDecideRequest{Decision: "accept", ExpectedStateDigest: cardB.StateDigest})
	if recB.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for skipped parts cardB, got %d %s", recB.Code, recB.Body.String())
	}
	if rowB, err := q.CoordinatorCardGetByID(t.Context(), cardB.ID); err != nil || rowB.Status != coordinator.CardStatusExpired {
		t.Fatalf("expected cardB marked expired, got status=%q err=%v", rowB.Status, err)
	}
	taskC := taskKeyByID(t, f, f.createApprovedTask(t, "P1 · Parts paused C", []string{"pkg/c.go"}))
	cardC := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "db:parts:" + taskC, TaskKey: taskC, PartKey: "R1", Title: "Запустить " + taskC, Rationale: []string{taskC}, ProposedAction: json.RawMessage(fmt.Sprintf(`{"parts":[{"task_key":%q,"part_key":"R1"}]}`, taskC))})
	cur, _ := q.CoordinatorGetSettings(t.Context())
	_, _ = q.CoordinatorUpdateSettings(t.Context(), dbgen.CoordinatorUpdateSettingsParams{Mode: coordinator.ModePaused, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget, DefaultProfile: cur.DefaultProfile, PauseReason: "pause"})
	rowC, _ := q.CoordinatorCardGetByID(t.Context(), cardC.ID)
	if _, _, err := f.app.coordination().ChiefEngine().ExecuteCardContour3(t.Context(), q, rowC, rowC.ProposedAction); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("expected paused conflict error on ExecuteCardContour3, got %v", err)
	}
	if expiredC, err := q.CoordinatorCardGetByID(t.Context(), cardC.ID); err != nil || expiredC.Status != coordinator.CardStatusExpired {
		t.Fatalf("expected cardC marked expired on Contour 3 conflict, got status=%q err=%v", expiredC.Status, err)
	}
}
func taskKeyByID(t *testing.T, f *coordTestFixture, taskID string) string {
	t.Helper()
	for _, tk := range readDeskStateJSON(t, f).Tasks {
		if tk.ID == taskID {
			return fmt.Sprintf("VRN-%d", tk.Number)
		}
	}
	t.Fatalf("task %s not found in /api/state", taskID)
	return ""
}

type execTestDeskLetter struct {
	ID                  int64 `json:"id"`
	Title, Status, Task string
}
type execTestDeskState struct {
	Tasks []struct {
		ID, State string
		Number    int
		Parts     []struct {
			Key     string `json:"key"`
			Request int64  `json:"request"`
		} `json:"parts"`
	} `json:"tasks"`
	Letters []execTestDeskLetter `json:"letters"`
}

func readDeskStateJSON(t *testing.T, f *coordTestFixture) execTestDeskState {
	t.Helper()
	rec := f.doOperator(t, http.MethodGet, "/api/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d %s", rec.Code, rec.Body.String())
	}
	var env StateSnapshot
	var st execTestDeskState
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(env.Data, &st); err != nil {
		t.Fatal(err)
	}
	return st
}
func createUnplannedTask(t *testing.T, f *coordTestFixture, title string) (string, string) {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, "/api/action", Command{Action: "create", Title: title, Repo: f.app.project, Rev: f.currentRev(t)})
	if rec.Code != http.StatusOK {
		t.Fatalf("create task = %d %s", rec.Code, rec.Body.String())
	}
	var res transaction.Result
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	for _, tk := range readDeskStateJSON(t, f).Tasks {
		if tk.ID == res.Task {
			return tk.ID, fmt.Sprintf("VRN-%d", tk.Number)
		}
	}
	t.Fatalf("created task %s not found in /api/state", res.Task)
	return "", ""
}
func createPendingLetter(t *testing.T, f *coordTestFixture, title, body string) int64 {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, "/api/action", Command{Action: "receive", Title: title, Body: body, Sender: "Внешний", Rev: f.currentRev(t)})
	if rec.Code != http.StatusOK {
		t.Fatalf("receive letter = %d %s", rec.Code, rec.Body.String())
	}
	var res transaction.Result
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return res.Letter
}
func enqueueCompletedPublicIntake(t *testing.T, f *coordTestFixture, ref, body string) coordination.CoordinatorIntakeJobView {
	t.Helper()
	f.app.coordination().SetCoordinatorIntakeExecutor(stubDeskIntakeExec{fn: func(_ context.Context, _ coordinator.RunnerProfile, _ string) (string, error) {
		raw, _ := json.Marshal(coordinator.ChunkExtract{ChunkIndex: 0, Intent: "feature_request", Claims: []coordinator.IntakeClaim{{Statement: body, QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}}})
		return string(raw), nil
	}})
	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{SourceKind: "eml", SourceRef: ref, Body: body, Confidentiality: "public", Sync: true})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("enqueue intake = %d %s", rec.Code, rec.Body.String())
	}
	var job coordination.CoordinatorIntakeJobView
	_ = json.Unmarshal(rec.Body.Bytes(), &job)
	return job
}
func prepareMergeDueResult(t *testing.T, f *coordTestFixture, repoDir, branch, relPath string) (string, string, string) {
	t.Helper()
	runExecGit(t, repoDir, "add", ".")
	runExecGit(t, repoDir, "commit", "-m", "chore: seed pkg files")
	taskID := f.createApprovedTask(t, "P0 · Merge-ready task", []string{relPath})
	var taskKey string
	for _, tk := range readDeskStateJSON(t, f).Tasks {
		if tk.ID == taskID {
			taskKey = fmt.Sprintf("VRN-%d", tk.Number)
			break
		}
	}
	baseSHA := runExecGit(t, repoDir, "rev-parse", "main")
	wtDir := filepath.Join(t.TempDir(), "wt")
	runExecGit(t, repoDir, "worktree", "add", "-b", branch, wtDir, baseSHA)
	wtDir = runExecGit(t, wtDir, "rev-parse", "--show-toplevel")
	startRec := f.doOperator(t, http.MethodPost, "/api/action", Command{Action: "start", Task: taskID, Part: "R1", Root: wtDir, Branch: branch, SHA: baseSHA, Rev: f.currentRev(t)})
	if startRec.Code != http.StatusOK {
		t.Fatalf("start run = %d %s", startRec.Code, startRec.Body.String())
	}
	var started transaction.Result
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)
	if err := os.WriteFile(filepath.Join(wtDir, relPath), []byte("package pkg\n\nfunc Ready() bool { return true }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runExecGit(t, wtDir, "add", relPath)
	runExecGit(t, wtDir, "commit", "-m", "feat: ready change")
	sha := runExecGit(t, wtDir, "rev-parse", "HEAD")
	subRec := f.doOperator(t, http.MethodPost, "/api/action", Command{Action: "submit", Task: taskID, Part: "R1", Root: wtDir, Branch: branch, Run: started.Run, SHA: sha, Body: "готово", Rev: f.currentRev(t)})
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit = %d %s", subRec.Code, subRec.Body.String())
	}
	var subRes transaction.Result
	_ = json.Unmarshal(subRec.Body.Bytes(), &subRes)
	if appRec := f.doOperator(t, http.MethodPost, "/api/action", Command{Action: "approve", ID: subRes.Request, Rev: f.currentRev(t)}); appRec.Code != http.StatusOK {
		t.Fatalf("approve result = %d %s", appRec.Code, appRec.Body.String())
	}
	if st := taskStateByID(readDeskStateJSON(t, f), taskID); st != "merge_due" {
		t.Fatalf("expected task %s in merge_due, got %q", taskKey, st)
	}
	return taskID, taskKey, sha
}
func runExecGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
func findCardByDedupe(t *testing.T, cards []coordination.CoordinatorActionCardView, dedupe string) coordination.CoordinatorActionCardView {
	t.Helper()
	for _, c := range cards {
		if c.DedupeKey == dedupe {
			return c
		}
	}
	t.Fatalf("card with dedupe_key=%q not found in %+v", dedupe, cards)
	return coordination.CoordinatorActionCardView{}
}
func mustListPendingCards(t *testing.T, f *coordTestFixture) coordination.CoordinatorCardsListResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodGet, "/api/coordinator/cards?status=pending", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/coordinator/cards?status=pending = %d %s", rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorCardsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}
func mustAcceptCard(t *testing.T, f *coordTestFixture, cardID int64, digest string) coordination.CoordinatorCardDecideResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardID), coordination.CoordinatorCardDecideRequest{Decision: "accept", ExpectedStateDigest: digest})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept card #%d = %d %s", cardID, rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorCardDecideResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func taskStateByID(snap execTestDeskState, id string) string {
	for _, tk := range snap.Tasks {
		if tk.ID == id {
			return tk.State
		}
	}
	return ""
}
func hasLetterWithTitleAndStatus(snap execTestDeskState, title, status string) bool {
	return slices.ContainsFunc(snap.Letters, func(l execTestDeskLetter) bool { return l.Title == title && l.Status == status })
}
func hasLetterWithTitleAndTask(snap execTestDeskState, title, taskID string) bool {
	return slices.ContainsFunc(snap.Letters, func(l execTestDeskLetter) bool { return l.Title == title && l.Task == taskID })
}
func hasLetterStatusAndTask(snap execTestDeskState, letterID int64, status, taskID string) bool {
	return slices.ContainsFunc(snap.Letters, func(l execTestDeskLetter) bool {
		return l.ID == letterID && l.Status == status && (taskID == "" || l.Task == taskID)
	})
}
