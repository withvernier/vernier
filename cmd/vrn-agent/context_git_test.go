package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func captureGitState(t *testing.T, repoDir, workDir string) string {
	t.Helper()
	objDir := checkoutGit(t, repoDir, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	var objects []string
	if err := filepath.WalkDir(objDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(objDir, path)
		if err != nil {
			return err
		}
		objects = append(objects, rel)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(objects)
	return strings.Join([]string{
		"refs=" + checkoutGit(t, repoDir, "for-each-ref", "--format=%(refname) %(objectname)"),
		"head=" + checkoutGit(t, workDir, "rev-parse", "HEAD"),
		"branch=" + checkoutGit(t, workDir, "branch", "--show-current"),
		"index=" + checkoutGit(t, workDir, "ls-files", "--stage"),
		"status=" + checkoutGit(t, workDir, "status", "--porcelain=v1", "--untracked-files=all"),
		"objects=" + strings.Join(objects, ","),
	}, "\n")
}

func writeTestFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
