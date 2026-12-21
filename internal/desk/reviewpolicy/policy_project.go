package reviewpolicy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// LoadTaskPrefix reads <repoRoot>/.vernier/policy.yaml and returns the validated project.task_prefix.
// When the file does not exist, it returns riskpath.DefaultTaskPrefix; invalid configs fail closed.
func LoadTaskPrefix(repoRoot string) (string, error) {
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		return riskpath.DefaultTaskPrefix, nil
	}
	full := filepath.Join(repoRoot, filepath.FromSlash(RepoPolicyRelPath))
	raw, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return riskpath.DefaultTaskPrefix, nil
	}
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать %s: %w", RepoPolicyRelPath, err)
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
