package coordinator

import (
	"strings"
	"testing"
)

func TestPromptEvaluatePrioritizesRequiredChecksAndAlwaysPassesTimeout(t *testing.T) {
	t.Parallel()
	heavyDir := t.TempDir()
	seedGoPkgWithTestFiles(t, heavyDir, "internal/coordinator", heavyGoPackageTestFileThreshold)
	seedGoPkgWithTestFiles(t, heavyDir, "internal/desk/orchestration/coordination", heavyGoPackageTestFileThreshold)

	in := PromptInput{
		TaskKey:      "VRN-1396",
		PartKey:      "R2",
		BaseRef:      "main",
		WorktreePath: heavyDir,
		AllowedPaths: []string{
			"internal/coordinator/prompt_commands.go",
			"internal/coordinator/prompt_commands_heavy.go",
			"internal/desk/orchestration/coordination/coordinator_supervisor_lifecycle_test.go",
		},
		RequiredChecks: []string{"go test -race -count=1 ./internal/coordinator -run TestPrompt"},
	}

	gotLocal, gotEval := optimizeHeavyGoCommands(in, resolveProjectTestCmd(in))
	wantLocal := "go vet ./internal/coordinator ./internal/desk/orchestration/coordination"
	wantEval := "go test -race -count=1 ./internal/coordinator -run TestPrompt"
	if gotLocal != wantLocal || gotEval != wantEval {
		t.Fatalf("optimizeHeavyGoCommands = (%q, %q), want (%q, %q)", gotLocal, gotEval, wantLocal, wantEval)
	}

	wantEvalCmd := `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'go test -race -count=1 ./internal/coordinator -run TestPrompt' -cmd 'go test -race -count=1 ./internal/coordinator -run TestPrompt' | jq -c '[.scenario_evidence]')`
	dispatch, err := BuildDispatchPrompt(in)
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	resume, err := BuildResumePrompt(ResumePromptInput{PromptInput: in, HasProviderSession: true})
	if err != nil {
		t.Fatalf("BuildResumePrompt: %v", err)
	}
	for _, rendered := range []string{dispatch, resume} {
		if !strings.Contains(rendered, wantEvalCmd) {
			t.Fatalf("prompt missing targeted evaluate command %q:\n%s", wantEvalCmd, rendered)
		}
		if strings.Contains(rendered, "go test -race -timeout 180s") {
			t.Fatalf("prompt must not fall back to broad heavy package command when targeted required_checks exist:\n%s", rendered)
		}
	}
}

func TestPromptEvaluateFallbackWithoutRequiredChecksUsesExplicitTimeout(t *testing.T) {
	t.Parallel()
	heavyDir := t.TempDir()
	seedGoPkgWithTestFiles(t, heavyDir, "internal/desk", heavyGoPackageTestFileThreshold)

	cases := []struct {
		name         string
		worktree     string
		paths        []string
		checks       []string
		wantEvalCmd  string
		wantLocalCmd string
	}{
		{
			name:         "no required checks on heavy package keeps safe fallback with -timeout 5m",
			worktree:     heavyDir,
			paths:        []string{"internal/desk/db.go"},
			wantLocalCmd: "go vet ./internal/desk",
			wantEvalCmd:  `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'VRN-1396 R2 verification' -cmd 'go test -race -timeout 180s ./internal/desk' | jq -c '[.scenario_evidence]')`,
		},
		{
			name:         "no required checks on default package keeps safe fallback with -timeout 5m",
			paths:        []string{"internal/coordinator/prompt_commands.go"},
			wantLocalCmd: "go test -race ./internal/coordinator",
			wantEvalCmd:  `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'VRN-1396 R2 verification' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		},
		{
			name:         "descriptive prose required checks do not override fallback command",
			paths:        []string{"internal/coordinator/prompt_commands.go"},
			checks:       []string{"Контрольный кейс проходит", "Verify fallback timeout"},
			wantLocalCmd: "go test -race ./internal/coordinator",
			wantEvalCmd:  `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'Контрольный кейс проходит' -scenario 'Verify fallback timeout' -cmd 'go test -race ./internal/coordinator' | jq -c '.evidence')`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := PromptInput{
				TaskKey:        "VRN-1396",
				PartKey:        "R2",
				BaseRef:        "main",
				WorktreePath:   tc.worktree,
				AllowedPaths:   tc.paths,
				RequiredChecks: tc.checks,
			}
			prompt, err := BuildDispatchPrompt(in)
			if err != nil {
				t.Fatalf("BuildDispatchPrompt: %v", err)
			}
			if !strings.Contains(prompt, tc.wantLocalCmd) {
				t.Fatalf("prompt missing local cmd %q:\n%s", tc.wantLocalCmd, prompt)
			}
			if !strings.Contains(prompt, tc.wantEvalCmd) {
				t.Fatalf("prompt missing fallback evaluate cmd %q:\n%s", tc.wantEvalCmd, prompt)
			}
		})
	}
}

func TestPromptEvaluateRequiredChecksCombinationsAndEdgeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		checks   []string
		explicit string
		wantEval string
	}{
		{
			name:     "backtick wrapped required check command is normalized",
			checks:   []string{"`go test -race ./internal/coordinator -run TestPrompt`"},
			wantEval: "go test -race ./internal/coordinator -run TestPrompt",
		},
		{
			name:     "mixed prose and executable required checks uses only executable command",
			checks:   []string{"Контрольный кейс без регрессий", "go test -race ./internal/coordinator -run TestPrompt"},
			wantEval: "go test -race ./internal/coordinator -run TestPrompt",
		},
		{
			name:     "multiple executable checks chain cleanly and wrap subdir cd in subshell",
			checks:   []string{"go test -race ./internal/coordinator -run TestPrompt", "cd web && bun test", "go test -race ./internal/coordinator -run TestPrompt"},
			wantEval: "go test -race ./internal/coordinator -run TestPrompt && (cd web && bun test)",
		},
		{
			name:     "recursive vrn agent evaluate inside required checks is ignored",
			checks:   []string{"vrn agent evaluate -ref HEAD -cmd 'go test ./...'"},
			wantEval: "go test -race ./internal/coordinator ./internal/desk",
		},
		{
			name:     "explicit TestCmd takes precedence over required checks",
			checks:   []string{"go test -race ./internal/coordinator -run TestPrompt"},
			explicit: "make lint-critical",
			wantEval: "make lint-critical",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := PromptInput{
				TaskKey:        "VRN-1396",
				PartKey:        "R2",
				BaseRef:        "main",
				AllowedPaths:   []string{"internal/coordinator/a.go", "internal/desk/b.go"},
				RequiredChecks: tc.checks,
				TestCmd:        tc.explicit,
			}
			_, gotEval := optimizeHeavyGoCommands(in, resolveProjectTestCmd(in))
			if gotEval != tc.wantEval {
				t.Fatalf("optimizeHeavyGoCommands eval = %q, want %q", gotEval, tc.wantEval)
			}
		})
	}
}

func TestPromptEvaluateTimeoutScalingFromCmd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		testCmd string
		want    string
	}{
		{
			name:    "default timeout when cmd has no timeout flag",
			testCmd: "go test -race ./internal/coordinator",
			want:    "-timeout 5m",
		},
		{
			name:    "default timeout when cmd timeout is within 5m",
			testCmd: "go test -race -timeout 180s ./internal/desk",
			want:    "-timeout 5m",
		},
		{
			name:    "extends evaluate timeout above embedded cmd timeout",
			testCmd: "go test -race -timeout 10m ./internal/desk",
			want:    "-timeout 10m30s",
		},
		{
			name:    "extends evaluate timeout for equals syntax and caps at 1h",
			testCmd: "go test -race -timeout=2h ./internal/desk",
			want:    "-timeout 60m",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := formatEvaluateScenarioCmd("VRN-1396", "R2", []string{"check"}, tc.testCmd)
			if !strings.Contains(got, "vrn agent evaluate -ref HEAD "+tc.want+" ") {
				t.Fatalf("formatEvaluateScenarioCmd = %q, want timeout flag %q", got, tc.want)
			}
		})
	}
}
