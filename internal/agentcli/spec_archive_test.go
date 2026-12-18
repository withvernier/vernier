package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func setupSpecArchiveCLIFixture(t *testing.T, changeSlug, tasksBody, baselineSpecBody string) string {
	t.Helper()
	repo := t.TempDir()
	const req = "### Requirement: Export report\nSystem SHALL export CSV.\n\n#### Scenario: Export works\n- **WHEN** operator requests export\n- **THEN** CSV is generated\n"
	writeTestFile(t, repo, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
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
	writeTestFile(t, repo, "docs/adr/ADR-0001-export.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0001: Export\n")
	if baselineSpecBody == "" {
		baselineSpecBody = "# Mail\n\n## Requirements\n\n" + req + "- Test: internal/desk/run_test.go#TestRun\n"
	}
	writeTestFile(t, repo, "openspec/specs/mail/spec.md", baselineSpecBody)
	writeTestFile(t, repo, "openspec/changes/"+changeSlug+"/proposal.md", "---\ntask: VRN-327\nadrs: [ADR-0001]\n---\n\n# Export\n")
	writeTestFile(t, repo, "openspec/changes/"+changeSlug+"/design.md", "# Design\n")
	writeTestFile(t, repo, "openspec/changes/"+changeSlug+"/tasks.md", tasksBody)
	writeTestFile(t, repo, "openspec/changes/"+changeSlug+"/specs/mail/spec.md", "## ADDED Requirements\n\n"+req)
	return repo
}

func TestSpecArchiveCLIDryRun(t *testing.T) {
	repo := setupSpecArchiveCLIFixture(t, "add-export", "- [x] Done\n", "")
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "spec", "archive", "add-export", "--dry-run", "--dir", repo,
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("spec archive --dry-run failed: %v\nout=%s", err, out.String())
	}
	var payload struct {
		Change      string                `json:"change"`
		DryRun      bool                  `json:"dry_run"`
		Ready       bool                  `json:"ready"`
		Archived    bool                  `json:"archived"`
		Source      string                `json:"source"`
		Destination string                `json:"destination"`
		Remediation *openspec.Remediation `json:"remediation"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode JSON: %v\nraw=%s", err, out.String())
	}
	if payload.Change != "add-export" || !payload.DryRun || !payload.Ready || payload.Archived || payload.Remediation != nil {
		t.Fatalf("unexpected dry-run payload: %+v", payload)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/add-export/proposal.md")); err != nil {
		t.Fatalf("dry-run should preserve source change: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/archive/add-export")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create archived directory, err=%v", err)
	}
}

func TestSpecArchiveCLIUnpromotedAndIncompleteRefusal(t *testing.T) {
	baseline := "# Mail\n\n## Requirements\n\n### Requirement: Existing\nSystem SHALL work.\n\n#### Scenario: Basic\n- **WHEN** run\n- **THEN** ok\n- Test: internal/desk/run_test.go#TestRun\n"
	repo := setupSpecArchiveCLIFixture(t, "add-export", "- [x] Done\n", baseline)
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "spec", "archive", "add-export", "--dir", repo,
	}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected failure for unpromoted change, got nil; out=%s", out.String())
	}
	var payload struct {
		Change       string                `json:"change"`
		Ready        bool                  `json:"ready"`
		Archived     bool                  `json:"archived"`
		TasksPending int                   `json:"tasks_pending"`
		Gaps         []string              `json:"gaps"`
		Error        string                `json:"error"`
		Remediation  *openspec.Remediation `json:"remediation"`
	}
	if decErr := json.Unmarshal(out.Bytes(), &payload); decErr != nil {
		t.Fatalf("decode failure JSON: %v\nraw=%s", decErr, out.String())
	}
	if payload.Ready || payload.Archived || len(payload.Gaps) == 0 || payload.Error == "" {
		t.Fatalf("unexpected refusal payload: %+v", payload)
	}
	if payload.Remediation == nil || payload.Remediation.RuleID != "spec.archive-unpromoted-knowledge" ||
		payload.Remediation.NextCmd != "vrn agent spec archive add-export --dry-run" {
		t.Fatalf("unexpected remediation: %+v", payload.Remediation)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "openspec/changes/add-export/proposal.md")); statErr != nil {
		t.Fatalf("source should remain untouched on refusal: %v", statErr)
	}

	incompleteRepo := setupSpecArchiveCLIFixture(t, "add-export", "- [x] Done\n- [ ] Open item\n", "")
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "spec", "archive", "add-export", "--dir", incompleteRepo,
	}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected failure for incomplete tasks, got nil; out=%s", out.String())
	}
	payload = struct {
		Change       string                `json:"change"`
		Ready        bool                  `json:"ready"`
		Archived     bool                  `json:"archived"`
		TasksPending int                   `json:"tasks_pending"`
		Gaps         []string              `json:"gaps"`
		Error        string                `json:"error"`
		Remediation  *openspec.Remediation `json:"remediation"`
	}{}
	if decErr := json.Unmarshal(out.Bytes(), &payload); decErr != nil {
		t.Fatalf("decode incomplete JSON: %v\nraw=%s", decErr, out.String())
	}
	if payload.TasksPending != 1 || payload.Remediation == nil || payload.Remediation.RuleID != "spec.archive-incomplete-tasks" ||
		payload.Remediation.NextCmd != "vrn agent spec archive add-export --dry-run" {
		t.Fatalf("unexpected incomplete tasks payload: %+v", payload)
	}
}

func TestSpecArchiveCLIMovesCompletedChange(t *testing.T) {
	repo := setupSpecArchiveCLIFixture(t, "add-export", "- [x] Implemented\n", "")
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "spec", "archive", "add-export", "--dir", repo,
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("spec archive failed: %v\nout=%s", err, out.String())
	}
	var payload struct {
		Change      string `json:"change"`
		DryRun      bool   `json:"dry_run"`
		Ready       bool   `json:"ready"`
		Archived    bool   `json:"archived"`
		Source      string `json:"source"`
		Destination string `json:"destination"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode archive JSON: %v\nraw=%s", err, out.String())
	}
	if payload.Change != "add-export" || payload.DryRun || !payload.Ready || !payload.Archived {
		t.Fatalf("unexpected archive payload: %+v", payload)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/add-export")); !os.IsNotExist(err) {
		t.Fatalf("source should have been moved away, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "openspec/changes/archive/add-export/proposal.md")); err != nil {
		t.Fatalf("archived proposal missing: %v", err)
	}
}

func TestSpecArchiveCLIFlagsAndInvalidInputs(t *testing.T) {
	repo := setupSpecArchiveCLIFixture(t, "add-export", "- [x] Done\n", "")
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{
		"spec", "archive", "-dry-run", "-dir=" + repo, "add-export",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("flags-before-slug dry-run failed: %v\nout=%s", err, out.String())
	}

	out.Reset()
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "spec", "archive", "../escape", "--dir", repo,
	}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected traversal rejection, got nil; out=%s", out.String())
	}
	var trav struct {
		Remediation *openspec.Remediation `json:"remediation"`
	}
	if decErr := json.Unmarshal(out.Bytes(), &trav); decErr != nil {
		t.Fatalf("decode traversal JSON: %v\nraw=%s", decErr, out.String())
	}
	if trav.Remediation == nil || trav.Remediation.RuleID != "spec.archive-invalid-slug" || trav.Remediation.NextCmd != "vrn agent spec list" {
		t.Fatalf("unexpected traversal remediation: %+v", trav.Remediation)
	}

	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{"agent", "spec", "archive"}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected missing slug error, got nil; out=%s", out.String())
	}
	var missing struct {
		Remediation *openspec.Remediation `json:"remediation"`
	}
	if decErr := json.Unmarshal(out.Bytes(), &missing); decErr != nil {
		t.Fatalf("decode missing slug JSON: %v\nraw=%s", decErr, out.String())
	}
	if missing.Remediation == nil || missing.Remediation.RuleID != "spec.archive-missing-slug" || missing.Remediation.NextCmd != "vrn agent spec list" {
		t.Fatalf("unexpected missing slug remediation: %+v", missing.Remediation)
	}
}
