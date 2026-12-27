package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/integration"
)

const testDerivedBatchPolicyYAML = "version: 1\nprofile: standard\nderived_paths:\n  - paths:\n      - \"gen/\"\n    regen: \"cat src/main.txt src/a.txt src/b.txt > gen/out.txt\"\n"

func (f *mergeFixture) acceptFilesOnWorktree(
	t *testing.T,
	title, branch, baseRef string,
	files map[string]string,
	planPaths []string,
) (string, string, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(branch, "/", "-"))
	f.git("worktree", "add", "-b", branch, wtPath, baseRef)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	baseSHA := runGitAt(t, wtPath, "rev-parse", "HEAD")

	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: planPaths}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)

	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wtPath, Branch: branch, SHA: baseSHA}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)

	for rel, content := range files {
		full := filepath.Join(wtPath, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitAt(t, wtPath, "add", rel)
	}
	runGitAt(t, wtPath, "commit", "-m", "feat: "+title)
	sha := runGitAt(t, wtPath, "rev-parse", "HEAD")

	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: wtPath, Branch: branch, Run: run, SHA: sha, Body: "verified " + title}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatalf("expected %s to be merge_due, got %s", title, current().State)
	}
	return id, sha, wtPath
}

func seedDerivedBatchBase(t *testing.T, policyYAML string) (*mergeFixture, string, string) {
	t.Helper()
	f, policyDir := newIsolatedMergeFixture(t)
	repo := f.app.repos[f.app.project]
	git := f.git

	writeRepoFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("switch", "main")
	writeRepoFile("src/main.txt", "main-base\n")
	writeRepoFile("src/a.txt", "a-base\n")
	writeRepoFile("src/b.txt", "b-base\n")
	writeRepoFile("src/shared.go", "package src\n// base\n")
	writeRepoFile("gen/out.txt", "base-gen\n")
	git("add", "src/main.txt", "src/a.txt", "src/b.txt", "src/shared.go", "gen/out.txt")
	if policyYAML != "" {
		writeRepoFile(".vernier/policy.yaml", policyYAML)
		git("add", ".vernier/policy.yaml")
	}
	git("commit", "-m", "seed derived batch base")
	baseMain := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)
	return f, policyDir, baseMain
}

func TestMergeBatchDerivedAndBisectCrossBranch(t *testing.T) {
	f, policyDir, baseMain := seedDerivedBatchBase(t, testDerivedBatchPolicyYAML)
	repo := f.app.repos[f.app.project]
	git := f.git

	_, shaA, _ := f.acceptFilesOnWorktree(t, "derived A", "feat/da", baseMain, map[string]string{
		"src/a.txt": "a-v2\n", "gen/out.txt": "stale-a\n",
	}, []string{"src/a.txt", "gen/out.txt"})
	_, shaB, _ := f.acceptFilesOnWorktree(t, "derived B", "feat/db", baseMain, map[string]string{
		"src/b.txt": "b-v2\n", "gen/out.txt": "stale-b\n",
	}, []string{"src/b.txt", "gen/out.txt"})

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "src/main.txt"), []byte("main-v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "src/main.txt")
	git("commit", "-m", "main advance source")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("init OOB cursor: %v", err)
	}
	f.read(t)

	verifyCmd := `test -f gen/out.txt && ! grep -q "<<<<<<" gen/out.txt && grep -q "main-v2" gen/out.txt && grep -q "a-v2" gen/out.txt && grep -q "b-v2" gen/out.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, nil)

	resp, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: repo.Key, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/da", "feat/db"}, Confirm: true,
	})
	if err != nil {
		t.Fatalf("MergeBatchFromMail with derived_paths conflict failed: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.SelfHealed || resp.MergedCount != 2 || resp.RequestCount != 2 {
		t.Fatalf("unexpected MergeBatchResponse: %+v", resp)
	}
	if got := git("show", "main:gen/out.txt"); got != "main-v2\na-v2\nb-v2" {
		t.Fatalf("main:gen/out.txt = %q, want main-v2\\na-v2\\nb-v2", got)
	}
	newMain := git("rev-parse", "main")
	if !repo.Contains(t.Context(), shaA, newMain) || !repo.Contains(t.Context(), shaB, newMain) {
		t.Fatalf("main %s missing merged commits %s / %s", newMain, shaA, shaB)
	}
	f.read(t)
	for _, task := range f.Tasks {
		if task.State != "evidence_complete" {
			t.Fatalf("task %s state = %q, want evidence_complete", task.ID, task.State)
		}
	}
	assertDerivedBatchZeroOOBAlerts(t, f, targetHead, newMain, 2)
}

func assertDerivedBatchZeroOOBAlerts(t *testing.T, f *mergeFixture, oldMain, newMain string, wantCommits int) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	chain := strings.Fields(f.git("rev-list", "--first-parent", "--reverse", oldMain+".."+newMain))
	if len(chain) != wantCommits {
		t.Fatalf("expected %d first-parent commits on %s..%s, got %d (%v)", wantCommits, oldMain, newMain, len(chain), chain)
	}
	q := dbgen.New(f.app.db)
	for _, sha := range chain {
		tracked, err := q.OOBCommitAlreadyTracked(t.Context(), dbgen.OOBCommitAlreadyTrackedParams{
			Repo: repo.Key, Branch: repo.Branch, CommitSha: sha,
		})
		if err != nil || !tracked {
			t.Fatalf("batch commit %s missing from harness_merge_log (tracked=%v err=%v)", sha, tracked, err)
		}
	}
	if err := f.app.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatalf("observeGit: %v", err)
	}
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("observeOutOfBandCommits: %v", err)
	}
	var oobCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatalf("count git_oob_commit: %v", err)
	}
	if oobCount != 0 {
		t.Fatalf("derived batch merge created %d false-positive git_oob_commit rows", oobCount)
	}
}

func TestMergeBatchDerivedAndBisectMainConflict(t *testing.T) {
	f, policyDir, baseMain := seedDerivedBatchBase(t, testDerivedBatchPolicyYAML)
	repo := f.app.repos[f.app.project]
	git := f.git

	_, shaA, _ := f.acceptFilesOnWorktree(t, "derived main A", "feat/dma", baseMain, map[string]string{
		"src/a.txt": "a-main-v2\n", "gen/out.txt": "a-gen\n",
	}, []string{"src/a.txt", "gen/out.txt"})
	_, shaB, _ := f.acceptFilesOnWorktree(t, "derived main B", "feat/dmb", baseMain, map[string]string{
		"src/b.txt": "b-main-v2\n", "gen/out.txt": "b-gen\n",
	}, []string{"src/b.txt", "gen/out.txt"})

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "src/main.txt"), []byte("main-v3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "gen/out.txt"), []byte("main-gen\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "src/main.txt", "gen/out.txt")
	git("commit", "-m", "main advance source and derived")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	verifyCmd := `test -f gen/out.txt && grep -q "main-v3" gen/out.txt && grep -q "a-main-v2" gen/out.txt && grep -q "b-main-v2" gen/out.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, nil)

	resp, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: repo.Key, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/dma", "feat/dmb"}, Confirm: true,
	})
	if err != nil {
		t.Fatalf("MergeBatchFromMail with main derived_paths conflict failed: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.MergedCount != 2 {
		t.Fatalf("unexpected MergeBatchResponse: %+v", resp)
	}
	if got := git("show", "main:gen/out.txt"); got != "main-v3\na-main-v2\nb-main-v2" {
		t.Fatalf("main:gen/out.txt = %q, want main-v3\\na-main-v2\\nb-main-v2", got)
	}
	newMain := git("rev-parse", "main")
	if !repo.Contains(t.Context(), shaA, newMain) || !repo.Contains(t.Context(), shaB, newMain) {
		t.Fatalf("main %s missing merged commits", newMain)
	}
}

func TestMergeBatchDerivedAndBisectSourceConflictFailClosed(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "regen-ran")
	policyYAML := "version: 1\nprofile: standard\nderived_paths:\n  - paths:\n      - \"gen/\"\n    regen: \"touch " + marker + " && cat src/main.txt src/a.txt src/b.txt > gen/out.txt\"\n"
	f, policyDir, baseMain := seedDerivedBatchBase(t, policyYAML)
	repo := f.app.repos[f.app.project]
	git := f.git

	_, _, _ = f.acceptFilesOnWorktree(t, "source conflict A", "feat/sca", baseMain, map[string]string{
		"collision": "file-version\n", "gen/out.txt": "gen-a\n",
	}, []string{"collision", "gen/out.txt"})
	_, _, _ = f.acceptFilesOnWorktree(t, "source conflict B", "feat/scb", baseMain, map[string]string{
		"collision/child.txt": "dir-version\n", "gen/out.txt": "gen-b\n",
	}, []string{"collision/child.txt", "gen/out.txt"})

	targetHead := git("rev-parse", "main")
	f.read(t)
	writeDerivedPolicy(t, policyDir, repo.Key, "true", nil)

	_, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: repo.Key, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/sca", "feat/scb"}, Confirm: true,
	})
	if err == nil {
		t.Fatal("expected fail-closed error on source conflict outside derived_paths")
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatal("derived_paths regen must NOT execute when a source file conflicts")
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("main moved despite non-derived source conflict")
	}
}

func TestMergeBatchDerivedAndBisectSelfHealEvalCulprit(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	_, sha1, wt1 := f.acceptOnWorktree(t, "heal ok 1", "feat/sh1", "sh1.txt", "ok 1\n", baseMain)
	_, sha2, wt2 := f.acceptOnWorktree(t, "heal ok 2", "feat/sh2", "sh2.txt", "ok 2\n", baseMain)
	_, sha3, wt3 := f.acceptOnWorktree(t, "heal bad 3", "feat/sh3", "sh3_bad.txt", "bad 3\n", baseMain)

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main diverge for self-heal")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatalf("init OOB cursor: %v", err)
	}
	f.read(t)

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test ! -f sh3_bad.txt"}`)
	payload := batchPayload(f.Rev, repo.Key, targetHead, []map[string]any{
		{"source": "feat/sh1", "sha": sha1},
		{"source": "feat/sh2", "sha": sha2},
		{"source": "feat/sh3", "sha": sha3},
	})
	payload["self_heal"] = true
	payload["cleanup_worktree"] = true

	rec := postMergeBatch(t, f, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/git/merge-batch self_heal HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resp integration.MergeBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode MergeBatchResponse: %v", err)
	}
	if !resp.Merged || !resp.Verified || !resp.SelfHealed || resp.MergedCount != 2 || resp.RequestCount != 2 {
		t.Fatalf("unexpected self-healed response: %+v", resp)
	}
	if len(resp.SkippedItems) != 1 || resp.SkippedItems[0].Source != "feat/sh3" || !strings.Contains(resp.Diagnostic, "feat/sh3") {
		t.Fatalf("unexpected skipped/diagnostic: skipped=%+v diag=%q", resp.SkippedItems, resp.Diagnostic)
	}

	newMain := git("rev-parse", "main")
	if !repo.Contains(t.Context(), sha1, newMain) || !repo.Contains(t.Context(), sha2, newMain) || repo.Contains(t.Context(), sha3, newMain) {
		t.Fatalf("unexpected commit containment on main %s", newMain)
	}
	f.read(t)
	if f.Tasks[0].State != "evidence_complete" || f.Tasks[1].State != "evidence_complete" || f.Tasks[2].State != "merge_due" {
		t.Fatalf("unexpected task states: %s, %s, %s", f.Tasks[0].State, f.Tasks[1].State, f.Tasks[2].State)
	}
	for _, wt := range []string{wt1, wt2} {
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Fatalf("expected passed worktree %s to be cleaned up, stat err=%v", wt, err)
		}
	}
	if _, err := os.Stat(wt3); err != nil {
		t.Fatalf("expected culprit worktree %s to remain intact, stat err=%v", wt3, err)
	}
	assertBatchMergeZeroOOBAlerts(t, f, targetHead, newMain, 2)
}

func TestMergeBatchDerivedAndBisectSelfHealFailClosed(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	_, _, _ = f.acceptOnWorktree(t, "inter A", "feat/ia", "ia.txt", "a\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "inter B", "feat/ib", "ib.txt", "b\n", baseMain)
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "main diverge interaction")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	req := integration.MergeBatchRequest{
		Rev: f.Rev, Repo: repo.Key, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/ia", "feat/ib"}, Confirm: true, SelfHeal: true,
	}

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"sh -c 'if [ -f ia.txt ] && [ -f ib.txt ]; then exit 1; fi'"}`)
	_, err := f.app.mergeService().MergeBatchFromMail(t.Context(), req)
	if err == nil || git("rev-parse", "main") != targetHead || !strings.Contains(err.Error(), "конфликт взаимодействия") {
		t.Fatalf("expected fail-closed interaction conflict, err=%v head=%s", err, git("rev-parse", "main"))
	}

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"exit 1"}`)
	_, err = f.app.mergeService().MergeBatchFromMail(t.Context(), req)
	if err == nil || git("rev-parse", "main") != targetHead {
		t.Fatalf("expected fail-closed when all branches fail, err=%v head=%s", err, git("rev-parse", "main"))
	}
}

func TestMergeBatchDerivedAndBisectSelfHealWithDerivedPaths(t *testing.T) {
	f, policyDir, baseMain := seedDerivedBatchBase(t, testDerivedBatchPolicyYAML)
	repo := f.app.repos[f.app.project]
	git := f.git

	_, shaA, _ := f.acceptFilesOnWorktree(t, "combo A", "feat/ca", baseMain, map[string]string{
		"src/a.txt": "combo-a\n", "gen/out.txt": "stale-ca\n",
	}, []string{"src/a.txt", "gen/out.txt"})
	_, shaB, _ := f.acceptFilesOnWorktree(t, "combo B", "feat/cb", baseMain, map[string]string{
		"src/b.txt": "combo-b\n", "gen/out.txt": "stale-cb\n",
	}, []string{"src/b.txt", "gen/out.txt"})
	_, shaBad, _ := f.acceptFilesOnWorktree(t, "combo bad", "feat/cbad", baseMain, map[string]string{
		"bad_flag.txt": "fail\n",
	}, []string{"bad_flag.txt"})

	targetHead := git("rev-parse", "main")
	f.read(t)
	codeBad := fmt.Sprintf("VRN-%d", f.Tasks[2].Number)

	verifyCmd := `test ! -f bad_flag.txt && test -f gen/out.txt && ! grep -q "<<<<<<" gen/out.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, nil)

	resp, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev: f.Rev, Repo: repo.Key, Target: "main", TargetHead: targetHead,
		Sources: []string{"feat/ca", "feat/cb", "feat/cbad"}, Confirm: true, SelfHeal: true,
	})
	if err != nil {
		t.Fatalf("MergeBatchFromMail self_heal + derived_paths failed: %v", err)
	}
	if !resp.Merged || !resp.Verified || !resp.SelfHealed || resp.MergedCount != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(resp.SkippedItems) != 1 || resp.SkippedItems[0].Source != "feat/cbad" || !strings.Contains(resp.Diagnostic, codeBad) {
		t.Fatalf("unexpected skipped/diagnostic: skipped=%+v diag=%q", resp.SkippedItems, resp.Diagnostic)
	}
	if got := git("show", "main:gen/out.txt"); got != "main-base\ncombo-a\ncombo-b" {
		t.Fatalf("main:gen/out.txt = %q, want main-base\\ncombo-a\\ncombo-b", got)
	}
	newMain := git("rev-parse", "main")
	if !repo.Contains(t.Context(), shaA, newMain) || !repo.Contains(t.Context(), shaB, newMain) || repo.Contains(t.Context(), shaBad, newMain) {
		t.Fatalf("unexpected commit containment on main %s", newMain)
	}
}
