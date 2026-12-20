package transaction_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"

	"github.com/google/go-cmp/cmp"
)

func TestOpenSpecSubmission(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Export"}, 200)
	bundle := &openspec.Bundle{Change: "add-export", Files: []openspec.File{
		{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
		{Path: "openspec/architecture.yaml", Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
		{Path: "openspec/changes/add-export/proposal.md", Body: fmt.Sprintf("---\ntask: VRN-%d\nadrs: [ADR-0001]\n---\n# Export\n", f.Tasks[0].Number)},
		{Path: "openspec/changes/add-export/specs/mail/spec.md", Body: "## ADDED Requirements\n\n### Requirement: Export\n\nSystem SHALL export.\n\n#### Scenario: Example\n\n- **WHEN** asked\n- **THEN** export\n"},
	}}
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Export", Paths: []string{"openspec/", "docs/adr/"}}}, OpenSpec: bundle}
	invalid := plan
	invalid.Spec = "# Other"
	f.post(t, invalid, 400)
	invalid = plan
	invalid.Task = f.post(t, Command{Action: "create", Title: "No repo", Repo: "none"}, 200)
	f.post(t, invalid, 400)
	invalid.Task = f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Other task"}, 200)
	f.post(t, invalid, 400)

	f.post(t, plan, 200)
	request := f.Tasks[0].Request
	original := f.Tasks[0].History[0]
	if original.Spec != bundle.Markdown() {
		t.Fatal("plan did not expose both pinned forms")
	}
	if diff := cmp.Diff(bundle, original.OpenSpec); diff != "" {
		t.Fatalf("pinned OpenSpec (-want +got):\n%s", diff)
	}
	for _, sql := range []string{"update desk_openspec set bundle='{}' where request_id=$1", "delete from desk_openspec where request_id=$1"} {
		if _, err := f.app.db.Exec(t.Context(), sql, request); err == nil {
			t.Fatal("OpenSpec was mutable")
		}
	}
	f.post(t, Command{Action: "approve", ID: request}, 200)
	cmd := Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	cmd.Run = criticalAccept(t, &f.client, cmd).Run
	cmd.Action, cmd.Body = "submit", "Tested"
	f.post(t, cmd, 400)
	write := func(file openspec.File, body string) {
		t.Helper()
		path := filepath.Join(repo.Path, file.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() {
		t.Helper()
		f.git("add", "--", "openspec", "docs/adr")
		if cmd.SHA == f.git("rev-parse", "main") {
			f.git("commit", "-m", "test: submit export")
		} else {
			f.git("commit", "--amend", "--no-edit")
		}
		cmd.SHA = f.git("rev-parse", "HEAD")
	}
	for _, file := range bundle.Files {
		write(file, file.Body)
	}
	for _, file := range bundle.Files {
		write(file, strings.TrimSuffix(file.Body, "\n")+" ")
		commit()
		// The checkout matches the plan, but the reviewed tree does not.
		write(file, file.Body)
		f.post(t, cmd, 400)
	}
	delta := bundle.Files[3]
	extra := openspec.File{Path: "openspec/changes/add-export/specs/additional/spec.md"}
	write(extra, delta.Body)
	commit()
	// Removing an unapproved delta only from the checkout is insufficient.
	if err := os.Remove(filepath.Join(repo.Path, extra.Path)); err != nil {
		t.Fatal(err)
	}
	f.post(t, cmd, 400)
	write(openspec.File{Path: "openspec/changes/add-export/tasks.md"}, "- [x] Export\n")
	commit()
	// Uncommitted edits cannot change the approved request or the reviewed tree.
	changed := strings.Replace(delta.Body, "export.", "import.", 1)
	write(delta, changed)
	f.post(t, cmd, 200)
	current := f.Tasks[0]
	if len(current.History) != 2 || current.History[0].OpenSpec != nil || current.History[1].Spec != original.Spec {
		t.Fatal("expected the original bundle only on the plan")
	}
	if diff := cmp.Diff(bundle, current.History[1].OpenSpec); diff != "" {
		t.Fatalf("pinned OpenSpec (-want +got):\n%s", diff)
	}
	f.post(t, Command{Action: "approve", ID: current.Parts[0].Request}, 200)
	plain := plan
	plain.Spec, plain.OpenSpec = bundle.Markdown(), nil
	f.post(t, plain, 200)
	if f.Tasks[0].History[0].Ref == original.Ref || f.Tasks[0].History[0].OpenSpec != nil {
		t.Fatal("plain Markdown must be distinct from an enforced snapshot")
	}
	plan.Replace = true
	bundle.Files[3].Body = changed
	f.post(t, plan, 200)
	if f.Tasks[0].History[0].Ref == original.Ref || f.Tasks[0].History[3].Spec != original.Spec {
		t.Fatal("revised materials did not produce a new, independent snapshot")
	}
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	if f.Tasks[0].Parts[0].State != "stale" {
		t.Fatal("changed OpenSpec retained the prior acceptance")
	}
}
