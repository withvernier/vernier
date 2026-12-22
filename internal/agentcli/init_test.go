package agentcli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
)

func TestInitNativeAgyHooksAndCodexFormat(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := runInit(context.Background(), repo, false, false, false)
	if err != nil {
		t.Fatalf("runInit failed: %v", err)
	}
	if res["ok"] != true {
		t.Fatalf("expected ok=true, got %+v", res)
	}

	// 1. Verify .agents/hooks.json uses native Antigravity "vernier" schema.
	agyRaw, err := os.ReadFile(filepath.Join(repo, ".agents/hooks.json"))
	if err != nil {
		t.Fatalf("read .agents/hooks.json: %v", err)
	}
	var agyDoc map[string]any
	if err := json.Unmarshal(agyRaw, &agyDoc); err != nil {
		t.Fatalf("unmarshal .agents/hooks.json: %v", err)
	}
	if _, hasLegacy := agyDoc["hooks"]; hasLegacy {
		t.Fatalf("fresh .agents/hooks.json must not have legacy hooks key: %s", agyRaw)
	}
	group, ok := agyDoc["vernier"].(map[string]any)
	if !ok {
		t.Fatalf("expected top-level vernier object in .agents/hooks.json: %s", agyRaw)
	}
	for _, ev := range []string{"SessionStart", "PreInvocation", "Stop"} {
		arr, ok := group[ev].([]any)
		if !ok || len(arr) != 1 {
			t.Fatalf("expected 1 entry in vernier.%s: %s", ev, agyRaw)
		}
		entry, _ := arr[0].(map[string]any)
		if entry["type"] != "command" || entry["command"] == "" {
			t.Fatalf("expected direct command entry for vernier.%s, got %+v", ev, entry)
		}
		if _, hasMatcher := entry["matcher"]; hasMatcher {
			t.Fatalf("vernier.%s must not wrap in matcher: %+v", ev, entry)
		}
	}
	for _, ev := range []string{"PreToolUse", "PostToolUse"} {
		arr, ok := group[ev].([]any)
		if !ok || len(arr) != 1 {
			t.Fatalf("expected 1 entry in vernier.%s: %s", ev, agyRaw)
		}
		entry, _ := arr[0].(map[string]any)
		if entry["matcher"] != "run_command|edit_file|write_file" {
			t.Fatalf("unexpected matcher in vernier.%s: %+v", ev, entry)
		}
		nested, _ := entry["hooks"].([]any)
		if len(nested) != 1 {
			t.Fatalf("expected 1 nested hook in vernier.%s: %+v", ev, entry)
		}
	}

	// 2. Verify .codex/hooks.json stays strictly in Codex {"hooks": {...}} format.
	codexRaw, err := os.ReadFile(filepath.Join(repo, ".codex/hooks.json"))
	if err != nil {
		t.Fatalf("read .codex/hooks.json: %v", err)
	}
	var codexDoc map[string]any
	if err := json.Unmarshal(codexRaw, &codexDoc); err != nil {
		t.Fatalf("unmarshal .codex/hooks.json: %v", err)
	}
	codexHooks, ok := codexDoc["hooks"].(map[string]any)
	if !ok || codexHooks["UserPromptSubmit"] == nil {
		t.Fatalf("expected Codex hooks.UserPromptSubmit in .codex/hooks.json: %s", codexRaw)
	}

	// 3. Verify starter .vrn/checks.json was generated for Go repo and not overwritten.
	checksPath := filepath.Join(repo, ".vrn/checks.json")
	checksRaw, err := os.ReadFile(checksPath)
	if err != nil || !strings.Contains(string(checksRaw), `"go-vet"`) {
		t.Fatalf("expected starter .vrn/checks.json with go-vet, got %q err=%v", string(checksRaw), err)
	}

	// Second run is completely idempotent.
	res2, err := runInit(context.Background(), repo, false, false, false)
	if err != nil {
		t.Fatalf("second runInit failed: %v", err)
	}
	for _, act := range res2["actions"].([]ops.InitAction) {
		if act.Action != "unchanged" {
			t.Fatalf("expected unchanged on second runInit, got %+v", act)
		}
	}
}

func TestInitMigratesLegacyAgyHooksCleanly(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	legacyAgy := `{
  "custom-team": {
    "Stop": [{"type": "command", "command": "echo team-stop"}]
  },
  "hooks": {
    "SessionStart": [
      {"matcher": "", "hooks": [{"type": "command", "command": "vrn hook --harness agy --event session_start"}]}
    ],
    "UserPromptSubmit": [
      {"matcher": "", "hooks": [{"type": "command", "command": "vrn hook --harness agy --event before_turn"}]}
    ]
  }
}
`
	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".agents/hooks.json"), []byte(legacyAgy), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := runInit(context.Background(), repo, false, false, false); err != nil {
		t.Fatalf("runInit migration failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(repo, ".agents/hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, hasLegacyHooks := doc["hooks"]; hasLegacyHooks {
		t.Fatalf("expected empty legacy hooks wrapper to be removed after migration, got: %s", raw)
	}
	if doc["custom-team"] == nil {
		t.Fatalf("expected custom-team top-level hook group preserved, got: %s", raw)
	}
	if doc["vernier"] == nil {
		t.Fatalf("expected vernier native group created, got: %s", raw)
	}
}

func TestInitGitHooksInstallerIdempotentAndPreservesExisting(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")

	// Pre-populate a custom user pre-commit hook.
	preCommitPath := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(preCommitPath), 0o755); err != nil {
		t.Fatal(err)
	}
	userScript := "#!/bin/sh\necho user-pre-commit\n"
	if err := os.WriteFile(preCommitPath, []byte(userScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// Dry-run must not modify or create git hooks.
	if _, err := runInit(context.Background(), repo, true, false, true); err != nil {
		t.Fatalf("dry-run --git-hooks failed: %v", err)
	}
	if got, _ := os.ReadFile(preCommitPath); string(got) != userScript {
		t.Fatalf("dry-run modified pre-commit: %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "hooks", "pre-push")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created pre-push")
	}

	// Real run merges pre-commit and creates pre-push with 0755.
	res, err := runInit(context.Background(), repo, false, false, true)
	if err != nil {
		t.Fatalf("runInit --git-hooks failed: %v", err)
	}
	if res["git_hooks"] != true {
		t.Fatalf("expected git_hooks=true in report: %+v", res)
	}

	preCommitRaw, err := os.ReadFile(preCommitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(preCommitRaw), "echo user-pre-commit") ||
		!strings.Contains(string(preCommitRaw), ops.GitHookBeginMarker) ||
		!strings.Contains(string(preCommitRaw), "command -v vrn") ||
		strings.Contains(string(preCommitRaw), "command -v ctx") ||
		!strings.Contains(string(preCommitRaw), "vrn hook --harness git --event pre_commit") {
		t.Fatalf("unexpected merged pre-commit: %s", preCommitRaw)
	}

	prePushPath := filepath.Join(repo, ".git", "hooks", "pre-push")
	prePushInfo, err := os.Stat(prePushPath)
	if err != nil {
		t.Fatalf("expected pre-push created: %v", err)
	}
	if prePushInfo.Mode()&0o111 == 0 {
		t.Fatalf("expected pre-push executable, mode=%v", prePushInfo.Mode())
	}
	prePushRaw, _ := os.ReadFile(prePushPath)
	if !strings.Contains(string(prePushRaw), "command -v vrn") ||
		strings.Contains(string(prePushRaw), "command -v ctx") ||
		!strings.Contains(string(prePushRaw), "vrn hook --harness git --event pre_push") ||
		strings.Contains(string(prePushRaw), "# BEGIN vernier managed pre-push stdin") {
		t.Fatalf("unexpected pre-push content: %s", prePushRaw)
	}

	// Second run is idempotent.
	res2, err := runInit(context.Background(), repo, false, false, true)
	if err != nil {
		t.Fatalf("second runInit --git-hooks failed: %v", err)
	}
	for _, act := range res2["actions"].([]ops.InitAction) {
		if act.Action != "unchanged" {
			t.Fatalf("expected unchanged on second --git-hooks run, got %+v", act)
		}
	}

	// Helper ops.InstallGitHooks directly is also idempotent.
	acts, err := ops.InstallGitHooks(repo)
	if err != nil {
		t.Fatalf("ops.InstallGitHooks failed: %v", err)
	}
	for _, a := range acts {
		if a.Action != "unchanged" {
			t.Fatalf("expected unchanged from ops.InstallGitHooks, got %+v", a)
		}
	}
}

const prePushPreambleBegin = "# BEGIN vernier managed pre-push stdin"

func verifyPrePushHookPreservesStdin(t *testing.T, initialHook string) {
	t.Helper()
	const refLines = "refs/heads/main 1111111111111111111111111111111111111111 refs/heads/main 2222222222222222222222222222222222222222\n" +
		"refs/tags/v0.7.0 1111111111111111111111111111111111111111 refs/tags/v0.7.0 0000000000000000000000000000000000000000\n"

	repo := initTestGitRepoBranch(t, "main")
	prePushPath := filepath.Join(repo, ".git", "hooks", "pre-push")
	if err := os.MkdirAll(filepath.Dir(prePushPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prePushPath, []byte(initialHook), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := runInit(context.Background(), repo, false, false, true)
	if err != nil {
		t.Fatalf("runInit --git-hooks failed: %v", err)
	}
	var prePushAction string
	for _, act := range res["actions"].([]ops.InitAction) {
		if act.Path == ".git/hooks/pre-push" {
			prePushAction = act.Action
		}
	}
	if prePushAction != "merge" {
		t.Fatalf("expected merge action for .git/hooks/pre-push, got %q", prePushAction)
	}

	raw, err := os.ReadFile(prePushPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), prePushPreambleBegin) || !strings.Contains(string(raw), ops.GitHookBeginMarker) {
		t.Fatalf("expected preamble and managed block in pre-push:\n%s", raw)
	}

	// Second init run must be strictly idempotent.
	res2, err := runInit(context.Background(), repo, false, false, true)
	if err != nil {
		t.Fatalf("second runInit --git-hooks failed: %v", err)
	}
	for _, act := range res2["actions"].([]ops.InitAction) {
		if act.Action != "unchanged" {
			t.Fatalf("expected unchanged on second runInit, got %+v", act)
		}
	}

	// Fake vrn binary in PATH that captures its stdin into $OUT_VRN.
	fakeBin := t.TempDir()
	fakeVrn := filepath.Join(fakeBin, "vrn")
	if err := os.WriteFile(fakeVrn, []byte("#!/bin/sh\ncat > \"$OUT_VRN\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	outForeign := filepath.Join(t.TempDir(), "foreign.txt")
	outVrn := filepath.Join(t.TempDir(), "vrn.txt")

	cmd := exec.Command("/bin/sh", prePushPath, "origin", "https://example.invalid/repo.git")
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader(refLines)
	cmd.Env = []string{
		"PATH=" + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"TMPDIR=" + tmpDir,
		"OUT_FOREIGN=" + outForeign,
		"OUT_VRN=" + outVrn,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pre-push hook failed: %v\noutput: %s\nscript:\n%s", err, out, raw)
	}

	gotForeign, err := os.ReadFile(outForeign)
	if err != nil {
		t.Fatalf("read OUT_FOREIGN: %v", err)
	}
	gotVrn, err := os.ReadFile(outVrn)
	if err != nil {
		t.Fatalf("read OUT_VRN: %v", err)
	}
	if string(gotForeign) != refLines {
		t.Fatalf("foreign hook stdin mismatch:\ngot:  %q\nwant: %q", string(gotForeign), refLines)
	}
	if string(gotVrn) != refLines {
		t.Fatalf("vrn hook stdin mismatch:\ngot:  %q\nwant: %q", string(gotVrn), refLines)
	}

	leftovers, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("read TMPDIR: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("expected TMPDIR cleaned up after hook exit, found %d leftover entries", len(leftovers))
	}
}

func TestInitGitPrePushPreservesStdinForForeignAndVernierHooks(t *testing.T) {
	t.Run("foreign_hook_only", func(t *testing.T) {
		verifyPrePushHookPreservesStdin(t, "#!/bin/sh\ncat > \"$OUT_FOREIGN\"\n")
	})

	t.Run("upgrade_existing_merged_hook", func(t *testing.T) {
		legacyMerged := `#!/bin/sh
cat > "$OUT_FOREIGN"

# BEGIN vernier managed hook
if command -v vrn >/dev/null 2>&1; then
  vrn hook --harness git --event pre_push || exit $?
elif [ -x ./bin/vrn ]; then
  ./bin/vrn hook --harness git --event pre_push || exit $?
fi
# END vernier managed hook
`
		verifyPrePushHookPreservesStdin(t, legacyMerged)
	})

	t.Run("skip_preamble_for_non_posix_shebang", func(t *testing.T) {
		repo := initTestGitRepoBranch(t, "main")
		prePushPath := filepath.Join(repo, ".git", "hooks", "pre-push")
		if err := os.MkdirAll(filepath.Dir(prePushPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prePushPath, []byte("#!/usr/bin/env python3\nimport sys\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := runInit(context.Background(), repo, false, false, true); err != nil {
			t.Fatalf("runInit --git-hooks failed: %v", err)
		}
		raw, err := os.ReadFile(prePushPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), prePushPreambleBegin) {
			t.Fatalf("non-POSIX pre-push must not receive sh preamble:\n%s", raw)
		}
	})
}
