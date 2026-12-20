package mail_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"vernier/internal/desk/transaction"
)

type unblockStateResponse struct {
	Unblocks map[string]DecisionUnblocks `json:"unblocks"`
	Data     struct {
		Rev     int64 `json:"rev"`
		Letters []struct {
			ID      int64            `json:"id"`
			Impacts []QuestionImpact `json:"impacts"`
		} `json:"letters"`
	} `json:"data"`
}

func readUnblocksState(t *testing.T, h http.Handler) unblockStateResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/state: HTTP %d: %s", rec.Code, rec.Body)
	}
	var out unblockStateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	return out
}

func TestQuestionImpactValidationAndImmutability(t *testing.T) {
	f := newProjectFixture(t)
	task1 := f.post(t, Command{Action: "create", Title: "Первая задача"}, 200)
	task2 := f.post(t, Command{Action: "create", Title: "Вторая задача"}, 200)
	group := f.post(t, Command{Action: "create", Title: "Группа задач", Group: true}, 200)

	// Invalid impacts on ask must be rejected with HTTP 400.
	invalid := []Command{
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: ""}}},
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: "not-a-uuid"}}},
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: group}}},
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: task2, Option: "Unknown"}}},
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: task2, Reason: "line1\nline2"}}},
		{Action: "ask", Task: task1, Title: "Q", Body: "B", Options: []string{"A", "B"}, Impacts: []QuestionImpact{{Task: task2, Option: "A"}, {Task: task2, Option: "A"}}},
		{Action: "receive", Task: task1, Title: "R", Body: "B", Impacts: []QuestionImpact{{Task: task2}}},
	}
	for i, cmd := range invalid {
		f.post(t, cmd, 400)
		_ = i
	}

	// Valid ask with impacts persists rows into immutable question_impact table.
	ask := Command{
		Rev:     f.Rev,
		Action:  "ask",
		Task:    task1,
		Title:   "Выбор контракта",
		Body:    "Какой формат использовать?",
		Options: []string{"JSON", "Protobuf"},
		Impacts: []QuestionImpact{
			{Task: task1, Reason: "Нужно зафиксировать сериализацию"},
			{Task: task2, Reason: "Клиент ждёт формат ответа"},
		},
	}
	res := acceptedAction(t, postFeature(f.handler, ask))
	f.read(t)

	snap := readUnblocksState(t, f.handler)
	if len(snap.Data.Letters) == 0 || snap.Data.Letters[0].ID != res.Letter || len(snap.Data.Letters[0].Impacts) != 2 {
		t.Fatalf("expected 2 persisted impacts on letter %d, got %+v", res.Letter, snap.Data.Letters)
	}

	// Verify immutable trigger rejects UPDATE and DELETE on question_impact.
	if _, err := f.app.db.Exec(t.Context(), "update question_impact set reason='edited' where letter_id=$1", res.Letter); err == nil {
		t.Fatal("expected UPDATE on question_impact to be rejected by immutable trigger")
	}
	if _, err := f.app.db.Exec(t.Context(), "delete from question_impact where letter_id=$1", res.Letter); err == nil {
		t.Fatal("expected DELETE on question_impact to be rejected by immutable trigger")
	}
}

func TestUnblocksScenarioAndBlockers(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	// T1 and T2: explicitly linked to a single clarification question (no other blockers).
	t1 := f.post(t, Command{Action: "create", Title: "Сервис выгрузки"}, 200)
	t2 := f.post(t, Command{Action: "create", Title: "Клиент выгрузки"}, 200)
	// T3: code task with a single part R1 submitted for review -> approval leads to merge_due (count 0).
	t3 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Патч с кодом"}, 200)
	// T4: linked to the question, but ALSO has an open plan_review -> must NOT increase counter.
	t4 := f.post(t, Command{Action: "create", Title: "Задача с планом на проверке"}, 200)
	// T5: mentioned only in question body text (NO explicit impact) -> must NOT increase counter.
	_ = f.post(t, Command{Action: "create", Title: "Упомянута только в тексте"}, 200)

	// Submit T3 result R1 for review.
	f.post(t, Command{Action: "plan", Task: t3, Rows: []Criteria{{Text: "Код патча"}}}, 200)
	var t3Req int64
	for _, card := range f.Tasks {
		if card.ID == t3 {
			t3Req = card.Request
		}
	}
	f.post(t, Command{Action: "approve", ID: t3Req}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: t3, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	runID := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	f.git("commit", "--allow-empty", "-m", "test: t3 commit")
	sha := f.git("rev-parse", "HEAD")
	subRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: t3, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: runID, SHA: sha, Body: "Готово",
	}))
	f.read(t)

	// Submit plan for T4 (leaves T4 in plan_review).
	planT4Res := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "plan", Task: t4, Rows: []Criteria{{Text: "Критерий T4"}},
	}))
	f.read(t)

	// Ask question on T1 affecting T1, T2, and T4; mention VRN-105 in body without explicit impact.
	qRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:     f.Rev,
		Action:  "ask",
		Task:    t1,
		Title:   "Формат отчёта",
		Body:    "Нужно выбрать формат (в тексте упомянута VRN-105, но явной связи нет).",
		Options: []string{"CSV", "Parquet"},
		Impacts: []QuestionImpact{
			{Task: t1, Reason: "Ждёт выбора формата выгрузки"},
			{Task: t2, Reason: "Нужно согласовать парсер клиента"},
			{Task: t4, Reason: "Тоже зависит от формата, но ждёт ещё и план"},
		},
	}))
	f.read(t)

	revBefore := f.Rev
	snap := readUnblocksState(t, f.handler)
	snap2 := readUnblocksState(t, f.handler)
	if snap.Data.Rev != revBefore || snap2.Data.Rev != revBefore {
		t.Fatalf("GET /api/state mutated rev: before=%d after1=%d after2=%d", revBefore, snap.Data.Rev, snap2.Data.Rev)
	}

	qKey := fmt.Sprintf("msg-%d", qRes.Letter)
	qInfo, ok := snap.Unblocks[qKey]
	if !ok {
		t.Fatalf("missing unblocks entry for %s: %+v", qKey, snap.Unblocks)
	}
	if qInfo.Count != 2 || qInfo.DependsOnOption || len(qInfo.Tasks) != 2 {
		t.Fatalf("question unblocks = %+v, want count=2 (T1, T2), depends_on_option=false", qInfo)
	}
	gotIDs := []string{qInfo.Tasks[0].TaskID, qInfo.Tasks[1].TaskID}
	if !slices.Equal(gotIDs, []string{t1, t2}) {
		t.Fatalf("question unblocked task IDs = %v, want [%s %s]", gotIDs, t1, t2)
	}
	if qInfo.Tasks[0].Reason != "Ждёт выбора формата выгрузки" || qInfo.Tasks[1].Reason != "Нужно согласовать парсер клиента" {
		t.Fatalf("unexpected reasons: %+v", qInfo.Tasks)
	}

	// Result review of T3 transitions to merge_due -> count must be 0.
	r3Key := fmt.Sprintf("review-%d", subRes.Request)
	r3Info, ok := snap.Unblocks[r3Key]
	if !ok || r3Info.Count != 0 || len(r3Info.Tasks) != 0 {
		t.Fatalf("result review leading to merge_due = %+v, want count=0", r3Info)
	}

	// Plan review of T4 also has another blocker (the open question) -> count must be 0.
	p4Key := fmt.Sprintf("review-%d", planT4Res.Request)
	p4Info, ok := snap.Unblocks[p4Key]
	if !ok || p4Info.Count != 0 || len(p4Info.Tasks) != 0 {
		t.Fatalf("plan review with extra blocker = %+v, want count=0", p4Info)
	}

	// Now approve T4's plan -> T4's only remaining blocker is qRes, so qRes count becomes 3!
	assertUnblocksCountsFollowOpenBlockers(t, f, planT4Res, qKey, t2, t4, t1, qRes)
}

func assertUnblocksCountsFollowOpenBlockers(t *testing.T, f *projectFixture, planT4Res transaction.Result, qKey string, t2 string, t4 string, t1 string, qRes transaction.Result) {
	t.Helper()
	f.post(t, Command{Action: "approve", ID: planT4Res.Request}, 200)
	snapAfterApprove := readUnblocksState(t, f.handler)
	if got := snapAfterApprove.Unblocks[qKey]; got.Count != 3 || len(got.Tasks) != 3 {
		t.Fatalf("after approving T4 plan, question unblocks = %+v, want count=3", got)
	}

	// Add a second open question on T2 -> T2 now has two blockers, so qRes count drops back to 2 (T1, T4).
	q2Res := acceptedAction(t, postFeature(f.handler, Command{
		Rev:     f.Rev,
		Action:  "ask",
		Task:    t2,
		Title:   "Таймаут клиента",
		Body:    "Сколько ждать?",
		Options: []string{"5s", "30s"},
	}))
	f.read(t)
	snapWithQ2 := readUnblocksState(t, f.handler)
	if got := snapWithQ2.Unblocks[qKey]; got.Count != 2 || len(got.Tasks) != 2 {
		t.Fatalf("with second question on T2, q1 unblocks = %+v, want count=2", got)
	}
	if got := snapWithQ2.Unblocks[fmt.Sprintf("msg-%d", q2Res.Letter)]; got.Count != 0 {
		t.Fatalf("with two questions on T2, q2 unblocks = %+v, want count=0", got)
	}

	// Add an open critical L3 on T4 -> T4 now also has another blocker, so qRes count drops to 1 (T1 only).
	critRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "critical",
		Task:   t4,
		Plan:   1,
		Part:   "R1",
		Change: "Сменить схему хранения",
		Body:   "Требуется миграция таблицы",
	}))
	f.read(t)
	snapWithCrit := readUnblocksState(t, f.handler)
	if got := snapWithCrit.Unblocks[qKey]; got.Count != 1 || len(got.Tasks) != 1 || got.Tasks[0].TaskID != t1 {
		t.Fatalf("with open L3 on T4, q1 unblocks = %+v, want count=1 (T1)", got)
	}
	if got := snapWithCrit.Unblocks[fmt.Sprintf("msg-%d", critRes.Letter)]; got.Count != 0 {
		t.Fatalf("L3 on T4 while q1 is open = %+v, want count=0", got)
	}

	// Answer q1 -> q1 disappears from unblocks; q2 now unblocks T2 (1) and L3 now unblocks T4 (1, depends_on_option).
	f.post(t, Command{Action: "answer", ID: qRes.Letter, Answer: "CSV"}, 200)
	snapAnswered := readUnblocksState(t, f.handler)
	if _, exists := snapAnswered.Unblocks[qKey]; exists {
		t.Fatalf("answered question %s must not remain in unblocks", qKey)
	}
	if got := snapAnswered.Unblocks[fmt.Sprintf("msg-%d", q2Res.Letter)]; got.Count != 1 || len(got.Tasks) != 1 || got.Tasks[0].TaskID != t2 {
		t.Fatalf("after answering q1, q2 unblocks = %+v, want count=1 (T2)", got)
	}
	critInfo := snapAnswered.Unblocks[fmt.Sprintf("msg-%d", critRes.Letter)]
	if critInfo.Count != 1 || !critInfo.DependsOnOption || len(critInfo.ByOption) != 2 || critInfo.ByOption[0].Count != 1 || critInfo.ByOption[1].Count != 0 {
		t.Fatalf("after answering q1, L3 unblocks = %+v, want count=1 depends_on_option=true", critInfo)
	}
}

func TestUnblocksOptionDependentAndMultiPartResult(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	t1 := f.post(t, Command{Action: "create", Title: "Миграция БД"}, 200)
	t2 := f.post(t, Command{Action: "create", Title: "Очередь событий"}, 200)
	t3 := f.post(t, Command{Action: "create", Title: "Локальный кэш"}, 200)

	// Option-dependent question: "PostgreSQL" unblocks T1 & T2; "SQLite" unblocks T3 only.
	qRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:     f.Rev,
		Action:  "ask",
		Task:    t1,
		Title:   "Хранилище",
		Body:    "Выберите движок",
		Options: []string{"PostgreSQL", "SQLite"},
		Impacts: []QuestionImpact{
			{Task: t1, Option: "PostgreSQL", Reason: "Запустит миграцию PostgreSQL"},
			{Task: t2, Option: "PostgreSQL", Reason: "Подключит LISTEN/NOTIFY"},
			{Task: t3, Option: "SQLite", Reason: "Переключит локальный кэш"},
		},
	}))
	f.read(t)

	// Multi-part code task: R1 submitted for review while R2 is still missing -> approving R1 does NOT transition to merge_due (count 1).
	tMulti := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Двухэтапная задача"}, 200)
	planRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   tMulti,
		Rows:   []Criteria{{Text: "Часть 1"}, {Text: "Часть 2"}},
	}))
	f.read(t)

	// Before plan approval, plan review itself unblocks tMulti on approve vs 0 on return.
	snapPlan := readUnblocksState(t, f.handler)
	pInfo := snapPlan.Unblocks[fmt.Sprintf("review-%d", planRes.Request)]
	if pInfo.Count != 1 || !pInfo.DependsOnOption || len(pInfo.ByOption) != 2 || pInfo.ByOption[0].Count != 1 || pInfo.ByOption[1].Count != 0 {
		t.Fatalf("plan review unblocks = %+v, want count=1 depends_on_option=true", pInfo)
	}

	f.post(t, Command{Action: "approve", ID: planRes.Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: tMulti, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	runID := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	f.git("commit", "--allow-empty", "-m", "test: multi part r1")
	sha := f.git("rev-parse", "HEAD")
	subR1 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: tMulti, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: runID, SHA: sha, Body: "R1 готово",
	}))
	f.read(t)

	snap := readUnblocksState(t, f.handler)
	qInfo := snap.Unblocks[fmt.Sprintf("msg-%d", qRes.Letter)]
	if qInfo.Count != 2 || !qInfo.DependsOnOption || len(qInfo.ByOption) != 2 {
		t.Fatalf("option-dependent question unblocks = %+v, want count=2 depends_on_option=true", qInfo)
	}
	if qInfo.ByOption[0].Option != "PostgreSQL" || qInfo.ByOption[0].Count != 2 || len(qInfo.ByOption[0].Tasks) != 2 {
		t.Fatalf("PostgreSQL option = %+v, want 2 tasks", qInfo.ByOption[0])
	}
	if qInfo.ByOption[1].Option != "SQLite" || qInfo.ByOption[1].Count != 1 || qInfo.ByOption[1].Tasks[0].TaskID != t3 {
		t.Fatalf("SQLite option = %+v, want 1 task (%s)", qInfo.ByOption[1], t3)
	}

	r1Info := snap.Unblocks[fmt.Sprintf("review-%d", subR1.Request)]
	if r1Info.Count != 1 || len(r1Info.Tasks) != 1 || r1Info.Tasks[0].TaskID != tMulti {
		t.Fatalf("multi-part result review unblocks = %+v, want count=1 (%s)", r1Info, tMulti)
	}
}
