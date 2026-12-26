package integration_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func findPlanBySHA(t *testing.T, plans []gitcheck.Integration, sha string) gitcheck.Integration {
	t.Helper()
	for _, p := range plans {
		if p.SHA == sha {
			return p
		}
	}
	t.Fatalf("plan for SHA %s not found in %+v", sha[:7], plans)
	return gitcheck.Integration{}
}

func startPairRangeSession(t *testing.T, f *mergeFixture, title string, paths []string, branch string) (transaction.PairStartResponse, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	wt, base := addTestWorktree(t, repo.Path, branch)
	started, err := f.app.transactions().PairStart(t.Context(), transaction.PairStartRequest{
		Title: title, Paths: paths, Root: wt, Branch: branch, BaseSHA: base, Holder: "dev-op",
	})
	if err != nil {
		t.Fatalf("PairStart(%s): %v", title, err)
	}
	f.read(t)
	return started, wt
}

func mailConfirmForPlan(f *mergeFixture, plan gitcheck.Integration) map[string]any {
	return map[string]any{
		"rev":            f.Rev,
		"repo":           plan.Repo,
		"source":         plan.Source,
		"target":         plan.Target,
		"sha":            plan.SHA,
		"targetHead":     plan.TargetHead,
		"updateCheckout": plan.UpdateCheckout,
		"confirm_l4":     true,
	}
}

func readPlans(t *testing.T, f *mergeFixture) []gitcheck.Integration {
	t.Helper()
	raw, err := f.app.readState(t.Context())
	if err != nil {
		t.Fatalf("readState: %v", err)
	}
	return f.app.mergeService().Integrations(t.Context(), raw)
}

func TestPairMultiCommitAutoMergeAndMailMerge(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	// 1. Single-commit Pair auto-merge.
	s1, wt1 := startPairRangeSession(t, f, "Single auto", []string{"single/"}, "pair/single-auto")
	sha1 := commitFileInWorktree(t, wt1, "single/a.md", "one\n", "single commit")
	fin1, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: s1.RunID, SHA: sha1, Summary: "Single auto", ChecksPassed: true, AutoMerge: true,
	})
	if err != nil || fin1.Status != "accepted" || !fin1.Merged || fin1.MergeKind != "pair" {
		t.Fatalf("single auto-merge failed: %+v, %v", fin1, err)
	}
	if head := f.git("rev-parse", "main"); head != sha1 {
		t.Fatalf("main = %s, want %s", head, sha1)
	}

	// 2. Multi-commit Pair (6 commits) auto-merge.
	s6, wt6 := startPairRangeSession(t, f, "Six auto", []string{"multi/"}, "pair/six-auto")
	var shas6 []string
	for _, rel := range []string{"multi/1.md", "multi/2.md", "multi/3.md", "multi/4.md", "multi/5.md", "multi/6.md"} {
		shas6 = append(shas6, commitFileInWorktree(t, wt6, rel, rel+"\n", "step "+rel))
	}
	tip6 := shas6[len(shas6)-1]
	fin6, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: s6.RunID, SHA: tip6, Summary: "Six commits auto", ChecksPassed: true, AutoMerge: true,
	})
	if err != nil || fin6.Status != "accepted" || !fin6.Merged || fin6.MergeKind != "pair" || fin6.MergeError != "" {
		t.Fatalf("6-commit auto-merge failed: %+v, %v", fin6, err)
	}
	if head := f.git("rev-parse", "main"); head != tip6 {
		t.Fatalf("main = %s, want %s", head, tip6)
	}

	// 3. Multi-commit Pair (4 commits) merged from Mail.
	s4, wt4 := startPairRangeSession(t, f, "Four mail", []string{"mailpair/"}, "pair/four-mail")
	var shas4 []string
	for _, rel := range []string{"mailpair/1.md", "mailpair/2.md", "mailpair/3.md", "mailpair/4.md"} {
		shas4 = append(shas4, commitFileInWorktree(t, wt4, rel, rel+"\n", "mail "+rel))
	}
	tip4 := shas4[len(shas4)-1]
	fin4, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: s4.RunID, SHA: tip4, Summary: "Four commits for mail", ChecksPassed: true, AutoMerge: false,
	})
	if err != nil || fin4.Status != "accepted" || fin4.Merged || !fin4.ReadyToMerge {
		t.Fatalf("4-commit pair finish failed: %+v, %v", fin4, err)
	}
	f.read(t)
	plan4 := findPlanBySHA(t, readPlans(t, f), tip4)
	if !plan4.CanMerge || plan4.MergeMode != gitcheck.MergeModeFastForward || len(plan4.Commits) != 4 {
		t.Fatalf("expected mergeable 4-commit fast-forward plan, got %+v", plan4)
	}
	rec := f.merge(t, mailConfirmForPlan(f, plan4))
	var res struct {
		Merged   bool
		Verified bool
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || !res.Merged || !res.Verified {
		t.Fatalf("mail merge failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if head := f.git("rev-parse", "main"); head != tip4 {
		t.Fatalf("main = %s, want %s", head, tip4)
	}
}

func TestPairRangeMainShiftThreeWayMergeAndConflict(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	repo := f.app.repos[f.app.project]

	// 1. Non-conflicting main shift -> contactless 3-way auto-merge succeeds in TryPairAutoMerge.
	s3, wt3 := startPairRangeSession(t, f, "Three-way pair", []string{"tw/"}, "pair/threeway")
	commitFileInWorktree(t, wt3, "tw/1.md", "one\n", "tw 1")
	commitFileInWorktree(t, wt3, "tw/2.md", "two\n", "tw 2")
	tip3 := commitFileInWorktree(t, wt3, "tw/3.md", "three\n", "tw 3")

	f.git("switch", "main")
	mainShift := commitFileInWorktree(t, repo.Path, "unrelated.txt", "main moved\n", "main shift")

	fin3, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: s3.RunID, SHA: tip3, Summary: "Three commits diverged", ChecksPassed: true, AutoMerge: true,
	})
	if err != nil || fin3.Status != "accepted" || !fin3.Merged || !fin3.ReadyToMerge || fin3.MergeKind != "pair" || fin3.MergeError != "" {
		t.Fatalf("expected diverged pair to auto-merge via contactless 3-way merge: %+v, %v", fin3, err)
	}
	newHead := f.git("rev-parse", "main")
	if newHead == mainShift || newHead == tip3 {
		t.Fatalf("expected 2-parent merge commit on main, got %s", newHead)
	}
	parents := strings.Fields(f.git("rev-list", "--parents", "-n", "1", newHead))
	if len(parents) != 3 || !slices.Contains(parents[1:], mainShift) || !slices.Contains(parents[1:], tip3) {
		t.Fatalf("expected merge commit parents (%s, %s), got %v", mainShift[:7], tip3[:7], parents)
	}
	var logApplied, logSource, logKind string
	if err := f.app.db.QueryRow(t.Context(), `select applied_sha, source_sha, merge_kind from harness_merge_log where task_id=$1 and request_id=$2`,
		fin3.TaskID, fin3.RequestID).Scan(&logApplied, &logSource, &logKind); err != nil {
		t.Fatalf("read harness_merge_log after 3-way pair auto-merge: %v", err)
	}
	if logApplied != newHead || logSource != tip3 || logKind != "pair" {
		t.Fatalf("harness_merge_log = (%s, %s, %s), want (%s, %s, pair)", logApplied, logSource, logKind, newHead, tip3)
	}
	f.read(t)
	if len(f.Tasks) == 0 || f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("expected 3-way pair auto-merge task to reach evidence_complete, got %+v", f.Tasks)
	}
	if gotFiles := f.git("ls-tree", "--name-only", "-r", newHead); !strings.Contains(gotFiles, "unrelated.txt") || !strings.Contains(gotFiles, "tw/3.md") {
		t.Fatalf("merged tree missing files from both sides: %s", gotFiles)
	}

	// 2. Conflicting main shift after acceptance -> TryPairAutoMerge and manual merge blocked without moving main.
	sConf, wtConf := startPairRangeSession(t, f, "Conflict pair", []string{"conf/"}, "pair/conflict")
	commitFileInWorktree(t, wtConf, "conf/data.txt", "pair v1\n", "conf 1")
	commitFileInWorktree(t, wtConf, "conf/extra.txt", "extra\n", "conf 2")
	tipConf := commitFileInWorktree(t, wtConf, "conf/data.txt", "pair v2\n", "conf 3")
	finConf, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: sConf.RunID, SHA: tipConf, Summary: "Conflict pair", ChecksPassed: true, AutoMerge: false,
	})
	if err != nil || finConf.Status != "accepted" {
		t.Fatalf("conflict pair finish failed: %+v, %v", finConf, err)
	}
	f.git("switch", "main")
	conflictMain := commitFileInWorktree(t, repo.Path, "conf/data.txt", "main conflicting\n", "main conflict")
	if merged, autoErr := f.app.mergeService().TryPairAutoMerge(t.Context(), repo, finConf, "pair/conflict", tipConf); merged || autoErr == nil {
		t.Fatalf("expected conflicting TryPairAutoMerge to fail, got merged=%v err=%v", merged, autoErr)
	}
	f.read(t)
	planConf := findPlanBySHA(t, readPlans(t, f), tipConf)
	if planConf.CanMerge || len(planConf.Conflicts) == 0 || len(planConf.Warnings) == 0 {
		t.Fatalf("expected conflict plan, got %+v", planConf)
	}
	f.reject(t, mailConfirmForPlan(f, planConf))
	if head := f.git("rev-parse", "main"); head != conflictMain {
		t.Fatalf("main moved on rejected conflict: %s != %s", head, conflictMain)
	}
}

func acceptRegularCommitOnWorktree(t *testing.T, f *mergeFixture, title, branch, rel, content, fromSHA string) (string, string) {
	t.Helper()
	f.read(t)
	repo := f.app.repos[f.app.project]
	wt := filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	runTestGit(t, repo.Path, "worktree", "add", "-b", branch, wt, fromSHA)
	if resolved, err := filepath.EvalSymlinks(wt); err == nil {
		wt = resolved
	}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: []string{rel}}}}, http.StatusOK)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, http.StatusOK)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wt, Branch: branch, SHA: fromSHA}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	sha := commitFileInWorktree(t, wt, rel, content, title)
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: wt, Branch: branch, Run: run, SHA: sha, Body: title}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, http.StatusOK)
	return wt, sha
}

func TestPairRangeScopedIsolationBlockedAndLegacyStrict(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	repo := f.app.repos[f.app.project]
	base := f.git("rev-parse", "main")

	// 1. Accept 3-commit Pair [c1, c2, c3] on pair/owner (AutoMerge: false).
	sOwn, wtOwn := startPairRangeSession(t, f, "Owner pair", []string{"owner/"}, "pair/owner")
	c1 := commitFileInWorktree(t, wtOwn, "owner/1.md", "1\n", "owner 1")
	c2 := commitFileInWorktree(t, wtOwn, "owner/2.md", "2\n", "owner 2")
	c3 := commitFileInWorktree(t, wtOwn, "owner/3.md", "3\n", "owner 3")
	finOwn, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: sOwn.RunID, SHA: c3, Summary: "Owner 3 commits", ChecksPassed: true, AutoMerge: false,
	})
	if err != nil || finOwn.Status != "accepted" {
		t.Fatalf("owner pair finish failed: %+v, %v", finOwn, err)
	}

	// 2. Another task branching from intermediate SHA c2 MUST NOT treat c2 as accepted.
	// Temporarily align main to c2 to accept b1, then restore main to base to test L4 merge gate.
	f.git("switch", "--detach", base)
	f.git("branch", "-f", "main", c2)
	_, b1 := acceptRegularCommitOnWorktree(t, f, "Borrow intermediate", "feat/borrow", "borrow/x.md", "x\n", c2)
	f.git("branch", "-f", "main", base)
	f.read(t)

	plans := readPlans(t, f)
	ownerPlan := findPlanBySHA(t, plans, c3)
	if !ownerPlan.CanMerge || len(ownerPlan.Commits) != 3 {
		t.Fatalf("expected owner pair plan to remain mergeable, got %+v", ownerPlan)
	}
	borrowPlan := findPlanBySHA(t, plans, b1)
	if borrowPlan.CanMerge || len(borrowPlan.Warnings) == 0 || !strings.Contains(borrowPlan.Warnings[0], "без подтверждённой приёмки") {
		t.Fatalf("expected borrow plan on intermediate SHA %s to be rejected, got %+v", c2[:7], borrowPlan)
	}
	f.reject(t, mailConfirmForPlan(f, borrowPlan))

	// 3. Tampered tree_sha in state projection stops integration with clear reason.
	rawState, err := f.app.readState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	realTree, err := repo.CommitTreeSHA(t.Context(), c3)
	if err != nil {
		t.Fatal(err)
	}
	tamperedState := json.RawMessage(strings.ReplaceAll(string(rawState), realTree, strings.Repeat("0", 40)))
	tamperedPlan := findPlanBySHA(t, f.app.mergeService().Integrations(t.Context(), tamperedState), c3)
	if tamperedPlan.CanMerge || len(tamperedPlan.Warnings) == 0 || !strings.Contains(tamperedPlan.Warnings[0], "tree_sha") {
		t.Fatalf("expected tampered tree_sha warning, got %+v", tamperedPlan)
	}

	// 4. Returned Pair blocks ALL its intermediate commits (including c1, c2, c3 via return_merge).
	f.post(t, Command{Action: "return_merge", Task: sOwn.TaskID, Part: "R1", Reason: "need fixes"}, http.StatusOK)
	f.read(t)
	afterReturn := findPlanBySHA(t, readPlans(t, f), b1)
	if afterReturn.CanMerge || len(afterReturn.Warnings) == 0 || !strings.Contains(afterReturn.Warnings[0], "вернули на доработку") {
		t.Fatalf("expected intermediate commit %s of returned pair to block with return reason, got %+v", c2[:7], afterReturn)
	}
	f.reject(t, mailConfirmForPlan(f, afterReturn))

	// 5. Legacy multi-commit branch without pair_range stays strictly rejected on unapproved parent.
	wtLeg, _ := addTestWorktree(t, repo.Path, "feat/legacy-parent")
	unapprovedParent := commitFileInWorktree(t, wtLeg, "legacy/p1.md", "p1\n", "unapproved parent")
	f.git("branch", "-f", "main", unapprovedParent)
	_, legTip := acceptRegularCommitOnWorktree(t, f, "Legacy child", "feat/legacy-child", "legacy/p2.md", "p2\n", unapprovedParent)
	f.git("branch", "-f", "main", base)
	f.read(t)
	legPlan := findPlanBySHA(t, readPlans(t, f), legTip)
	if legPlan.CanMerge || len(legPlan.Warnings) == 0 || !strings.Contains(legPlan.Warnings[0], unapprovedParent[:7]) {
		t.Fatalf("expected legacy branch without pair_range to stop on %s, got %+v", unapprovedParent[:7], legPlan)
	}
	f.reject(t, mailConfirmForPlan(f, legPlan))

	// 6. History tampering on a fresh Pair branch before auto-merge or Mail merge stops with clear reason.
	sTamp, wtTamp := startPairRangeSession(t, f, "Tamper tip", []string{"tamp/"}, "pair/tamper")
	commitFileInWorktree(t, wtTamp, "tamp/1.md", "1\n", "tamp 1")
	tampTip := commitFileInWorktree(t, wtTamp, "tamp/2.md", "2\n", "tamp 2")
	finTamp, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID: sTamp.RunID, SHA: tampTip, Summary: "Tamper target", ChecksPassed: true, AutoMerge: false,
	})
	if err != nil || finTamp.Status != "accepted" {
		t.Fatalf("tamper pair finish: %+v, %v", finTamp, err)
	}
	_ = commitFileInWorktree(t, wtTamp, "tamp/3.md", "extra\n", "extra commit after finish")
	merged, autoErr := f.app.mergeService().TryPairAutoMerge(t.Context(), repo, finTamp, "pair/tamper", tampTip)
	if merged || autoErr == nil || !strings.Contains(autoErr.Error(), "изменилась") {
		t.Fatalf("expected TryPairAutoMerge to fail with branch-changed reason, got merged=%v err=%v", merged, autoErr)
	}
	// Restore branch to tampTip and simulate shallow repo before merge.
	runTestGit(t, wtTamp, "reset", "--hard", tampTip)
	commonDir, err := repo.CommonDir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	shallowFile := filepath.Join(commonDir, "shallow")
	if err := os.WriteFile(shallowFile, []byte(base+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(shallowFile) })
	merged, shallowErr := f.app.mergeService().TryPairAutoMerge(t.Context(), repo, finTamp, "pair/tamper", tampTip)
	if merged || shallowErr == nil || !strings.Contains(shallowErr.Error(), "полную историю") {
		t.Fatalf("expected shallow repo to block TryPairAutoMerge, got merged=%v err=%v", merged, shallowErr)
	}
	if head := f.git("rev-parse", "main"); head != base || c1 == "" {
		t.Fatalf("main must remain at %s, got %s", base, head)
	}
}
