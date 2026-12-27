package coordinator

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultTaskPrefix     = "VRN"
	DefaultPartRetryCap   = 2
	maxPartRetryCap       = 10
	maxCoordinatorTimeout = 30 * time.Minute

	verifiableNonTaskRefPattern = `\b(?:dispatch|intake|claim|letter|run|card|review|request)(?:_id|_job_id)?\s*[:=#]\s*[A-Za-z0-9_:-]+|\b(?:commit|sha(?:256)?)\s*[:=#]\s*[0-9a-f]{7,64}\b`
)

var (
	taskPrefixRe             = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	anyTaskKeyRe             = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
	verifiableNonTaskRefRe   = regexp.MustCompile(`(?i)(?:` + verifiableNonTaskRefPattern + `)`)
	taskKeyRegexpCache       sync.Map
	verifiableRefRegexpCache sync.Map
)

// ValidateTaskPrefix trims, uppercases, and validates a task prefix against ^[A-Z][A-Z0-9]{1,9}$.
func ValidateTaskPrefix(raw string) (string, error) {
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if !taskPrefixRe.MatchString(norm) {
		return "", fmt.Errorf("invalid task_prefix %q (expected ^[A-Z][A-Z0-9]{1,9}$)", raw)
	}
	return norm, nil
}

// NormalizeTaskPrefix returns the validated uppercase prefix or DefaultTaskPrefix ("VRN").
func NormalizeTaskPrefix(raw string) string {
	if norm, err := ValidateTaskPrefix(raw); err == nil {
		return norm
	}
	return DefaultTaskPrefix
}

func resolveTaskPrefix(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return DefaultTaskPrefix, true
	}
	norm, err := ValidateTaskPrefix(raw)
	return norm, err == nil
}

// TaskKeyRegexp returns a cached regexp matching ^<PREFIX>-[1-9][0-9]*$ for the normalized prefix.
func TaskKeyRegexp(prefix string) *regexp.Regexp {
	norm := NormalizeTaskPrefix(prefix)
	if cached, ok := taskKeyRegexpCache.Load(norm); ok {
		return cached.(*regexp.Regexp)
	}
	compiled := regexp.MustCompile(`^` + norm + `-[1-9][0-9]*$`)
	actual, _ := taskKeyRegexpCache.LoadOrStore(norm, compiled)
	return actual.(*regexp.Regexp)
}

// ValidTaskKey reports whether key matches ^<PREFIX>-[1-9][0-9]*$ for prefix (defaulting empty prefix to VRN).
// Explicitly invalid non-empty prefixes fail closed.
func ValidTaskKey(key, prefix string) bool {
	norm, ok := resolveTaskPrefix(prefix)
	if !ok {
		return false
	}
	return TaskKeyRegexp(norm).MatchString(strings.TrimSpace(key))
}

func verifiableRefRegexp(prefix string) *regexp.Regexp {
	norm, ok := resolveTaskPrefix(prefix)
	if !ok {
		return verifiableNonTaskRefRe
	}
	if cached, ok := verifiableRefRegexpCache.Load(norm); ok {
		return cached.(*regexp.Regexp)
	}
	compiled := regexp.MustCompile(`(?i)(?:\b` + norm + `-[1-9][0-9]*\b|` + verifiableNonTaskRefPattern + `)`)
	actual, _ := verifiableRefRegexpCache.LoadOrStore(norm, compiled)
	return actual.(*regexp.Regexp)
}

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
		if !anyTaskKeyRe.MatchString(task) {
			return fmt.Errorf("invalid task_priorities key %q (expected PREFIX-N)", task)
		}
		if err := validateTaskPriorityValue(task, priority); err != nil {
			return err
		}
	}
	return nil
}

// ValidateTaskPrioritiesWithPrefix validates task_priorities keys strictly against taskPrefix (defaulting to VRN).
func ValidateTaskPrioritiesWithPrefix(priorities map[string]string, taskPrefix string) error {
	norm, ok := resolveTaskPrefix(taskPrefix)
	if !ok {
		return fmt.Errorf("invalid task_prefix %q", taskPrefix)
	}
	re := TaskKeyRegexp(norm)
	for task, priority := range priorities {
		if !re.MatchString(task) {
			return fmt.Errorf("invalid task_priorities key %q (expected %s-N)", task, norm)
		}
		if err := validateTaskPriorityValue(task, priority); err != nil {
			return err
		}
	}
	return nil
}

func validateTaskPriorityValue(task, priority string) error {
	switch priority {
	case "P0", "P1", "P2", "P3":
		return nil
	default:
		return fmt.Errorf("task_priorities.%s must be P0, P1, P2 or P3, got %q", task, priority)
	}
}

func cmpOr(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
