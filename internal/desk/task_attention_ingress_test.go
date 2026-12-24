package desk

import (
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestTaskAttentionIngress(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)
	var pgVersion int
	if err := f.app.db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&pgVersion); err != nil || pgVersion/10000 != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", pgVersion, err)
	}
	project, err := q.GetProjectIdentity(ctx, f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	task := f.post(t, Command{Action: "create", Title: "Task Attention ingress"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Review the updated requirement"}}}, 200)
	message := Command{
		Action: "receive", Rev: f.Rev, Task: task, Part: "R1", CommandID: "task-attention-ingress",
		Title: "Requirement update", Body: "Include the latest acceptance detail.",
	}
	human := acceptedAction(t, postFeature(f.handler, message))
	if human.Letter == 0 || human.Task != task {
		t.Fatalf("interactive receive = %+v, want a letter in task %s", human, task)
	}
	assertIngressAuthorship(t, q, human.Letter, "human_direct")
	replay := acceptedAction(t, postFeature(f.handler, message))
	if replay.Letter != human.Letter || replay.Rev != human.Rev {
		t.Fatalf("replay = %+v, want original result %+v", replay, human)
	}

	// An approved Chief action can execute with the operator's browser principal.
	operator := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"})
	message.Rev = human.Rev
	message.CommandID = ""
	chief, err := f.app.coordination().ActionExecutor.Change(operator, message)
	if err != nil || chief.Letter == 0 || chief.Letter == human.Letter || chief.Task != task {
		t.Fatalf("coordinator receive = %+v, error = %v, want a new letter in task %s", chief, err, task)
	}
	assertIngressAuthorship(t, q, chief.Letter, "delegated_auto")

	rows, err := q.ListTaskAttention(ctx, dbgen.ListTaskAttentionParams{ProjectID: project.ProjectID, TaskID: task})
	if err != nil || len(rows) != 1 {
		t.Fatalf("task attention rows = %+v, error = %v, want one from the interactive receive", rows, err)
	}
	row := rows[0]
	if row.SourceLetterID != human.Letter || row.SourceAuthorship != "human_direct" ||
		row.SourceActorID != "local" || row.SourceRole != "admin" || row.Status != "pending" ||
		row.PartKey == nil || *row.PartKey != "R1" || row.PlanRev == nil || *row.PlanRev != 1 ||
		row.CriterionRev == nil || *row.CriterionRev != 1 {
		t.Fatalf("unexpected task attention source snapshot: %+v", row)
	}
}

func assertIngressAuthorship(t *testing.T, q *dbgen.Queries, letter int64, want string) {
	t.Helper()
	if got, err := q.GetMessageAuthorship(t.Context(), letter); err != nil || got != want {
		t.Fatalf("letter %d authorship = %q, error = %v, want %q", letter, got, err, want)
	}
}
