package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func sampleHintArchitecture() Architecture {
	return Architecture{
		Components: []Component{
			{
				ID:        "desk",
				Name:      "HTTP и обработка команд",
				Container: "server",
				Code:      []string{"cmd/vrn-desk", "internal/desk"},
			},
			{
				ID:        "model",
				Name:      "Данные задач и представления состояния",
				Container: "postgres",
				Code:      []string{"internal/desk/tables.sql", "internal/desk/sql"},
			},
			{
				ID:        "agent",
				Name:      "Команды CLI и хуки",
				Container: "cli",
				Code:      []string{"internal/agentcli", "cmd/vrn-agent"},
			},
		},
		Traces: []Trace{
			{Component: "desk", File: "internal/desk/writecheck.go", Symbol: "checkWrite", Test: "internal/desk/writecheck_test.go#TestWriteCheckTwoWorktrees"},
			{Component: "desk", File: "internal/desk/work.go", Symbol: "presentResult", Test: "internal/desk/openspec_test.go#TestOpenSpecSubmission"},
			{Component: "agent", File: "internal/agentcli/check_write.go", Symbol: "checkWrite", Test: "cmd/vrn-agent/check_write_test.go#TestCheckWrite"},
		},
	}
}

func TestResolvePathHintsSpecificityAndDeterminism(t *testing.T) {
	arch := sampleHintArchitecture()

	hints := ResolvePathHints(arch, []string{
		"internal/desk/writecheck.go",
		"internal/desk/tables.sql",
		"internal/agentcli/cmd_write.go",
		"internal/desk/writecheck.go",
		"../outside/escape.go",
		"docs/unknown.md",
	})
	if len(hints) != 3 {
		t.Fatalf("expected 3 hints (agent, desk, model), got %+v", hints)
	}
	if hints[0].Component != "agent" || !slices.Equal(hints[0].Matched, []string{"internal/agentcli/cmd_write.go"}) {
		t.Fatalf("unexpected agent hint: %+v", hints[0])
	}
	if !slices.Equal(hints[0].Code, []string{"cmd/vrn-agent", "internal/agentcli"}) {
		t.Fatalf("expected sorted code roots for agent, got %+v", hints[0].Code)
	}
	if !slices.Equal(hints[0].Tests, []string{"cmd/vrn-agent/check_write_test.go"}) {
		t.Fatalf("expected trace test for agent, got %+v", hints[0].Tests)
	}

	if hints[1].Component != "desk" || !slices.Equal(hints[1].Matched, []string{"internal/desk/writecheck.go"}) {
		t.Fatalf("unexpected desk hint: %+v", hints[1])
	}
	if !slices.Equal(hints[1].Tests, []string{"internal/desk/openspec_test.go", "internal/desk/writecheck_test.go"}) {
		t.Fatalf("expected sorted trace tests for desk, got %+v", hints[1].Tests)
	}

	// More specific code root internal/desk/tables.sql must map to model rather than desk.
	if hints[2].Component != "model" || !slices.Equal(hints[2].Matched, []string{"internal/desk/tables.sql"}) {
		t.Fatalf("expected model hint for tables.sql, got %+v", hints[2])
	}
}

func TestResolvePathHintsFromDirAndAbsolutePaths(t *testing.T) {
	dir := t.TempDir()
	archYAML := `system: {id: demo, name: Demo}
components:
  - id: desk
    name: Desk Server
    container: server
    code: [internal/desk, cmd/vrn-desk]
traces:
  - {component: desk, file: internal/desk/writecheck.go, symbol: checkWrite, test: internal/desk/writecheck_test.go#TestWriteCheck}
`
	if err := os.MkdirAll(filepath.Join(dir, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "openspec", "architecture.yaml"), []byte(archYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	absTarget := filepath.Join(dir, "internal", "desk", "new_file.go")
	hints := ResolvePathHintsFromDir(dir, []string{absTarget, filepath.Join(t.TempDir(), "foreign.go")})
	if len(hints) != 1 || hints[0].Component != "desk" {
		t.Fatalf("expected desk hint for absolute path inside dir, got %+v", hints)
	}
	if !slices.Equal(hints[0].Matched, []string{"internal/desk/new_file.go"}) {
		t.Fatalf("expected relativized matched path, got %+v", hints[0].Matched)
	}

	// Missing manifest returns nil without error.
	if got := ResolvePathHintsFromDir(t.TempDir(), []string{"internal/desk/writecheck.go"}); len(got) != 0 {
		t.Fatalf("expected nil hints when manifest missing, got %+v", got)
	}
}

func TestFormatPathHintsSummary(t *testing.T) {
	if got := FormatPathHintsSummary(nil); got != "" {
		t.Fatalf("expected empty summary for nil hints, got %q", got)
	}
	summary := FormatPathHintsSummary([]PathHint{
		{
			Component: "desk",
			Code:      []string{"cmd/vrn-desk", "internal/desk"},
			Tests:     []string{"t1_test.go", "t2_test.go", "t3_test.go", "t4_test.go"},
		},
	})
	if !strings.HasPrefix(summary, "path_hints: desk [cmd/vrn-desk, internal/desk]") {
		t.Fatalf("unexpected summary prefix: %q", summary)
	}
	if !strings.Contains(summary, "(tests: t1_test.go, t2_test.go, t3_test.go, +1)") {
		t.Fatalf("expected bounded tests list with +1 overflow, got %q", summary)
	}
}
