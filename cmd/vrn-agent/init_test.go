package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, out)
	}
	return dir
}

type initReport struct {
	OK        bool         `json:"ok"`
	Root      string       `json:"root"`
	DryRun    bool         `json:"dry_run"`
	LocalOnly bool         `json:"local_only"`
	Actions   []initAction `json:"actions"`
	Warnings  []string     `json:"warnings"`
}

func runInitCLI(t *testing.T, args ...string) (initReport, error) {
	t.Helper()
	var out bytes.Buffer
	err := runOperator(t.Context(), append([]string{"init"}, args...), nil, &out)
	if err != nil {
		return initReport{}, err
	}
	var rep initReport
	if uerr := json.Unmarshal(out.Bytes(), &rep); uerr != nil {
		t.Fatalf("invalid init JSON %q: %v", out.String(), uerr)
	}
	return rep, nil
}

func actionMap(actions []initAction) map[string]string {
	m := make(map[string]string, len(actions))
	for _, a := range actions {
		m[a.Path] = a.Action
	}
	return m
}

func TestInitDryRunCleanAndBrownfield(t *testing.T) {
	// 1. Clean repository: --dry-run must not create any files.
	repo := initGitRepo(t)
	t.Chdir(repo)

	rep, err := runInitCLI(t, "--dry-run")
	if err != nil {
		t.Fatalf("init --dry-run failed: %v", err)
	}
	if !rep.OK || !rep.DryRun || rep.LocalOnly {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}
	acts := actionMap(rep.Actions)
	for _, p := range []string{
		"openspec/config.yaml",
		"openspec/architecture.yaml",
		".agents/hooks.json",
		".codex/hooks.json",
		".gitignore",
	} {
		if acts[p] != "create" {
			t.Fatalf("expected create for %s, got %q (all=%v)", p, acts[p], acts)
		}
		if _, statErr := os.Stat(filepath.Join(repo, p)); !os.IsNotExist(statErr) {
			t.Fatalf("dry-run must not create %s", p)
		}
	}

	// 2. Brownfield repository: existing openspec/config.yaml, custom hook, and .gitignore stay untouched.
	if err := os.MkdirAll(filepath.Join(repo, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	customConfig := "schema: custom\n"
	if err := os.WriteFile(filepath.Join(repo, "openspec/config.yaml"), []byte(customConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	customHooks := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo user"}]}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".agents/hooks.json"), []byte(customHooks), 0o644); err != nil {
		t.Fatal(err)
	}
	customIgnore := "dist/\n"
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(customIgnore), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err = runInitCLI(t, "--dry-run")
	if err != nil {
		t.Fatalf("brownfield dry-run failed: %v", err)
	}
	acts = actionMap(rep.Actions)
	if acts["openspec/config.yaml"] != "unchanged" || acts["openspec/architecture.yaml"] != "create" || acts[".agents/hooks.json"] != "merge" || acts[".gitignore"] != "merge" {
		t.Fatalf("unexpected brownfield dry-run actions: %v", acts)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, ".agents/hooks.json")); string(got) != customHooks {
		t.Fatalf("dry-run modified .agents/hooks.json: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(got) != customIgnore {
		t.Fatalf("dry-run modified .gitignore: %q", string(got))
	}
}

func TestInitIdempotentAndPreservesUserHooks(t *testing.T) {
	repo := initGitRepo(t)
	t.Chdir(repo)

	if err := os.MkdirAll(filepath.Join(repo, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	customConfig := "schema: keep-me\n"
	if err := os.WriteFile(filepath.Join(repo, "openspec/config.yaml"), []byte(customConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		userDoc := `{
  "custom_flag": true,
  "hooks": {
    "PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "my-check"}]}],
    "SessionStart": [{"matcher": "", "hooks": [{"type": "command", "command": "echo welcome"}]}]
  }
}
`
		if err := os.WriteFile(full, []byte(userDoc), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// First run merges CTX hooks and creates missing files.
	rep1, err := runInitCLI(t)
	if err != nil {
		t.Fatalf("first init failed: %v", err)
	}
	acts1 := actionMap(rep1.Actions)
	if acts1["openspec/config.yaml"] != "unchanged" || acts1["openspec/architecture.yaml"] != "create" || acts1[".agents/hooks.json"] != "merge" || acts1[".codex/hooks.json"] != "merge" {
		t.Fatalf("unexpected first init actions: %v", acts1)
	}

	// Verify user openspec/config.yaml was preserved verbatim.
	if got, _ := os.ReadFile(filepath.Join(repo, "openspec/config.yaml")); string(got) != customConfig {
		t.Fatalf("openspec/config.yaml overwritten: %q", string(got))
	}

	// Verify user hooks + CTX hook both exist in both files.
	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		raw, err := os.ReadFile(filepath.Join(repo, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid merged JSON in %s: %v", rel, err)
		}
		if doc["custom_flag"] != true {
			t.Fatalf("%s lost custom_flag: %s", rel, string(raw))
		}
		text := string(raw)
		if !strings.Contains(text, "my-check") || !strings.Contains(text, "echo welcome") || !strings.Contains(text, "vrn hook --harness") {
			t.Fatalf("%s missing preserved or merged hooks: %s", rel, text)
		}
		wantEvents := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"}
		if rel == ".agents/hooks.json" {
			wantEvents = []string{"SessionStart", "PreInvocation", "PreToolUse", "PostToolUse", "Stop"}
		}
		for _, ev := range wantEvents {
			if !strings.Contains(text, ev) {
				t.Fatalf("%s missing lifecycle hook event %s: %s", rel, ev, text)
			}
		}
	}

	// Second run must be completely idempotent.
	rep2, err := runInitCLI(t)
	if err != nil {
		t.Fatalf("second init failed: %v", err)
	}
	for _, a := range rep2.Actions {
		if a.Action != "unchanged" {
			t.Fatalf("expected unchanged on second init, got %+v", a)
		}
	}
}

func TestInitLocalOnlyUsesGitInfoExclude(t *testing.T) {
	repo := initGitRepo(t)
	t.Chdir(repo)

	origGitignore := "node_modules/\n"
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(origGitignore), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := runInitCLI(t, "--local-only")
	if err != nil {
		t.Fatalf("init --local-only failed: %v", err)
	}
	if !rep.OK || !rep.LocalOnly {
		t.Fatalf("unexpected local-only report: %+v", rep)
	}
	acts := actionMap(rep.Actions)
	if _, hasGitignore := acts[".gitignore"]; hasGitignore {
		t.Fatalf("--local-only must not touch .gitignore: %v", acts)
	}
	if acts[".git/info/exclude"] != "merge" && acts[".git/info/exclude"] != "create" {
		t.Fatalf("expected .git/info/exclude action, got %v", acts)
	}

	// .gitignore must remain unchanged.
	if got, _ := os.ReadFile(filepath.Join(repo, ".gitignore")); string(got) != origGitignore {
		t.Fatalf(".gitignore was modified in --local-only mode: %q", string(got))
	}

	// .git/info/exclude must contain CTX patterns.
	excludeBytes, err := os.ReadFile(filepath.Join(repo, ".git/info/exclude"))
	if err != nil {
		t.Fatalf("read .git/info/exclude: %v", err)
	}
	excludeText := string(excludeBytes)
	for _, want := range []string{".ctx/", ".vrn-agent/", ".agents/hooks.json", ".codex/hooks.json"} {
		if !strings.Contains(excludeText, want) {
			t.Fatalf(".git/info/exclude missing %q: %s", want, excludeText)
		}
	}

	// Second run is idempotent.
	rep2, err := runInitCLI(t, "--local-only")
	if err != nil {
		t.Fatalf("second local-only init failed: %v", err)
	}
	for _, a := range rep2.Actions {
		if a.Action != "unchanged" {
			t.Fatalf("expected unchanged on second --local-only init, got %+v", a)
		}
	}
}

func TestInitInvalidHooksJSONFailsClosed(t *testing.T) {
	repo := initGitRepo(t)
	t.Chdir(repo)

	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := "{not valid json"
	hookPath := filepath.Join(repo, ".agents/hooks.json")
	if err := os.WriteFile(hookPath, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := runInitCLI(t); err == nil {
		t.Fatal("expected error on invalid hooks.json")
	}
	if got, _ := os.ReadFile(hookPath); string(got) != broken {
		t.Fatalf("invalid hooks.json must not be modified, got %q", string(got))
	}
}

func TestInitRejectsSymlinkEscapeAndBadArgs(t *testing.T) {
	repo := initGitRepo(t)
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".agents/hooks.json")); err != nil {
		t.Fatal(err)
	}

	t.Chdir(repo)
	if _, err := runInitCLI(t); err == nil {
		t.Fatal("expected symlink rejection error")
	}
	if got, _ := os.ReadFile(outside); string(got) != "{}\n" {
		t.Fatalf("symlink target was modified: %q", string(got))
	}

	if _, err := runInitCLI(t, "unexpected-arg"); err == nil {
		t.Fatal("expected usage error for positional arg")
	}
}

func TestInitOutsideGitWarnsAndRejectsLocalOnly(t *testing.T) {
	nonGit := t.TempDir()
	t.Chdir(nonGit)

	rep, err := runInitCLI(t, "--dry-run")
	if err != nil {
		t.Fatalf("init --dry-run outside git failed: %v", err)
	}
	if len(rep.Warnings) == 0 {
		t.Fatal("expected warning when running outside git repo")
	}

	if _, err := runInitCLI(t, "--local-only"); err == nil {
		t.Fatal("expected error for --local-only outside git repo")
	}
}
