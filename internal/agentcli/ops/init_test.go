package ops_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
)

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
