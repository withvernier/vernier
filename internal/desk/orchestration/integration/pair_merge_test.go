package integration_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
)

func TestPairAutoMergeVerifiesFinalTree(t *testing.T) {
	for _, tc := range []struct{ name, policy, wantError string }{
		{"failed", `{"*":"false"}`, l4CodeCheckFailed},
		{"dirty", `{"*":"echo dirty > notes/sample.go"}`, l4CodeDirtyEval},
		{"missing", `{"other":"true"}`, l4CodeMissingCmd},
		{"passed", `{"*":"test -f notes/sample.go"}`, ""},
		{"target moved", "", "изменились"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeFixture(t)
			repo := f.app.repos[f.app.project]
			wt, base := addTestWorktree(t, repo.Path, "pair/verify")
			started, err := f.app.transactions().PairStart(t.Context(), transaction.PairStartRequest{
				Title: "Verify pair", Paths: []string{"notes/"}, Root: wt,
				Branch: "pair/verify", BaseSHA: base, Holder: "dev-op",
			})
			if err != nil {
				t.Fatal(err)
			}
			sha := commitFileInWorktree(t, wt, "notes/sample.go", "package notes\n", "add sample")
			wantHead := base
			policy := tc.policy
			if policy == "" {
				// Simulate a competing merge during verification in the isolated fixture.
				f.git("commit", "--allow-empty", "-m", "other")
				wantHead = f.git("rev-parse", "HEAD")
				policy = fmt.Sprintf(`{"*":"git -C '%s' update-ref refs/heads/main %s %s"}`, repo.Path, wantHead, base)
			}
			t.Setenv("VRN_MERGE_CHECKS", policy)
			got, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
				RunID: started.RunID, SHA: sha, Summary: "Add sample", ChecksPassed: true, AutoMerge: true,
			})
			if err != nil || got.Status != "accepted" {
				t.Fatalf("pair finish: %+v, %v", got, err)
			}
			if tc.wantError == "" {
				wantHead = sha
				if !got.Merged || !got.ReadyToMerge || got.MergeKind != "pair" || got.MergeError != "" {
					t.Fatalf("expected verified merge: %+v", got)
				}
			} else if got.Merged || got.ReadyToMerge || got.MergeKind != "" || !strings.Contains(got.MergeError, tc.wantError) {
				t.Fatalf("expected blocked merge with %q: %+v", tc.wantError, got)
			}
			if head := f.git("rev-parse", "main"); head != wantHead {
				t.Fatalf("main = %s, want %s", head, wantHead)
			}
		})
	}
}

func TestPairAutoMergeRequiresItsOwnAcceptedRequest(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	sha := f.accept(t, "request binding")
	repo := f.app.repos[f.app.project]
	base := f.git("rev-parse", "main")
	task := f.Tasks[0]
	finish := transaction.PairFinishResponse{Rev: f.Rev, TaskID: task.ID, RequestID: task.Parts[0].Request + 1}
	merged, err := f.app.mergeService().TryPairAutoMerge(t.Context(), repo, finish, "feat/one", sha)
	if merged || !errors.Is(err, stale) || f.git("rev-parse", "main") != base {
		t.Fatalf("expected stale pair request and unchanged main, got merged=%v err=%v", merged, err)
	}
}

func TestPairMergeObservesGitEvenWhenMergeLogFails(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	sha := f.accept(t, "pair log failure still observes")
	repo := f.app.repos[f.app.project]
	task := f.Tasks[0]
	finish := transaction.PairFinishResponse{Rev: f.Rev, TaskID: task.ID, RequestID: task.Parts[0].Request}

	t.Setenv("VRN_GIT_AUTO_FETCH", "1")
	t.Setenv("VRN_GIT_REMOTE", "missing-remote")
	if _, err := f.app.db.Exec(t.Context(), `ALTER TABLE harness_merge_log ADD CONSTRAINT fail_pair_log CHECK (false)`); err != nil {
		t.Fatalf("add harness_merge_log constraint: %v", err)
	}
	defer func() {
		_, _ = f.app.db.Exec(t.Context(), `ALTER TABLE harness_merge_log DROP CONSTRAINT IF EXISTS fail_pair_log`)
	}()

	merged, err := f.app.mergeService().TryPairAutoMerge(t.Context(), repo, finish, "feat/one", sha)
	if !merged || err == nil {
		t.Fatalf("expected merged=true with PairInsertMergeLog error, got merged=%v err=%v", merged, err)
	}
	if head := f.git("rev-parse", "main"); head != sha {
		t.Fatalf("main = %s, want %s", head, sha)
	}
	f.read(t)
	if row := f.Tasks[0]; row.State != "evidence_complete" || row.History[0].Proof != sha {
		t.Fatalf("expected TryPairAutoMerge to record git_proof despite PairInsertMergeLog failure: %+v", row)
	}
}

func TestPairAutoMergeThreeWayVerifiesMergedTree(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    string
		wantError string
	}{
		{"failed_check", `{"*":"false"}`, l4CodeCheckFailed},
		{"verified_both_sides", `{"*":"test -f main_side.txt && test -f notes/pair_side.go"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newIsolatedMergeFixture(t)
			repo := f.app.repos[f.app.project]
			wt, base := addTestWorktree(t, repo.Path, "pair/tw-"+tc.name)
			started, err := f.app.transactions().PairStart(t.Context(), transaction.PairStartRequest{
				Title: "Three-way " + tc.name, Paths: []string{"notes/"}, Root: wt,
				Branch: "pair/tw-" + tc.name, BaseSHA: base, Holder: "dev-op",
			})
			if err != nil {
				t.Fatal(err)
			}
			sha := commitFileInWorktree(t, wt, "notes/pair_side.go", "package notes\n", "pair side")
			f.git("switch", "main")
			mainHead := commitFileInWorktree(t, repo.Path, "main_side.txt", "main\n", "main side")

			t.Setenv("VRN_MERGE_CHECKS", tc.policy)
			got, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
				RunID: started.RunID, SHA: sha, Summary: "Three-way verify", ChecksPassed: true, AutoMerge: true,
			})
			if err != nil || got.Status != "accepted" {
				t.Fatalf("pair finish: %+v, %v", got, err)
			}
			if tc.wantError == "" {
				if !got.Merged || !got.ReadyToMerge || got.MergeKind != "pair" || got.MergeError != "" {
					t.Fatalf("expected verified 3-way auto-merge: %+v", got)
				}
				if head := f.git("rev-parse", "main"); head == mainHead || head == sha {
					t.Fatalf("expected new 3-way merge commit on main, got %s", head)
				}
			} else {
				if got.Merged || got.ReadyToMerge || !strings.Contains(got.MergeError, tc.wantError) {
					t.Fatalf("expected failed 3-way auto-merge with %q: %+v", tc.wantError, got)
				}
				if head := f.git("rev-parse", "main"); head != mainHead {
					t.Fatalf("main moved on failed 3-way check: %s != %s", head, mainHead)
				}
			}
		})
	}
}
