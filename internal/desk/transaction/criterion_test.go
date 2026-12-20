package transaction_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type letterCriterionView struct {
	Part           string `json:"part"`
	Plan           int    `json:"plan"`
	PlanRequest    int64  `json:"plan_request"`
	Version        int    `json:"version"`
	CurrentVersion int    `json:"current_version"`
	CurrentPlan    int    `json:"current_plan"`
	Status         string `json:"status"`
}

type criterionLetter struct {
	ID        int64                `json:"id"`
	Parent    *int64               `json:"parent"`
	Task      string               `json:"task"`
	Private   bool                 `json:"private"`
	Answer    string               `json:"answer"`
	Criterion *letterCriterionView `json:"criterion"`
}

func readCriterionLetters(t *testing.T, h http.Handler) map[int64]criterionLetter {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var view struct {
		Data struct {
			Letters []criterionLetter `json:"letters"`
		} `json:"data"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	byID := make(map[int64]criterionLetter, len(view.Data.Letters))
	for _, l := range view.Data.Letters {
		byID[l.ID] = l
	}
	return byID
}

func TestLetterCriterionLifecycle(t *testing.T) {
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Export formats"}, 200)

	// Binding before any plan exists must fail with 400.
	c.post(t, Command{Action: "ask", Task: task, Part: "R1", Title: "Early", Body: "No plan yet", Options: []string{"A", "B"}}, 400)
	c.post(t, Command{Action: "receive", Task: task, Part: "R1", Title: "Early", Body: "No plan yet"}, 400)
	c.post(t, Command{Action: "receive", Part: "R1", Title: "No task", Body: "Missing task"}, 400)

	// Plan v1: R1 = CSV, R2 = Excel v1.
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV UTF-8"}, {Text: "Excel rounding 2 decimals"}}}, 200)
	plan1Req := c.Tasks[0].Request
	c.post(t, Command{Action: "approve", ID: plan1Req}, 200)

	// Nonexistent part must fail with 400.
	c.post(t, Command{Action: "ask", Task: task, Part: "R3", Title: "Bad part", Body: "Missing", Options: []string{"A", "B"}}, 400)

	// Legacy / unbound letter and reply stay without criterion binding.
	legacyRoot := criticalAccept(t, &c, Command{Action: "receive", Task: task, Title: "Legacy", Body: "General question"}).Letter
	c.post(t, Command{Action: "receive", ID: legacyRoot, Part: "R1", Title: "Re: Legacy", Body: "Cannot attach part on reply"}, 400)
	legacyReply := criticalAccept(t, &c, Command{Action: "receive", ID: legacyRoot, Title: "Re: Legacy", Body: "General answer"}).Letter

	// Question on R1 (CSV), answered, plus multi-level replies.
	csvAsk := criticalAccept(t, &c, Command{Action: "ask", Task: task, Part: "R1", Title: "CSV delimiter", Body: "Comma or semicolon?", Options: []string{"Comma", "Semicolon"}}).Letter
	c.post(t, Command{Action: "answer", ID: csvAsk, Answer: "Comma"}, 200)
	csvReply1 := criticalAccept(t, &c, Command{Action: "receive", ID: csvAsk, Title: "Re: CSV delimiter", Body: "Use comma for RFC 4180"}).Letter
	csvReply2 := criticalAccept(t, &c, Command{Action: "receive", ID: csvReply1, Title: "Re: CSV delimiter", Body: "Confirmed"}).Letter

	// Thread on R2 (Excel), plus multi-level replies and conflicting-part rejection.
	excelRoot := criticalAccept(t, &c, Command{Action: "receive", Task: task, Part: "R2", Title: "Excel rounding", Body: "Half up or banker?"}).Letter
	c.post(t, Command{Action: "receive", ID: excelRoot, Part: "R1", Title: "Re: Excel", Body: "Wrong part"}, 400)
	excelReply1 := criticalAccept(t, &c, Command{Action: "receive", ID: excelRoot, Part: "R2", Title: "Re: Excel rounding", Body: "Half up to 2 decimals"}).Letter
	excelReply2 := criticalAccept(t, &c, Command{Action: "receive", ID: excelReply1, Title: "Re: Excel rounding", Body: "Understood"}).Letter

	// Verify append-only immutability at DB level.
	if _, err := app.db.Exec(t.Context(), "update letter_criterion set criterion_rev = 99 where letter_id = $1", excelReply1); err == nil {
		t.Fatal("letter_criterion allowed UPDATE")
	}
	if _, err := app.db.Exec(t.Context(), "delete from letter_criterion where letter_id = $1", excelReply1); err == nil {
		t.Fatal("letter_criterion allowed DELETE")
	}

	assertBinding := func(byID map[int64]criterionLetter, id int64, want *letterCriterionView) {
		t.Helper()
		l, ok := byID[id]
		if !ok {
			t.Fatalf("missing letter %d", id)
		}
		if want == nil {
			if l.Criterion != nil {
				t.Fatalf("letter %d: got criterion %+v, want nil", id, l.Criterion)
			}
			return
		}
		if l.Criterion == nil || *l.Criterion != *want {
			t.Fatalf("letter %d: got criterion %+v, want %+v", id, l.Criterion, want)
		}
	}

	// Before plan v2: both R1 and R2 are current.
	letters := readCriterionLetters(t, c.handler)
	assertBinding(letters, legacyRoot, nil)
	assertBinding(letters, legacyReply, nil)
	wantCSVv1 := &letterCriterionView{Part: "R1", Plan: 1, PlanRequest: plan1Req, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"}
	wantExcelv1 := &letterCriterionView{Part: "R2", Plan: 1, PlanRequest: plan1Req, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"}
	for _, id := range []int64{csvAsk, csvReply1, csvReply2} {
		assertBinding(letters, id, wantCSVv1)
	}
	for _, id := range []int64{excelRoot, excelReply1, excelReply2} {
		assertBinding(letters, id, wantExcelv1)
	}

	// Plan v2 changes ONLY R2 (Excel); R1 (CSV) stays identical.
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV UTF-8"}, {Text: "Excel rounding 4 decimals"}}}, 200)
	plan2Req := c.Tasks[0].Request
	c.post(t, Command{Action: "approve", ID: plan2Req}, 200)

	// Late reply on old Excel v1 thread must still inherit v1 and show as changed.
	excelLateReply := criticalAccept(t, &c, Command{Action: "receive", ID: excelReply2, Title: "Re: Excel rounding", Body: "Follow-up on old thread"}).Letter
	// New question on Excel under plan v2 must bind to v2 and be current.
	excelV2Ask := criticalAccept(t, &c, Command{Action: "ask", Task: task, Part: "R2", Title: "Excel v2 precision", Body: "Confirm 4 decimals", Options: []string{"Yes", "No"}}).Letter

	letters = readCriterionLetters(t, c.handler)
	assertBinding(letters, legacyRoot, nil)
	assertBinding(letters, legacyReply, nil)

	wantCSVAfterV2 := &letterCriterionView{Part: "R1", Plan: 1, PlanRequest: plan1Req, Version: 1, CurrentVersion: 1, CurrentPlan: 2, Status: "current"}
	wantExcelAfterV2 := &letterCriterionView{Part: "R2", Plan: 1, PlanRequest: plan1Req, Version: 1, CurrentVersion: 2, CurrentPlan: 2, Status: "changed"}
	wantExcelV2New := &letterCriterionView{Part: "R2", Plan: 2, PlanRequest: plan2Req, Version: 2, CurrentVersion: 2, CurrentPlan: 2, Status: "current"}

	for _, id := range []int64{csvAsk, csvReply1, csvReply2} {
		assertBinding(letters, id, wantCSVAfterV2)
	}
	for _, id := range []int64{excelRoot, excelReply1, excelReply2, excelLateReply} {
		assertBinding(letters, id, wantExcelAfterV2)
	}
	assertBinding(letters, excelV2Ask, wantExcelV2New)
}

func TestLetterCriterionPrivacyEMLAndNoAutoApprove(t *testing.T) {
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Private discussion"}, 200)
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV export"}, {Text: "Excel export"}}}, 200)
	plan1Req := c.Tasks[0].Request

	// Plan is NOT approved yet (plan_review). Post a private message bound to R2 and reply to it.
	privRoot := criticalAccept(t, &c, Command{Action: "receive", Task: task, Part: "R2", Private: true, Title: "Private Excel", Body: "Internal notes"}).Letter
	privReply := criticalAccept(t, &c, Command{Action: "receive", ID: privRoot, Private: false, Title: "Re: Private Excel", Body: "Looks good, approve"}).Letter

	// Replies must never auto-approve the plan or requirements.
	var decisions int
	if err := app.db.QueryRow(t.Context(), "select count(*) from decision").Scan(&decisions); err != nil {
		t.Fatal(err)
	}
	if c.Tasks[0].State != "plan_review" || decisions != 0 {
		t.Fatalf("reply altered plan approval state: %+v decisions=%d", c.Tasks[0], decisions)
	}

	letters := readCriterionLetters(t, c.handler)
	if !letters[privRoot].Private || !letters[privReply].Private {
		t.Fatalf("privacy lost on reply: root=%+v reply=%+v", letters[privRoot], letters[privReply])
	}
	want := letterCriterionView{Part: "R2", Plan: 1, PlanRequest: plan1Req, Version: 1, CurrentVersion: 1, CurrentPlan: 1, Status: "current"}
	if letters[privReply].Criterion == nil || *letters[privReply].Criterion != want {
		t.Fatalf("private reply criterion: got %+v, want %+v", letters[privReply].Criterion, want)
	}

	// Verify ADR-0013 quarantine for .eml import and external replies in an already-linked thread:
	// root .eml stays pending with suggested_task_id until operator links it; a later external reply
	// preserves parent/privacy without auto-activating message_task or letter_criterion.
	dir := t.TempDir()
	rootEML := emlFixture("bound-root", "", "Question about VRN-101")
	if err := os.WriteFile(filepath.Join(dir, "01.eml"), []byte(rootEML), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := app.ImportMail(t.Context(), dir); n != 1 || err != nil {
		t.Fatalf("import root: %d %v", n, err)
	}
	var maildirRootID int64
	if err := app.db.QueryRow(t.Context(), "select id from message where account=$1 and external_id=$2", mailAccount, "<bound-root@mail.test>").Scan(&maildirRootID); err != nil {
		t.Fatal(err)
	}
	// Operator explicitly links root EML to task, then attaches criterion.
	c.read(t)
	c.post(t, Command{Action: "link", ID: maildirRootID, Task: task}, 200)
	if _, err := app.db.Exec(t.Context(),
		"insert into letter_criterion(letter_id,task_id,plan_rev,part,code,criterion_rev,plan_request_id) values($1,$2,1,'R2','R2',1,$3)",
		maildirRootID, task, plan1Req); err != nil {
		t.Fatal(err)
	}
	replyEML := emlFixture("bound-reply", "In-Reply-To: <bound-root@mail.test>\r\n", "Reply via email")
	if err := os.WriteFile(filepath.Join(dir, "02.eml"), []byte(replyEML), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := app.ImportMail(t.Context(), dir); n != 1 || err != nil {
		t.Fatalf("import reply: %d %v", n, err)
	}
	var maildirReplyID int64
	if err := app.db.QueryRow(t.Context(), "select id from message where account=$1 and external_id=$2", mailAccount, "<bound-reply@mail.test>").Scan(&maildirReplyID); err != nil {
		t.Fatal(err)
	}
	letters = readCriterionLetters(t, c.handler)
	if !letters[maildirReplyID].Private || letters[maildirReplyID].Task != "" || letters[maildirReplyID].Criterion != nil {
		t.Fatalf("external untrusted .eml reply must stay quarantined (private, unlinked, no auto-criterion): %+v", letters[maildirReplyID])
	}
}
