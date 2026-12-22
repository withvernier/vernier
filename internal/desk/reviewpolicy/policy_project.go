package reviewpolicy

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"vernier/internal/desk/riskpath"
)

// ProjectConfig defines project-level settings in .vernier/policy.yaml.
type ProjectConfig struct {
	TaskPrefix string `yaml:"task_prefix"`
}

var taskKeyRegexpCache sync.Map

// DefaultProjectConfig returns the default project configuration.
func DefaultProjectConfig() ProjectConfig {
	return ProjectConfig{
		TaskPrefix: riskpath.DefaultTaskPrefix,
	}
}

// ParseProjectConfig validates project configuration, defaulting empty task_prefix to VRN
// and failing closed on explicitly invalid values.
func ParseProjectConfig(raw ProjectConfig) (ProjectConfig, error) {
	if strings.TrimSpace(raw.TaskPrefix) == "" {
		return DefaultProjectConfig(), nil
	}
	norm, err := riskpath.ValidateTaskPrefix(raw.TaskPrefix)
	if err != nil {
		return ProjectConfig{}, fmt.Errorf("некорректный project.task_prefix %q: %w", raw.TaskPrefix, err)
	}
	return ProjectConfig{TaskPrefix: norm}, nil
}

// EffectiveTaskPrefix returns the normalized task prefix for the policy.
func (p RiskPolicy) EffectiveTaskPrefix() string {
	return riskpath.NormalizeTaskPrefix(p.Project.TaskPrefix)
}

// LoadTaskPrefix reads <repoRoot>/.vernier/policy.yaml (falling back to Git blob in bare repos)
// and returns the validated project.task_prefix. Missing file returns DefaultTaskPrefix; invalid configs fail closed.
func LoadTaskPrefix(repoRoot string) (string, error) {
	return LoadTaskPrefixForBranch(repoRoot, "")
}

// LoadTaskPrefixForBranch reads .vernier/policy.yaml from the live working tree first, falling
// back to git show <targetBranch>:.vernier/policy.yaml when the working-tree file is absent.
func LoadTaskPrefixForBranch(repoRoot, targetBranch string) (string, error) {
	raw, found, err := readRepoPolicyBytes(repoRoot, targetBranch)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать %s: %w", RepoPolicyRelPath, err)
	}
	if !found {
		return riskpath.DefaultTaskPrefix, nil
	}
	policy, err := ParsePolicyYAML(raw)
	if err != nil {
		return "", err
	}
	return policy.EffectiveTaskPrefix(), nil
}

// TaskKeyRegexp returns a cached regexp matching canonical task keys for the normalized prefix.
func TaskKeyRegexp(prefix string) *regexp.Regexp {
	norm := riskpath.NormalizeTaskPrefix(prefix)
	if cached, ok := taskKeyRegexpCache.Load(norm); ok {
		return cached.(*regexp.Regexp)
	}
	compiled := regexp.MustCompile(`\b` + norm + `-([1-9][0-9]*)\b`)
	actual, _ := taskKeyRegexpCache.LoadOrStore(norm, compiled)
	return actual.(*regexp.Regexp)
}
