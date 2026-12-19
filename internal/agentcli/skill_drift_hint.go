package agentcli

import (
	"os"
	"strings"

	"vernier/internal/agentcli/ops"
)

const (
	skillDriftWarningCode = "skill_drifted"
	skillDriftNextCmd     = "vrn setup"
	skipSkillDriftEnv     = "VRN_SKIP_SKILL_DRIFT_HINT"
)

// briefDoctorWarningsCollector is injectable for deterministic tests.
var briefDoctorWarningsCollector = defaultCollectBriefDoctorWarnings

// skillDriftHomeDir resolves the home directory for SKILL.md drift checks (injectable in tests).
var skillDriftHomeDir = os.UserHomeDir

// collectBriefDoctorWarnings returns compact doctor_warnings entries for brief
// only when installed SKILL.md files have drifted from the embedded reference.
func collectBriefDoctorWarnings() []object {
	if shouldSkipSkillDriftHint(os.Getenv(skipSkillDriftEnv)) {
		return nil
	}
	if briefDoctorWarningsCollector == nil {
		return nil
	}
	return briefDoctorWarningsCollector()
}

func shouldSkipSkillDriftHint(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	return v != "" && v != "0" && v != "false" && v != "no"
}

func defaultCollectBriefDoctorWarnings() []object {
	if skillDriftHomeDir == nil {
		return nil
	}
	home, err := skillDriftHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return collectSkillDriftWarningsForHome(home)
}

func collectSkillDriftWarningsForHome(home string) []object {
	paths := ops.FindDriftedSkillPaths(home)
	if len(paths) == 0 {
		return nil
	}
	return []object{
		{
			"code":     skillDriftWarningCode,
			"paths":    paths,
			"next_cmd": skillDriftNextCmd,
		},
	}
}
