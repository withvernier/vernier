package codecheck

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func setupErrorHygieneFixtureRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	writeVendorFixtureFile(t, root, "go.mod", "module example.com/errhygiene\n\ngo 1.24\n")
	writeVendorFixtureFile(t, root, "docs/adr/.keep", "")
	writeVendorFixtureFile(t, root, "openspec/changes/.keep", "")
	writeVendorFixtureFile(t, root, "openspec/specs/core/spec.md", "# core Specification\n\n## Purpose\n\nDemo.\n\n## Requirements\n\n### Requirement: Demo\nThe system SHALL pass demo validation.\n\n#### Scenario: Clean\n- **WHEN** checked\n- **THEN** it passes\n- Test: `internal/service/service_test.go#TestService`\n")
	writeVendorFixtureFile(t, root, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: user, name: User}]
external: [{id: git, name: Git}]
containers: [{id: server, name: Server}]
components:
  - {id: svc, name: Service, container: server, code: [internal/service], capabilities: [core]}
relations:
  - {from: user, to: server, label: Uses}
  - {from: svc, to: git, label: Reads}
traces:
  - {component: svc, file: internal/service/service.go, symbol: Run, test: internal/service/service_test.go#TestService}
`)
	writeVendorFixtureFile(t, root, "internal/service/errors.go", "package service\n\nimport \"errors\"\n\nvar ErrNotFound = errors.New(\"not found\")\n")
	writeVendorFixtureFile(t, root, "internal/service/service.go", "package service\n\nimport (\n\t\"errors\"\n\t\"strings\"\n)\n\nfunc Run(err error) bool {\n\treturn errors.Is(err, ErrNotFound)\n}\n\nfunc redactToken(err error, secretToken string) bool {\n\treturn err != nil && secretToken != \"\" && strings.Contains(err.Error(), secretToken)\n}\n")
	writeVendorFixtureFile(t, root, "internal/service/service_test.go", "package service\n\nimport \"testing\"\n\nfunc TestService(t *testing.T) {}\n")
	writeVendorFixtureFile(t, root, "internal/service/legacy.go", "package service\n\nimport (\n\t\"errors\"\n\t\"io\"\n\t\"strings\"\n)\n\nvar ErrLegacy = errors.New(\"legacy\")\n\nfunc legacyCheck(err error) bool {\n\treturn err == io.EOF || strings.Contains(err.Error(), \"legacy timeout\")\n}\n")
	writeVendorFixtureFile(t, root, "cmd/tool/main.go", "package main\n\nimport \"io\"\n\nfunc legacyEOF(err error) bool {\n\treturn err == io.EOF\n}\n")

	runGitForVendorTest(t, root, "init", "-b", "main")
	runGitForVendorTest(t, root, "add", "-A")
	runGitForVendorTest(t, root, "commit", "-m", "base")

	cmd := exec.Command("git", "-C", root, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return root, strings.TrimSpace(string(out))
}

func TestErrorHygieneReflexionStrictAndRatchet(t *testing.T) {
	root, baseSHA := setupErrorHygieneFixtureRepo(t)

	// 1. Clean branch with baseline legacy violations (in internal/ and cmd/) must pass -reflexion -strict.
	out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err != nil {
		t.Fatalf("RunArchCheck(clean baseline) failed: %v (out=%+v)", err, out)
	}
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("expected ok=true on clean baseline, got %+v", out)
	}
	if out["error_hygiene"] != nil {
		t.Fatalf("expected no error_hygiene payload when clean, got %+v", out["error_hygiene"])
	}

	// 2. New strings.Contains(err.Error(), ...) fails -reflexion -strict and populates remediation, while -report-only passes with payload.
	badStrPath := filepath.Join(root, "internal", "service", "bad_str.go")
	writeVendorFixtureFile(t, root, "internal/service/bad_str.go", "package service\n\nimport \"strings\"\n\nfunc isTimeout(err error) bool {\n\treturn strings.Contains(err.Error(), \"deadline exceeded\")\n}\n")
	out, err = RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err == nil || !strings.Contains(err.Error(), openspec.RuleErrorHygiene) || !strings.Contains(err.Error(), openspec.ErrorHygieneKindStringMatch) {
		t.Fatalf("expected %s (%s) error, got err=%v out=%+v", openspec.RuleErrorHygiene, openspec.ErrorHygieneKindStringMatch, err, out)
	}
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("expected ok=false on violation, got %+v", out)
	}
	rep, ok := out["error_hygiene"].(openspec.ErrorHygieneReport)
	if !ok || rep.OK || rep.NewCount != 1 || rep.BaselineCount != 4 {
		t.Fatalf("unexpected error_hygiene report: %+v", out["error_hygiene"])
	}
	if out["remediation"] == nil {
		t.Fatalf("expected remediation in strict output: %+v", out)
	}
	reportOnlyOut, reportOnlyErr := RunArchCheck(ArchCheckOptions{Reflexion: true, ReportOnly: true, Dir: root})
	if reportOnlyErr != nil {
		t.Fatalf("expected -report-only to succeed without error, got %v", reportOnlyErr)
	}
	if reportOnlyOut["error_hygiene"] == nil {
		t.Fatalf("expected error_hygiene payload in -report-only output: %+v", reportOnlyOut)
	}
	if err := os.Remove(badStrPath); err != nil {
		t.Fatalf("remove bad_str.go: %v", err)
	}

	// 3. New direct sentinel comparison (err == Err...) in cmd/ fails -reflexion -strict.
	badCmpPath := filepath.Join(root, "cmd", "tool", "bad_cmp.go")
	writeVendorFixtureFile(t, root, "cmd/tool/bad_cmp.go", "package main\n\nimport \"io\"\n\nfunc isUnexpectedEOF(err error) bool {\n\treturn err == io.ErrUnexpectedEOF\n}\n")
	out, err = RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err == nil || !strings.Contains(err.Error(), openspec.RuleErrorHygiene) || !strings.Contains(err.Error(), openspec.ErrorHygieneKindDirectCompare) {
		t.Fatalf("expected %s (%s) error, got err=%v out=%+v", openspec.RuleErrorHygiene, openspec.ErrorHygieneKindDirectCompare, err, out)
	}
	if err := os.Remove(badCmpPath); err != nil {
		t.Fatalf("remove bad_cmp.go: %v", err)
	}

	// 4. New exported sentinel var Err... outside errors.go in pkg/ fails -reflexion -strict, including via explicit -base.
	writeVendorFixtureFile(t, root, "pkg/api/bad_sentinel.go", "package api\n\nimport \"errors\"\n\nvar ErrOutside = errors.New(\"outside errors.go\")\n")
	runGitForVendorTest(t, root, "checkout", "-b", "feat/check")
	runGitForVendorTest(t, root, "add", "-A")
	runGitForVendorTest(t, root, "commit", "-m", "add bad sentinel")

	out, err = RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, BaseRef: baseSHA, Dir: root})
	if err == nil || !strings.Contains(err.Error(), openspec.RuleErrorHygiene) || !strings.Contains(err.Error(), openspec.ErrorHygieneKindSentinelOutsideErrorsGo) {
		t.Fatalf("expected %s (%s) error with explicit -base, got err=%v out=%+v", openspec.RuleErrorHygiene, openspec.ErrorHygieneKindSentinelOutsideErrorsGo, err, out)
	}
	rep, ok = out["error_hygiene"].(openspec.ErrorHygieneReport)
	if !ok || rep.BaseSHA != baseSHA || rep.NewCount != 1 {
		t.Fatalf("expected base_sha=%s and new_count=1, got %+v", baseSHA, out["error_hygiene"])
	}
}

func TestErrorHygieneExplicitBaseErrorsAndNonGit(t *testing.T) {
	dir := t.TempDir()
	writeVendorFixtureFile(t, dir, "internal/sample/bad.go", "package sample\n\nimport \"errors\"\n\nvar ErrLoose = errors.New(\"loose\")\n")

	// Zero SHA must fail closed.
	if _, err := checkErrorHygieneGit(context.Background(), dir, strings.Repeat("0", 40)); err == nil {
		t.Fatal("expected error for zero SHA base")
	}

	// Explicit base outside git repo must fail closed.
	if _, err := checkErrorHygieneGit(context.Background(), dir, "main"); err == nil {
		t.Fatal("expected error for explicit base outside git repo")
	}

	// Without git repo and without explicit base, direct AST scan still reports violations.
	rep, err := checkErrorHygieneGit(context.Background(), dir, "")
	if err != nil {
		t.Fatalf("checkErrorHygieneGit(non-git): %v", err)
	}
	if rep.OK || len(rep.Violations) != 1 || rep.Violations[0].Kind != openspec.ErrorHygieneKindSentinelOutsideErrorsGo {
		t.Fatalf("expected 1 sentinel_outside_errors_go violation, got %+v", rep)
	}
}

func TestErrorHygieneRealRepoPasses(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	report, err := checkErrorHygieneGit(context.Background(), repoRoot, "")
	if err != nil {
		t.Fatalf("checkErrorHygieneGit(repo): %v", err)
	}
	if !report.OK {
		t.Fatalf("expected real repo error hygiene OK=true, got violations:\n%s",
			strings.Join(openspec.FormatErrorHygieneViolations(report.Violations), "\n"))
	}
}
