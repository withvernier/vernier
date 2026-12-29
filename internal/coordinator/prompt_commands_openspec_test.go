package coordinator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPromptCommandsFormatLocalVerifyChainCmdOpenSpec(t *testing.T) {
	t.Parallel()

	withoutOpenSpec := t.TempDir()
	withOpenSpec := t.TempDir()
	if err := os.Mkdir(filepath.Join(withOpenSpec, "openspec"), 0o755); err != nil {
		t.Fatalf("mkdir openspec: %v", err)
	}
	withOpenSpecFile := t.TempDir()
	if err := os.WriteFile(filepath.Join(withOpenSpecFile, "openspec"), []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("write openspec file: %v", err)
	}

	cases := []struct {
		name         string
		testCmd      string
		baseRef      string
		worktreePath string
		want         string
	}{
		{
			name:         "without openspec dir omits reflexion",
			testCmd:      "go test -race ./internal/coordinator",
			baseRef:      "main",
			worktreePath: withoutOpenSpec,
			want:         "go test -race ./internal/coordinator && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
		{
			name:         "without openspec dir keeps subshell for cd test command",
			testCmd:      "cd web && bun test",
			baseRef:      "main",
			worktreePath: withoutOpenSpec,
			want:         "(cd web && bun test) && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
		{
			name:         "with openspec dir preserves reflexion unchanged",
			testCmd:      "go test -race ./internal/coordinator",
			baseRef:      "main",
			worktreePath: withOpenSpec,
			want:         "go test -race ./internal/coordinator && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
		{
			name:         "regular openspec file omits reflexion",
			testCmd:      "go test -race ./...",
			baseRef:      "main",
			worktreePath: withOpenSpecFile,
			want:         "go test -race ./... && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
		{
			name:         "empty worktree path keeps reflexion fallback",
			testCmd:      "go test -race ./...",
			baseRef:      "main",
			worktreePath: "",
			want:         "go test -race ./... && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
		{
			name:         "missing worktree path keeps reflexion fallback",
			testCmd:      "go test -race ./...",
			baseRef:      "main",
			worktreePath: filepath.Join(withoutOpenSpec, "does-not-exist"),
			want:         "go test -race ./... && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatLocalVerifyChainCmd(tc.testCmd, tc.baseRef, tc.worktreePath); got != tc.want {
				t.Fatalf("formatLocalVerifyChainCmd(%q, %q, %q) = %q, want %q", tc.testCmd, tc.baseRef, tc.worktreePath, got, tc.want)
			}
		})
	}
}

func TestPromptCommandsDispatchAndResumeOpenSpecReflexion(t *testing.T) {
	t.Parallel()

	withoutOpenSpec := t.TempDir()
	seedPromptRepoFiles(t, withoutOpenSpec, []string{"go.mod", "pkg/app.go"})

	withOpenSpec := t.TempDir()
	seedPromptRepoFiles(t, withOpenSpec, []string{"go.mod", "pkg/app.go"})
	if err := os.Mkdir(filepath.Join(withOpenSpec, "openspec"), 0o755); err != nil {
		t.Fatalf("mkdir openspec: %v", err)
	}

	const reflexionCmd = "vrn agent arch check -reflexion -strict"

	cases := []struct {
		name          string
		worktreePath  string
		wantChain     string
		wantReflexion bool
	}{
		{
			name:          "repo without openspec omits reflexion in dispatch and resume",
			worktreePath:  withoutOpenSpec,
			wantChain:     "go test -race ./pkg && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
			wantReflexion: false,
		},
		{
			name:          "repo with openspec keeps reflexion in dispatch and resume",
			worktreePath:  withOpenSpec,
			wantChain:     "go test -race ./pkg && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
			wantReflexion: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := PromptInput{
				TaskKey:      "VRN-1394",
				PartKey:      "R2",
				BaseRef:      "main",
				WorktreePath: tc.worktreePath,
				AllowedPaths: []string{"pkg/app.go"},
			}
			dispatch, err := BuildDispatchPrompt(in)
			if err != nil {
				t.Fatalf("BuildDispatchPrompt: %v", err)
			}
			resumeNative, err := BuildResumePrompt(ResumePromptInput{PromptInput: in, HasProviderSession: true})
			if err != nil {
				t.Fatalf("BuildResumePrompt(native): %v", err)
			}
			resumeFallback, err := BuildResumePrompt(ResumePromptInput{PromptInput: in, HasProviderSession: false})
			if err != nil {
				t.Fatalf("BuildResumePrompt(fallback): %v", err)
			}

			for label, rendered := range map[string]string{
				"dispatch":        dispatch,
				"resume-native":   resumeNative,
				"resume-fallback": resumeFallback,
			} {
				if !strings.Contains(rendered, tc.wantChain) {
					t.Fatalf("%s prompt missing expected chain %q:\n%s", label, tc.wantChain, rendered)
				}
				if got := strings.Contains(rendered, reflexionCmd); got != tc.wantReflexion {
					t.Fatalf("%s prompt contains reflexion = %v, want %v:\n%s", label, got, tc.wantReflexion, rendered)
				}
			}
		})
	}
}
