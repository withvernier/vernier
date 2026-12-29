package plugins

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adhocore/gronx"
	"github.com/bmatcuk/doublestar/v4"
	"go.yaml.in/yaml/v3"

	"vernier/pkg/pluginapi"
)

const (
	// WorkflowSchemaVersion is the required schema version for .vernier/workflows.yaml.
	WorkflowSchemaVersion = 1
	// MaxWorkflowFileBytes bounds .vernier/workflows.yaml size (256 KiB).
	MaxWorkflowFileBytes = 256 << 10
	// MaxWorkflowRules caps the number of workflow rules declared in one file.
	MaxWorkflowRules = 64
	// MaxWorkflowSteps caps steps per workflow rule to prevent runaway chains.
	MaxWorkflowSteps = 8
	// MaxWorkflowMatchEntries bounds match predicates per workflow rule.
	MaxWorkflowMatchEntries = 32
)

var (
	// ErrInvalidWorkflowFile indicates a syntax, schema, or bounds violation in .vernier/workflows.yaml.
	ErrInvalidWorkflowFile = errors.New("plugins: invalid workflows file")
	// ErrInvalidCronExpr indicates a malformed 5-field cron expression.
	ErrInvalidCronExpr = errors.New("plugins: invalid cron expression")

	workflowIDRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	workflowStepIDRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	workflowPlaceholderRe = regexp.MustCompile(`\{\{\s*((?:event\.[A-Za-z0-9_.-]+)|(?:steps\.[A-Za-z0-9_-]+\.[A-Za-z0-9_.-]+))\s*\}\}`)
)

// WorkflowFile is the strict declarative root schema for .vernier/workflows.yaml.
type WorkflowFile struct {
	Version   int            `yaml:"version" json:"version"`
	Workflows []WorkflowRule `yaml:"workflows" json:"workflows"`
}

// WorkflowRule defines one event- or cron-triggered declarative action chain.
type WorkflowRule struct {
	ID      string            `yaml:"id" json:"id"`
	Name    string            `yaml:"name,omitempty" json:"name,omitempty"`
	Enabled bool              `yaml:"enabled" json:"enabled"`
	On      WorkflowTrigger   `yaml:"on" json:"on"`
	Match   map[string]string `yaml:"match,omitempty" json:"match,omitempty"`
	Steps   []WorkflowStep    `yaml:"steps" json:"steps"`
}

// WorkflowTrigger specifies when a WorkflowRule fires (event glob, cron schedule, or both).
type WorkflowTrigger struct {
	Event        string `yaml:"event,omitempty" json:"event,omitempty"`
	SourcePlugin string `yaml:"source_plugin,omitempty" json:"source_plugin,omitempty"`
	ScheduleCron string `yaml:"schedule_cron,omitempty" json:"schedule_cron,omitempty"`
}

// WorkflowStep defines one plugin action invocation inside a WorkflowRule chain.
type WorkflowStep struct {
	ID              string         `yaml:"id" json:"id"`
	Plugin          string         `yaml:"plugin" json:"plugin"`
	Action          string         `yaml:"action" json:"action"`
	RiskTier        string         `yaml:"risk_tier" json:"risk_tier"`
	RequireApproval *bool          `yaml:"require_approval,omitempty" json:"require_approval,omitempty"`
	InputTemplate   map[string]any `yaml:"input_template,omitempty" json:"input_template,omitempty"`
	ContinueOnError bool           `yaml:"continue_on_error,omitempty" json:"continue_on_error,omitempty"`
}

// ParseWorkflowFile strictly decodes and validates a .vernier/workflows.yaml payload.
func ParseWorkflowFile(data []byte) (WorkflowFile, error) {
	if len(data) > MaxWorkflowFileBytes {
		return WorkflowFile{}, fmt.Errorf("%w: file exceeds max size %d bytes", ErrInvalidWorkflowFile, MaxWorkflowFileBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return WorkflowFile{}, fmt.Errorf("%w: empty workflows file", ErrInvalidWorkflowFile)
	}

	var wf WorkflowFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&wf); err != nil {
		return WorkflowFile{}, fmt.Errorf("%w: %w", ErrInvalidWorkflowFile, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return WorkflowFile{}, fmt.Errorf("%w: unexpected trailing YAML document", ErrInvalidWorkflowFile)
	}
	if err := wf.Validate(); err != nil {
		return WorkflowFile{}, err
	}
	return wf, nil
}

// LoadWorkflowFile reads and strictly validates <repoRoot>/.vernier/workflows.yaml.
// Symlinks and non-regular files are rejected fail-closed.
func LoadWorkflowFile(repoRoot string) (WorkflowFile, error) {
	yamlPath := filepath.Join(filepath.Clean(strings.TrimSpace(repoRoot)), ".vernier", "workflows.yaml")
	fi, err := os.Lstat(yamlPath)
	if err != nil {
		return WorkflowFile{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return WorkflowFile{}, fmt.Errorf("%w: .vernier/workflows.yaml must be a regular non-symlink file", ErrInvalidWorkflowFile)
	}
	data, err := readBoundedFile(yamlPath, MaxWorkflowFileBytes)
	if err != nil {
		return WorkflowFile{}, fmt.Errorf("%w: %w", ErrInvalidWorkflowFile, err)
	}
	return ParseWorkflowFile(data)
}

// Validate checks schema version, bounds, trigger invariants, cron syntax, and step definitions.
func (f WorkflowFile) Validate() error {
	if f.Version != WorkflowSchemaVersion {
		return fmt.Errorf("%w: version must be %d, got %d", ErrInvalidWorkflowFile, WorkflowSchemaVersion, f.Version)
	}
	if len(f.Workflows) > MaxWorkflowRules {
		return fmt.Errorf("%w: too many workflows (%d > %d)", ErrInvalidWorkflowFile, len(f.Workflows), MaxWorkflowRules)
	}
	seenIDs := make(map[string]struct{}, len(f.Workflows))
	for i, rule := range f.Workflows {
		if err := validateWorkflowRule(rule, seenIDs); err != nil {
			return fmt.Errorf("%w: workflows[%d]: %w", ErrInvalidWorkflowFile, i, err)
		}
	}
	return nil
}

func validateWorkflowRule(rule WorkflowRule, seenIDs map[string]struct{}) error {
	if !workflowIDRe.MatchString(rule.ID) {
		return fmt.Errorf("invalid workflow id %q", rule.ID)
	}
	if _, dup := seenIDs[rule.ID]; dup {
		return fmt.Errorf("duplicate workflow id %q", rule.ID)
	}
	seenIDs[rule.ID] = struct{}{}

	if rule.Name != "" && (!utf8.ValidString(rule.Name) || strings.ContainsAny(rule.Name, "\r\n\x00")) {
		return fmt.Errorf("invalid workflow name for %q", rule.ID)
	}
	if err := validateWorkflowTrigger(rule.On); err != nil {
		return fmt.Errorf("workflow %q trigger: %w", rule.ID, err)
	}
	if err := validateWorkflowMatch(rule.Match); err != nil {
		return fmt.Errorf("workflow %q match: %w", rule.ID, err)
	}
	if len(rule.Steps) == 0 {
		return fmt.Errorf("workflow %q must define at least 1 step", rule.ID)
	}
	if len(rule.Steps) > MaxWorkflowSteps {
		return fmt.Errorf("workflow %q has %d steps (max %d)", rule.ID, len(rule.Steps), MaxWorkflowSteps)
	}
	seenSteps := make(map[string]struct{}, len(rule.Steps))
	for i, step := range rule.Steps {
		if err := validateWorkflowStep(step, seenSteps); err != nil {
			return fmt.Errorf("workflow %q steps[%d]: %w", rule.ID, i, err)
		}
	}
	return nil
}

func validateWorkflowTrigger(tr WorkflowTrigger) error {
	ev := strings.TrimSpace(tr.Event)
	cronExpr := strings.TrimSpace(tr.ScheduleCron)
	if ev == "" && cronExpr == "" {
		return errors.New("at least one of on.event or on.schedule_cron is required")
	}
	if ev != "" && (!utf8.ValidString(ev) || strings.ContainsAny(ev, "\r\n\x00")) {
		return fmt.Errorf("invalid on.event %q", tr.Event)
	}
	if tr.SourcePlugin != "" && (!utf8.ValidString(tr.SourcePlugin) || strings.ContainsAny(tr.SourcePlugin, "\r\n\x00")) {
		return fmt.Errorf("invalid on.source_plugin %q", tr.SourcePlugin)
	}
	if cronExpr != "" {
		if err := ValidateCronExpr(cronExpr); err != nil {
			return err
		}
	}
	return nil
}

func validateWorkflowMatch(m map[string]string) error {
	if len(m) > MaxWorkflowMatchEntries {
		return fmt.Errorf("too many match entries (%d > %d)", len(m), MaxWorkflowMatchEntries)
	}
	for k, v := range m {
		if strings.TrimSpace(k) == "" || !utf8.ValidString(k) || strings.ContainsAny(k, "\r\n\x00") {
			return fmt.Errorf("invalid match key %q", k)
		}
		if !utf8.ValidString(v) || strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("invalid match value for %q", k)
		}
	}
	return nil
}

func validateWorkflowStep(step WorkflowStep, seenSteps map[string]struct{}) error {
	if !workflowStepIDRe.MatchString(step.ID) {
		return fmt.Errorf("invalid step id %q", step.ID)
	}
	if _, dup := seenSteps[step.ID]; dup {
		return fmt.Errorf("duplicate step id %q", step.ID)
	}
	seenSteps[step.ID] = struct{}{}

	pluginID := strings.TrimSpace(step.Plugin)
	if pluginID == "" || strings.ContainsAny(pluginID, "/\\\r\n\x00") || strings.Contains(pluginID, "..") {
		return fmt.Errorf("invalid plugin id %q", step.Plugin)
	}
	if strings.TrimSpace(step.Action) == "" || strings.ContainsAny(step.Action, "\r\n\x00") {
		return fmt.Errorf("invalid action %q", step.Action)
	}
	if !pluginapi.IsValidActionRiskTier(step.RiskTier) {
		return fmt.Errorf("invalid risk_tier %q", step.RiskTier)
	}
	return nil
}

// RenderWorkflowInput deterministically clones tmpl and replaces ONLY literal
// {{event.<key>}} and {{steps.<id>.<key>}} placeholders in string values.
// No code execution, method calls, or second-pass interpolation are performed.
func RenderWorkflowInput(tmpl map[string]any, vars map[string]string) map[string]any {
	if tmpl == nil {
		return nil
	}
	out := make(map[string]any, len(tmpl))
	for k, v := range tmpl {
		out[k] = renderWorkflowValue(v, vars)
	}
	return out
}

func renderWorkflowValue(v any, vars map[string]string) any {
	switch typed := v.(type) {
	case string:
		return renderWorkflowString(typed, vars)
	case map[string]any:
		return RenderWorkflowInput(typed, vars)
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = renderWorkflowValue(elem, vars)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, elem := range typed {
			out[i] = renderWorkflowString(elem, vars)
		}
		return out
	default:
		return typed
	}
}

func renderWorkflowString(s string, vars map[string]string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return workflowPlaceholderRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := workflowPlaceholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		return vars[sub[1]]
	})
}

// ValidateCronExpr validates a standard 5-field cron expression (minute hour dom month dow).
func ValidateCronExpr(expr string) error {
	normalized, err := normalizeCronExpr(expr)
	if err != nil {
		return err
	}
	if !gronx.IsValid(normalized) {
		return fmt.Errorf("%w: %q", ErrInvalidCronExpr, expr)
	}
	return nil
}

// MatchesCron reports whether t matches the 5-field cron expression (minute hour dom month dow).
func MatchesCron(expr string, t time.Time) (bool, error) {
	normalized, err := normalizeCronExpr(expr)
	if err != nil {
		return false, err
	}
	due, err := gronx.New().IsDue(normalized, t)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrInvalidCronExpr, err)
	}
	return due, nil
}

func normalizeCronExpr(expr string) (string, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: empty or malformed expression", ErrInvalidCronExpr)
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return "", fmt.Errorf("%w: expected 5 fields, got %d", ErrInvalidCronExpr, len(fields))
	}
	return strings.Join(fields, " "), nil
}

// matchGlob matches s against a doublestar glob pattern, failing closed on malformed patterns.
func matchGlob(pattern, s string) bool {
	if !doublestar.ValidatePattern(pattern) {
		return false
	}
	matched, err := doublestar.Match(pattern, s)
	return err == nil && matched
}
