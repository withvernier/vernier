package ops

import (
	"os"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

const (
	SkillDriftWarningCode = "skill_drifted"
	SkillDriftNextCmd     = "vrn setup"
	SkipSkillDriftEnv     = "VRN_SKIP_SKILL_DRIFT_HINT"
)

// BriefDoctorWarningsCollector is injectable for deterministic tests.
var BriefDoctorWarningsCollector = DefaultCollectBriefDoctorWarnings

// SkillDriftHomeDir resolves the home directory for SKILL.md drift checks (injectable in tests).
var SkillDriftHomeDir = os.UserHomeDir

// CollectBriefDoctorWarnings returns compact doctor_warnings entries for brief
// only when installed SKILL.md files have drifted from the embedded reference.
func CollectBriefDoctorWarnings() []deskclient.Object {
	if ShouldSkipSkillDriftHint(os.Getenv(SkipSkillDriftEnv)) {
		return nil
	}
	if BriefDoctorWarningsCollector == nil {
		return nil
	}
	return BriefDoctorWarningsCollector()
}

func ShouldSkipSkillDriftHint(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	return v != "" && v != "0" && v != "false" && v != "no"
}

func DefaultCollectBriefDoctorWarnings() []deskclient.Object {
	if SkillDriftHomeDir == nil {
		return nil
	}
	home, err := SkillDriftHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return CollectSkillDriftWarningsForHome(home)
}

func CollectSkillDriftWarningsForHome(home string) []deskclient.Object {
	paths := FindDriftedSkillPaths(home)
	if len(paths) == 0 {
		return nil
	}
	return []deskclient.Object{
		{
			"code":     SkillDriftWarningCode,
			"paths":    paths,
			"next_cmd": SkillDriftNextCmd,
		},
	}
}
