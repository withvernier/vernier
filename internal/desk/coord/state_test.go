package coord

import (
	"testing"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestStateDigestIgnoresOrderAndDetectsChanges(t *testing.T) {
	settings := dbgen.CoordinatorSetting{Mode: "auto", WaveUsed: 1}
	dispatches := []dbgen.CoordinatorDispatch{{ID: 1, TaskKey: "VRN-1", PartKey: "R1"}, {ID: 2, TaskKey: "VRN-2", PartKey: "R1"}}
	a := CanonicalStateDigest(settings, dispatches, schedule.Report{}, []string{"b", "a"})
	b := CanonicalStateDigest(settings, []dbgen.CoordinatorDispatch{dispatches[1], dispatches[0]}, schedule.Report{}, []string{"a", "b", "a"})
	if a != b {
		t.Fatal("state digest changed on reorder")
	}
	settings.PausedByBreaker = true
	if CanonicalStateDigest(settings, dispatches, schedule.Report{}, []string{"a", "b"}) == a {
		t.Fatal("breaker change was ignored")
	}
}

func TestBuildChiefActiveRunsDeduplicates(t *testing.T) {
	ds := []dbgen.CoordinatorDispatch{{ID: 7, TaskKey: "VRN-1", PartKey: "R1", Status: coordinator.DispatchPendingConfirm}, {ID: 8, TaskKey: "VRN-2", PartKey: "R1", WorkRunID: 99, Status: "running"}}
	ids, runs := BuildChiefActiveRuns(ds, []schedule.Active{{Task: "VRN-2", Part: "R1", Run: 99}, {Task: "VRN-3", Part: "R1", Run: 100}})
	if ids["VRN-1:R1"] != 7 || len(runs) != 2 || runs[0].WorkRunID != 99 || runs[1].WorkRunID != 100 {
		t.Fatalf("unexpected runs %+v ids %+v", runs, ids)
	}
}

func TestCanonicalStateDigestWithSignalsDetectsPendingDecisionsOpenCardsIntakeAndFriction(t *testing.T) {
	settings := dbgen.CoordinatorSetting{Mode: "auto", WaveUsed: 1}
	base := CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		PendingDecisions: []coordinator.ChiefPendingDecision{
			{Kind: "result", Gate: "A2", TaskKey: "VRN-2", PartKey: "R1", RequestID: 20},
			{Kind: "question", Gate: "A1", TaskKey: "VRN-1", LetterID: 10},
		},
		OpenCards: []coordinator.ChiefOpenCard{
			{ID: 2, Kind: "dispatch_batch", DedupeKey: "k2", TaskKey: "VRN-2", Confidentiality: "public"},
			{ID: 1, Kind: "recovery_action", DedupeKey: "k1", TaskKey: "VRN-1", Confidentiality: "public"},
		},
		IntakeReadyIDs: []int64{42, 7, 42},
		Friction: []coordinator.ChiefFrictionGroup{
			{Category: "slow_tests", SkillSHA: "bbb", TotalCount: 2, HighCount: 0},
			{Category: "cli_ergonomics", SkillSHA: "aaa", TotalCount: 1, HighCount: 1},
		},
	})
	reordered := CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		PendingDecisions: []coordinator.ChiefPendingDecision{
			{Kind: "question", Gate: "A1", TaskKey: "VRN-1", LetterID: 10},
			{Kind: "result", Gate: "A2", TaskKey: "VRN-2", PartKey: "R1", RequestID: 20},
		},
		OpenCards: []coordinator.ChiefOpenCard{
			{ID: 1, Kind: "recovery_action", DedupeKey: "k1", TaskKey: "VRN-1", Confidentiality: "public"},
			{ID: 2, Kind: "dispatch_batch", DedupeKey: "k2", TaskKey: "VRN-2", Confidentiality: "public"},
			{ID: 99, Kind: "triage_intake", DedupeKey: "priv", TaskKey: "VRN-9", Confidentiality: coordinator.IntakeConfidentialityPrivate},
		},
		IntakeReadyIDs: []int64{7, 42},
		Friction: []coordinator.ChiefFrictionGroup{
			{Category: "cli_ergonomics", SkillSHA: "aaa", TotalCount: 1, HighCount: 1},
			{Category: "slow_tests", SkillSHA: "bbb", TotalCount: 2, HighCount: 0},
		},
	})
	if base != reordered {
		t.Fatalf("digest changed on reordering or private card addition: %q != %q", base, reordered)
	}
	if CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		PendingDecisions: []coordinator.ChiefPendingDecision{{Kind: "result", Gate: "A2", TaskKey: "VRN-2", PartKey: "R1", RequestID: 21}},
	}) == base {
		t.Fatal("pending decision change did not alter digest")
	}
	if CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		IntakeReadyIDs: []int64{7, 42, 43},
	}) == base {
		t.Fatal("intake_ready change did not alter digest")
	}
	if CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		Friction: []coordinator.ChiefFrictionGroup{{Category: "cli_ergonomics", SkillSHA: "aaa", TotalCount: 2, HighCount: 1}},
	}) == base {
		t.Fatal("friction change did not alter digest")
	}
	if CanonicalStateDigestWithSignals(settings, nil, schedule.Report{}, nil, StateDigestSignals{
		OpenCards: []coordinator.ChiefOpenCard{{ID: 1, Kind: "recovery_action", DedupeKey: "k1", TaskKey: "VRN-1", Confidentiality: "public"}},
	}) == base {
		t.Fatal("open cards change did not alter digest")
	}
}
