package coord

import (
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
)

func TestFrictionPacketGroupsByCategoryAndSkill(t *testing.T) {
	rows := []dbgen.AgentFrictionReport{
		{ID: 1, Category: " Build ", SkillSha: "a", Severity: "high", CorroborationStatus: "contradicted"},
		{ID: 2, Category: "build", SkillSha: "b", TaskKey: "VRN-2", Summary: "repeat", CorroborationStatus: "corroborated"},
		{ID: 3, Category: "Build", SkillSha: "B", TaskKey: "VRN-2", Summary: "repeat"},
		{ID: 4, Category: "none", SkillSha: "b"},
	}
	got := groupOpenFrictionForPacket(rows, strings.ToLower)
	if len(got) != 2 || got[0].SkillSHA != "b" || !got[0].ActionRecommended || got[0].CorroboratedCount != 1 || got[0].TotalCount != 2 || len(got[0].TaskKeys) != 1 || len(got[0].SampleSummaries) != 1 || got[1].ActionRecommended {
		t.Fatalf("groups = %+v", got)
	}
}
