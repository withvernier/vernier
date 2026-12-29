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

func runGitForVendorTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@vernier.local",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@vernier.local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func writeVendorFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestDeskVendorHygieneReflexionStrictAndRatchet(t *testing.T) {
	root := t.TempDir()
	writeVendorFixtureFile(t, root, "go.mod", "module example.com/testrepo\n\ngo 1.24\n")
	writeVendorFixtureFile(t, root, "docs/adr/.keep", "")
	writeVendorFixtureFile(t, root, "openspec/changes/.keep", "")
	writeVendorFixtureFile(t, root, "openspec/specs/mail/spec.md", "# mail Specification\n\n## Purpose\n\nDemo.\n\n## Requirements\n\n### Requirement: Demo\nThe system SHALL pass demo validation.\n\n#### Scenario: Clean\n- **WHEN** checked\n- **THEN** it passes\n- Test: `internal/desk/plugindesk/bridge_test.go#TestBridge`\n")
	writeVendorFixtureFile(t, root, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: user, name: User}]
external: [{id: git, name: Git}]
containers: [{id: server, name: Server}]
components:
  - {id: desk, name: Desk, container: server, code: [internal/desk], capabilities: [mail]}
relations:
  - {from: user, to: server, label: Uses}
  - {from: desk, to: git, label: Reads}
traces:
  - {component: desk, file: internal/desk/plugindesk/bridge.go, symbol: ChatBridge, test: internal/desk/plugindesk/bridge_test.go#TestBridge}
`)
	writeVendorFixtureFile(t, root, "internal/desk/legacy.go", "package desk\nconst legacyGitHubProvider = \"github\"\n")
	writeVendorFixtureFile(t, root, "internal/desk/plugindesk/bridge.go", "package plugindesk\nimport _ \"github.com/example/pkg\"\nfunc ChatBridge() {}\n")
	writeVendorFixtureFile(t, root, "internal/desk/plugindesk/bridge_test.go", "package plugindesk\nimport \"testing\"\nfunc TestBridge(t *testing.T) {}\n")
	writeVendorFixtureFile(t, root, "plugins/telegram/main.go", "package main\nfunc TelegramBot() {}\n")

	runGitForVendorTest(t, root, "init", "-b", "main")
	runGitForVendorTest(t, root, "add", "-A")
	runGitForVendorTest(t, root, "commit", "-m", "base")

	// 1. Baseline internal/desk/ mention + clean plugindesk/ + plugins/telegram/* must pass -reflexion -strict.
	out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err != nil {
		t.Fatalf("RunArchCheck(clean baseline) failed: %v (out=%+v)", err, out)
	}

	// 2. Adding a new vendor mention in internal/desk/ fails brownfield ratchet.
	writeVendorFixtureFile(t, root, "internal/desk/extra.go", "package desk\nfunc SendToSlack() {}\n")
	out, err = RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err == nil || !strings.Contains(err.Error(), openspec.RuleDeskVendorHygiene) {
		t.Fatalf("expected %s error for new internal/desk/ vendor mention, got err=%v out=%+v", openspec.RuleDeskVendorHygiene, err, out)
	}
	if out["desk_vendor_hygiene"] == nil {
		t.Fatalf("expected desk_vendor_hygiene payload in output: %+v", out)
	}
	if err := os.Remove(filepath.Join(root, "internal/desk/extra.go")); err != nil {
		t.Fatalf("remove extra.go: %v", err)
	}

	// 3. Adding any vendor mention in internal/desk/plugindesk/ fails strictly even if committed in base.
	writeVendorFixtureFile(t, root, "internal/desk/plugindesk/bad.go", "package plugindesk\nconst telegramPlugin = \"telegram\"\n")
	runGitForVendorTest(t, root, "add", "-A")
	runGitForVendorTest(t, root, "commit", "-m", "bad plugindesk")
	out, err = RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err == nil || !strings.Contains(err.Error(), "telegram") {
		t.Fatalf("expected strict plugindesk failure even when in base, got err=%v out=%+v", err, out)
	}
}

func TestDeskVendorHygieneRealRepoPasses(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	report, err := checkDeskVendorHygieneGit(context.Background(), repoRoot, "")
	if err != nil {
		t.Fatalf("checkDeskVendorHygieneGit(repo): %v", err)
	}
	if !report.OK {
		t.Fatalf("expected real repo desk vendor hygiene OK=true, got violations:\n%s",
			strings.Join(openspec.FormatDeskVendorViolations(report.Violations), "\n"))
	}
}
