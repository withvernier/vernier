package transaction_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/transaction"
)

const attentionOtherProject = "8e81b6e9-3a68-4038-9638-3df7522031c8"

func attentionProjectID(t *testing.T, f *projectFixture) string {
	t.Helper()
	p, err := dbgen.New(f.app.db).GetProjectIdentity(t.Context(), f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	return p.ProjectID
}

func attentionOperator(ctx context.Context) context.Context {
	return deskkit.WithPrincipal(ctx, deskkit.Principal{
		Role: deskkit.RoleOperator, ID: "user:attention-author",
		ActorID: "attention-author", ProjectRole: deskkit.ProjectRoleMember,
	})
}

func attentionLetter(task string) Command {
	return Command{Action: "receive", Task: task, Title: "Thread update", Body: "Please review the new acceptance detail."}
}

func receiveAttentionLetter(t *testing.T, f *projectFixture, ctx context.Context, c Command, account string) int64 {
	t.Helper()
	var id int64
	if err := pgx.BeginFunc(ctx, f.app.db, func(tx pgx.Tx) error {
		var err error
		_, id, err = f.app.transactions().NewWork(ctx, tx).ReceiveID(c, account, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTaskAttentionReceiveAndReplay(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "Attention task"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Check the output"}}}, 200)
	project := attentionProjectID(t, f)
	q := dbgen.New(f.app.db)
	ctx := transaction.WithInteractiveTaskMessage(attentionOperator(t.Context()), project, "session-ref")
	c := attentionLetter(task)
	c.Rev = f.Rev
	c.Part = "R1"
	c.Sender = "Chief"
	var applyCount int
	send := func() (transaction.Result, error) {
		return commands.ExecuteIdempotent(ctx, f.app.base().Commands(), "attention-author", "action",
			"task-attention-command", c, func() (transaction.Result, bool, error) {
				applyCount++
				res, err := f.app.change(ctx, c)
				return res, err == nil, err
			})
	}
	first, err := send()
	if err != nil {
		t.Fatal(err)
	}
	replay, err := send()
	if err != nil || replay.Letter != first.Letter || applyCount != 1 {
		t.Fatalf("replay = %+v, error = %v, apply count = %d", replay, err, applyCount)
	}
	reply := attentionLetter("")
	reply.ID = first.Letter
	replyID := receiveAttentionLetter(t, f, ctx, reply, "local")

	list := dbgen.ListTaskAttentionParams{ProjectID: project, TaskID: task}
	rows, err := q.ListTaskAttention(ctx, list)
	if err != nil || len(rows) != 2 || rows[0].SourceLetterID != first.Letter || rows[1].SourceLetterID != replyID {
		t.Fatalf("attention rows = %+v, error = %v", rows, err)
	}
	for _, row := range rows {
		if row.Status != "pending" || row.SourceActorID != "attention-author" ||
			row.SourceAuthorship != "human_direct" || row.SourceRole != "member" ||
			row.SourceCredentialRef == nil || *row.SourceCredentialRef != "session-ref" ||
			row.PlanRev == nil || *row.PlanRev != 1 || row.PartKey == nil || *row.PartKey != "R1" ||
			row.CriterionRev == nil || *row.CriterionRev != 1 {
			t.Fatalf("unexpected source snapshot: %+v", row)
		}
	}
	stored, err := q.EnqueueTaskAttention(ctx, dbgen.EnqueueTaskAttentionParams{
		ProjectID: project, TaskID: task, SourceLetterID: first.Letter, SourceActorID: "another-author", SourceRole: "admin",
	})
	if err != nil || stored.ID != rows[0].ID || stored.SourceActorID != rows[0].SourceActorID || stored.SourceRole != rows[0].SourceRole {
		t.Fatalf("duplicate enqueue changed original snapshot: %+v, %v", stored, err)
	}
	list.ProjectID = attentionOtherProject
	if rows, err := q.ListTaskAttention(ctx, list); err != nil || len(rows) != 0 {
		t.Fatalf("cross-project list = %+v, %v", rows, err)
	}
	_, err = q.EnqueueTaskAttention(ctx, dbgen.EnqueueTaskAttentionParams{
		ProjectID: attentionOtherProject, TaskID: task, SourceLetterID: first.Letter, SourceActorID: "another-author", SourceRole: "admin",
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-project enqueue error = %v", err)
	}
}

func TestTaskAttentionExcludesIneligibleLetters(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "Work thread"}, 200)
	group := f.post(t, Command{Action: "create", Title: "Group", Group: true}, 200)
	project := attentionProjectID(t, f)
	op := attentionOperator(t.Context())
	human := transaction.WithInteractiveTaskMessage(op, project, "")
	agent := deskkit.WithPrincipal(human, deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:worker"})
	chief := deskkit.WithPrincipal(human, deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:chief"})
	pat := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role: deskkit.RoleOperator, ID: "pat:attention-author",
		ActorID: "attention-author", ProjectRole: deskkit.ProjectRoleMember,
	})
	viewer := deskkit.WithPrincipal(human, deskkit.Principal{
		Role: deskkit.RoleOperator, ID: "user:viewer", ActorID: "viewer", ProjectRole: deskkit.ProjectRoleViewer,
	})
	base := attentionLetter(task)
	private := base
	private.Private = true
	privateID := receiveAttentionLetter(t, f, op, private, "local")
	privateReply := attentionLetter("")
	privateReply.ID = privateID
	autoLink := attentionLetter("")
	var taskNumber int
	if err := f.app.db.QueryRow(t.Context(), "SELECT number FROM item WHERE task_id = $1", task).Scan(&taskNumber); err != nil {
		t.Fatal(err)
	}
	autoLink.Title = fmt.Sprintf("Update for VRN-%d", taskNumber)
	legacy := base
	legacy.Sender = "human_direct"
	for _, tc := range []struct {
		name, account, want string
		ctx                 context.Context
		command             Command
	}{
		{"unmarked session", "local", "legacy_unknown", op, legacy},
		{"personal token", "local", "legacy_unknown", pat, base},
		{"viewer", "local", "legacy_unknown", viewer, base},
		{"delegated session", "local", "delegated_auto", transaction.WithDelegatedTaskMessage(human), base},
		{"agent progress", "local", "agent", agent, base},
		{"chief", "local", "agent", chief, base},
		{"system", "system", "system", human, base},
		{"external", "maildir", "external", human, base},
		{"private", "local", "human_direct", human, private},
		{"inherited privacy", "local", "human_direct", human, privateReply},
		{"group thread", "local", "human_direct", human, attentionLetter(group)},
		{"auto link", "local", "human_direct", human, autoLink},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := receiveAttentionLetter(t, f, tc.ctx, tc.command, tc.account)
			got, err := dbgen.New(f.app.db).GetMessageAuthorship(t.Context(), id)
			if err != nil || got != tc.want {
				t.Fatalf("authorship = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	testAttentionExternalProvenance(t, f, human, base)
	var queued int
	if err := f.app.db.QueryRow(t.Context(), "SELECT count(*) FROM task_attention").Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("ineligible letters queued = %d, %v", queued, err)
	}
}

func testAttentionExternalProvenance(t *testing.T, f *projectFixture, ctx context.Context, c Command) {
	t.Helper()
	c.Sender = "attention-author"
	prov := transaction.ProvenanceInput{
		Channel: "jira", SenderKind: "human", AuthorPrincipalID: "attention-author",
		Integrity: "trusted", Confidentiality: "public",
	}
	var id int64
	if err := pgx.BeginFunc(ctx, f.app.db, func(tx pgx.Tx) error {
		var err error
		_, id, _, err = f.app.transactions().NewWork(ctx, tx).ReceiveWithProvenance(c, "jira", "", prov, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := dbgen.New(f.app.db).GetMessageAuthorship(ctx, id); err != nil || got != "external" {
		t.Fatalf("external import authorship = %q, %v", got, err)
	}
}

func TestTaskAttentionRollback(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "Atomic receive"}, 200)
	q := dbgen.New(f.app.db)
	ctx := transaction.WithInteractiveTaskMessage(attentionOperator(t.Context()), attentionProjectID(t, f), "")
	c := attentionLetter(task)
	c.Rev = f.Rev
	_, err := f.app.db.Exec(ctx, "ALTER TABLE task_attention ADD CHECK (false)")
	if err != nil {
		t.Fatal(err)
	}
	postCommit := false
	res, err := f.app.base().Change(ctx, f.app.transactions(), c, harness.ChangeOptions{
		PublishEvent: true,
		AfterTx:      func(context.Context, *transaction.Result) { postCommit = true },
	})
	if err == nil || !strings.Contains(err.Error(), "enqueue task attention") || res.Letter == 0 || postCommit {
		t.Fatalf("failed receive = %+v, error = %v, post-commit = %t", res, err, postCommit)
	}
	var partial bool
	err = f.app.db.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM message WHERE id = $1)
    OR EXISTS (SELECT FROM letter WHERE id = $1)
    OR EXISTS (SELECT FROM message_task WHERE message_id = $1)
    OR EXISTS (SELECT FROM message_provenance WHERE message_id = $1)
    OR EXISTS (SELECT FROM task_attention WHERE source_letter_id = $1)
`, res.Letter).Scan(&partial)
	if err != nil || partial {
		t.Fatalf("partial receive persisted = %t, %v", partial, err)
	}
	if rev, err := q.GetDeskRev(ctx); err != nil || rev != f.Rev {
		t.Fatalf("desk revision after rollback = %d, %v; want %d", rev, err, f.Rev)
	}
	wrongProject := transaction.WithInteractiveTaskMessage(attentionOperator(t.Context()), attentionOtherProject, "")
	if _, err := f.app.change(wrongProject, c); err == nil || !strings.Contains(err.Error(), "не совпадает") {
		t.Fatalf("wrong-project receive error = %v", err)
	}
}

func TestTaskAttentionClaimLease(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "Lease queue"}, 200)
	db := f.app.db
	ctx := t.Context()
	project := attentionProjectID(t, f)
	human := transaction.WithInteractiveTaskMessage(attentionOperator(ctx), project, "")
	firstLetter := receiveAttentionLetter(t, f, human, attentionLetter(task), "local")
	secondLetter := receiveAttentionLetter(t, f, human, attentionLetter(task), "local")
	q := dbgen.New(db)
	claim := dbgen.ClaimTaskAttentionParams{ProjectID: project, LeaseSeconds: 30}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	first, err := dbgen.New(tx).ClaimTaskAttention(ctx, claim)
	if err != nil || first.SourceLetterID != firstLetter || first.AttemptCount != 1 || first.ClaimToken == nil {
		t.Fatalf("first claim = %+v, %v", first, err)
	}
	// The first row is locked by tx. A concurrent claimant takes the next row.
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	second, err := q.ClaimTaskAttention(short, claim)
	if err != nil || second.SourceLetterID != secondLetter || second.ClaimToken == nil {
		t.Fatalf("concurrent claim = %+v, %v", second, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	checkAttentionLeaseRecovery(t, f, claim, first, second)
}

func checkAttentionLeaseRecovery(t *testing.T, f *projectFixture, claim dbgen.ClaimTaskAttentionParams, first, second dbgen.TaskAttention) {
	t.Helper()
	ctx := t.Context()
	db := f.app.db
	q := dbgen.New(db)
	step := dbgen.UpdateTaskAttentionStatusParams{
		ProjectID: claim.ProjectID, ID: first.ID, ClaimToken: *first.ClaimToken,
		ExpectedStatus: "claimed", NextStatus: "routing",
	}
	if _, err := q.UpdateTaskAttentionStatus(ctx, step); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE task_attention SET claim_until = clock_timestamp() - interval '1 second' WHERE id = $1", first.ID); err != nil {
		t.Fatal(err)
	}
	step.ExpectedStatus, step.NextStatus = "routing", "escalated"
	if _, err := q.UpdateTaskAttentionStatus(ctx, step); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expired routing lease wrote outcome: %v", err)
	}
	if n, err := q.ReleaseExpiredTaskAttentionClaims(ctx, attentionOtherProject); err != nil || n != 0 {
		t.Fatalf("cross-project release = %d, %v", n, err)
	}
	if n, err := q.ReleaseExpiredTaskAttentionClaims(ctx, claim.ProjectID); err != nil || n != 1 {
		t.Fatalf("released %d claims, error = %v", n, err)
	}
	retry, err := q.ClaimTaskAttention(ctx, claim)
	if err != nil || retry.ID != first.ID || retry.AttemptCount != 2 ||
		retry.ClaimToken == nil || *retry.ClaimToken == *first.ClaimToken {
		t.Fatalf("renewed claim = %+v, %v", retry, err)
	}
	step.ExpectedStatus, step.NextStatus = "claimed", "routing"
	if _, err := q.UpdateTaskAttentionStatus(ctx, step); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale claim token wrote status: %v", err)
	}
	step.ClaimToken = *retry.ClaimToken
	if _, err := q.UpdateTaskAttentionStatus(ctx, step); err != nil {
		t.Fatal(err)
	}
	kind, ref := "escalation", "desk:action-card/1"
	step.ExpectedStatus, step.NextStatus = "routing", "escalated"
	step.OutcomeKind, step.OutcomeRef = &kind, &ref
	closed, err := q.UpdateTaskAttentionStatus(ctx, step)
	if err != nil || closed.Status != "escalated" || closed.CompletedAt == nil ||
		closed.ClaimToken != nil || closed.ClaimUntil != nil || closed.OutcomeRef == nil || *closed.OutcomeRef != ref {
		t.Fatalf("completed attention = %+v, %v", closed, err)
	}
	later := time.Now().Add(time.Hour)
	step.ID, step.ClaimToken = second.ID, *second.ClaimToken
	step.ExpectedStatus, step.NextStatus = "claimed", "deferred"
	step.OutcomeKind, step.OutcomeRef, step.NextAvailableAt = nil, nil, &later
	if _, err := q.UpdateTaskAttentionStatus(ctx, step); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimTaskAttention(ctx, claim); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("completed or deferred row was claimable: %v", err)
	}
}

func TestApplySubmitBlockedByPendingWorkerAttention(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Submit attention gate"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{
			{Text: "Part R1", Paths: []string{"reports/"}},
			{Text: "Part R2", Paths: []string{"docs/"}},
		},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	run1 := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head,
	}).Run
	wt2 := filepath.Join(t.TempDir(), "wt-r2")
	f.git("worktree", "add", "-b", "feat/two", wt2, "HEAD")
	if resolved, err := filepath.EvalSymlinks(wt2); err == nil {
		wt2 = resolved
	}
	run2 := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R2", Root: wt2, Branch: "feat/two", SHA: head,
	}).Run

	reportPath := filepath.Join(repo.Path, "reports", "out.txt")
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reportPath, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "reports/out.txt")
	f.git("commit", "-m", "test: submit gate report")
	commitSHA := f.git("rev-parse", "HEAD")

	project := attentionProjectID(t, f)
	human := transaction.WithInteractiveTaskMessage(attentionOperator(t.Context()), project, "")
	letterRun1 := receiveAttentionLetter(t, f, human, attentionLetter(task), "local")
	letterRun2 := receiveAttentionLetter(t, f, human, attentionLetter(task), "local")
	letterPriv := receiveAttentionLetter(t, f, human, attentionLetter(task), "local")

	var attRun1 int64
	if err := f.app.db.QueryRow(t.Context(), `
UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $1, attempt_count = 1
WHERE source_letter_id = $2 RETURNING id`, run1, letterRun1).Scan(&attRun1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(), `
UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $1, attempt_count = 1
WHERE source_letter_id = $2`, run2, letterRun2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(), `
UPDATE task_attention SET status = 'waiting_worker', assigned_run_id = $1, attempt_count = 1
WHERE source_letter_id = $2`, run1, letterPriv); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(), `UPDATE letter SET private = true WHERE id = $1`, letterPriv); err != nil {
		t.Fatal(err)
	}
	f.read(t)

	submitCmd := Command{
		Rev: f.Rev, Action: "submit", Task: task, Part: "R1", Run: run1,
		Root: repo.Path, Branch: "feat/one", SHA: commitSHA, Body: "Ready",
	}
	rec := postFeature(f.handler, submitCmd)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("submit with waiting_worker = HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Fatalf("expected application/problem+json, got %q", ct)
	}
	var refusal transaction.PendingAttentionSubmitError
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("decode refusal: %v (%s)", err, rec.Body.String())
	}
	if refusal.Code != "pending_task_attention" || len(refusal.PendingAttentionIDs) != 1 || refusal.PendingAttentionIDs[0] != attRun1 {
		t.Fatalf("unexpected refusal payload: %+v", refusal)
	}
	if refusal.Remediation == nil || !strings.Contains(refusal.Remediation.NextCmd, "vrn agent context") ||
		!strings.Contains(refusal.Remediation.NextCmd, "vrn agent attention list") {
		t.Fatalf("missing remediation.next_cmd: %+v", refusal.Remediation)
	}

	// Closing run1's public waiting_worker unblocks submit even while run2's and private rows remain.
	if _, err := f.app.db.Exec(t.Context(), `
UPDATE task_attention
SET status = 'completed', outcome_kind = 'incorporated', outcome_ref = $2, completed_at = clock_timestamp()
WHERE id = $1`, attRun1, "commit:"+commitSHA); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	submitCmd.Rev = f.Rev
	f.post(t, submitCmd, http.StatusOK)
}
