package transaction_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
	"vernier/internal/security"
)

type projectedPairRange struct {
	BaseSHA string   `json:"base_sha"`
	TipSHA  string   `json:"tip_sha"`
	TreeSHA string   `json:"tree_sha"`
	Commits []string `json:"commits"`
}

type pairRangePartSnapshot struct {
	Key       string              `json:"key"`
	Request   int64               `json:"request"`
	Commits   map[string]string   `json:"commits"`
	PairRange *projectedPairRange `json:"pair_range"`
}

type pairRangeHistorySnapshot struct {
	ID        int64               `json:"id"`
	Commits   map[string]string   `json:"commits"`
	PairRange *projectedPairRange `json:"pair_range"`
}

type pairRangeTaskSnapshot struct {
	ID      string                     `json:"id"`
	Parts   []pairRangePartSnapshot    `json:"parts"`
	History []pairRangeHistorySnapshot `json:"history"`
}

type stateWithPairRange struct {
	Tasks []pairRangeTaskSnapshot `json:"tasks"`
}

func findPairRangeTask(snap stateWithPairRange, taskID string) (pairRangeTaskSnapshot, bool) {
	for _, task := range snap.Tasks {
		if task.ID == taskID {
			return task, true
		}
	}
	return pairRangeTaskSnapshot{}, false
}

func readPairRangeState(t *testing.T, f *projectFixture, summary bool) stateWithPairRange {
	t.Helper()
	var raw []byte
	var err error
	if summary {
		q := desktest.ReadDeskSQL(t, "state_summary.sql")
		err = f.app.db.QueryRow(t.Context(), q, 50, false).Scan(&raw)
	} else {
		err = f.app.db.QueryRow(t.Context(), stateQuery).Scan(&raw)
	}
	if err != nil {
		t.Fatalf("query state(summary=%v): %v", summary, err)
	}
	var out stateWithPairRange
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal state(summary=%v): %v", summary, err)
	}
	return out
}

func startPairTestSession(t *testing.T, f *projectFixture, title string, paths []string, wt, branch, base string) transaction.PairStartResponse {
	t.Helper()
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }
	rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title: title, Paths: paths, Root: wt, Branch: branch, BaseSHA: base, Holder: "dev-op",
	}, opAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/start (%s) = HTTP %d: %s", title, rec.Code, rec.Body.String())
	}
	var started transaction.PairStartResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	return started
}

func TestPairSingleAndMultiCommitRangeProjectionAndImmutability(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// 1. Legacy non-pair result must NOT emit pair_range in state.sql or state_summary.sql.
	legacyTask := submitLegacyNonPairTask(t, f, repo.Key, repo.Path)

	// 2. Single-commit Pair session records pair_result_range with 1 commit.
	wt1, base1 := addTestWorktree(t, repo.Path, "pair/single")
	s1 := startPairTestSession(t, f, "Single step", []string{"single/"}, wt1, "pair/single", base1)
	sha1 := commitFileInWorktree(t, wt1, "single/a.md", "one\n", "single step")
	rec1 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: s1.RunID, SHA: sha1, Summary: "Single step", ChecksPassed: true, AutoMerge: false,
	}, opAuth)
	if rec1.Code != http.StatusOK {
		t.Fatalf("single pair finish = HTTP %d: %s", rec1.Code, rec1.Body.String())
	}
	var fin1 transaction.PairFinishResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &fin1)
	if fin1.Status != "accepted" || !fin1.ReadyToMerge {
		t.Fatalf("unexpected single finish: %+v", fin1)
	}

	// 3. Multi-commit Pair session (6 commits, mirroring run 977) records exact linear range.
	wt6, base6 := addTestWorktree(t, repo.Path, "pair/six")
	s6 := startPairTestSession(t, f, "Six steps", []string{"multi/"}, wt6, "pair/six", base6)
	var shas []string
	for _, rel := range []string{"multi/1.md", "multi/2.md", "multi/3.md", "multi/4.md", "multi/5.md", "multi/6.md"} {
		shas = append(shas, commitFileInWorktree(t, wt6, rel, rel+"\n", "commit "+rel))
	}
	tip6 := shas[len(shas)-1]
	wantTree6, err := repo.CommitTreeSHA(t.Context(), tip6)
	if err != nil {
		t.Fatal(err)
	}
	rec6 := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: s6.RunID, SHA: tip6, Summary: "Six linear commits", ChecksPassed: true, AutoMerge: true,
	}, opAuth)
	if rec6.Code != http.StatusOK {
		t.Fatalf("multi pair finish = HTTP %d: %s", rec6.Code, rec6.Body.String())
	}
	var fin6 transaction.PairFinishResponse
	_ = json.Unmarshal(rec6.Body.Bytes(), &fin6)
	if fin6.Status != "accepted" || !fin6.Merged {
		t.Fatalf("unexpected multi finish: %+v", fin6)
	}

	// Verify both state.sql and state_summary.sql project pair_range ONLY for pair results.
	for _, summary := range []bool{false, true} {
		snap := readPairRangeState(t, f, summary)
		assertLegacyPairRangeAbsent(t, summary, snap, legacyTask)
		assertSinglePairRangeProjected(t, summary, snap, s1.TaskID, base1, sha1)
		assertMultiPairRangeProjected(t, summary, snap, s6.TaskID, repo.Key, base6, tip6, wantTree6, shas, fin6.RequestID)
	}

	// Verify pair_result_range is strictly append-only (reject_edit trigger).
	if _, err := f.app.db.Exec(t.Context(), `UPDATE pair_result_range SET tip_sha = base_sha WHERE request_id = $1`, fin6.RequestID); err == nil {
		t.Fatal("UPDATE on pair_result_range must fail due to reject_edit() trigger")
	}
	if _, err := f.app.db.Exec(t.Context(), `DELETE FROM pair_result_range WHERE request_id = $1`, fin6.RequestID); err == nil {
		t.Fatal("DELETE on pair_result_range must fail due to reject_edit() trigger")
	}
}

func submitLegacyNonPairTask(t *testing.T, f *projectFixture, repoKey, repoPath string) string {
	t.Helper()
	legacyTask := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Legacy single"}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: legacyTask, Rows: []Criteria{{Text: "Legacy", Paths: []string{"legacy/"}}}}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, http.StatusOK)
	wtLegacy, baseLegacy := addTestWorktree(t, repoPath, "feat/legacy")
	startRec := postFeature(f.handler, Command{Action: "start", Rev: f.Rev, Task: legacyTask, Part: "R1", Root: wtLegacy, Branch: "feat/legacy", SHA: baseLegacy, Holder: "agent-legacy"})
	if startRec.Code != http.StatusOK {
		t.Fatalf("legacy start = HTTP %d: %s", startRec.Code, startRec.Body.String())
	}
	var startRes transaction.Result
	_ = json.Unmarshal(startRec.Body.Bytes(), &startRes)
	f.read(t)
	legacySHA := commitFileInWorktree(t, wtLegacy, "legacy/a.txt", "legacy\n", "legacy commit")
	f.post(t, Command{Action: "submit", Task: legacyTask, Part: "R1", Run: startRes.Run, Root: wtLegacy, Branch: "feat/legacy", SHA: legacySHA, Body: "done", Holder: "agent-legacy"}, http.StatusOK)
	return legacyTask
}

func assertLegacyPairRangeAbsent(t *testing.T, summary bool, snap stateWithPairRange, legacyTask string) {
	t.Helper()
	task, ok := findPairRangeTask(snap, legacyTask)
	if !ok {
		t.Fatalf("summary=%v: legacy task %s missing from state", summary, legacyTask)
	}
	if task.Parts[0].PairRange != nil {
		t.Fatalf("summary=%v: legacy part unexpectedly has pair_range: %+v", summary, task.Parts[0].PairRange)
	}
	for _, h := range task.History {
		if h.PairRange != nil {
			t.Fatalf("summary=%v: legacy history unexpectedly has pair_range: %+v", summary, h.PairRange)
		}
	}
}

func assertSinglePairRangeProjected(t *testing.T, summary bool, snap stateWithPairRange, taskID, baseSHA, tipSHA string) {
	t.Helper()
	task, ok := findPairRangeTask(snap, taskID)
	if !ok {
		t.Fatalf("summary=%v: single pair task %s missing from state", summary, taskID)
	}
	got := task.Parts[0].PairRange
	if got == nil || got.BaseSHA != baseSHA || got.TipSHA != tipSHA || !slices.Equal(got.Commits, []string{tipSHA}) {
		t.Fatalf("summary=%v: single part pair_range = %+v", summary, got)
	}
}

func assertMultiPairRangeProjected(t *testing.T, summary bool, snap stateWithPairRange, taskID, repoKey, baseSHA, tipSHA, wantTree string, shas []string, reqID int64) {
	t.Helper()
	task, ok := findPairRangeTask(snap, taskID)
	if !ok {
		t.Fatalf("summary=%v: multi pair task %s missing from state", summary, taskID)
	}
	got := task.Parts[0].PairRange
	if got == nil || got.BaseSHA != baseSHA || got.TipSHA != tipSHA || got.TreeSHA != wantTree || !slices.Equal(got.Commits, shas) {
		t.Fatalf("summary=%v: multi part pair_range = %+v, want base=%s tip=%s tree=%s commits=%v", summary, got, baseSHA, tipSHA, wantTree, shas)
	}
	if task.Parts[0].Commits[repoKey] != tipSHA {
		t.Fatalf("summary=%v: review_request.commits must keep tip sha %s, got %v", summary, tipSHA, task.Parts[0].Commits)
	}
	foundHist := false
	for _, h := range task.History {
		if h.ID != reqID {
			continue
		}
		foundHist = true
		if h.PairRange == nil || !slices.Equal(h.PairRange.Commits, shas) || h.PairRange.TreeSHA != wantTree {
			t.Fatalf("summary=%v: history pair_range = %+v", summary, h.PairRange)
		}
	}
	if !foundHist {
		t.Fatalf("summary=%v: request %d missing from history", summary, reqID)
	}
}

func TestPairFinishRejectsTamperedHistoryMergeForeignAndIntermediateScope(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// 1. Tip changed before finish -> stopped before acceptance, run stays active.
	wtTip, baseTip := addTestWorktree(t, repo.Path, "pair/tip-change")
	sTip := startPairTestSession(t, f, "Tip change", []string{"tip/"}, wtTip, "pair/tip-change", baseTip)
	c1 := commitFileInWorktree(t, wtTip, "tip/1.md", "one\n", "one")
	_ = commitFileInWorktree(t, wtTip, "tip/2.md", "two\n", "two")
	tipRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sTip.RunID, SHA: c1, Summary: "stale tip", ChecksPassed: true,
	}, opAuth)
	if tipRec.Code != http.StatusBadRequest || !strings.Contains(tipRec.Body.String(), "вершина ветки") {
		t.Fatalf("expected tip change rejection, got %d %s", tipRec.Code, tipRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sTip.RunID}, opAuth)

	// 2. Intermediate commit leaves allowed_paths and later commit reverts it -> rejected before acceptance!
	wtScope, baseScope := addTestWorktree(t, repo.Path, "pair/inter-scope")
	sScope := startPairTestSession(t, f, "Inter scope", []string{"ok/"}, wtScope, "pair/inter-scope", baseScope)
	badCommit := commitFileInWorktree(t, wtScope, "outside/leak.txt", "leak\n", "leak")
	if err := os.Remove(filepath.Join(wtScope, "outside", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	gitInDir(t, wtScope, "add", "-A")
	gitInDir(t, wtScope, "commit", "-m", "remove leak")
	goodTip := commitFileInWorktree(t, wtScope, "ok/clean.md", "clean\n", "clean")
	scopeRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sScope.RunID, SHA: goodTip, Summary: "clean tip", ChecksPassed: true,
	}, opAuth)
	if scopeRec.Code != http.StatusBadRequest || !strings.Contains(scopeRec.Body.String(), badCommit[:7]) || !strings.Contains(scopeRec.Body.String(), "outside/leak.txt") {
		t.Fatalf("expected intermediate scope violation for %s, got %d %s", badCommit[:7], scopeRec.Code, scopeRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sScope.RunID}, opAuth)

	// 3. Merge commit inside pair range -> rejected before acceptance.
	wtMerge, baseMerge := addTestWorktree(t, repo.Path, "pair/with-merge")
	sMerge := startPairTestSession(t, f, "With merge", []string{"mrg/"}, wtMerge, "pair/with-merge", baseMerge)
	gitInDir(t, wtMerge, "branch", "side-tmp", baseMerge)
	wtSide := filepath.Join(t.TempDir(), "side-wt")
	gitInDir(t, repo.Path, "worktree", "add", wtSide, "side-tmp")
	commitFileInWorktree(t, wtSide, "mrg/side.md", "side\n", "side")
	commitFileInWorktree(t, wtMerge, "mrg/main.md", "main\n", "main")
	gitInDir(t, wtMerge, "merge", "--no-ff", "side-tmp", "-m", "merge side")
	mergeTip := gitInDir(t, wtMerge, "rev-parse", "HEAD")
	mergeRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sMerge.RunID, SHA: mergeTip, Summary: "merge", ChecksPassed: true,
	}, opAuth)
	if mergeRec.Code != http.StatusBadRequest || !strings.Contains(mergeRec.Body.String(), "merge-коммит") {
		t.Fatalf("expected merge commit rejection, got %d %s", mergeRec.Code, mergeRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sMerge.RunID}, opAuth)

	// 4. History rewrite (base no longer ancestor of HEAD) -> rejected before acceptance.
	wtRewrite, baseRewrite := addTestWorktree(t, repo.Path, "pair/rewrite")
	sRewrite := startPairTestSession(t, f, "Rewrite", []string{"rw/"}, wtRewrite, "pair/rewrite", baseRewrite)
	gitInDir(t, wtRewrite, "commit", "--amend", "--allow-empty", "-m", "rewritten base")
	rewrittenTip := commitFileInWorktree(t, wtRewrite, "rw/a.md", "a\n", "after rewrite")
	rwRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sRewrite.RunID, SHA: rewrittenTip, Summary: "rewritten", ChecksPassed: true,
	}, opAuth)
	if rwRec.Code != http.StatusBadRequest || !strings.Contains(rwRec.Body.String(), "не содержит исходный коммит базы") {
		t.Fatalf("expected history rewrite rejection, got %d %s", rwRec.Code, rwRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sRewrite.RunID}, opAuth)

	// 5. Foreign / blocked commit from another task included in pair range -> rejected before acceptance.
	wtOther, baseOther := addTestWorktree(t, repo.Path, "pair/other-task")
	sOther := startPairTestSession(t, f, "Other task", []string{"shared/"}, wtOther, "pair/other-task", baseOther)
	otherC1 := commitFileInWorktree(t, wtOther, "shared/1.md", "1\n", "other 1")
	otherTip := commitFileInWorktree(t, wtOther, "shared/2.md", "2\n", "other 2")
	finOther := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sOther.RunID, SHA: otherTip, Summary: "other finished", ChecksPassed: true,
	}, opAuth)
	if finOther.Code != http.StatusOK {
		t.Fatalf("other finish: %d %s", finOther.Code, finOther.Body.String())
	}

	wtForeign, baseForeign := addTestWorktree(t, repo.Path, "pair/foreign")
	sForeign := startPairTestSession(t, f, "Foreign include", []string{"shared/"}, wtForeign, "pair/foreign", baseForeign)
	// Fast-forward pair/foreign to include otherC1 (an intermediate commit of sOther's pair_result_range!) and add own commit.
	gitInDir(t, wtForeign, "reset", "--hard", otherC1)
	foreignTip := commitFileInWorktree(t, wtForeign, "shared/3.md", "3\n", "own step on foreign intermediate")
	forRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sForeign.RunID, SHA: foreignTip, Summary: "with foreign", ChecksPassed: true,
	}, opAuth)
	if forRec.Code != http.StatusBadRequest || !strings.Contains(forRec.Body.String(), otherC1[:7]) || !strings.Contains(forRec.Body.String(), sOther.TaskKey) {
		t.Fatalf("expected foreign commit rejection citing %s and %s, got %d %s", otherC1[:7], sOther.TaskKey, forRec.Code, forRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sForeign.RunID}, opAuth)
}

func TestPairFinishProtectedZoneIntermediateA3AndMainShift(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	// 1. Intermediate commit touches A3 critical security zone and next commit reverts it -> MUST still escalate A3!
	wtA3, baseA3 := addTestWorktree(t, repo.Path, "pair/a3-intermediate")
	sA3 := startPairTestSession(t, f, "Intermediate A3", []string{"internal/security/", "notes/"}, wtA3, "pair/a3-intermediate", baseA3)
	commitFileInWorktree(t, wtA3, "internal/security/probe.go", "package security\n", "touch security")
	if err := os.Remove(filepath.Join(wtA3, "internal", "security", "probe.go")); err != nil {
		t.Fatal(err)
	}
	gitInDir(t, wtA3, "add", "-A")
	gitInDir(t, wtA3, "commit", "-m", "revert security")
	tipA3 := commitFileInWorktree(t, wtA3, "notes/final.md", "done\n", "final note")
	a3Rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sA3.RunID, SHA: tipA3, Summary: "A3 intermediate", ChecksPassed: true,
	}, opAuth)
	if a3Rec.Code != http.StatusOK {
		t.Fatalf("A3 finish = HTTP %d: %s", a3Rec.Code, a3Rec.Body.String())
	}
	var resA3 transaction.PairFinishResponse
	_ = json.Unmarshal(a3Rec.Body.Bytes(), &resA3)
	if resA3.Status != "escalated" || resA3.EscalationLevel != "A3" {
		t.Fatalf("expected A3 escalation for reverted intermediate security touch, got %+v", resA3)
	}

	// 2. Main shifts forward with a NON-CONFLICTING commit while multi-commit pair is active -> accepted cleanly.
	wtShiftOK, baseShiftOK := addTestWorktree(t, repo.Path, "pair/main-shift-ok")
	sShiftOK := startPairTestSession(t, f, "Shift main clean", []string{"shiftok/"}, wtShiftOK, "pair/main-shift-ok", baseShiftOK)
	commitFileInWorktree(t, wtShiftOK, "shiftok/1.md", "step 1\n", "step 1")
	tipShiftOK := commitFileInWorktree(t, wtShiftOK, "shiftok/2.md", "step 2\n", "step 2")
	gitInDir(t, repo.Path, "switch", "main")
	commitFileInWorktree(t, repo.Path, "unrelated.txt", "main moved\n", "main shift clean")

	shiftOKRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sShiftOK.RunID, SHA: tipShiftOK, Summary: "Main shifted cleanly", ChecksPassed: true,
	}, opAuth)
	if shiftOKRec.Code != http.StatusOK {
		t.Fatalf("clean main shift finish = HTTP %d: %s", shiftOKRec.Code, shiftOKRec.Body.String())
	}
	var resShiftOK transaction.PairFinishResponse
	_ = json.Unmarshal(shiftOKRec.Body.Bytes(), &resShiftOK)
	if resShiftOK.Status != "accepted" {
		t.Fatalf("expected accepted after clean main shift, got %+v", resShiftOK)
	}

	// 3. Main shifts forward with a CONFLICTING commit on the same file -> stopped BEFORE acceptance!
	wtShiftConflict, baseConflict := addTestWorktree(t, repo.Path, "pair/main-shift-conflict")
	sConflict := startPairTestSession(t, f, "Shift main conflict", []string{"conflict/"}, wtShiftConflict, "pair/main-shift-conflict", baseConflict)
	commitFileInWorktree(t, wtShiftConflict, "conflict/data.txt", "pair v1\n", "pair 1")
	tipConflict := commitFileInWorktree(t, wtShiftConflict, "conflict/data.txt", "pair v2\n", "pair 2")
	gitInDir(t, repo.Path, "switch", "main")
	commitFileInWorktree(t, repo.Path, "conflict/data.txt", "main conflicting change\n", "main conflict")

	conflictRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sConflict.RunID, SHA: tipConflict, Summary: "Conflicting shift", ChecksPassed: true,
	}, opAuth)
	if conflictRec.Code != http.StatusBadRequest || !strings.Contains(conflictRec.Body.String(), "конфликт") {
		t.Fatalf("expected conflict rejection after conflicting main shift, got %d %s", conflictRec.Code, conflictRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sConflict.RunID}, opAuth)

	// 4. Hidden unaccepted commit before base_sha (branch started ahead of main) -> rejected before acceptance.
	gitInDir(t, repo.Path, "switch", "main")
	wtHidden, _ := addTestWorktree(t, repo.Path, "pair/hidden-prebase")
	hiddenPre := commitFileInWorktree(t, wtHidden, "hidden/pre.md", "unreviewed\n", "hidden pre-base")
	sHidden := startPairTestSession(t, f, "Hidden prebase", []string{"hidden/"}, wtHidden, "pair/hidden-prebase", hiddenPre)
	hiddenTip := commitFileInWorktree(t, wtHidden, "hidden/post.md", "post\n", "post-base")
	hiddenRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sHidden.RunID, SHA: hiddenTip, Summary: "hidden prebase", ChecksPassed: true,
	}, opAuth)
	if hiddenRec.Code != http.StatusBadRequest || !strings.Contains(hiddenRec.Body.String(), hiddenPre[:7]) {
		t.Fatalf("expected rejection for unaccepted pre-base commit %s, got %d %s", hiddenPre[:7], hiddenRec.Code, hiddenRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sHidden.RunID}, opAuth)

	// 5. Tainted multi-commit pair run -> 403 ErrTaintBlocked before acceptance.
	wtTaint, baseTaint := addTestWorktree(t, repo.Path, "pair/multi-taint")
	sTaint := startPairTestSession(t, f, "Multi taint", []string{"taint/"}, wtTaint, "pair/multi-taint", baseTaint)
	commitFileInWorktree(t, wtTaint, "taint/1.md", "1\n", "step 1")
	tipTaint := commitFileInWorktree(t, wtTaint, "taint/2.md", "2\n", "step 2")
	f.read(t)
	f.post(t, Command{
		Action: "taint_run", Task: sTaint.TaskID, Run: sTaint.RunID,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:untrusted.eml",
	}, http.StatusOK)
	taintRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID: sTaint.RunID, SHA: tipTaint, Summary: "tainted multi", ChecksPassed: true,
	}, opAuth)
	if taintRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on tainted multi-commit pair, got %d %s", taintRec.Code, taintRec.Body.String())
	}
	_ = doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/abort", transaction.PairAbortRequest{RunID: sTaint.RunID}, opAuth)
}
