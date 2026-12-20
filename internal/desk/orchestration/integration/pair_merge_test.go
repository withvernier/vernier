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
	f := newMergeFixture(t)
	isolateMergeHome(t)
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
