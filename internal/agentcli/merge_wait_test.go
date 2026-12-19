package agentcli

import (
	"slices"
	"strings"
	"testing"
)

func mergeWaitFixture() task {
	return task{
		ID: "t123", Number: 123, Kind: "work", Repo: "repo", Branch: "main",
		Plan: 2, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 12, Due: []string{"repo"}, Commits: map[string]string{"repo": strings.Repeat("a", 40)}},
			{Key: "R2", State: "review", Request: 13},
		},
		History: []review{
			{ID: 11, Key: "R1", Plan: 1, Decision: "approve", When: "old", Proof: "old"},
			{ID: 12, Key: "R1", Plan: 1, Decision: "approve", At: "submitted", When: "2026-12-19T10:00:00Z"},
			{ID: 13, Key: "R2", Plan: 2},
		},
	}
}

func TestNextMergeWaitSeparatesNeighboursFromDependencies(t *testing.T) {
	s := state{}
	work := mergeWaitFixture()
	out, err := local(8791).projectNext(s, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	wait := out["merge_wait"].(*mergeWait)
	if out["next"] != "wait_result" || !slices.Equal(out["reviews"].([]int64), []int64{13}) ||
		wait.Readiness != "results_due" || wait.Unfinished["R2"] != "review" || len(wait.Depends)+len(wait.Unmet) != 0 {
		t.Fatalf("independent sibling must not become a dependency: %+v, %+v", out, wait)
	}
	if len(wait.Accepted) != 1 || wait.Accepted[0] != (waitingResult{
		Part: "R1", Request: 12, SHA: work.Parts[0].Commits["repo"], ApprovedAt: work.History[1].When,
	}) {
		t.Fatalf("expected carried approval, got %+v", wait.Accepted)
	}

	work.Parts[0].Depends = []string{"VRN-42:R1", "VRN-55"}
	work.Parts[1].Depends = []string{"R1"}
	s.Data.Tasks = []task{{Number: 42, Verdict: "approve", Parts: []part{{Key: "R1", State: "accepted"}}}}
	out, err = local(8791).projectNext(s, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	wait = out["merge_wait"].(*mergeWait)
	if !slices.Equal(wait.Depends["R1"], work.Parts[0].Depends) || !slices.Equal(wait.Depends["R2"], []string{"R1"}) ||
		!slices.Equal(wait.Unmet["R1"], []string{"VRN-55"}) || len(wait.Unmet) != 1 || out["next"] != "wait_result" {
		t.Fatalf("preserve dependency direction and separate unmet edges: %+v", wait)
	}
}

func TestNextMergeWaitFollowsChecksAndA4WithoutChangingActions(t *testing.T) {
	work := mergeWaitFixture()
	work.Parts = work.Parts[:1]
	work.State = "checks_due"
	work.Parts[0].ChecksDue = []string{"verify scenario"}
	out, err := local(8791).projectNext(state{}, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	wait := out["merge_wait"].(*mergeWait)
	if out["next"] != "checks" || wait.Readiness != "checks_due" || len(wait.Unfinished) != 0 ||
		!slices.Equal(wait.ChecksDue["R1"], work.Parts[0].ChecksDue) || out["participation"].(participation)["merge"] != "" {
		t.Fatalf("checks before A4: %+v, %+v", out, wait)
	}

	work.State = "merge_due"
	work.Parts[0].ChecksDue = nil
	out, err = local(8791).projectNext(state{}, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	wait = out["merge_wait"].(*mergeWait)
	if out["next"] != "developer_merge" || wait.Readiness != "ready_for_a4" || len(wait.ChecksDue) != 0 ||
		out["participation"].(participation)["merge"] != "A4" {
		t.Fatalf("A4 readiness without attributing the wait: %+v, %+v", out, wait)
	}

	work.History[1].Proof = "integrated"
	out, err = local(8791).projectNext(state{}, work, nil)
	if err != nil || out["merge_wait"] != nil || out["next"] != "developer_merge" {
		t.Fatalf("a current proof must clear the diagnostic only: %+v, %v", out, err)
	}
	work.State = "evidence_complete"
	out, err = local(8791).projectNext(state{}, work, nil)
	if err != nil || out["merge_wait"] != nil || out["next"] != "done" {
		t.Fatalf("completed task: %+v, %v", out, err)
	}
}

func TestNextMergeWaitUsesOnlyOutstandingRepoResults(t *testing.T) {
	work := mergeWaitFixture()
	work.History = nil
	work.Parts[1] = part{Key: "R2", State: "accepted", Due: []string{"another"}, Commits: map[string]string{"repo": "b"}}
	wait := projectMergeWait(state{}, work)
	if wait == nil || len(wait.Accepted) != 1 || wait.Accepted[0].Part != "R1" || wait.Accepted[0].ApprovedAt != "" {
		t.Fatalf("do not invent missing approval times or wait on other repositories: %+v", wait)
	}
	work.Parts[0].Due = nil
	if wait := projectMergeWait(state{}, work); wait != nil {
		t.Fatalf("no outstanding proof: %+v", wait)
	}
}

func TestNextMergeWaitLeavesActiveSiblingResumable(t *testing.T) {
	work := mergeWaitFixture()
	work.Parts[1] = part{Key: "R2", State: "missing", Depends: []string{"R1"}}
	work.Parts = append(work.Parts, part{
		Key: "R3", State: "accepted", Request: 14, Due: []string{"repo"}, Commits: map[string]string{"repo": "other"},
	})
	work.History[1].Proof = "included"
	work.Runs = []binding{{ID: 7, Part: "R2", Plan: work.Plan, Root: "/test", Branch: "feature"}}
	out, err := local(8791).projectNext(state{}, work, object{"root": "/test", "branch": "feature"})
	if err != nil {
		t.Fatal(err)
	}
	wait := out["merge_wait"].(*mergeWait)
	if out["next"] != "resume" || out["resume"] != int64(7) || len(wait.Accepted) != 1 ||
		wait.Accepted[0].Part != "R3" || wait.Unfinished["R2"] != "missing" || len(wait.Unmet) != 0 {
		t.Fatalf("partial proof or resume misrepresented: %+v, %+v", out, wait)
	}
}
