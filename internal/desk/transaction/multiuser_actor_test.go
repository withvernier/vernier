package transaction_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
	"vernier/internal/security"
)

type actorStateHistory struct {
	ID           int64  `json:"id"`
	Key          string `json:"key"`
	Decision     string `json:"decision"`
	ActorID      string `json:"actor_id"`
	ActorName    string `json:"actor_name"`
	DiffComments []struct {
		Author    string `json:"author"`
		ActorID   string `json:"actor_id"`
		ActorName string `json:"actor_name"`
	} `json:"diff_comments"`
}

type actorStatePayload struct {
	Tasks []struct {
		ID      string              `json:"id"`
		History []actorStateHistory `json:"history"`
	} `json:"tasks"`
}

func seedProjectAdminActor(t *testing.T, f *projectFixture, project, actorID, displayName string) context.Context {
	t.Helper()
	q := dbgen.New(f.app.db)
	if _, err := q.IdentityUpsertActor(t.Context(), dbgen.IdentityUpsertActorParams{
		ID:          actorID,
		Kind:        "human",
		DisplayName: displayName,
		GitName:     displayName,
		GitEmail:    "alice@example.test",
	}); err != nil {
		t.Fatalf("upsert actor: %v", err)
	}
	if _, err := q.IdentityUpsertProjectMember(t.Context(), dbgen.IdentityUpsertProjectMemberParams{
		ProjectID: project,
		ActorID:   actorID,
		Role:      deskkit.ProjectRoleAdmin,
	}); err != nil {
		t.Fatalf("upsert project member: %v", err)
	}
	return deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role:        deskkit.RoleOperator,
		ID:          actorID,
		ActorID:     actorID,
		DisplayName: displayName,
		GitName:     displayName,
		GitEmail:    "alice@example.test",
		ProjectRole: deskkit.ProjectRoleAdmin,
	})
}

func execAsActor(t *testing.T, f *projectFixture, ctx context.Context, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = f.Rev
	res, err := f.app.change(ctx, cmd)
	if err != nil {
		t.Fatalf("action %s failed: %v", cmd.Action, err)
	}
	f.read(t)
	return res
}

func assertStateHistoryActor(t *testing.T, label string, raw []byte, taskID string, reqID int64, wantID, wantName string) actorStateHistory {
	t.Helper()
	var payload actorStatePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("%s decode: %v", label, err)
	}
	for _, tk := range payload.Tasks {
		if tk.ID != taskID {
			continue
		}
		for _, h := range tk.History {
			if h.ID == reqID {
				if h.ActorID != wantID || h.ActorName != wantName {
					t.Fatalf("%s history[%d]: got actor_id=%q actor_name=%q, want %q / %q", label, reqID, h.ActorID, h.ActorName, wantID, wantName)
				}
				return h
			}
		}
	}
	t.Fatalf("%s missing history entry %d for task %s", label, reqID, taskID)
	return actorStateHistory{}
}

func assertStateAndDetailActor(t *testing.T, f *projectFixture, taskID string, reqID int64, wantID, wantName string) actorStateHistory {
	t.Helper()
	var fullRaw, summaryRaw []byte
	if err := f.app.db.QueryRow(t.Context(), desktest.ReadDeskSQL(t, "state.sql")).Scan(&fullRaw); err != nil {
		t.Fatalf("query state.sql: %v", err)
	}
	if err := f.app.db.QueryRow(t.Context(), desktest.ReadDeskSQL(t, "state_summary.sql"), -1, false).Scan(&summaryRaw); err != nil {
		t.Fatalf("query state_summary.sql: %v", err)
	}
	hist := assertStateHistoryActor(t, "state.sql", fullRaw, taskID, reqID, wantID, wantName)
	assertStateHistoryActor(t, "state_summary.sql", summaryRaw, taskID, reqID, wantID, wantName)

	q := dbgen.New(f.app.db)
	taskDetail, err := q.MailGetTaskDetailJSON(t.Context(), dbgen.MailGetTaskDetailJSONParams{TaskID: taskID})
	if err != nil {
		t.Fatalf("MailGetTaskDetailJSON: %v", err)
	}
	var td struct {
		History []actorStateHistory `json:"history"`
	}
	if err := json.Unmarshal(taskDetail.Task, &td); err != nil {
		t.Fatalf("decode task detail: %v", err)
	}
	var found bool
	for _, h := range td.History {
		if h.ID == reqID {
			found = true
			if h.ActorID != wantID || h.ActorName != wantName {
				t.Fatalf("MailGetTaskDetailJSON history[%d]: got %q/%q want %q/%q", reqID, h.ActorID, h.ActorName, wantID, wantName)
			}
		}
	}
	if !found {
		t.Fatalf("MailGetTaskDetailJSON missing request %d", reqID)
	}

	revDetail, err := q.MailGetReviewDetailJSON(t.Context(), reqID)
	if err != nil {
		t.Fatalf("MailGetReviewDetailJSON: %v", err)
	}
	var rd actorStateHistory
	if err := json.Unmarshal(revDetail.Review, &rd); err != nil {
		t.Fatalf("decode review detail: %v", err)
	}
	if rd.ActorID != wantID || rd.ActorName != wantName {
		t.Fatalf("MailGetReviewDetailJSON[%d]: got %q/%q want %q/%q", reqID, rd.ActorID, rd.ActorName, wantID, wantName)
	}
	return hist
}

func TestMultiUserActorAttributionEndToEnd(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	const (
		aliceID   = "usr:alice"
		aliceName = "Alice Developer"
	)
	aliceCtx := seedProjectAdminActor(t, f, repo.Key, aliceID, aliceName)

	// 1. Alice creates task, submits plan, and approves plan.
	task := execAsActor(t, f, aliceCtx, Command{Action: "create", Repo: repo.Key, Title: "Multi-user workflow"}).Task
	var ownerID string
	if err := f.app.db.QueryRow(t.Context(), "select owner_id from task where id=$1", task).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if ownerID != aliceID {
		t.Fatalf("task.owner_id = %q, want %q", ownerID, aliceID)
	}

	planReq := execAsActor(t, f, aliceCtx, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Implement multi-user attribution", Paths: []string{"reports/"}}},
	}).Request
	var planRequestedBy, planReviewer string
	if err := f.app.db.QueryRow(t.Context(), "select requested_by, reviewer from review_request where id=$1", planReq).Scan(&planRequestedBy, &planReviewer); err != nil {
		t.Fatal(err)
	}
	if planRequestedBy != aliceID || (planReviewer != "local" && planReviewer != "*") {
		t.Fatalf("plan review_request: requested_by=%q reviewer=%q", planRequestedBy, planReviewer)
	}

	execAsActor(t, f, aliceCtx, Command{Action: "approve", ID: planReq})
	assertStateAndDetailActor(t, f, task, planReq, aliceID, aliceName)

	// 2. Start run, handoff offer/accept, taint + endorse (spoofed EndorsedBy must be ignored!).
	head := f.git("rev-parse", "HEAD")
	run1 := execAsActor(t, f, aliceCtx, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "worker-a",
	}).Run
	offer := execAsActor(t, f, aliceCtx, Command{
		Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "worker-a", Recipient: "worker-b",
		Root: repo.Path, Branch: "feat/one", SHA: head,
	})
	run2 := execAsActor(t, f, aliceCtx, Command{
		Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Run: run1, Part: "R1",
		Holder: "worker-b", Accept: true, Root: repo.Path, Branch: "feat/one", SHA: head,
	}).Run

	execAsActor(t, f, aliceCtx, Command{
		Action: "taint_run", Task: task, Run: run2,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:ext.eml",
	})
	execAsActor(t, f, aliceCtx, Command{
		Action: "endorse_run", Task: task, Run: run2, Endorsed: true, EndorsedBy: "mallory-spoof",
	})
	var endorsedBy string
	if err := f.app.db.QueryRow(t.Context(), "select taint_endorsed_by from work_run where id=$1", run2).Scan(&endorsedBy); err != nil {
		t.Fatal(err)
	}
	if endorsedBy != aliceID {
		t.Fatalf("taint_endorsed_by = %q, want authenticated %q (must ignore client EndorsedBy)", endorsedBy, aliceID)
	}

	// 3. Question answer & critical decision attribute usr:alice.
	verifyAliceQuestionAndCritical(t, f, aliceCtx, task, aliceID)

	// 4. Submit result, return with diff comment (author defaults to displayName), re-submit, decide_parts approve.
	verifyAliceSubmitReturnAndRecheck(t, f, aliceCtx, task, run2, aliceID, aliceName)
}

func verifyAliceQuestionAndCritical(t *testing.T, f *projectFixture, aliceCtx context.Context, task, aliceID string) {
	t.Helper()
	qRes := execAsActor(t, f, aliceCtx, Command{
		Action: "ask", Task: task, Title: "Format", Body: "Pick one", Options: []string{"JSON", "YAML"},
	})
	execAsActor(t, f, aliceCtx, Command{
		Action: "answer", ID: qRes.Letter, Answer: "JSON", Sender: transaction.AutonomyActorCoordinator,
	})
	var answeredBy string
	if err := f.app.db.QueryRow(t.Context(), "select answered_by from question where letter_id=$1", qRes.Letter).Scan(&answeredBy); err != nil {
		t.Fatal(err)
	}
	if answeredBy != aliceID {
		t.Fatalf("question.answered_by = %q, want %q", answeredBy, aliceID)
	}

	crit := execAsActor(t, f, aliceCtx, Command{
		Action: "critical", Task: task, Plan: 1, Part: "R1", Change: "Schema tweak", Body: "Need L3 approval",
	})
	digest := criticalSnapshot(t, &f.client, task, "R1", "pending", crit.Letter).Critical.PageSHA256
	execAsActor(t, f, aliceCtx, Command{
		Action: "decide_critical", Task: task, Plan: 1, Part: "R1", ID: crit.Letter,
		Verdict: "approve", ConfirmL3: true, PageSHA256: digest, Body: "Approved by Alice",
	})
	var critActor string
	if err := f.app.db.QueryRow(t.Context(), "select actor_id from critical_decision where letter_id=$1", crit.Letter).Scan(&critActor); err != nil {
		t.Fatal(err)
	}
	if critActor != aliceID {
		t.Fatalf("critical_decision.actor_id = %q, want %q", critActor, aliceID)
	}
}

func verifyAliceSubmitReturnAndRecheck(t *testing.T, f *projectFixture, aliceCtx context.Context, task string, runID int64, aliceID, aliceName string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	outFile := filepath.Join(repo.Path, "reports", "alice.txt")
	if err := os.MkdirAll(filepath.Dir(outFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outFile, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "reports/alice.txt")
	f.git("commit", "-m", "feat: alice v1")
	sha1 := f.git("rev-parse", "HEAD")

	sub1 := execAsActor(t, f, aliceCtx, Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Root: repo.Path, Branch: "feat/one", SHA: sha1, Holder: "worker-b", Body: "First submit",
	}).Request
	var subRequestedBy string
	if err := f.app.db.QueryRow(t.Context(), "select requested_by from review_request where id=$1", sub1).Scan(&subRequestedBy); err != nil {
		t.Fatal(err)
	}
	if subRequestedBy != aliceID {
		t.Fatalf("submit review_request.requested_by = %q, want %q", subRequestedBy, aliceID)
	}

	execAsActor(t, f, aliceCtx, Command{
		Action: "return", ID: sub1, Body: "Add v2",
		DiffComments: []DiffCommentInput{{FilePath: "reports/alice.txt", LineNumber: 1, Body: "Bump content"}},
	})
	retHist := assertStateAndDetailActor(t, f, task, sub1, aliceID, aliceName)
	if len(retHist.DiffComments) != 1 || retHist.DiffComments[0].Author != aliceName || retHist.DiffComments[0].ActorName != aliceName {
		t.Fatalf("unexpected diff_comments in state: %+v", retHist.DiffComments)
	}

	// Re-start on a fresh branch from main, commit v2, submit, and approve via decide_parts (Exercises DecisionsCountEligibleParts).
	f.git("switch", "-c", "feat/two", "main")
	mainHead := f.git("rev-parse", "HEAD")
	run3 := execAsActor(t, f, aliceCtx, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/two", SHA: mainHead, Holder: "worker-b",
	}).Run
	if err := os.MkdirAll(filepath.Dir(outFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outFile, []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "reports/alice.txt")
	f.git("commit", "-m", "feat: alice v2")
	sha2 := f.git("rev-parse", "HEAD")
	sub2 := execAsActor(t, f, aliceCtx, Command{
		Action: "submit", Task: task, Part: "R1", Run: run3, Root: repo.Path, Branch: "feat/two", SHA: sha2, Holder: "worker-b", Body: "Second submit",
	}).Request
	execAsActor(t, f, aliceCtx, Command{
		Action:    "decide",
		Task:      task,
		Decisions: []PartDecision{{ID: sub2, Verdict: "approve"}},
	})
	assertStateAndDetailActor(t, f, task, sub2, aliceID, aliceName)

	// Downstream task with input dependency -> record_input_check attributes usr:alice.
	downstream := execAsActor(t, f, aliceCtx, Command{Action: "create", Repo: "none", Title: "Downstream recheck"}).Task
	dsPlan := execAsActor(t, f, aliceCtx, Command{
		Action: "plan",
		Task:   downstream,
		Rows:   []Criteria{{Text: "Verify upstream", Inputs: []InputRef{{Task: task, Part: "R1"}}}},
	}).Request
	execAsActor(t, f, aliceCtx, Command{Action: "approve", ID: dsPlan})
	rs := readRecheckState(t, f.handler)
	dsTask := findRecheckTask(t, rs, downstream)
	if len(dsTask.InputChecks) == 0 {
		t.Fatal("expected opened input_check for downstream task")
	}
	checkID := dsTask.InputChecks[0].ID
	execAsActor(t, f, aliceCtx, Command{
		Action: "record_input_check", Task: downstream, ID: checkID, Passed: boolPtr(true), Body: "Verified by Alice",
	})
	var recheckActor string
	if err := f.app.db.QueryRow(t.Context(), "select actor_id from input_check_outcome where check_id=$1 order by id desc limit 1", checkID).Scan(&recheckActor); err != nil {
		t.Fatal(err)
	}
	if recheckActor != aliceID {
		t.Fatalf("input_check_outcome.actor_id = %q, want %q", recheckActor, aliceID)
	}
}
