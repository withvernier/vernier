package agentcli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestScheduleCLIReportsInterruptedAssessment(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	active := queueTask(1, "Active", "active.go")
	active.Runs = []binding{{ID: 1, Plan: 1, Part: "R1", Holder: "alice"}}
	var snapshot state
	snapshot.Data.Tasks = []task{active, queueTask(2, "Ready", "ready.go")}
	report := buildScheduleContext(ctx, snapshot, "bob")
	if report.Failure == nil || report.Failure.Code != "assessment_cancelled" || len(report.Active) != 1 || len(report.Compatible) != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	for name, payload := range map[string]any{"full": report, "compact": compactBriefSchedule(report)} {
		data, err := json.Marshal(payload)
		if err != nil || !strings.Contains(string(data), `"assessment_cancelled"`) ||
			!strings.Contains(string(data), `"compatible":[]`) || !strings.Contains(string(data), `"holder":"alice"`) {
			t.Errorf("%s CLI snapshot lost cancellation/active data: %s (%v)", name, data, err)
		}
	}
}
