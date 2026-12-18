package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type recheckState struct {
	Data struct {
		Rev   int64         `json:"rev"`
		Tasks []recheckTask `json:"tasks"`
	} `json:"data"`
}

type recheckInput struct {
	TaskID       string `json:"task_id"`
	Task         string `json:"task"`
	Title        string `json:"title"`
	Part         string `json:"part"`
	RequestID    int64  `json:"request_id"`
	Version      int    `json:"version"`
	CriterionRev int    `json:"criterion_rev"`
	ArtifactRef  string `json:"artifact_ref"`
}

type recheckRecord struct {
	ID         int64          `json:"id"`
	Plan       int            `json:"plan"`
	Part       string         `json:"part"`
	Digest     string         `json:"digest"`
	Status     string         `json:"status"`
	IsLatest   bool           `json:"is_latest"`
	OpenedAt   string         `json:"opened_at"`
	Passed     *bool          `json:"passed"`
	Evidence   *string        `json:"evidence"`
	Actor      *string        `json:"actor"`
	ObservedAt *string        `json:"observed_at"`
	Inputs     []recheckInput `json:"inputs"`
}

type recheckTask struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	Number      int64           `json:"number"`
	Plan        int64           `json:"plan"`
	Request     int64           `json:"request"`
	InputChecks []recheckRecord `json:"input_checks"`
	Parts       []struct {
		Key        string         `json:"key"`
		State      string         `json:"state"`
		Request    int64          `json:"request"`
		ChecksDue  []string       `json:"checks_due"`
		Inputs     []recheckInput `json:"inputs"`
		InputCheck *recheckRecord `json:"input_check"`
	} `json:"parts"`
}

func readRecheckState(t *testing.T, h http.Handler) recheckState {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/state: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out recheckState
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func findRecheckTask(t *testing.T, s recheckState, id string) recheckTask {
	t.Helper()
	for _, task := range s.Data.Tasks {
		if task.ID == id {
			return task
		}
	}
	t.Fatalf("task %s not found", id)
	return recheckTask{}
}

func boolPtr(v bool) *bool { return &v }

func TestRecheckChangedInputVersions(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	h := app.Handler(testHost)
	c := client{handler: h}
	c.read(t)

	// Shared group proves implicit grouping does not couple unrelated tasks.
	group := c.post(t, Command{Action: "create", Title: "Финансовая отчётность", Group: true}, 200)
	csvTask := c.post(t, Command{Action: "create", Title: "Выгрузка CSV", Parent: group, Repo: "none"}, 200)
	excelTask := c.post(t, Command{Action: "create", Title: "Выгрузка Excel", Parent: group, Repo: "none"}, 200)
	combinedTask := c.post(t, Command{Action: "create", Title: "Общая сверка сумм", Parent: group, Repo: "none"}, 200)
	unboundTask := c.post(t, Command{Action: "create", Title: "Независимый текстовый отчёт", Parent: group, Repo: "none"}, 200)

	planAndApprove := func(task string, rows []Criteria) {
		t.Helper()
		res := acceptedAction(t, postFeature(h, Command{Action: "plan", Task: task, Rows: rows, Rev: c.Rev}))
		c.read(t)
		c.post(t, Command{Action: "approve", ID: res.Request}, 200)
	}
	planAndApprove(csvTask, []Criteria{{Text: "Сформировать CSV"}})
	planAndApprove(excelTask, []Criteria{{Text: "Сформировать Excel"}})
	planAndApprove(unboundTask, []Criteria{{Text: "Подготовить независимый отчёт"}})
	planAndApprove(combinedTask, []Criteria{{
		Text: "Проверить совпадение сумм между CSV и Excel",
		Inputs: []InputRef{
			{Task: excelTask, Part: "R1"},
			{Task: csvTask, Part: "R1"},
		},
	}})

	submit := func(task, part, body string) int64 {
		t.Helper()
		res := acceptedAction(t, postFeature(h, Command{Action: "submit", Task: task, Part: part, Body: body, Rev: c.Rev}))
		c.read(t)
		return res.Request
	}

	// Accept CSV v1 via approve and Excel v1 via batch decide.
	csvV1 := submit(csvTask, "R1", "CSV v1: сумма 1000")
	c.post(t, Command{Action: "approve", ID: csvV1}, 200)
	// Only CSV is accepted so far: no combined input check yet.
	st := readRecheckState(t, h)
	comb := findRecheckTask(t, st, combinedTask)
	if len(comb.InputChecks) != 0 {
		t.Fatalf("expected no check before both inputs accepted, got %+v", comb.InputChecks)
	}

	excelV1 := submit(excelTask, "R1", "Excel v1: сумма 1000")
	c.post(t, Command{Action: "decide", Task: excelTask, Decisions: []PartDecision{{ID: excelV1, Verdict: "approve"}}}, 200)

	// Exactly ONE input check opened for (CSV v1, Excel v1).
	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if len(comb.InputChecks) != 1 {
		t.Fatalf("expected 1 check for (CSV v1, Excel v1), got %d: %+v", len(comb.InputChecks), comb.InputChecks)
	}
	check1 := comb.InputChecks[0]
	if check1.Status != "pending" || !check1.IsLatest || len(check1.Inputs) != 2 {
		t.Fatalf("unexpected check1: %+v", check1)
	}
	if comb.Parts[0].InputCheck == nil || comb.Parts[0].InputCheck.ID != check1.ID {
		t.Fatalf("part input_check mismatch: %+v", comb.Parts[0].InputCheck)
	}

	// Submit and approve the combined task's result; it MUST stay open (checks_due) until check1 passes.
	combReq := submit(combinedTask, "R1", "Сверка подготовлена")
	c.post(t, Command{Action: "approve", ID: combReq}, 200)

	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if comb.State != "checks_due" {
		t.Fatalf("combined task must remain checks_due before verification, got %s", comb.State)
	}
	if len(comb.Parts[0].ChecksDue) != 1 || comb.Parts[0].ChecksDue[0] != inputCheckKey {
		t.Fatalf("expected checks_due=[%s], got %+v", inputCheckKey, comb.Parts[0].ChecksDue)
	}

	// Record passing verification for exact (CSV v1, Excel v1) set.
	c.post(t, Command{
		Action: "record_input_check",
		Task:   combinedTask,
		ID:     check1.ID,
		Digest: check1.Digest,
		Passed: boolPtr(true),
		Body:   "Суммы CSV v1 и Excel v1 совпадают (1000 = 1000)",
	}, 200)

	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if comb.State != "evidence_complete" {
		t.Fatalf("combined task should complete after passing check1, got %s", comb.State)
	}
	if comb.InputChecks[0].Status != "passed" || comb.InputChecks[0].Passed == nil || !*comb.InputChecks[0].Passed {
		t.Fatalf("expected check1 passed, got %+v", comb.InputChecks[0])
	}

	// Developer fixes Excel: Excel v2 is submitted and approved.
	excelV2 := submit(excelTask, "R1", "Excel v2: исправлены формулы, сумма 1000")
	c.post(t, Command{Action: "approve", ID: excelV2}, 200)

	// Desk MUST open exactly ONE new check for (CSV v1, Excel v2), keep CSV v1 accepted,
	// preserve (CSV v1, Excel v1) history, and keep the combined task open (checks_due).
	st, comb, check2 := assertRecheckKeepsOnlyLatestInputVersions(t, st, h, comb, combinedTask, csvTask, csvV1, check1, excelTask, excelV2)

	// Duplicate input update events MUST NOT open another check.
	assertRecheckIsIdempotentAndPreservesHistory(t, &c, excelTask, combinedTask, st, h, comb, check2, check1, submit, unboundTask, app)
}

func assertRecheckKeepsOnlyLatestInputVersions(t *testing.T, st recheckState, h http.Handler, comb recheckTask, combinedTask string, csvTask string, csvV1 int64, check1 recheckRecord, excelTask string, excelV2 int64) (recheckState, recheckTask, recheckRecord) {
	t.Helper()
	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	csv := findRecheckTask(t, st, csvTask)
	if csv.State != "evidence_complete" || csv.Parts[0].State != "accepted" || csv.Parts[0].Request != csvV1 {
		t.Fatalf("CSV v1 independent acceptance was altered: %+v", csv)
	}
	if comb.State != "checks_due" {
		t.Fatalf("combined task must reopen as checks_due after Excel v2, got %s", comb.State)
	}
	if len(comb.InputChecks) != 2 {
		t.Fatalf("expected 2 checks (current + history), got %d: %+v", len(comb.InputChecks), comb.InputChecks)
	}
	check2 := comb.InputChecks[0]
	hist1 := comb.InputChecks[1]
	if check2.Status != "pending" || !check2.IsLatest || check2.Digest == check1.Digest {
		t.Fatalf("unexpected check2: %+v", check2)
	}
	if hist1.ID != check1.ID || hist1.Status != "superseded_passed" || hist1.IsLatest || hist1.Passed == nil || !*hist1.Passed {
		t.Fatalf("prior check1 history corrupted: %+v", hist1)
	}
	if hist1.Evidence == nil || *hist1.Evidence != "Суммы CSV v1 и Excel v1 совпадают (1000 = 1000)" {
		t.Fatalf("prior check1 evidence missing: %+v", hist1)
	}
	// Verify check2 pins CSV v1 (req=csvV1, v1) and Excel v2 (req=excelV2, v2).
	var sawCSV, sawExcel bool
	for _, inp := range check2.Inputs {
		switch inp.TaskID {
		case csvTask:
			sawCSV = true
			if inp.RequestID != csvV1 || inp.Version != 1 {
				t.Fatalf("check2 CSV pin wrong: %+v", inp)
			}
		case excelTask:
			sawExcel = true
			if inp.RequestID != excelV2 || inp.Version != 2 {
				t.Fatalf("check2 Excel pin wrong: %+v", inp)
			}
		}
	}
	if !sawCSV || !sawExcel {
		t.Fatalf("check2 missing expected inputs: %+v", check2.Inputs)
	}
	return st, comb, check2
}

func assertRecheckIsIdempotentAndPreservesHistory(t *testing.T, c *client, excelTask string, combinedTask string, st recheckState, h http.Handler, comb recheckTask, check2 recheckRecord, check1 recheckRecord, submit func(task string, part string, body string) int64, unboundTask string, app *App) {
	t.Helper()
	c.post(t, Command{Action: "sync_input_checks", Task: excelTask, Part: "R1"}, 200)
	c.post(t, Command{Action: "sync_input_checks", Task: combinedTask}, 200)
	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if len(comb.InputChecks) != 2 || comb.InputChecks[0].ID != check2.ID {
		t.Fatalf("duplicate event created extra check: %+v", comb.InputChecks)
	}

	// Reject recording outcome against superseded check1 or mismatched digest.
	c.post(t, Command{Action: "record_input_check", Task: combinedTask, ID: check1.ID, Passed: boolPtr(true), Body: "stale"}, 400)
	c.post(t, Command{Action: "record_input_check", Task: combinedTask, ID: check2.ID, Digest: check1.Digest, Passed: boolPtr(true), Body: "wrong digest"}, 400)
	c.post(t, Command{Action: "record_input_check", Task: combinedTask, ID: check2.ID, Passed: boolPtr(false), Body: "   "}, 400)

	// Recording a failing check keeps combined task open.
	c.post(t, Command{Action: "record_input_check", Task: combinedTask, ID: check2.ID, Digest: check2.Digest, Passed: boolPtr(false), Body: "Расхождение 50 руб."}, 200)
	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if comb.State != "checks_due" || comb.InputChecks[0].Status != "failed" {
		t.Fatalf("failed check must keep task checks_due, got state=%s check=%+v", comb.State, comb.InputChecks[0])
	}

	// Unbound report runs and completes completely independently while combined task is checks_due.
	unboundReq := submit(unboundTask, "R1", "Независимый отчёт готов")
	c.post(t, Command{Action: "approve", ID: unboundReq}, 200)
	st = readRecheckState(t, h)
	unbound := findRecheckTask(t, st, unboundTask)
	if unbound.State != "evidence_complete" || len(unbound.InputChecks) != 0 || len(unbound.Parts[0].Inputs) != 0 {
		t.Fatalf("unbound report should complete unaffected: %+v", unbound)
	}
	if got := findRecheckTask(t, st, combinedTask).State; got != "checks_due" {
		t.Fatalf("combined task unexpectedly changed state: %s", got)
	}

	// Passing check2 completes the combined task while preserving history of check1.
	c.post(t, Command{Action: "record_input_check", Task: combinedTask, ID: check2.ID, Digest: check2.Digest, Passed: boolPtr(true), Body: "Суммы CSV v1 и Excel v2 совпадают"}, 200)
	st = readRecheckState(t, h)
	comb = findRecheckTask(t, st, combinedTask)
	if comb.State != "evidence_complete" {
		t.Fatalf("expected evidence_complete after check2 passed, got %s", comb.State)
	}
	if len(comb.InputChecks) != 2 || comb.InputChecks[0].Status != "passed" || comb.InputChecks[1].Status != "superseded_passed" {
		t.Fatalf("unexpected final input check history: %+v", comb.InputChecks)
	}

	// Verify append-only immutability on plan_input, input_check, input_check_outcome.
	ctx := context.Background()
	for _, stmt := range []string{
		"update plan_input set input_part='R2'",
		"delete from plan_input",
		"update input_check set part='R2'",
		"delete from input_check",
		"update input_check_outcome set passed=false",
		"delete from input_check_outcome",
	} {
		if _, err := app.db.Exec(ctx, stmt); err == nil {
			t.Fatalf("expected append-only rejection for %q", stmt)
		}
	}
}

func TestRecheckValidationAndBatchDecision(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	h := app.Handler(testHost)
	c := client{handler: h}
	c.read(t)

	group := c.post(t, Command{Action: "create", Title: "Группа", Group: true}, 200)
	task := c.post(t, Command{Action: "create", Title: "Пайплайн в одной задаче", Repo: "none"}, 200)

	// Invalid declared inputs are rejected cleanly.
	for _, tc := range []struct {
		name   string
		inputs []InputRef
	}{
		{"self dependency", []InputRef{{Task: task, Part: "R1"}}},
		{"group target", []InputRef{{Task: group, Part: "R1"}}},
		{"missing internal part", []InputRef{{Task: task, Part: "R4"}}},
		{"bad part format", []InputRef{{Task: task, Part: "R0"}}},
		{"duplicate", []InputRef{{Task: task, Part: "R2"}, {Task: task, Part: "R2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.post(t, Command{
				Action: "plan",
				Task:   task,
				Rows: []Criteria{
					{Text: "Проверка", Inputs: tc.inputs},
					{Text: "Вход CSV"},
				},
			}, 400)
		})
	}

	// Valid internal dependencies: R3 depends on R1 (CSV) and R2 (Excel).
	planRes := acceptedAction(t, postFeature(h, Command{
		Action: "plan",
		Task:   task,
		Rev:    c.Rev,
		Rows: []Criteria{
			{Text: "CSV"},
			{Text: "Excel"},
			{Text: "Сверка CSV+Excel", Inputs: []InputRef{{Task: task, Part: "R1"}, {Task: task, Part: "R2"}}},
		},
	}))
	c.read(t)
	c.post(t, Command{Action: "approve", ID: planRes.Request}, 200)

	submit := func(part, body string) int64 {
		t.Helper()
		res := acceptedAction(t, postFeature(h, Command{Action: "submit", Task: task, Part: part, Body: body, Rev: c.Rev}))
		c.read(t)
		return res.Request
	}
	r1v1 := submit("R1", "CSV v1")
	r2v1 := submit("R2", "Excel v1")
	c.post(t, Command{Action: "decide", Task: task, Decisions: []PartDecision{
		{ID: r1v1, Verdict: "approve"},
		{ID: r2v1, Verdict: "approve"},
	}}, 200)

	st := readRecheckState(t, h)
	tk := findRecheckTask(t, st, task)
	if len(tk.InputChecks) != 1 {
		t.Fatalf("expected 1 check after batch v1 approval, got %d", len(tk.InputChecks))
	}

	// Batch approving both R1 v2 and R2 v2 together opens ONE check (R1 v2, R2 v2), no intermediate pair.
	r1v2 := submit("R1", "CSV v2")
	r2v2 := submit("R2", "Excel v2")
	c.post(t, Command{Action: "decide", Task: task, Decisions: []PartDecision{
		{ID: r1v2, Verdict: "approve"},
		{ID: r2v2, Verdict: "approve"},
	}}, 200)

	st = readRecheckState(t, h)
	tk = findRecheckTask(t, st, task)
	if len(tk.InputChecks) != 2 {
		t.Fatalf("expected 2 total checks (no intermediate pair), got %d: %+v", len(tk.InputChecks), tk.InputChecks)
	}
	for _, inp := range tk.InputChecks[0].Inputs {
		if inp.Version != 2 {
			t.Fatalf("expected both inputs at v2 in batch check, got %+v", inp)
		}
	}
}

func TestShouldCutoffRecheck(t *testing.T) {
	baseCSV := inputSnapshot{
		TaskID:       "task-csv",
		Task:         "VRN-10",
		Part:         "R1",
		RequestID:    101,
		Version:      1,
		CriterionRev: 1,
		ArtifactRef:  "sha-csv-v1",
		ContractSHA:  "contract-csv-aaa",
	}
	baseExcel := inputSnapshot{
		TaskID:       "task-excel",
		Task:         "VRN-11",
		Part:         "R1",
		RequestID:    201,
		Version:      1,
		CriterionRev: 1,
		ArtifactRef:  "sha-excel-v1",
		ContractSHA:  "contract-excel-bbb",
	}

	t.Run("same contract_sha on updated upstream triggers early cutoff", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.Version = 2
		updatedExcel.ArtifactRef = "sha-excel-v2"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseCSV, baseExcel},
			[]inputSnapshot{baseCSV, updatedExcel},
		)
		if !cutoff {
			t.Fatalf("expected early cutoff=true when contract_sha is unchanged")
		}
		if !slices.Equal(unchanged, []string{"VRN-11:R1"}) {
			t.Fatalf("unchanged = %v, want [VRN-11:R1]", unchanged)
		}
	})

	t.Run("multiple updated upstreams all keep same contract_sha", func(t *testing.T) {
		updatedCSV := baseCSV
		updatedCSV.RequestID = 102
		updatedCSV.ArtifactRef = "sha-csv-v2"

		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.ArtifactRef = "sha-excel-v2"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseExcel, baseCSV},
			[]inputSnapshot{updatedCSV, updatedExcel},
		)
		if !cutoff {
			t.Fatalf("expected early cutoff=true when all changed upstreams keep contract_sha")
		}
		if !slices.Equal(unchanged, []string{"VRN-10:R1", "VRN-11:R1"}) {
			t.Fatalf("unchanged = %v, want [VRN-10:R1 VRN-11:R1]", unchanged)
		}
	})

	t.Run("changed contract_sha disables early cutoff", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.ArtifactRef = "sha-excel-v2"
		updatedExcel.ContractSHA = "contract-excel-ccc"

		cutoff, unchanged := ShouldCutoffRecheck(
			[]inputSnapshot{baseCSV, baseExcel},
			[]inputSnapshot{baseCSV, updatedExcel},
		)
		if cutoff || len(unchanged) != 0 {
			t.Fatalf("expected cutoff=false on changed contract_sha, got cutoff=%v unchanged=%v", cutoff, unchanged)
		}
	})

	t.Run("empty contract_sha preserves legacy recheck behavior", func(t *testing.T) {
		legacyPrev := baseExcel
		legacyPrev.ContractSHA = ""
		legacyCurr := baseExcel
		legacyCurr.RequestID = 202
		legacyCurr.ArtifactRef = "sha-excel-v2"
		legacyCurr.ContractSHA = ""

		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{legacyPrev}, []inputSnapshot{legacyCurr}); cutoff {
			t.Fatalf("expected cutoff=false when contract_sha is empty in both snapshots")
		}

		// Empty in prev, non-empty in curr -> must not cut off.
		currWithSHA := legacyCurr
		currWithSHA.ContractSHA = "contract-new"
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{legacyPrev}, []inputSnapshot{currWithSHA}); cutoff {
			t.Fatalf("expected cutoff=false when prev contract_sha is empty")
		}

		// Non-empty in prev, empty in curr -> must not cut off.
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseExcel}, []inputSnapshot{legacyCurr}); cutoff {
			t.Fatalf("expected cutoff=false when curr contract_sha is empty")
		}
	})

	assertCutoffConsidersCriteriaAndInputDigest(t, baseExcel, baseCSV)
}

func assertCutoffConsidersCriteriaAndInputDigest(t *testing.T, baseExcel inputSnapshot, baseCSV inputSnapshot) {
	t.Helper()
	t.Run("changed criterion_rev disables early cutoff even with same contract_sha", func(t *testing.T) {
		updatedExcel := baseExcel
		updatedExcel.RequestID = 202
		updatedExcel.CriterionRev = 2

		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseExcel}, []inputSnapshot{updatedExcel}); cutoff {
			t.Fatalf("expected cutoff=false when criterion_rev changed")
		}
	})

	t.Run("identical snapshots or mismatched input key sets return false", func(t *testing.T) {
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseCSV}, []inputSnapshot{baseCSV}); cutoff {
			t.Fatalf("expected cutoff=false when nothing changed")
		}
		if cutoff, _ := ShouldCutoffRecheck([]inputSnapshot{baseCSV}, []inputSnapshot{baseCSV, baseExcel}); cutoff {
			t.Fatalf("expected cutoff=false when input set cardinality changed")
		}
		if cutoff, _ := ShouldCutoffRecheck(nil, nil); cutoff {
			t.Fatalf("expected cutoff=false for empty snapshots")
		}
	})

	t.Run("inputSetDigest reflects contract_sha when present and stays stable when empty", func(t *testing.T) {
		a := baseExcel
		a.ContractSHA = ""
		b := baseExcel
		b.ContractSHA = "contract-v1"
		c := baseExcel
		c.ContractSHA = "contract-v2"

		if inputSetDigest([]inputSnapshot{a}) == inputSetDigest([]inputSnapshot{b}) {
			t.Fatalf("expected digest to differ when contract_sha is populated")
		}
		if inputSetDigest([]inputSnapshot{b}) == inputSetDigest([]inputSnapshot{c}) {
			t.Fatalf("expected digest to differ when contract_sha changes")
		}
	})
}
