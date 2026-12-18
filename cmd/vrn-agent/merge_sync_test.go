package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setupMergeSyncRepo(t *testing.T) (mainDir, wtDir string, gitRun func(dir string, args ...string) string) {
	t.Helper()
	base := t.TempDir()
	mainDir = filepath.Join(base, "repo")
	wtDir = filepath.Join(base, "wt-feat")
	if err := os.MkdirAll(mainDir, 0700); err != nil {
		t.Fatal(err)
	}
	gitRun = func(dir string, args ...string) string {
		t.Helper()
		return checkoutGit(t, dir, args...)
	}
	gitRun(mainDir, "init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(mainDir, "shared.txt"), []byte("line1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "add", "shared.txt")
	gitRun(mainDir, "commit", "-m", "init")
	gitRun(mainDir, "worktree", "add", "-b", "feat/sync", wtDir, "main")
	return mainDir, wtDir, gitRun
}

func runMergeSyncCLI(args ...string) (object, string, error) {
	var out bytes.Buffer
	full := append([]string{"merge-sync"}, args...)
	err := run(context.Background(), full, strings.NewReader(""), &out)
	raw := strings.TrimSpace(out.String())
	if raw == "" {
		return nil, raw, err
	}
	var parsed object
	_ = json.Unmarshal([]byte(raw), &parsed)
	return parsed, raw, err
}

func TestMergeSyncCleanDiverged(t *testing.T) {
	mainDir, wtDir, gitRun := setupMergeSyncRepo(t)

	// Advance main on main.txt and feat/sync on feat.txt.
	if err := os.WriteFile(filepath.Join(mainDir, "main.txt"), []byte("main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "add", "main.txt")
	gitRun(mainDir, "commit", "-m", "main change")

	if err := os.WriteFile(filepath.Join(wtDir, "feat.txt"), []byte("feat\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtDir, "add", "feat.txt")
	gitRun(wtDir, "commit", "-m", "feat change")

	res, raw, err := runMergeSyncCLI("--dir", wtDir, "--target", "main")
	if err != nil {
		t.Fatalf("clean merge-sync failed: %v (out=%s)", err, raw)
	}
	if res["status"] != "synced" || res["branch"] != "feat/sync" || res["target"] != "main" {
		t.Fatalf("unexpected clean merge-sync result: %+v", res)
	}
	head := gitRun(wtDir, "rev-parse", "HEAD")
	if res["head"] != head {
		t.Fatalf("head mismatch: got %v want %s", res["head"], head)
	}
	if data, err := os.ReadFile(filepath.Join(wtDir, "main.txt")); err != nil || string(data) != "main\n" {
		t.Fatalf("expected main.txt merged into worktree: %q %v", data, err)
	}
}

func TestMergeSyncConflictMarkersAndContinue(t *testing.T) {
	mainDir, wtDir, gitRun := setupMergeSyncRepo(t)

	if err := os.WriteFile(filepath.Join(mainDir, "shared.txt"), []byte("main version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "add", "shared.txt")
	gitRun(mainDir, "commit", "-m", "main conflict edit")

	if err := os.WriteFile(filepath.Join(wtDir, "shared.txt"), []byte("feat version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtDir, "add", "shared.txt")
	gitRun(wtDir, "commit", "-m", "feat conflict edit")

	// 1. Initial merge-sync hits conflict and returns JSON + error.
	res, raw, err := runMergeSyncCLI("--dir", wtDir, "--target", "main")
	if err == nil {
		t.Fatalf("expected conflict error, got nil (out=%s)", raw)
	}
	if res["status"] != "conflict" {
		t.Fatalf("expected conflict status, got %+v", res)
	}
	conflicts, _ := res["conflicts"].([]any)
	if len(conflicts) != 1 || conflicts[0] != "shared.txt" {
		t.Fatalf("unexpected conflicts list: %+v", res["conflicts"])
	}

	// 2. --continue before git add fails because file is still unmerged.
	res, _, err = runMergeSyncCLI("--dir", wtDir, "--continue")
	if err == nil || res["status"] != "conflict" {
		t.Fatalf("expected unmerged conflict rejection, got res=%+v err=%v", res, err)
	}

	// 3. Stage file while conflict markers still remain -> rejected with conflict_markers!
	gitRun(wtDir, "add", "shared.txt")
	res, raw, err = runMergeSyncCLI("--dir", wtDir, "--continue")
	if err == nil || res["status"] != "conflict_markers" {
		t.Fatalf("expected conflict_markers rejection, got res=%+v raw=%s err=%v", res, raw, err)
	}
	markers, _ := res["marker_files"].([]any)
	if len(markers) == 0 || !strings.HasPrefix(markers[0].(string), "shared.txt:") {
		t.Fatalf("expected shared.txt:line in marker_files, got %+v", res["marker_files"])
	}
	if !hasMergeHead(context.Background(), wtDir) {
		t.Fatal("MERGE_HEAD should remain intact after rejected --continue")
	}

	// 4. Also add a binary file containing NUL + "<<<<<<<" bytes; scanner must skip binary files.
	if err := os.WriteFile(filepath.Join(wtDir, "blob.bin"), []byte("\x00<<<<<<<binary\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtDir, "add", "blob.bin")

	// 5. Resolve markers cleanly, stage, and --continue succeeds.
	if err := os.WriteFile(filepath.Join(wtDir, "shared.txt"), []byte("resolved version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtDir, "add", "shared.txt")
	res, raw, err = runMergeSyncCLI("--dir", wtDir, "--target", "main", "--continue")
	if err != nil || res["status"] != "synced" {
		t.Fatalf("expected synced after marker cleanup, got res=%+v raw=%s err=%v", res, raw, err)
	}
	if hasMergeHead(context.Background(), wtDir) {
		t.Fatal("MERGE_HEAD should be cleared after successful --continue")
	}
}

func TestMergeSyncAbort(t *testing.T) {
	mainDir, wtDir, gitRun := setupMergeSyncRepo(t)

	if err := os.WriteFile(filepath.Join(mainDir, "shared.txt"), []byte("main side\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "add", "shared.txt")
	gitRun(mainDir, "commit", "-m", "main edit")

	if err := os.WriteFile(filepath.Join(wtDir, "shared.txt"), []byte("feat side\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtDir, "add", "shared.txt")
	gitRun(wtDir, "commit", "-m", "feat edit")
	beforeHead := gitRun(wtDir, "rev-parse", "HEAD")

	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--target", "main"); err == nil {
		t.Fatal("expected conflict")
	}

	res, raw, err := runMergeSyncCLI("--dir", wtDir, "--abort")
	if err != nil || res["status"] != "aborted" || res["head"] != beforeHead {
		t.Fatalf("unexpected --abort result: res=%+v raw=%s err=%v", res, raw, err)
	}
	if hasMergeHead(context.Background(), wtDir) {
		t.Fatal("MERGE_HEAD should be gone after --abort")
	}
}

func TestMergeSyncGuardrailsAndTargetAutoDetect(t *testing.T) {
	mainDir, wtDir, gitRun := setupMergeSyncRepo(t)

	// Mutually exclusive --continue and --abort.
	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--continue", "--abort"); err == nil {
		t.Fatal("expected error for --continue + --abort")
	}
	// Running on target branch main is rejected.
	if _, _, err := runMergeSyncCLI("--dir", mainDir, "--target", "main"); err == nil {
		t.Fatal("expected error when running merge-sync on target branch")
	}
	// --abort and --continue without MERGE_HEAD are rejected.
	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--abort"); err == nil {
		t.Fatal("expected error for --abort without active merge")
	}
	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--continue"); err == nil {
		t.Fatal("expected error for --continue without active merge")
	}
	// Dirty working tree rejected.
	dirtyFile := filepath.Join(wtDir, "uncommitted.txt")
	if err := os.WriteFile(dirtyFile, []byte("dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--target", "main"); err == nil {
		t.Fatal("expected error for dirty working tree")
	}
	_ = os.Remove(dirtyFile)

	// Auto-detect custom target branch from vrn-desk /api/state.
	gitRun(mainDir, "branch", "release", "main")
	if err := os.WriteFile(filepath.Join(mainDir, "rel.txt"), []byte("rel\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "switch", "release")
	gitRun(mainDir, "add", "rel.txt")
	gitRun(mainDir, "commit", "-m", "release commit")
	gitRun(mainDir, "switch", "main")

	canonWT, _ := filepath.EvalSymlinks(wtDir)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(object{
			"project": "local",
			"repos":   object{"local": object{"path": mainDir, "branch": "release"}},
			"data": object{
				"rev": 1,
				"tasks": []object{
					{"number": 150, "id": "t1", "branch": "release", "runs": []binding{{ID: 1, Root: canonWT, Branch: "feat/sync"}}},
				},
			},
		})
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var out bytes.Buffer
	err := run(context.Background(), []string{"-port", port, "merge-sync", "-dir", wtDir}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("merge-sync with auto-detected target failed: %v (out=%s)", err, out.String())
	}
	var res object
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res["status"] != "synced" || res["target"] != "release" {
		t.Fatalf("unexpected auto-detected target result: %+v (%v)", res, err)
	}

	// Verify detached HEAD is rejected.
	gitRun(wtDir, "checkout", "--detach", "HEAD")
	if _, _, err := runMergeSyncCLI("--dir", wtDir, "--target", "main"); err == nil {
		t.Fatal("expected detached HEAD rejection")
	}

	// Verify diff3 marker detection helper directly.
	tmp := filepath.Join(t.TempDir(), "diff3.txt")
	_ = os.WriteFile(tmp, []byte("ok\n<<<<<<< HEAD\na\n||||||| base\nb\n=======\nc\n>>>>>>> main\n"), 0600)
	lines, err := fileConflictMarkerLines(tmp)
	if err != nil || !slices.Equal(lines, []int{2, 4, 6, 8}) {
		t.Fatalf("unexpected diff3 marker lines: %v err=%v", lines, err)
	}
}
