package coordinator

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"vernier/internal/processenv"
)

// HostCLISemaphoreConfig injects host-wide CLI semaphore bounds (ADR-0065).
type HostCLISemaphoreConfig struct {
	Dir         string
	MaxParallel int
	WaitTimeout time.Duration
}

var defaultHostCLICfg atomic.Pointer[HostCLISemaphoreConfig]

// SetDefaultHostCLIConfig injects default host CLI semaphore settings via DI.
func SetDefaultHostCLIConfig(cfg *HostCLISemaphoreConfig) {
	if cfg == nil {
		defaultHostCLICfg.Store(nil)
		return
	}
	cp := *cfg
	defaultHostCLICfg.Store(&cp)
}

func currentHostCLIConfig() *HostCLISemaphoreConfig {
	cfg := defaultHostCLICfg.Load()
	if cfg == nil {
		return nil
	}
	cp := *cfg
	return &cp
}

const (
	ModeSuggest = "suggest"
	ModeArmed   = "armed"
	ModePaused  = "paused"

	DispatchPendingConfirm = "pending_confirm"
	DispatchQueued         = "queued"
	DispatchRunning        = "running"
	DispatchStalled        = "stalled"
	DispatchCompleted      = "completed"
	DispatchFailed         = "failed"
	DispatchStopped        = "stopped"
	DispatchSkipped        = "skipped"

	ParserCodexJSONL  = "codex_jsonl"
	ParserClaudeJSONL = "claude_jsonl"
	ParserText        = "text"
	ParserACP         = "acp"

	PromptModeStdin = "stdin"
	PromptModeArg   = "arg"
	PromptModeACP   = "acp"

	HookStatusReady         = "ready"
	HookStatusNotConfigured = "not_configured"
	HookStatusUnsupported   = "unsupported"

	DefaultMaxParallel    = 2
	DefaultWaveBudget     = 6
	DefaultIdleTimeout    = "5m"
	DefaultMaxRuntime     = "45m"
	DefaultFailFastLimit  = 2
	DefaultFailFastWindow = "2m"
	DefaultLogMaxBytes    = 5 * 1024 * 1024
)

var forbiddenEnvKeys = map[string]bool{
	"VRN_OPERATOR_TOKEN":  true,
	"VRN_CONNECTOR_TOKEN": true,
	"CTX_OPERATOR_TOKEN":  true,
	"CTX_CONNECTOR_TOKEN": true,
}

// ValidMode reports whether mode is one of suggest, armed, or paused.
func ValidMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeSuggest, ModeArmed, ModePaused:
		return true
	default:
		return false
	}
}

// RunnerProfile defines how the coordinator invokes one CLI agent profile.
type RunnerProfile struct {
	Label       string            `koanf:"label" yaml:"label,omitempty" json:"label,omitempty"`
	Binary      string            `koanf:"binary" yaml:"binary" json:"binary"`
	Args        []string          `koanf:"args" yaml:"args,omitempty" json:"args,omitempty"`
	Parser      string            `koanf:"parser" yaml:"parser,omitempty" json:"parser,omitempty"`
	PromptMode  string            `koanf:"prompt_mode" yaml:"prompt_mode,omitempty" json:"prompt_mode,omitempty"`
	EnvAllow    []string          `koanf:"env_allow" yaml:"env_allow,omitempty" json:"env_allow,omitempty"`
	Env         map[string]string `koanf:"env" yaml:"env,omitempty" json:"env,omitempty"`
	IdleTimeout string            `koanf:"idle_timeout" yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
	MaxRuntime  string            `koanf:"max_runtime" yaml:"max_runtime,omitempty" json:"max_runtime,omitempty"`
	Enabled     *bool             `koanf:"enabled" yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

// IsEnabled returns whether the runner profile is active (true when unset).
func (p RunnerProfile) IsEnabled() bool {
	return p.Enabled == nil || *p.Enabled
}

// RunnersConfig mirrors ~/.vernier/runners.yaml.
type RunnersConfig struct {
	DefaultProfile string                   `koanf:"default_profile" yaml:"default_profile,omitempty" json:"default_profile,omitempty"`
	Profiles       map[string]RunnerProfile `koanf:"profiles" yaml:"profiles,omitempty" json:"profiles,omitempty"`
}

// ProjectOverride overrides global coordinator settings for one project key.
type ProjectOverride struct {
	ExecutionLimits `koanf:",squash" yaml:",inline"`
	TaskPriorities  map[string]string `koanf:"task_priorities" yaml:"task_priorities,omitempty" json:"task_priorities,omitempty"`

	Mode           string `koanf:"mode" yaml:"mode,omitempty" json:"mode,omitempty"`
	MaxParallel    *int   `koanf:"max_parallel" yaml:"max_parallel,omitempty" json:"max_parallel,omitempty"`
	WaveBudget     *int   `koanf:"wave_budget" yaml:"wave_budget,omitempty" json:"wave_budget,omitempty"`
	DefaultProfile string `koanf:"default_profile" yaml:"default_profile,omitempty" json:"default_profile,omitempty"`
	IdleTimeout    string `koanf:"idle_timeout" yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
	MaxRuntime     string `koanf:"max_runtime" yaml:"max_runtime,omitempty" json:"max_runtime,omitempty"`
}

// CoordinatorConfig mirrors ~/.vernier/coordinator.yaml.
type CoordinatorConfig struct {
	ExecutionLimits `koanf:",squash" yaml:",inline"`
	TaskPriorities  map[string]string `koanf:"-" yaml:"-" json:"-"`

	Mode           string                     `koanf:"mode" yaml:"mode" json:"mode"`
	MaxParallel    int                        `koanf:"max_parallel" yaml:"max_parallel" json:"max_parallel"`
	WaveBudget     int                        `koanf:"wave_budget" yaml:"wave_budget" json:"wave_budget"`
	DefaultProfile string                     `koanf:"default_profile" yaml:"default_profile,omitempty" json:"default_profile,omitempty"`
	IdleTimeout    string                     `koanf:"idle_timeout" yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
	MaxRuntime     string                     `koanf:"max_runtime" yaml:"max_runtime,omitempty" json:"max_runtime,omitempty"`
	FailFastLimit  int                        `koanf:"fail_fast_limit" yaml:"fail_fast_limit,omitempty" json:"fail_fast_limit,omitempty"`
	FailFastWindow string                     `koanf:"fail_fast_window" yaml:"fail_fast_window,omitempty" json:"fail_fast_window,omitempty"`
	LogMaxBytes    int64                      `koanf:"log_max_bytes" yaml:"log_max_bytes,omitempty" json:"log_max_bytes,omitempty"`
	Projects       map[string]ProjectOverride `koanf:"projects" yaml:"projects,omitempty" json:"projects,omitempty"`
}

// DetectedRunner describes an available or missing CLI agent profile for the Desk UI.
type DetectedRunner struct {
	ID            string        `json:"id"`
	Label         string        `json:"label"`
	Binary        string        `json:"binary"`
	ResolvedPath  string        `json:"resolved_path,omitempty"`
	Available     bool          `json:"available"`
	HookSupported bool          `json:"hook_supported"`
	HookStatus    string        `json:"hook_status"`
	Default       bool          `json:"default"`
	Builtin       bool          `json:"builtin"`
	Profile       RunnerProfile `json:"profile"`
}

// DryRunResult reports the outcome of a non-mutating profile verification probe.
type DryRunResult struct {
	ProfileID    string   `json:"profile_id"`
	Binary       string   `json:"binary"`
	ResolvedPath string   `json:"resolved_path,omitempty"`
	Args         []string `json:"args"`
	Available    bool     `json:"available"`
	Version      string   `json:"version,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// Dispatch represents one coordinator dispatch record shared across DB, supervisor, and API.
type Dispatch struct {
	ID              int64      `json:"id"`
	TaskID          string     `json:"task_id,omitempty"`
	TaskKey         string     `json:"task_key"`
	TaskTitle       string     `json:"task_title"`
	PartKey         string     `json:"part_key"`
	PlanVersion     int64      `json:"plan_version"`
	Repo            string     `json:"repo,omitempty"`
	Priority        int        `json:"priority"`
	ProfileID       string     `json:"profile_id,omitempty"`
	Holder          string     `json:"holder,omitempty"`
	Status          string     `json:"status"`
	BaseRef         string     `json:"base_ref,omitempty"`
	StackBasePart   string     `json:"stack_base_part,omitempty"`
	StackBaseBranch string     `json:"stack_base_branch,omitempty"`
	StackBaseSHA    string     `json:"stack_base_sha,omitempty"`
	WorkRunID       int64      `json:"work_run_id,omitempty"`
	Branch          string     `json:"branch,omitempty"`
	WorktreePath    string     `json:"worktree_path,omitempty"`
	PID             int        `json:"pid,omitempty"`
	ExitCode        *int       `json:"exit_code,omitempty"`
	LogPath              string     `json:"log_path,omitempty"`
	ErrorMessage         string     `json:"error_message,omitempty"`
	ProviderSessionID    string     `json:"provider_session_id,omitempty"`
	InterruptedByRestart bool       `json:"interrupted_by_restart,omitempty"`
	TriggerEvent         string     `json:"trigger_event,omitempty"`
	TriggerRev      int64      `json:"trigger_rev,omitempty"`
	Paths           []string   `json:"paths"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	LastActivityAt  *time.Time `json:"last_activity_at,omitempty"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ModeRequest updates coordinator mode, parallelism, wave budget, or default profile.
type ModeRequest struct {
	Mode           string  `json:"mode,omitempty"`
	MaxParallel    *int    `json:"max_parallel,omitempty"`
	WaveBudget     *int    `json:"wave_budget,omitempty"`
	DefaultProfile *string `json:"default_profile,omitempty"`
	PauseReason    string  `json:"pause_reason,omitempty"`
	ResetWave      bool    `json:"reset_wave,omitempty"`
}

// ApproveRequest confirms one or more pending dispatches for execution.
type ApproveRequest struct {
	IDs       []int64 `json:"ids"`
	ProfileID string  `json:"profile_id,omitempty"`
}

// SkipRequest skips one or more pending dispatches.
type SkipRequest struct {
	IDs []int64 `json:"ids"`
}

// RetryRequest retries a failed, stopped, or stalled dispatch.
type RetryRequest struct {
	ProfileID string `json:"profile_id,omitempty"`
}

// ResumeRequest resumes a failed, stopped, or stalled dispatch in its preserved worktree.
type ResumeRequest struct {
	ProfileID string `json:"profile_id,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
}

// DispatchesResponse wraps a list of coordinator dispatches.
type DispatchesResponse struct {
	Dispatches []Dispatch `json:"dispatches"`
}

// RunnersResponse lists detected CLI agent profiles and default selection.
type RunnersResponse struct {
	DefaultProfile string           `json:"default_profile,omitempty"`
	Runners        []DetectedRunner `json:"runners"`
}

// LogsResponse returns trailing log lines for a dispatch.
type LogsResponse struct {
	DispatchID int64  `json:"dispatch_id"`
	Status     string `json:"status"`
	LogPath    string `json:"log_path,omitempty"`
	Lines      string `json:"lines"`
}

// LoadOptions specifies file paths and project scope for loading coordinator configs.
type LoadOptions struct {
	ConfigDir          string
	ProjectKey         string
	ProjectConfigPath  string
	ProjectRunnersPath string
	Environ            func() []string
}

// DefaultCoordinatorConfig returns safe out-of-the-box defaults.
func DefaultCoordinatorConfig() CoordinatorConfig {
	return CoordinatorConfig{
		Mode:           ModeSuggest,
		MaxParallel:    DefaultMaxParallel,
		WaveBudget:     DefaultWaveBudget,
		IdleTimeout:    DefaultIdleTimeout,
		MaxRuntime:     DefaultMaxRuntime,
		FailFastLimit:  DefaultFailFastLimit,
		FailFastWindow: DefaultFailFastWindow,
		LogMaxBytes:    DefaultLogMaxBytes,
		Projects:       map[string]ProjectOverride{},
	}
}

// DefaultRunnersConfig returns an empty overlay using built-in CLI presets.
func DefaultRunnersConfig() RunnersConfig {
	return RunnersConfig{
		Profiles: map[string]RunnerProfile{},
	}
}

// ValidateCoordinatorConfig validates field bounds and duration syntax.
func ValidateCoordinatorConfig(cfg CoordinatorConfig) error {
	if err := cfg.ExecutionLimits.validate(); err != nil {
		return err
	}
	if !ValidMode(cfg.Mode) {
		return fmt.Errorf("invalid coordinator mode %q (allowed: suggest, armed, paused)", cfg.Mode)
	}
	if cfg.MaxParallel < 1 || cfg.MaxParallel > 32 {
		return fmt.Errorf("max_parallel must be between 1 and 32, got %d", cfg.MaxParallel)
	}
	if cfg.WaveBudget < 0 || cfg.WaveBudget > 500 {
		return fmt.Errorf("wave_budget must be between 0 and 500 (0 = unlimited), got %d", cfg.WaveBudget)
	}
	if cfg.FailFastLimit < 1 || cfg.FailFastLimit > 20 {
		return fmt.Errorf("fail_fast_limit must be between 1 and 20, got %d", cfg.FailFastLimit)
	}
	for label, raw := range map[string]string{
		"idle_timeout":     cfg.IdleTimeout,
		"max_runtime":      cfg.MaxRuntime,
		"fail_fast_window": cfg.FailFastWindow,
	} {
		if raw == "" {
			continue
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid %s duration %q", label, raw)
		}
	}
	for proj, ov := range cfg.Projects {
		if err := validateProjectOverride(proj, ov); err != nil {
			return err
		}
	}
	return nil
}

func validateProjectOverride(project string, ov ProjectOverride) error {
	if err := ov.ExecutionLimits.validate(); err != nil {
		return fmt.Errorf("project %q: %w", project, err)
	}
	if err := validateTaskPriorities(ov.TaskPriorities); err != nil {
		return fmt.Errorf("project %q: %w", project, err)
	}
	if ov.Mode != "" && !ValidMode(ov.Mode) {
		return fmt.Errorf("project %q: invalid mode %q", project, ov.Mode)
	}
	if ov.MaxParallel != nil && (*ov.MaxParallel < 1 || *ov.MaxParallel > 32) {
		return fmt.Errorf("project %q: max_parallel must be between 1 and 32", project)
	}
	if ov.WaveBudget != nil && (*ov.WaveBudget < 0 || *ov.WaveBudget > 500) {
		return fmt.Errorf("project %q: wave_budget must be between 0 and 500", project)
	}
	for label, raw := range map[string]string{"idle_timeout": ov.IdleTimeout, "max_runtime": ov.MaxRuntime} {
		if raw == "" {
			continue
		}
		if d, err := time.ParseDuration(raw); err != nil || d <= 0 {
			return fmt.Errorf("project %q: invalid %s duration %q", project, label, raw)
		}
	}
	return nil
}

// RunnersValidationOptions controls optional strict runner validation rules
// enforced in remote server mode.
type RunnersValidationOptions struct {
	RestrictBinaries bool
	AllowedBinaries  []string
}

// DefaultAllowedRunnerBinaries returns the default bare binary names allowed
// for CLI/ACP runners in remote server mode.
func DefaultAllowedRunnerBinaries() []string {
	return []string{
		"claude",
		"codex",
		"agy",
		"gemini",
		"claude-agent-acp",
		"codex-acp",
		"opencode",
	}
}

// ValidateRunnerBinaryAllowlist ensures binary is a bare executable name without
// path separators or traversal segments and matches the configured allowlist.
func ValidateRunnerBinaryAllowlist(binary string, allowed []string) error {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		return fmt.Errorf("runner binary is required")
	}
	if strings.ContainsAny(bin, "/\\") || bin == "." || bin == ".." || strings.Contains(bin, "..") || filepath.Base(bin) != bin {
		return fmt.Errorf("runner binary %q must be a bare executable name without path separators", binary)
	}
	list := allowed
	if len(list) == 0 {
		list = DefaultAllowedRunnerBinaries()
	}
	for _, entry := range list {
		norm := strings.TrimSpace(entry)
		if norm == "" || strings.ContainsAny(norm, "/\\") || strings.Contains(norm, "..") {
			continue
		}
		if bin == norm {
			return nil
		}
	}
	return fmt.Errorf("runner binary %q is not in the allowed remote runner binary list", binary)
}

// ValidateRunnersConfigWithOptions validates runner profiles and, when RestrictBinaries
// is enabled, restricts every profile's Binary to the configured allowlist.
func ValidateRunnersConfigWithOptions(cfg RunnersConfig, opts RunnersValidationOptions) error {
	if err := ValidateRunnersConfig(cfg); err != nil {
		return err
	}
	if !opts.RestrictBinaries {
		return nil
	}
	for id, prof := range cfg.Profiles {
		if err := ValidateRunnerBinaryAllowlist(prof.Binary, opts.AllowedBinaries); err != nil {
			return fmt.Errorf("runner profile %q: %w", id, err)
		}
	}
	return nil
}

// ValidateRunnersConfig validates profile definitions and blocks operator secret env vars.
func ValidateRunnersConfig(cfg RunnersConfig) error {
	for id, prof := range cfg.Profiles {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("runner profile id must not be empty")
		}
		if strings.TrimSpace(prof.Binary) == "" {
			return fmt.Errorf("runner profile %q: binary is required", id)
		}
		if prof.Parser != "" && prof.Parser != ParserCodexJSONL && prof.Parser != ParserClaudeJSONL && prof.Parser != ParserText && prof.Parser != ParserACP {
			return fmt.Errorf("runner profile %q: unsupported parser %q", id, prof.Parser)
		}
		if prof.PromptMode != "" && prof.PromptMode != PromptModeStdin && prof.PromptMode != PromptModeArg && prof.PromptMode != PromptModeACP {
			return fmt.Errorf("runner profile %q: unsupported prompt_mode %q", id, prof.PromptMode)
		}
		for _, k := range prof.EnvAllow {
			if processenv.IsForbiddenKey(k) || forbiddenEnvKeys[strings.ToUpper(strings.TrimSpace(k))] {
				return fmt.Errorf("runner profile %q: env_allow must not include operator/connector token %q", id, k)
			}
		}
		for k := range prof.Env {
			if processenv.IsForbiddenKey(k) || forbiddenEnvKeys[strings.ToUpper(strings.TrimSpace(k))] {
				return fmt.Errorf("runner profile %q: env must not include operator/connector token %q", id, k)
			}
		}
		for label, raw := range map[string]string{"idle_timeout": prof.IdleTimeout, "max_runtime": prof.MaxRuntime} {
			if raw == "" {
				continue
			}
			if d, err := time.ParseDuration(raw); err != nil || d <= 0 {
				return fmt.Errorf("runner profile %q: invalid %s duration %q", id, label, raw)
			}
		}
	}
	return nil
}
