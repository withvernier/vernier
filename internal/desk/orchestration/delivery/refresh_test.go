package delivery_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"

	"github.com/google/go-cmp/cmp"
)

func submitKnowledge(t *testing.T, f *projectFixture, name string) string {
	t.Helper()
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: name}, 200)
	current := func() card {
		for _, c := range f.Tasks {
			if c.ID == id {
				return c
			}
		}
		t.Fatal("missing task")
		return card{}
	}
	prefix := "openspec/changes/" + name + "/"
	b := &openspec.Bundle{Change: name, Files: []openspec.File{
		{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
		{Path: "openspec/architecture.yaml", Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
		{Path: prefix + "proposal.md", Body: fmt.Sprintf("---\ntask: VRN-%d\nadrs: [ADR-0001]\n---\n# Export\n", current().Number)},
		{Path: prefix + "specs/mail/spec.md", Body: "## ADDED Requirements\n\n### Requirement: " + name + "\n\nSystem SHALL export.\n\n#### Scenario: Example\n\n- **WHEN** asked\n- **THEN** export\n"},
	}}
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: name, Paths: []string{"openspec/", "docs/adr/"}}}, OpenSpec: b}, 200)
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)
	cmd := Command{Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	cmd.Run = criticalAccept(t, &f.client, cmd).Run
	for _, file := range b.Files {
		p := filepath.Join(repo.Path, file.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(file.Body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.git("add", "--", "openspec", "docs/adr")
	f.git("commit", "-m", "test: "+name)
	cmd.Action, cmd.Body, cmd.SHA = "submit", "Tested", f.git("rev-parse", "HEAD")
	f.post(t, cmd, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatal(current().State)
	}
	return cmd.SHA
}

func TestRefreshKnowledge(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	refresh := func() {
		t.Helper()
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
	}
	csv := submitKnowledge(t, f, "export-csv")
	excel := submitKnowledge(t, f, "export-excel")
	refresh()
	if len(f.Letters) > 0 {
		t.Fatal("proposal before proof")
	}
	f.git("update-ref", "refs/heads/main", excel)
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	prior := f.Tasks
	for _, task := range prior {
		if task.State != "evidence_complete" {
			t.Fatal(task.State)
		}
	}
	// A failed analysis must not undo the committed evidence.
	f.git("rm", "openspec/architecture.yaml")
	f.git("commit", "-m", "test: break catalog")
	f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
	if err := deliveryFor(f.app).RefreshKnowledge(ctx); err == nil {
		t.Fatal("missing manifest")
	}
	f.read(t)
	if len(f.Letters) > 0 {
		t.Fatal("proof or mail changed")
	}
	if diff := cmp.Diff(prior, f.Tasks); diff != "" {
		t.Fatalf("tasks (-want +got):\n%s", diff)
	}
	f.git("revert", "--no-edit", "HEAD")
	f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
	errors := make(chan error, 2)
	for range 2 {
		go func() { errors <- deliveryFor(f.app).RefreshKnowledge(ctx) }()
	}
	for range 2 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if len(f.Letters) != 1 || f.Letters[0].Status != "pending" || f.Letters[0].Task != "" {
		t.Fatal("expected one independent proposal")
	}
	if diff := cmp.Diff(prior, f.Tasks); diff != "" {
		t.Fatalf("tasks (-want +got):\n%s", diff)
	}
	var body string
	if err := f.app.db.QueryRow(ctx, "select body from letter where id=$1", f.Letters[0].ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		csv, excel, "export-csv", "export-excel", "ADR-0001", "desk",
		"vrn agent spec archive export-csv",
		"vrn agent spec archive export-excel",
	} {
		if !strings.Contains(body, part) {
			t.Fatal(part, body)
		}
	}
	f.post(t, Command{Action: "take", ID: f.Letters[0].ID, Repo: f.app.project}, 200)
	rev := f.Rev
	f.git("commit", "--allow-empty", "-m", "test: move target")
	f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
	refresh()
	if f.Rev != rev || len(f.Letters) != 1 || len(f.Tasks) != 3 || f.Letters[0].Status != "accepted" {
		t.Fatal("duplicate after take")
	}
}

func TestRefreshAlreadyPromoted(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	submitKnowledge(t, f, "export-csv")
	repo := f.app.repos[f.app.project]
	dir := filepath.Join(repo.Path, "openspec/specs/mail")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := "## Requirements\n### Requirement: export-csv\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n- Test: example.go#TestExport\n"
	if err := os.WriteFile(filepath.Join(dir, "spec.md"), []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	archiveDir := filepath.Join(repo.Path, "openspec/changes/archive")
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo.Path, "openspec/changes/export-csv"), filepath.Join(archiveDir, "export-csv")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "-A", "--", "openspec")
	f.git("commit", "-m", "test: promote and archive")
	f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	rev := f.Rev
	for range 2 {
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.read(t)
	if f.Rev != rev || len(f.Letters) > 0 {
		t.Fatal("unexpected proposal or revision")
	}
	var n int
	if err := f.app.db.QueryRow(ctx, "select count(*) from knowledge_reviewed where letter_id is null").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	submitKnowledge(t, f, "export-excel")
	f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
	if err := f.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	if len(f.Letters) != 1 || f.Letters[0].Task != "" || f.Letters[0].Status != "pending" {
		t.Fatal("auto-linked to the original task")
	}
}

func TestRefreshDeduplicatesPendingProposalAndOpenTask(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()

	mergeAndRefresh := func(sha string) {
		t.Helper()
		f.git("update-ref", "refs/heads/main", sha)
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
	}

	// 1. First merged change creates one pending proposal.
	sha1 := submitKnowledge(t, f, "dedup-one")
	mergeAndRefresh(sha1)
	pendingCount := func() int {
		n := 0
		for _, l := range f.Letters {
			if l.Status == "pending" {
				n++
			}
		}
		return n
	}
	if pendingCount() != 1 {
		t.Fatalf("expected 1 pending proposal after first merge, got %d (%+v)", pendingCount(), f.Letters)
	}
	rootID := f.Letters[0].ID

	// 2. Second merged change while first proposal is still pending must append a reply
	// in the SAME thread instead of creating a second pending proposal.
	sha2 := submitKnowledge(t, f, "dedup-two")
	mergeAndRefresh(sha2)
	if pendingCount() != 1 {
		t.Fatalf("expected still 1 pending proposal after second merge, got %d (%+v)", pendingCount(), f.Letters)
	}
	if len(f.Letters) != 2 {
		t.Fatalf("expected 2 letters (root + reply) in the same thread, got %d", len(f.Letters))
	}
	var replyID int64
	for _, l := range f.Letters {
		if l.ID != rootID {
			replyID = l.ID
		}
	}
	var parentID int64
	if err := f.app.db.QueryRow(ctx, "SELECT parent_id FROM reply WHERE letter_id=$1", replyID).Scan(&parentID); err != nil || parentID != rootID {
		t.Fatalf("expected reply %d to root %d, got parent=%d err=%v", replyID, rootID, parentID, err)
	}

	// 3. Accept the proposal -> creates one open `needs_plan` knowledge task.
	// Third merged change while that task is open must append to the task's thread
	// (linked to the same task) and NOT create a new pending proposal or second task.
	f.post(t, Command{Action: "take", ID: rootID, Repo: f.app.project}, 200)
	var knowledgeTaskID string
	for _, l := range f.Letters {
		if l.ID == rootID {
			knowledgeTaskID = l.Task
			break
		}
	}
	if knowledgeTaskID == "" {
		t.Fatal("expected accepted knowledge proposal to link a task")
	}
	tasksBeforeThird := len(f.Tasks)

	sha3 := submitKnowledge(t, f, "dedup-three")
	mergeAndRefresh(sha3)
	if pendingCount() != 0 {
		t.Fatalf("expected 0 pending proposals while knowledge task is open, got %d", pendingCount())
	}
	if len(f.Tasks) != tasksBeforeThird+1 { // +1 for dedup-three itself, NO new knowledge task
		t.Fatalf("expected no duplicate knowledge task, got %d tasks (was %d)", len(f.Tasks), tasksBeforeThird)
	}
	newest := f.Letters[0]
	for _, l := range f.Letters {
		if l.ID > newest.ID {
			newest = l
		}
	}
	if newest.Task != knowledgeTaskID || newest.Status != "linked" {
		t.Fatalf("expected third merge notice linked to open task %s, got %+v", knowledgeTaskID, newest)
	}

	// 4. After dismissing a fresh proposal (when no open task exists), a subsequent merge
	// creates a new pending proposal cleanly.
	assertDismissalAllowsFreshRefreshProposal(ctx, t)
}

func assertDismissalAllowsFreshRefreshProposal(ctx context.Context, t *testing.T) {
	f2 := newProjectFixture(t)
	s1 := submitKnowledge(t, f2, "after-dismiss-1")
	f2.git("update-ref", "refs/heads/main", s1)
	if err := f2.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := deliveryFor(f2.app).RefreshKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	f2.read(t)
	if len(f2.Letters) != 1 || f2.Letters[0].Status != "pending" {
		t.Fatalf("expected 1 pending proposal in f2, got %+v", f2.Letters)
	}
	f2.post(t, Command{Action: "dismiss", ID: f2.Letters[0].ID}, 200)

	s2 := submitKnowledge(t, f2, "after-dismiss-2")
	f2.git("update-ref", "refs/heads/main", s2)
	if err := f2.app.mergeService().ObserveGit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := deliveryFor(f2.app).RefreshKnowledge(ctx); err != nil {
		t.Fatal(err)
	}
	f2.read(t)
	pendingAfterDismiss := 0
	for _, l := range f2.Letters {
		if l.Status == "pending" {
			pendingAfterDismiss++
		}
	}
	if pendingAfterDismiss != 1 {
		t.Fatalf("expected 1 fresh pending proposal after previous dismissal, got %d", pendingAfterDismiss)
	}
}

func TestRefreshSkipsClosedKnowledgeTasks(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	merge := func(name string) {
		t.Helper()
		sha := submitKnowledge(t, f, name)
		f.git("update-ref", "refs/heads/main", sha)
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
				t.Fatal(err)
			}
		}
		f.read(t)
	}
	pending := func() int64 {
		t.Helper()
		var id int64
		for _, l := range f.Letters {
			if l.Status == "pending" {
				if id != 0 {
					t.Fatal("duplicate pending proposals")
				}
				id = l.ID
			}
		}
		if id == 0 {
			t.Fatal("expected a fresh proposal after closure")
		}
		return id
	}
	merge("before-close")
	root := pending()
	replacement := f.post(t, Command{Action: "create", Repo: f.app.project, Title: "Other task"}, 200)
	for _, status := range []string{"cancelled", "superseded"} {
		f.post(t, Command{Action: "take", ID: root, Repo: f.app.project}, 200)
		var id string
		for _, l := range f.Letters {
			if l.ID == root {
				id = l.Task
			}
		}
		if id == "" {
			t.Fatal("missing linked task")
		}
		payload := map[string]any{"action": "close_task", "rev": f.Rev, "task": id, "status": status}
		if status == "superseded" {
			payload["superseded_by"] = replacement
		}
		rec := doCloseTaskReq(t, f.handler, testHost, "POST", "/api/action", "operator", payload)
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		f.read(t)
		merge("after-" + status)
		root = pending()
		var misplaced int
		if err := f.app.db.QueryRow(ctx, `select count(*) from message_task mt join message m on m.id=mt.message_id where mt.task_id=$1 and m.account='knowledge'`, id).Scan(&misplaced); err != nil || misplaced != 1 {
			t.Fatalf("expected just the original notice on closed task, got %d: %v", misplaced, err)
		}
	}
}

func TestRefreshThreadScope(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	w := f.app.transactions().NewWork(ctx, tx)
	var original int64
	for i, tc := range []struct {
		repo, branch string
		followup     bool
	}{
		{"repo-a", "main", false},
		{"repo-b", "main", false},
		{"repo-a", "release", false},
		{"repo-a", "main", true},
		{"repo-a", "main", true},
	} {
		id, err := w.UpsertKnowledgeRefreshLetter(tc.repo, tc.branch, "Изменение")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			original = id
		}
		var status, body string
		var parent int64
		if err := w.QueryRow(w.Context, `select l.status,l.body,coalesce(r.parent_id,0)
 from letter l left join reply r on r.letter_id=l.id where l.id=$1`, id).Scan(&status, &body, &parent); err != nil {
			t.Fatal(err)
		}
		if tc.followup {
			if status != "dismissed" || parent != original || body != "Изменение" {
				t.Fatalf("expected a direct follow-up to %d, got %s %d %q", original, status, parent, body)
			}
		} else if status != "pending" || parent != 0 {
			t.Fatalf("expected a new proposal for %s/%s, got %s %d", tc.repo, tc.branch, status, parent)
		}
		if _, err := w.Exec(w.Context, `insert into knowledge_reviewed(repo,branch,reviewed_commit,change_name,observed_head,letter_id)
 values ($1,$2,$3,'change','head',$4)`, tc.repo, tc.branch, fmt.Sprintf("commit-%d", i), id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefreshArchiveLifecycleBranches(t *testing.T) {
	t.Run("promoted_but_unarchived_creates_ready_to_archive_letter", func(t *testing.T) {
		f := newProjectFixture(t)
		ctx := t.Context()
		submitKnowledge(t, f, "export-csv")
		repo := f.app.repos[f.app.project]
		dir := filepath.Join(repo.Path, "openspec/specs/mail")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		spec := "## Requirements\n### Requirement: export-csv\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n- Test: example.go#TestExport\n"
		if err := os.WriteFile(filepath.Join(dir, "spec.md"), []byte(spec), 0600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "--", "openspec/specs")
		f.git("commit", "-m", "test: promote without archive")
		f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
		if len(f.Letters) != 1 || f.Letters[0].Status != "pending" {
			t.Fatalf("expected 1 pending archive reminder letter, got %+v", f.Letters)
		}
		var body string
		if err := f.app.db.QueryRow(ctx, "select body from letter where id=$1", f.Letters[0].ID).Scan(&body); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"Готово к архивации",
			"openspec/changes/export-csv",
			"vrn agent spec archive export-csv --dry-run",
			"vrn agent spec archive export-csv",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("expected %q in archive reminder body, got:\n%s", want, body)
			}
		}
		if strings.Contains(body, "Добавить «export-csv»") {
			t.Fatalf("expected no knowledge gap lines when already promoted, got:\n%s", body)
		}
	})

	t.Run("unarchived_with_gaps_includes_promote_and_archive_steps", func(t *testing.T) {
		f := newProjectFixture(t)
		ctx := t.Context()
		sha := submitKnowledge(t, f, "export-json")
		f.git("update-ref", "refs/heads/main", sha)
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
		if len(f.Letters) != 1 || f.Letters[0].Status != "pending" {
			t.Fatalf("expected 1 pending knowledge letter, got %+v", f.Letters)
		}
		var body string
		if err := f.app.db.QueryRow(ctx, "select body from letter where id=$1", f.Letters[0].ID).Scan(&body); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"Добавить «export-json» в openspec/specs/mail/spec.md",
			"После переноса требований выполните архивацию: vrn agent spec archive export-json",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("expected %q in letter body, got:\n%s", want, body)
			}
		}
		if strings.Contains(body, "Готово к архивации") {
			t.Fatalf("expected no ready-to-archive section while gaps remain, got:\n%s", body)
		}
	})

	t.Run("promoted_and_archived_creates_no_letter", func(t *testing.T) {
		f := newProjectFixture(t)
		ctx := t.Context()
		submitKnowledge(t, f, "export-parquet")
		repo := f.app.repos[f.app.project]
		dir := filepath.Join(repo.Path, "openspec/specs/mail")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		spec := "## Requirements\n### Requirement: export-parquet\nSystem SHALL export.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n- Test: example.go#TestExport\n"
		if err := os.WriteFile(filepath.Join(dir, "spec.md"), []byte(spec), 0600); err != nil {
			t.Fatal(err)
		}
		archiveDir := filepath.Join(repo.Path, "openspec/changes/archive")
		if err := os.MkdirAll(archiveDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(repo.Path, "openspec/changes/export-parquet"), filepath.Join(archiveDir, "export-parquet")); err != nil {
			t.Fatal(err)
		}
		f.git("add", "-A", "--", "openspec")
		f.git("commit", "-m", "test: promote and archive")
		f.git("update-ref", "refs/heads/main", f.git("rev-parse", "HEAD"))
		if err := f.app.mergeService().ObserveGit(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
		rev := f.Rev
		if err := deliveryFor(f.app).RefreshKnowledge(ctx); err != nil {
			t.Fatal(err)
		}
		f.read(t)
		if f.Rev != rev || len(f.Letters) != 0 {
			t.Fatalf("expected no letter and unchanged rev=%d, got rev=%d letters=%+v", rev, f.Rev, f.Letters)
		}
	})
}
