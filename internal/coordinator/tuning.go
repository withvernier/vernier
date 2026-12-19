package coordinator

import (
	"fmt"
	"regexp"
	"time"
)

const (
	DefaultPartRetryCap   = 2
	maxPartRetryCap       = 10
	maxCoordinatorTimeout = 30 * time.Minute
)

var taskPriorityKey = regexp.MustCompile(`^VRN-[1-9][0-9]*$`)

// ExecutionLimits holds optional budgets for coordinator operations and retries.
type ExecutionLimits struct {
	ChiefTimeout             *string `koanf:"chief_timeout" yaml:"chief_timeout,omitempty" json:"chief_timeout,omitempty"`
	ChiefDeepAnalysisTimeout *string `koanf:"chief_deep_analysis_timeout" yaml:"chief_deep_analysis_timeout,omitempty" json:"chief_deep_analysis_timeout,omitempty"`
	IntakeTimeout            *string `koanf:"intake_timeout" yaml:"intake_timeout,omitempty" json:"intake_timeout,omitempty"`
	PartRetryCap             *int    `koanf:"part_retry_cap" yaml:"part_retry_cap,omitempty" json:"part_retry_cap,omitempty"`
}

func (t ExecutionLimits) validate() error {
	for _, field := range []struct {
		name  string
		value *string
	}{
		{"chief_timeout", t.ChiefTimeout},
		{"chief_deep_analysis_timeout", t.ChiefDeepAnalysisTimeout},
		{"intake_timeout", t.IntakeTimeout},
	} {
		if field.value == nil {
			continue
		}
		d, err := time.ParseDuration(*field.value)
		if err != nil || d < time.Second || d > maxCoordinatorTimeout {
			return fmt.Errorf("%s must be between 1s and %s, got %q", field.name, maxCoordinatorTimeout, *field.value)
		}
	}
	if t.PartRetryCap != nil && (*t.PartRetryCap < 1 || *t.PartRetryCap > maxPartRetryCap) {
		return fmt.Errorf("part_retry_cap must be between 1 and %d, got %d", maxPartRetryCap, *t.PartRetryCap)
	}
	return nil
}

func (t *ExecutionLimits) apply(override ExecutionLimits) {
	if override.ChiefTimeout != nil {
		t.ChiefTimeout = override.ChiefTimeout
	}
	if override.ChiefDeepAnalysisTimeout != nil {
		t.ChiefDeepAnalysisTimeout = override.ChiefDeepAnalysisTimeout
	}
	if override.IntakeTimeout != nil {
		t.IntakeTimeout = override.IntakeTimeout
	}
	if override.PartRetryCap != nil {
		t.PartRetryCap = override.PartRetryCap
	}
}

func (cfg CoordinatorConfig) ChiefExecutionTimeout() time.Duration {
	return coordinatorTimeout(cfg.ChiefTimeout, DefaultChiefTurnTimeout)
}

func (cfg CoordinatorConfig) ChiefDeepExecutionTimeout() time.Duration {
	return coordinatorTimeout(cfg.ChiefDeepAnalysisTimeout, DefaultChiefDeepAnalysisTimeout)
}

func (cfg CoordinatorConfig) IntakeExecutionTimeout() time.Duration {
	return coordinatorTimeout(cfg.IntakeTimeout, DefaultIntakeTimeout)
}

func (cfg CoordinatorConfig) EffectivePartRetryCap() int {
	if cfg.PartRetryCap == nil {
		return DefaultPartRetryCap
	}
	return *cfg.PartRetryCap
}

func coordinatorTimeout(raw *string, fallback time.Duration) time.Duration {
	if raw == nil {
		return fallback
	}
	d, err := time.ParseDuration(*raw)
	if err != nil || d < time.Second || d > maxCoordinatorTimeout {
		return fallback
	}
	return d
}

func validateTaskPriorities(priorities map[string]string) error {
	for task, priority := range priorities {
		if !taskPriorityKey.MatchString(task) {
			return fmt.Errorf("invalid task_priorities key %q (expected VRN-N)", task)
		}
		switch priority {
		case "P0", "P1", "P2", "P3":
		default:
			return fmt.Errorf("task_priorities.%s must be P0, P1, P2 or P3, got %q", task, priority)
		}
	}
	return nil
}
