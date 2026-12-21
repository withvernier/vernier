package reports_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"vernier/internal/desk/orchestration/reports"
)

func TestParseActivityWindow(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantDur time.Duration
		wantErr bool
	}{
		{"", "12h", 12 * time.Hour, false},
		{"12h", "12h", 12 * time.Hour, false},
		{"1h", "1h", time.Hour, false},
		{"6h", "6h", 6 * time.Hour, false},
		{"24H", "24h", 24 * time.Hour, false},
		{"7d", "", 0, true},
		{"bogus", "", 0, true},
	}
	for _, tc := range cases {
		got, dur, err := reports.ParseActivityWindow(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseActivityWindow(%q): expected error, got %q/%v", tc.in, got, dur)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseActivityWindow(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want || dur != tc.wantDur {
			t.Errorf("ParseActivityWindow(%q) = (%q, %v), want (%q, %v)", tc.in, got, dur, tc.want, tc.wantDur)
		}
	}
}

func TestClampActivityRunInterval(t *testing.T) {
	fromTS, toTS := int64(1000), int64(2000)
	end := func(v int64) *int64 { return &v }

	// Before window -> excluded.
	if _, _, ok := reports.ClampActivityRunInterval(100, end(900), fromTS, toTS); ok {
		t.Error("interval ending before fromTS must be excluded")
	}
	// After window -> excluded.
	if _, _, ok := reports.ClampActivityRunInterval(2100, end(2500), fromTS, toTS); ok {
		t.Error("interval starting after toTS must be excluded")
	}
	// Overlapping left and right -> clamped.
	s, e, ok := reports.ClampActivityRunInterval(500, end(2500), fromTS, toTS)
	if !ok || s != fromTS || e == nil || *e != toTS {
		t.Fatalf("clamped = (%d, %v, %v), want (%d, %d, true)", s, e, ok, fromTS, toTS)
	}
	// Active (open) run started before window -> start clamped, end remains nil.
	s, e, ok = reports.ClampActivityRunInterval(400, nil, fromTS, toTS)
	if !ok || s != fromTS || e != nil {
		t.Fatalf("open clamped = (%d, %v, %v), want (%d, nil, true)", s, e, ok, fromTS)
	}
	// Active run inside window -> preserved.
	s, e, ok = reports.ClampActivityRunInterval(1500, nil, fromTS, toTS)
	if !ok || s != 1500 || e != nil {
		t.Fatalf("open inner = (%d, %v, %v), want (1500, nil, true)", s, e, ok)
	}
}

func TestParseGitLogOutputMergeAndRegularAndWindowFilter(t *testing.T) {
	raw := "" +
		"aaaaaaa111111111111111111111111111111111\x1f1500\x1fparent1 parent2\x1fMerge branch 'feat/vrn-768-r1' into main\n" +
		"bbbbbbb222222222222222222222222222222222\x1f1200\x1fparent1\x1ffeat(desk): implement VRN-775 timeline\n" +
		"ccccccc333333333333333333333333333333333\x1f900\x1fparent1\x1fout of window commit\n" +
		"malformed line without separators\n"

	commits := reports.ParseGitLogOutput(raw, 1000, 2000)
	if len(commits) != 2 {
		t.Fatalf("len(commits) = %d, want 2 (%+v)", len(commits), commits)
	}
	// Sorted ascending by TS.
	if commits[0].ShortSHA != "bbbbbbb" || commits[0].IsMerge || commits[0].Task != "VRN-775" {
		t.Errorf("commits[0] = %+v, want regular commit VRN-775", commits[0])
	}
	if commits[1].ShortSHA != "aaaaaaa" || !commits[1].IsMerge || commits[1].Task != "VRN-768" {
		t.Errorf("commits[1] = %+v, want merge commit VRN-768", commits[1])
	}
}

func TestReadActivityTimelineEmptyAndSyntheticGitRepo(t *testing.T) {
	// Empty state with nil DB and empty repo path must never panic and returns empty non-nil slices.
	emptyResp, err := reports.ReadActivityTimeline(context.Background(), nil, "", "6h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline empty: %v", err)
	}
	if emptyResp.Window != "6h" || emptyResp.Runs == nil || emptyResp.Commits == nil || emptyResp.Friction.Items == nil {
		t.Fatalf("expected initialized non-nil slices, got %+v", emptyResp)
	}

	// Synthetic temp git repo with 1 regular commit and 1 merge commit.
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("commit", "--allow-empty", "-m", "feat: VRN-775 base commit")
	runGit("checkout", "-b", "feat-side")
	runGit("commit", "--allow-empty", "-m", "feat: VRN-776 side work")
	runGit("checkout", "main")
	runGit("merge", "--no-ff", "feat-side", "-m", "Merge VRN-776 into main")

	resp, err := reports.ReadActivityTimeline(context.Background(), nil, filepath.Clean(dir), "1h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline synthetic git: %v", err)
	}
	if len(resp.Commits) < 3 {
		t.Fatalf("expected >= 3 commits, got %d (%+v)", len(resp.Commits), resp.Commits)
	}
	merges := 0
	for _, c := range resp.Commits {
		if c.IsMerge {
			merges++
		}
	}
	if merges != 1 {
		t.Errorf("merge commits = %d, want 1", merges)
	}
	if resp.Oversight == nil || resp.Oversight.DecisionsTotal != 0 || resp.Oversight.RubberStampRisk != reports.RubberStampRiskLow {
		t.Errorf("oversight = %+v, want zeroed low-risk oversight", resp.Oversight)
	}
}

func TestComputeActivityOversightEmpty(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	got := reports.ComputeActivityOversight(nil, now)
	if got.DecisionsTotal != 0 || got.ApprovedCount != 0 || got.InterventionsCount != 0 {
		t.Fatalf("empty counts = %+v, want all zero", got)
	}
	if got.InterventionRate != 0 || got.MedianReviewSec != 0 || got.FastStreakMax != 0 {
		t.Fatalf("empty rates/medians = %+v, want all zero", got)
	}
	if got.RubberStampRisk != reports.RubberStampRiskLow || got.CooldownRecommended {
		t.Fatalf("empty risk/cooldown = %+v, want low / false", got)
	}
}

func TestComputeActivityOversightNormalRhythmAndMixedInterventions(t *testing.T) {
	base := time.Date(2026, 4, 20, 10, 0, 0, 0, time.UTC)
	ts := func(sec int) *time.Time {
		v := base.Add(time.Duration(sec) * time.Second)
		return &v
	}
	samples := []reports.OperatorDecisionSample{
		{CreatedAt: ts(0), DecidedAt: base.Add(60 * time.Second), Verdict: "approve"},
		{CreatedAt: ts(100), DecidedAt: base.Add(190 * time.Second), Verdict: "return"},
		{CreatedAt: ts(300), DecidedAt: base.Add(345 * time.Second), Verdict: "accepted"},
		{CreatedAt: ts(500), DecidedAt: base.Add(575 * time.Second), Verdict: "edited"},
	}

	got := reports.ComputeActivityOversight(samples, base.Add(600*time.Second))
	if got.DecisionsTotal != 4 || got.ApprovedCount != 2 || got.InterventionsCount != 2 {
		t.Fatalf("counts = %+v, want 4/2/2", got)
	}
	if got.InterventionRate != 0.5 {
		t.Errorf("intervention_rate = %v, want 0.5", got.InterventionRate)
	}
	// Durations: 60, 90, 45, 75 -> sorted [45, 60, 75, 90] -> median 67.5
	if got.MedianReviewSec != 67.5 {
		t.Errorf("median_review_sec = %v, want 67.5", got.MedianReviewSec)
	}
	if got.FastStreakMax != 0 {
		t.Errorf("fast_streak_max = %d, want 0", got.FastStreakMax)
	}
	if got.RubberStampRisk != reports.RubberStampRiskLow || got.CooldownRecommended {
		t.Errorf("risk/cooldown = (%q, %v), want (low, false)", got.RubberStampRisk, got.CooldownRecommended)
	}
}

func TestComputeActivityOversightFastStreakTriggersHighAndCooldown(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)
	samples := make([]reports.OperatorDecisionSample, 0, 5)
	for i := range 5 {
		created := base.Add(time.Duration(i*10) * time.Second)
		decided := created.Add(6 * time.Second)
		samples = append(samples, reports.OperatorDecisionSample{
			CreatedAt: &created,
			DecidedAt: decided,
			Verdict:   "approve",
		})
	}

	got := reports.ComputeActivityOversight(samples, base.Add(2*time.Minute))
	if got.DecisionsTotal != 5 || got.ApprovedCount != 5 || got.InterventionsCount != 0 {
		t.Fatalf("counts = %+v, want 5/5/0", got)
	}
	if got.FastStreakMax != 5 {
		t.Errorf("fast_streak_max = %d, want 5", got.FastStreakMax)
	}
	if got.MedianReviewSec != 6 {
		t.Errorf("median_review_sec = %v, want 6", got.MedianReviewSec)
	}
	if got.RubberStampRisk != reports.RubberStampRiskHigh {
		t.Errorf("rubber_stamp_risk = %q, want high", got.RubberStampRisk)
	}
	if !got.CooldownRecommended {
		t.Errorf("cooldown_recommended = false, want true")
	}
}

func TestComputeActivityOversightVolumeZeroInterventionsHighRisk(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)
	samples := make([]reports.OperatorDecisionSample, 0, 8)
	// Each decision takes 18s (>= 15s so fast_streak_max == 0, but < 20s median with 0 interventions and >= 8 total).
	for i := range 8 {
		created := base.Add(time.Duration(i*60) * time.Second)
		decided := created.Add(18 * time.Second)
		samples = append(samples, reports.OperatorDecisionSample{
			CreatedAt: &created,
			DecidedAt: decided,
			Verdict:   "merge",
		})
	}

	got := reports.ComputeActivityOversight(samples, base.Add(10*time.Minute))
	if got.FastStreakMax != 0 {
		t.Errorf("fast_streak_max = %d, want 0", got.FastStreakMax)
	}
	if got.RubberStampRisk != reports.RubberStampRiskHigh || !got.CooldownRecommended {
		t.Errorf("risk/cooldown = (%q, %v), want (high, true)", got.RubberStampRisk, got.CooldownRecommended)
	}
}

func TestComputeActivityOversightElevatedAndStreakResetByIntervention(t *testing.T) {
	base := time.Date(2026, 4, 20, 11, 0, 0, 0, time.UTC)
	mk := func(offsetSec, durSec int, verdict string) reports.OperatorDecisionSample {
		c := base.Add(time.Duration(offsetSec) * time.Second)
		return reports.OperatorDecisionSample{
			CreatedAt: &c,
			DecidedAt: c.Add(time.Duration(durSec) * time.Second),
			Verdict:   verdict,
		}
	}
	samples := []reports.OperatorDecisionSample{
		mk(0, 8, "approve"),
		mk(20, 9, "approve"),
		mk(40, 10, "approve"),
		mk(70, 40, "changes_requested"),
		mk(140, 11, "approve"),
		mk(170, 12, "approve"),
	}

	got := reports.ComputeActivityOversight(samples, base.Add(5*time.Minute))
	if got.DecisionsTotal != 6 || got.ApprovedCount != 5 || got.InterventionsCount != 1 {
		t.Fatalf("counts = %+v, want 6/5/1", got)
	}
	if got.FastStreakMax != 3 {
		t.Errorf("fast_streak_max = %d, want 3 (streak reset on intervention)", got.FastStreakMax)
	}
	if got.RubberStampRisk != reports.RubberStampRiskElevated || got.CooldownRecommended {
		t.Errorf("risk/cooldown = (%q, %v), want (elevated, false)", got.RubberStampRisk, got.CooldownRecommended)
	}
}

func TestComputeActivityOversightLongContinuousSessionCooldown(t *testing.T) {
	base := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	buildContinuous := func(withBreak bool) []reports.OperatorDecisionSample {
		out := make([]reports.OperatorDecisionSample, 0, 12)
		cursor := base
		for i := range 12 {
			if withBreak && i == 6 {
				cursor = cursor.Add(6 * time.Minute)
			}
			c := cursor
			d := cursor.Add(45 * time.Second)
			verdict := "approve"
			if i%4 == 0 {
				verdict = "return"
			}
			out = append(out, reports.OperatorDecisionSample{CreatedAt: &c, DecidedAt: d, Verdict: verdict})
			cursor = d.Add(2 * time.Minute)
		}
		return out
	}

	continuous := buildContinuous(false)
	windowEnd := continuous[len(continuous)-1].DecidedAt.Add(time.Minute)
	gotCont := reports.ComputeActivityOversight(continuous, windowEnd)
	if gotCont.RubberStampRisk != reports.RubberStampRiskLow {
		t.Errorf("continuous slow risk = %q, want low", gotCont.RubberStampRisk)
	}
	if !gotCont.CooldownRecommended {
		t.Errorf("continuous 12 decisions in <60m without >=5m pause must recommend cooldown")
	}

	withBreak := buildContinuous(true)
	windowEndBreak := withBreak[len(withBreak)-1].DecidedAt.Add(time.Minute)
	gotBreak := reports.ComputeActivityOversight(withBreak, windowEndBreak)
	if gotBreak.CooldownRecommended {
		t.Errorf("12 decisions split by 6m pause must NOT recommend cooldown, got %+v", gotBreak)
	}
}

func TestComputeActivityOversightMissingCreatedAtAndInterShiftCutoff(t *testing.T) {
	base := time.Date(2026, 4, 20, 10, 0, 0, 0, time.UTC)
	// First decision has no CreatedAt; second is 2 hours later (>1h cutoff -> excluded from median);
	// next 3 are 5s apart (consecutive approvals without CreatedAt -> fast streak).
	samples := []reports.OperatorDecisionSample{
		{DecidedAt: base, Verdict: "approve"},
		{DecidedAt: base.Add(2 * time.Hour), Verdict: "approve"},
		{DecidedAt: base.Add(2*time.Hour + 5*time.Second), Verdict: "approve"},
		{DecidedAt: base.Add(2*time.Hour + 10*time.Second), Verdict: "approve"},
	}

	got := reports.ComputeActivityOversight(samples, base.Add(3*time.Hour))
	// Only the two 5s intervals are <= 3600s -> median must be 5s (not skewed by 7200s pause).
	if got.MedianReviewSec != 5 {
		t.Errorf("median_review_sec = %v, want 5", got.MedianReviewSec)
	}
	if got.RubberStampRisk != reports.RubberStampRiskElevated {
		t.Errorf("rubber_stamp_risk = %q, want elevated", got.RubberStampRisk)
	}
}
