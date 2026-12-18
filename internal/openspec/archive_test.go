package openspec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupArchiveFixture(t *testing.T, changeSlug, tasksBody, baselineSpecBody string) string {
	t.Helper()
	repo := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const req = "### Requirement: Export report\nSystem SHALL export CSV.\n\n#### Scenario: Export works\n- **WHEN** operator requests export\n- **THEN** CSV is generated\n"
	write("openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: desk, name: Desk, container: app, code: [internal/desk], capabilities: [mail]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: desk, file: internal/desk/run.go, symbol: Run, test: internal/desk/run_test.go#TestRun}
`)
	write("docs/adr/ADR-0001-export.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0001: Export\n")
	if baselineSpecBody == "" {
		baselineSpecBody = "# Mail\n\n## Requirements\n\n" + req + "- Test: internal/desk/run_test.go#TestRun\n"
	}
	write("openspec/specs/mail/spec.md", baselineSpecBody)
	write("openspec/changes/"+changeSlug+"/proposal.md", "---\ntask: VRN-327\nadrs: [ADR-0001]\n---\n\n# Export\n")
	write("openspec/changes/"+changeSlug+"/design.md", "# Design\n")
	write("openspec/changes/"+changeSlug+"/tasks.md", tasksBody)
	write("openspec/changes/"+changeSlug+"/specs/mail/spec.md", "## ADDED Requirements\n\n"+req)
	return repo
}

func TestArchiveChangeDryRunDoesNotMutateDisk(t *testing.T) {
	repo := setupArchiveFixture(t, "add-export", "- [x] Implement\n- [X] Verify\n~~~md\n- [ ] Example inside fence\n~~~\n", "")

	report, err := ArchiveChange(repo, "add-export", true)
	if err != nil {
		t.Fatalf("dry-run archive failed: %v (report=%+v)", err, report)
	}
	if !report.DryRun || !report.Ready || report.Archived {
		t.Fatalf("unexpected dry-run report: %+v", report)
	}
	if report.TasksDone != 2 || report.TasksPending != 0 {
		t.Fatalf("unexpected task counters: %+v", report)
	}
	if report.Source != "openspec/changes/add-export" || report.Destination != "openspec/changes/archive/add-export" {
		t.Fatalf("unexpected paths: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/add-export/proposal.md")); err != nil {
		t.Fatalf("dry-run should keep source intact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/archive")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create archive dir, got err=%v", err)
	}
}

func TestArchiveChangeSuccessMovesDirectory(t *testing.T) {
	repo := setupArchiveFixture(t, "add-export", "- [x] Done\n", "")

	report, err := ArchiveChange(repo, "add-export", false)
	if err != nil {
		t.Fatalf("archive failed: %v (report=%+v)", err, report)
	}
	if report.DryRun || !report.Ready || !report.Archived || report.Remediation != nil {
		t.Fatalf("unexpected archive report: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/add-export")); !os.IsNotExist(err) {
		t.Fatalf("source directory should be moved away, err=%v", err)
	}
	for _, rel := range []string{
		"openspec/changes/archive/add-export/proposal.md",
		"openspec/changes/archive/add-export/design.md",
		"openspec/changes/archive/add-export/tasks.md",
		"openspec/changes/archive/add-export/specs/mail/spec.md",
	} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected archived file %s: %v", rel, err)
		}
	}
}

func TestArchiveChangeRejectsUnpromotedGaps(t *testing.T) {
	baseline := "# Mail\n\n## Requirements\n\n### Requirement: Other\nSystem SHALL work.\n\n#### Scenario: Basic\n- **WHEN** invoked\n- **THEN** succeeds\n- Test: internal/desk/run_test.go#TestRun\n"
	repo := setupArchiveFixture(t, "add-export", "- [x] Done\n", baseline)

	report, err := ArchiveChange(repo, "add-export", false)
	if err == nil {
		t.Fatalf("expected error for unpromoted gaps, got nil (report=%+v)", report)
	}
	if report.Ready || report.Archived || len(report.Gaps) == 0 {
		t.Fatalf("expected gaps refusal report, got %+v", report)
	}
	if !strings.Contains(strings.Join(report.Gaps, "\n"), "Добавить «Export report»") {
		t.Fatalf("expected missing requirement gap, got %v", report.Gaps)
	}
	rem, ok := ExtractRemediation(err)
	if !ok || rem.RuleID != "spec.archive-unpromoted-knowledge" || rem.NextCmd != "vrn agent spec archive add-export --dry-run" {
		t.Fatalf("unexpected remediation: ok=%v rem=%+v", ok, rem)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "openspec/changes/add-export")); statErr != nil {
		t.Fatalf("source must remain untouched on gap refusal: %v", statErr)
	}
}

func TestArchiveChangeRejectsIncompleteTasks(t *testing.T) {
	repo := setupArchiveFixture(t, "add-export", "- [x] Done\n- [ ] Still pending\n", "")

	report, err := ArchiveChange(repo, "add-export", false)
	if err == nil {
		t.Fatalf("expected error for incomplete tasks, got nil (report=%+v)", report)
	}
	if report.Ready || report.Archived || report.TasksDone != 1 || report.TasksPending != 1 {
		t.Fatalf("unexpected incomplete tasks report: %+v", report)
	}
	rem, ok := ExtractRemediation(err)
	if !ok || rem.RuleID != "spec.archive-incomplete-tasks" || rem.NextCmd != "vrn agent spec archive add-export --dry-run" {
		t.Fatalf("unexpected remediation: ok=%v rem=%+v", ok, rem)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "openspec/changes/add-export")); statErr != nil {
		t.Fatalf("source must remain untouched on incomplete tasks: %v", statErr)
	}
}

func TestArchiveChangeRejectsInvalidSlugsMissingAndCollision(t *testing.T) {
	repo := setupArchiveFixture(t, "add-export", "- [x] Done\n", "")

	for _, bad := range []string{"", "../escape", "a/b", "a\\b", ".hidden", "archive", "UpperCase", ".."} {
		report, err := ArchiveChange(repo, bad, false)
		if err == nil {
			t.Fatalf("slug %q: expected error, got nil", bad)
		}
		rem, ok := ExtractRemediation(err)
		if !ok || rem.RuleID != "spec.archive-invalid-slug" || rem.NextCmd != "vrn agent spec list" {
			t.Fatalf("slug %q: unexpected remediation ok=%v rem=%+v report=%+v", bad, ok, rem, report)
		}
	}

	// Missing slug
	missingReport, err := ArchiveChange(repo, "does-not-exist", true)
	if err == nil {
		t.Fatalf("expected error for missing slug, got nil")
	}
	if rem, ok := ExtractRemediation(err); !ok || rem.RuleID != "spec.archive-not-found" || rem.NextCmd != "vrn agent spec list" {
		t.Fatalf("missing slug remediation mismatch: ok=%v rem=%+v report=%+v", ok, rem, missingReport)
	}

	// Collision with existing openspec/changes/archive/<slug>
	existingArch := filepath.Join(repo, "openspec/changes/archive/add-export")
	if err := os.MkdirAll(existingArch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingArch, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	collReport, err := ArchiveChange(repo, "add-export", false)
	if err == nil {
		t.Fatalf("expected error for archive collision, got nil")
	}
	if rem, ok := ExtractRemediation(err); !ok || rem.RuleID != "spec.archive-collision" || rem.NextCmd != "vrn agent spec list" {
		t.Fatalf("collision remediation mismatch: ok=%v rem=%+v report=%+v", ok, rem, collReport)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "openspec/changes/add-export/proposal.md")); statErr != nil {
		t.Fatalf("source must remain untouched on collision: %v", statErr)
	}
	if data, readErr := os.ReadFile(filepath.Join(existingArch, "marker.txt")); readErr != nil || string(data) != "keep" {
		t.Fatalf("existing archive must remain untouched on collision: data=%q err=%v", data, readErr)
	}
}
