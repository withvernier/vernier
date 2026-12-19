package agentcli

import (
	"context"
	"encoding/json"
	"os"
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
	if !strings.Contains(string(prePushRaw), "vrn hook --harness git --event pre_push") {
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

func TestInitCleansLegacyCtxNextAndDedupesCodexHooksWhilePreservingUserHooks(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")

	legacyAgy := `{
  "ctx-next": {
    "SessionStart": [{"type": "command", "command": "ctx hook --harness agy --event session_start"}],
    "Stop": [{"type": "command", "command": "ctx hook --harness agy --event stop"}]
  },
  "custom-team": {
    "Stop": [
      {"type": "command", "command": "ctx hook --harness agy --event stop"},
      {"type": "command", "command": "echo team-stop"}
    ]
  },
  "vernier": {
    "SessionStart": [
      {"type": "command", "command": "ctx hook --harness agy --event session_start"},
      {"type": "command", "command": "vrn hook --harness agy --event session_start", "timeout": 15},
      {"type": "command", "command": "vrn hook -harness agy -event session_start", "timeout": 15},
      {"type": "command", "command": "echo keep-agy-user"}
    ]
  }
}
`
	legacyCodex := `{
  "hooks": {
    "SessionStart": [
      {"matcher": "", "hooks": [{"type": "command", "command": "ctx hook --harness codex --event session_start"}]},
      {"matcher": "", "hooks": [{"type": "command", "command": "vrn hook --harness codex --event session_start", "timeout": 15}]},
      {"matcher": "", "hooks": [{"type": "command", "command": "vrn hook --harness codex --event session_start", "timeout": 15}]},
      {"matcher": "", "hooks": [
        {"type": "command", "command": "ctx-agent brief"},
        {"type": "command", "command": "echo keep-codex-inline"}
      ]},
      {"matcher": "", "hooks": [{"type": "command", "command": "echo keep-codex-user"}]}
    ],
    "PreToolUse": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "ctx hook --harness codex --event pre_tool"}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "vrn hook --harness codex --event pre_tool", "timeout": 15}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "vrn hook -harness codex -event pre_tool", "timeout": 15}]}
    ]
  }
}
`
	for rel, body := range map[string]string{
		".agents/hooks.json": legacyAgy,
		".codex/hooks.json":  legacyCodex,
	} {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := runInit(context.Background(), repo, false, false, false); err != nil {
		t.Fatalf("runInit cleanup failed: %v", err)
	}

	// Verify .agents/hooks.json: ctx-next removed, ctx hook stripped, duplicates deduped, custom hooks preserved.
	agyRaw, err := os.ReadFile(filepath.Join(repo, ".agents/hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	agyText := string(agyRaw)
	if strings.Contains(agyText, `"ctx-next"`) || strings.Contains(agyText, "ctx hook") {
		t.Fatalf(".agents/hooks.json still has legacy ctx-next or ctx hook:\n%s", agyText)
	}
	if !strings.Contains(agyText, "echo team-stop") || !strings.Contains(agyText, "echo keep-agy-user") {
		t.Fatalf(".agents/hooks.json lost custom user hooks:\n%s", agyText)
	}
	if got := strings.Count(agyText, "session_start"); got != 1 {
		t.Fatalf("expected exactly 1 session_start hook in .agents/hooks.json after dedup, got %d:\n%s", got, agyText)
	}

	// Verify .codex/hooks.json: ctx hook / ctx-agent stripped, vrn hook deduped, user hooks preserved.
	codexRaw, err := os.ReadFile(filepath.Join(repo, ".codex/hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	codexText := string(codexRaw)
	if strings.Contains(codexText, "ctx hook") || strings.Contains(codexText, "ctx-agent") {
		t.Fatalf(".codex/hooks.json still has legacy hooks:\n%s", codexText)
	}
	if !strings.Contains(codexText, "echo keep-codex-inline") || !strings.Contains(codexText, "echo keep-codex-user") {
		t.Fatalf(".codex/hooks.json lost custom user hooks:\n%s", codexText)
	}
	for _, ev := range []string{"session_start", "before_turn", "pre_tool", "post_tool", "stop"} {
		if got := strings.Count(codexText, ev); got != 1 {
			t.Fatalf("expected exactly 1 %s hook in .codex/hooks.json after dedup, got %d:\n%s", ev, got, codexText)
		}
	}

	// Re-running init must be completely idempotent (unchanged).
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
