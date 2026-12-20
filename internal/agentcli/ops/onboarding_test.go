package ops_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
)

// Exercise the PATH and version checks used by doctor. Desk owns the
// onboarding runner list and tests it through the status endpoint.
func TestInspectOnboardingCLIAndRunnersReadOnly(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	missing := ops.CheckCLIInPath()
	if missing["ok"] != false || missing["status"] != "not_in_path" {
		t.Fatalf("unexpected missing CLI result: %v", missing)
	}
	if hint, _ := missing["hint"].(string); !strings.Contains(hint, "--install-bin") {
		t.Fatalf("missing CLI install hint: %v", missing)
	}
	vrn := filepath.Join(bin, "vrn")
	if err := os.WriteFile(vrn, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	found := ops.CheckCLIInPath()
	want, err := filepath.EvalSymlinks(vrn)
	if err != nil {
		t.Fatal(err)
	}
	if found["ok"] != true || found["status"] != "ok" || found["path"] != want {
		t.Fatalf("unexpected CLI info: %v", found)
	}
	for _, name := range []string{"git", "pg_config"} {
		if result, ok := ops.CheckBinaryVersion(t.Context(), name, "--version"); ok || result["ok"] != false || result["error"] == nil {
			t.Fatalf("missing %s: %v", name, result)
		}
		script := "#!/bin/sh\n[ \"$1\" = --version ] || exit 1\necho " + name + " 1.2.3\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		if result, ok := ops.CheckBinaryVersion(t.Context(), name, "--version"); !ok || result["version"] != name+" 1.2.3" {
			t.Fatalf("%s version: %v", name, result)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("probes changed HOME: %v, %v", entries, err)
	}
}

func TestInspectAndSetupOnboardingSkillsLifecycle(t *testing.T) {
	home := t.TempDir()
	missing, ok := ops.CheckCodexRulesAndSkills(home)
	if ok || missing["rules"].(object)["status"] != "missing" {
		t.Fatalf("unexpected fresh HOME: %v", missing)
	}
	for _, skill := range missing["skills"].([]object) {
		if skill["status"] != "missing" {
			t.Fatalf("expected missing skill: %v", skill)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("inspection changed HOME: %v, %v", entries, err)
	}
	setup, err := ops.RunSetup(home, false, false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if setup["ok"] != true || setup["drifted"] != 0 {
		t.Fatalf("unexpected setup result: %v", setup)
	}
	fresh, ok := ops.CheckCodexRulesAndSkills(home)
	if !ok || fresh["rules"].(object)["status"] != "ok" {
		t.Fatalf("expected fresh skills and rules: %v", fresh)
	}
	tools := map[string]bool{}
	for _, skill := range fresh["skills"].([]object) {
		if skill["status"] != "ok" || skill["expected_sha256"] != skill["actual_sha256"] {
			t.Fatalf("unexpected skill: %v", skill)
		}
		if skill["kind"] == "skill" {
			tools[skill["env"].(string)] = true
		}
	}
	if len(tools) != 2 || !tools["agy"] || !tools["codex"] {
		t.Fatalf("unexpected CLI setup targets: %v", tools)
	}
	path := filepath.Join(home, ".codex", "skills", "vernier", "SKILL.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const edit = "# local edit\n"
	if err := os.WriteFile(path, []byte(edit), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ops.CheckCodexRulesAndSkills(home); ok {
		t.Fatal("doctor missed a local edit")
	}
	conflict, err := ops.RunSetup(home, false, false, false, false)
	if err != nil || conflict["ok"] != false || conflict["drifted"] != 1 {
		t.Fatalf("expected one conflict: %v, %v", conflict, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != edit {
		t.Fatalf("setup clobbered local edit: %q, %v", got, err)
	}
	if _, err := ops.RunSetup(home, false, true, false, false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
		t.Fatalf("force setup failed to restore skill: %v", err)
	}
	if res, ok := ops.CheckCodexRulesAndSkills(home); !ok {
		t.Fatalf("expected fresh after force sync: %v", res)
	}
}

func TestRunOnboardingInitDryRunLocalOnlyAndTracked(t *testing.T) {
	// 1. Dry-run makes zero disk changes.
	repo1 := initTestGitRepoBranch(t, "main")
	if err := os.WriteFile(filepath.Join(repo1, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo1, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo1, "add", "go.mod", "main.go")
	runGitCmd(t, repo1, "commit", "-m", "init sample go app")

	preview, err := RunInit(t.Context(), repo1, InitOptions{Shadow: true, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run shadow failed: %v", err)
	}
	if preview["dry_run"] != true || preview["shadow"] != true || preview["ok"] != true {
		t.Fatalf("unexpected dry-run preview: %+v", preview)
	}
	acts := preview["actions"].([]ops.InitAction)
	if !slices.ContainsFunc(acts, func(a ops.InitAction) bool { return a.Path == ".git/info/exclude" }) || slices.ContainsFunc(acts, func(a ops.InitAction) bool { return a.Path == ".gitignore" }) {
		t.Fatalf("unexpected shadow plan: %v", acts)
	}
	if _, err := os.Stat(filepath.Join(repo1, "openspec")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create openspec/, err=%v", err)
	}
	if status := strings.TrimSpace(runGitCmd(t, repo1, "status", "--short")); status != "" {
		t.Fatalf("dry-run dirtied repo: %s", status)
	}

	// 2. Apply shadow: creates files locally and excludes them via .git/info/exclude so git status stays clean.
	appliedLocal, err := RunInit(t.Context(), repo1, InitOptions{Shadow: true})
	if err != nil {
		t.Fatalf("apply shadow failed: %v", err)
	}
	if appliedLocal["dry_run"] != false || appliedLocal["shadow"] != true {
		t.Fatalf("unexpected applied shadow result: %+v", appliedLocal)
	}
	if _, err := os.Stat(filepath.Join(repo1, "openspec", "architecture.yaml")); err != nil {
		t.Fatalf("expected openspec/architecture.yaml created: %v", err)
	}
	if status := strings.TrimSpace(runGitCmd(t, repo1, "status", "--short")); status != "" {
		t.Fatalf("expected 100%% clean git status in shadow mode, got:\n%s", status)
	}

	if _, err := os.Stat(filepath.Join(repo1, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("shadow created .gitignore: %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, repo1, "check-ignore", "openspec/architecture.yaml")); got != "openspec/architecture.yaml" {
		t.Fatalf("missing shadow exclude: %q", got)
	}

	// Desk additionally creates docs/adr/README.md when initializing a tracked project.
	repo2 := initTestGitRepoBranch(t, "main")
	appliedTracked, err := RunInit(t.Context(), repo2, InitOptions{})
	if err != nil {
		t.Fatalf("apply tracked failed: %v", err)
	}
	if appliedTracked["shadow"] != false || appliedTracked["local_only"] != false || appliedTracked["ok"] != true {
		t.Fatalf("unexpected tracked result: %+v", appliedTracked)
	}
	for _, rel := range []string{"openspec/config.yaml", "openspec/architecture.yaml", ".vrn/checks.json", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(repo2, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected tracked file %s: %v", rel, err)
		}
	}
}
