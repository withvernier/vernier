package observability

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestFrictionDefaultsAndRuneLimits(t *testing.T) {
	m := &Metrics{Project: " local ", SkillSHA: func() string { return "current" }}
	none, err := m.normalizeFrictionSubmitRequest(FrictionSubmitRequest{Category: " NONE "})
	if err != nil || none.Severity != "low" || none.Summary != "Ничего не мешало" || none.ProjectKey != "local" || none.SkillSHA != "current" {
		t.Fatalf("default report = %+v, %v", none, err)
	}
	long := strings.Repeat("ж", 1001)
	report, err := m.normalizeFrictionSubmitRequest(FrictionSubmitRequest{
		Category: "CLI_Ergonomics", TaskKey: " vrn-42 ", PartKey: " r2 ", SkillSHA: " supplied ",
		Summary: long, Suggestion: long, CommandHint: long,
	})
	if err != nil || report.SkillSHA != "supplied" || report.Category != "cli_ergonomics" || report.Severity != "med" || report.TaskKey != "VRN-42" || report.PartKey != "R2" {
		t.Fatalf("normalized report = %+v, %v", report, err)
	}
	if report.Summary != strings.Repeat("ж", 1000) || report.Suggestion != report.Summary || report.CommandHint != strings.Repeat("ж", 300) {
		t.Fatal("report field limits must count Unicode code points")
	}
}

func TestFrictionTaintGateSeesNormalizedKeyBeforeWrite(t *testing.T) {
	handler := &FrictionHandler{
		Metrics: &Metrics{SkillSHA: func() string { return "current" }},
		Publish: func(deskkit.StreamEvent) { t.Fatal("published rejected report") },
	}
	req := FrictionSubmitRequest{Category: "none", RunID: 73, TaskKey: " vrn-42 "}
	if _, err := handler.submitFrictionReport(t.Context(), req); err == nil {
		t.Fatal("missing taint gate allowed submission")
	}
	handler.CheckTaint = func(_ context.Context, _ *dbgen.Queries, run int64, task string) error {
		if run != 73 || task != "VRN-42" {
			t.Fatalf("checked run %d task %q", run, task)
		}
		return deskkit.ErrTaintBlocked
	}
	if response, err := handler.submitFrictionReport(t.Context(), req); !errors.Is(err, deskkit.ErrTaintBlocked) || response.Accepted {
		t.Fatalf("blocked submission returned %+v, %v", response, err)
	}
}

func TestFrictionEvidenceOnlyInOperatorProjection(t *testing.T) {
	row := dbgen.AgentFrictionReport{
		Summary: "visible", CorroborationStatus: FrictionContradicted, CorroborationNote: "private", CorroboratingEventIds: json.RawMessage("[7,11]"),
	}
	agent, err := json.Marshal(mapAgentFrictionView(row))
	if err != nil || strings.Contains(string(agent), "corroborat") || strings.Contains(string(agent), "private") || !strings.Contains(string(agent), "visible") {
		t.Fatalf("agent projection: %s (%v)", agent, err)
	}
	op := mapOperatorFrictionView(row)
	if op.CorroborationNote != "private" || op.CorroborationStatus != FrictionContradicted || !slices.Equal(op.CorroboratingEventIDs, []int64{7, 11}) {
		t.Fatalf("operator projection: %+v", op)
	}
	row.CorroboratingEventIds = nil
	if ids := mapOperatorFrictionView(row).CorroboratingEventIDs; ids == nil || len(ids) != 0 {
		t.Fatalf("empty event list must encode as [], got %#v", ids)
	}
}
