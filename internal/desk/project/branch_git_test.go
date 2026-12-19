package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadBranchFileUsesCommittedBytes(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if _, err := runProjectGit(t.Context(), repo, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	git("init", "-b", "main", "--template=")
	path := filepath.Join(repo, "policy.yaml")
	const policy = "\nprofile: strict\n\n"
	if err := os.WriteFile(path, []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "policy.yaml")
	git("-c", "user.name=Tester", "-c", "user.email=test@example.invalid", "commit", "-m", "policy")
	if err := os.WriteFile(path, []byte("profile: standard"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", t.TempDir())
	for _, branch := range []string{"main", " refs/heads/main "} {
		raw, err := ReadBranchFile(t.Context(), repo, branch, "policy.yaml")
		if err != nil || string(raw) != policy {
			t.Fatalf("branch %q: got %q, err=%v", branch, raw, err)
		}
	}
	for _, branch := range []string{"", "-p", "refs/heads/-p"} {
		if _, err := ReadBranchFile(t.Context(), repo, branch, "policy.yaml"); err == nil {
			t.Errorf("accepted %q", branch)
		}
	}
}
