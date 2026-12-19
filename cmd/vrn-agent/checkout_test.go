package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func checkoutGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	opts := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}
	cmd := exec.CommandContext(t.Context(), "git", append(opts, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestInspectCheckout(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, dir, "init", "--template=", "-b", "main")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	check := func(branch, head string, dirty, staged bool) {
		t.Helper()
		got, err := inspectCheckout(t.Context(), link, sub)
		want := object{"root": root, "branch": branch, "head": head, "dirty": dirty, "staged": staged}
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("checkout (-want +got):\n%s", diff)
		}
	}
	check("main", "", false, false)
	file := filepath.Join(dir, "file\n# branch.head wrong")
	if err := os.WriteFile(file, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	check("main", "", true, false)
	checkoutGit(t, dir, "add", "--", filepath.Base(file))
	check("main", "", true, true)
	checkoutGit(t, dir, "commit", "-m", "init")
	head := checkoutGit(t, dir, "rev-parse", "HEAD")
	check("main", head, false, false)
	checkoutGit(t, dir, "switch", "--detach")
	check("", head, false, false)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("", head, true, false)
	checkoutGit(t, dir, "add", "-u")
	check("", head, true, true)
}

func TestInspectCheckoutBoundaries(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for _, path := range []string{dir, other} {
		checkoutGit(t, path, "init", "--template=", "-b", "main")
	}
	checkoutGit(t, dir, "config", "core.fsmonitor", "touch monitor-ran")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, "bad"))
	if got, err := inspectCheckout(t.Context(), dir, other); err == nil || got != nil {
		t.Fatal("foreign repo accepted")
	}
	if _, err := inspectCheckout(t.Context(), dir, dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"monitor-ran", ".git/index", ".git/index.lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected file %s: %v", name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := inspectCheckout(ctx, dir, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestInspectCheckoutNoLocalFilters(t *testing.T) {
	dir := t.TempDir()
	checkoutGit(t, dir, "init", "--template=", "-b", "main")
	for name, contents := range map[string]string{".gitattributes": "file filter=local\n", "file": "initial"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkoutGit(t, dir, "add", "--", ".gitattributes", "file")
	checkoutGit(t, dir, "commit", "-m", "init")
	checkoutGit(t, dir, "config", "filter.local.clean", "touch filter-ran && cat")
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := inspectCheckout(t.Context(), dir, dir)
	if err != nil || snapshot["dirty"] != true || snapshot["staged"] != false {
		t.Fatalf("inspectCheckout = %v, %v", snapshot, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "filter-ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected local filter: %v", err)
	}
}
