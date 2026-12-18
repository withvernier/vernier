package schedule

import (
	"context"
	"testing"
)

func TestScheduleFiltersTasksFromOtherActiveBranch(t *testing.T) {
	baseSnap := Snapshot{
		Rev:          12,
		ActiveBranch: "feat/checkout-flow",
		Tasks: []Task{
			{
				ID:      "t-dev",
				Number:  124,
				Title:   "Old task on dev",
				Kind:    "work",
				Repo:    "local-repo",
				Branch:  "dev",
				State:   "results_due",
				Verdict: "approve",
				Plan:    1,
				Parts:   []PartSpec{{Key: "R1", State: "missing", Paths: []string{"a.go"}}},
			},
			{
				ID:      "t-feat",
				Number:  125,
				Title:   "Task on active feat branch",
				Kind:    "work",
				Repo:    "local-repo",
				Branch:  "feat/checkout-flow",
				State:   "results_due",
				Verdict: "approve",
				Plan:    1,
				Parts:   []PartSpec{{Key: "R1", State: "missing", Paths: []string{"b.go"}}},
			},
		},
	}

	report := Build(context.Background(), baseSnap, "", Options{})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-125" || report.Compatible[0].Branch != "feat/checkout-flow" {
		t.Fatalf("expected only VRN-125 on feat/checkout-flow in compatible, got %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-124" || report.Waiting[0].Branch != "dev" {
		t.Fatalf("expected VRN-124 in waiting, got %+v", report.Waiting)
	}
	if len(report.Waiting[0].Reasons) != 1 || report.Waiting[0].Reasons[0].Code != "branch_mismatch" {
		t.Fatalf("expected branch_mismatch reason, got %+v", report.Waiting[0].Reasons)
	}
	if report.Waiting[0].Unblock == nil || report.Waiting[0].Unblock.Action != "switch_branch" || report.Waiting[0].Unblock.Target != "dev" {
		t.Fatalf("expected switch_branch unblock hint for dev, got %+v", report.Waiting[0].Unblock)
	}

	// Switching active branch back to dev restores VRN-124 and blocks VRN-125.
	baseSnap.ActiveBranch = "dev"
	devReport := Build(context.Background(), baseSnap, "", Options{})
	if len(devReport.Compatible) != 1 || devReport.Compatible[0].Task != "VRN-124" {
		t.Fatalf("expected VRN-124 ready when active branch is dev, got %+v", devReport.Compatible)
	}
	if len(devReport.Waiting) != 1 || devReport.Waiting[0].Task != "VRN-125" || devReport.Waiting[0].Reasons[0].Code != "branch_mismatch" {
		t.Fatalf("expected VRN-125 blocked with branch_mismatch when active branch is dev, got %+v", devReport.Waiting)
	}

	// Legacy snapshot with empty ActiveBranch does not filter out tasks.
	baseSnap.ActiveBranch = ""
	legacyReport := Build(context.Background(), baseSnap, "", Options{})
	if len(legacyReport.Compatible) != 2 || len(legacyReport.Waiting) != 0 {
		t.Fatalf("expected both tasks compatible when ActiveBranch is empty, got compatible=%+v waiting=%+v", legacyReport.Compatible, legacyReport.Waiting)
	}
}
