package coordination_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/gitcheck"
)

func TestChiefPendingControlLevels(t *testing.T) {
	raw := []byte(`{"letters":[{"id":1,"status":"pending"},{"id":2,"critical":{}}],"tasks":[{"history":[{"id":3}]}]}`)
	for _, tc := range []struct {
		level      string
		a1, a2, a3 bool
	}{
		{coordination.ControlLevelA0, false, false, false},
		{coordination.ControlLevelA1, true, false, false},
		{coordination.ControlLevelA2, true, true, false},
		{coordination.ControlLevelA3, true, true, true},
		{coordination.ControlLevelA4, true, true, true},
		{"unknown", false, false, false},
	} {
		got := coord.PendingDecisions(t.Context(), raw, tc.level, nil)
		if len(got) != 3 || got[0].Gate != "A3" || got[0].Delegable != tc.a3 ||
			got[1].Gate != "A1" || got[1].Delegable != tc.a1 ||
			got[2].Gate != "A2" || got[2].Delegable != tc.a2 {
			t.Errorf("control level %q: %+v", tc.level, got)
		}
	}
	for _, invalid := range []string{"", "{", `{"tasks":true}`} {
		if got := coord.PendingDecisions(t.Context(), []byte(invalid), coordination.ControlLevelA4, nil); got != nil {
			t.Errorf("malformed snapshot %q: %+v", invalid, got)
		}
	}
}

func TestChiefPendingDecisionsIncludesMergeBlocked(t *testing.T) {
	raw := []byte(`{"letters":[],"tasks":[]}`)
	got := coord.PendingDecisions(t.Context(), raw, coordination.ControlLevelA4, func(_ context.Context, _ json.RawMessage) []gitcheck.Integration {
		return []gitcheck.Integration{
			{CanMerge: true, SHA: "aaa111", Source: "feat/ok", Target: "main"},
			{CanMerge: false, SHA: "bbb222", Source: "feat/blocked", Target: "main", MergeBlocked: "dirty worktree"},
			{CanMerge: false, SHA: "ccc333", Source: "feat/conflict", Target: "main", Conflicts: []string{"go.mod"}},
		}
	})
	if len(got) != 3 {
		t.Fatalf("expected 3 A4 decisions (1 merge + 2 merge_blocked), got %+v", got)
	}
	if got[0].Kind != "merge" || !got[0].Delegable || got[0].MergeBlocked != "" {
		t.Fatalf("unexpected clean merge decision: %+v", got[0])
	}
	if got[1].Kind != "merge_blocked" || got[1].Delegable || got[1].MergeBlocked != "dirty worktree" {
		t.Fatalf("unexpected blocked merge decision: %+v", got[1])
	}
	if got[2].Kind != "merge_blocked" || got[2].Delegable || got[2].MergeBlocked != "conflicts: go.mod" {
		t.Fatalf("unexpected conflict merge decision: %+v", got[2])
	}
}

func TestChiefFastChatForwardsRecentQAAndContextToDeepChat(t *testing.T) {
	f := newChiefFixture(t)
	_ = seedFastChatSessionWithTurn(t, f, "main-cli-qa-forward")
	q := dbgen.New(f.app.db)
	disp, err := q.CoordinatorUpsertPendingDispatch(t.Context(), dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskKey: "VRN-901", TaskTitle: "Broken worker", PartKey: "R1",
		PlanVersion: 1, Repo: f.app.coordination().ChiefEngine().ProjectKey(), Priority: 1,
		ProfileID: "claude", Paths: []byte(`["a.go"]`),
	})
	if err != nil {
		t.Fatalf("seed pending dispatch: %v", err)
	}
	exitCode := int32(2)
	if _, err := q.CoordinatorFinishDispatch(t.Context(), dbgen.CoordinatorFinishDispatchParams{
		ID: disp.ID, Status: "failed", ExitCode: &exitCode, ErrorMessage: "exit status 2: vet failed",
	}); err != nil {
		t.Fatalf("mark failed dispatch: %v", err)
	}

	var deepPrompt string
	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.Ephemeral {
			return coordinator.ChiefExecResult{Output: "Блокер на VRN-901 связан с go vet."}, nil
		}
		deepPrompt = req.Prompt
		return coordinator.ChiefExecResult{
			SessionID: "main-cli-qa-forward",
			Output:    chiefVrnActionsOutput("Принял контекст Fast-Chat.", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	eng := f.app.coordination().ChiefEngine()

	fastResp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "почему упал VRN-901?",
	})
	if err != nil || fastResp.Turn.Status != coordinator.TurnStatusCompleted {
		t.Fatalf("Fast-Chat Wake failed: resp=%+v err=%v", fastResp.Turn, err)
	}
	deepResp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "запусти волну и разблокируй VRN-901",
	})
	if err != nil || deepResp.Turn.Status != coordinator.TurnStatusCompleted {
		t.Fatalf("Deep-Chat Wake failed: resp=%+v err=%v", deepResp.Turn, err)
	}
	for _, want := range []string{
		"почему упал VRN-901?",
		"Блокер на VRN-901 связан с go vet.",
		`"recent_fast_chat"`,
		`"failed_dispatches"`,
		`"VRN-901"`,
		`"disk_free_mb"`,
	} {
		if !strings.Contains(deepPrompt, want) {
			t.Fatalf("Deep-Chat prompt missing %q:\n%s", want, deepPrompt)
		}
	}
}
