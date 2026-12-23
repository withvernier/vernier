package coordinator

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func createFakeLinkedWorktree(t *testing.T) (worktreeDir, commonGitDir string) {
	t.Helper()
	root := t.TempDir()
	commonGitDir = filepath.Join(root, "repo", ".git")
	wtGitDir := filepath.Join(commonGitDir, "worktrees", "coord-test")
	worktreeDir = filepath.Join(root, "repo", ".worktrees", "coord-test")
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatalf("mkdir wtGitDir: %v", err)
	}
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatalf("mkdir worktreeDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	return worktreeDir, canonicalPath(commonGitDir)
}

func TestInjectCodexWorktreeAddDir_WorkspaceWriteAndResume(t *testing.T) {
	t.Parallel()
	wtDir, commonGitDir := createFakeLinkedWorktree(t)
	profile := RunnerProfile{Binary: "/opt/homebrew/bin/codex"}

	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "preset_sandbox_before_exec",
			in:   []string{"--sandbox", "workspace-write", "exec", "--json", "-"},
			want: []string{"--sandbox", "workspace-write", "--add-dir", commonGitDir, "exec", "--json", "-"},
		},
		{
			name: "config_sandbox_after_exec",
			in:   []string{"exec", "-c", `sandbox_mode="workspace-write"`, "--json", "-"},
			want: []string{"--add-dir", commonGitDir, "exec", "-c", `sandbox_mode="workspace-write"`, "--json", "-"},
		},
		{
			name: "resume_exec",
			in:   []string{"--sandbox", "workspace-write", "exec", "resume", "sess-1", "--json", "-"},
			want: []string{"--sandbox", "workspace-write", "--add-dir", commonGitDir, "exec", "resume", "sess-1", "--json", "-"},
		},
		{
			name: "already_present_deduped",
			in:   []string{"--add-dir", commonGitDir, "exec", "--json", "-"},
			want: []string{"--add-dir", commonGitDir, "exec", "--json", "-"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := InjectCodexWorktreeAddDir(profile, tc.in, wtDir)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInjectCodexWorktreeAddDir_SkipsReadOnlyNormalRepoAndOtherRunners(t *testing.T) {
	t.Parallel()
	wtDir, _ := createFakeLinkedWorktree(t)
	codexProfile := RunnerProfile{Binary: "codex"}

	readOnlyArgs := [][]string{
		{"--sandbox", "read-only", "exec", "--json", "-"},
		{"-s=read-only", "exec", "--json", "-"},
		{"exec", "-c", `sandbox_mode="read-only"`, "--json", "-"},
		{"exec", "--config=sandbox_mode=read-only", "--json", "-"},
	}
	for _, in := range readOnlyArgs {
		got := InjectCodexWorktreeAddDir(codexProfile, in, wtDir)
		if !slices.Equal(got, in) {
			t.Fatalf("read-only must not inject --add-dir: got %v, want %v", got, in)
		}
	}

	normalRepo := t.TempDir()
	if err := os.Mkdir(filepath.Join(normalRepo, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	in := []string{"--sandbox", "workspace-write", "exec", "--json", "-"}
	if got := InjectCodexWorktreeAddDir(codexProfile, in, normalRepo); !slices.Equal(got, in) {
		t.Fatalf("normal repo with .git dir must not inject --add-dir: got %v", got)
	}

	claudeProfile := RunnerProfile{Binary: "claude"}
	if got := InjectCodexWorktreeAddDir(claudeProfile, in, wtDir); !slices.Equal(got, in) {
		t.Fatalf("non-codex runner must not inject --add-dir: got %v", got)
	}
}
