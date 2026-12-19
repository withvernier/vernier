package desk

import (
	"context"
	"os"
	"os/exec"
	"sync"

	"vernier/internal/openspec"
)

const (
	onboardingModeLocalOnly = "local_only"
	onboardingModeTracked   = "tracked"

	onboardingPrepareMarker       = "[vrn-onboarding:prepare-project]"
	onboardingPrepareDefaultTitle = "Подготовить проект для Vernier: карта C4, стартовые ADR и спецификации OpenSpec"
)

// OnboardingCLIStatus reports CLI binary availability on PATH.
type OnboardingCLIStatus struct {
	CLIInPath   bool   `json:"cli_in_path"`
	CLIPath     string `json:"cli_path,omitempty"`
	AgentInPath bool   `json:"agent_in_path"`
	AgentPath   string `json:"agent_path,omitempty"`
	InstallHint string `json:"install_hint,omitempty"`
	Platform    string `json:"platform"`
}

// OnboardingSkillToolStatus reports installed skill status for one AI tool.
type OnboardingSkillToolStatus struct {
	Tool         string `json:"tool"`
	Status       string `json:"status"`
	Installed    bool   `json:"installed"`
	Drifted      bool   `json:"drifted"`
	ToolDetected bool   `json:"tool_detected"`
	Path         string `json:"path"`
	RulesOK      *bool  `json:"rules_ok,omitempty"`
	FilesTotal   int    `json:"files_total"`
	FilesFresh   int    `json:"files_fresh"`
	FilesDrifted int    `json:"files_drifted"`
	FilesMissing int    `json:"files_missing"`
}

// OnboardingSkillsStatus summarizes embedded Vernier skill installation across tools.
type OnboardingSkillsStatus struct {
	Status          string                      `json:"status"`
	SkillsInstalled bool                        `json:"skills_installed"`
	SkillsDrifted   bool                        `json:"skills_drifted"`
	EmbeddedSHA256  string                      `json:"embedded_sha256,omitempty"`
	Tools           []OnboardingSkillToolStatus `json:"tools"`
}

// OnboardingRunnerItem reports detection and configuration status for one CLI runner.
type OnboardingRunnerItem struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Binary        string `json:"binary"`
	Available     bool   `json:"available"`
	ResolvedPath  string `json:"resolved_path,omitempty"`
	Version       string `json:"version,omitempty"`
	Configured    bool   `json:"configured"`
	Default       bool   `json:"default"`
	HookSupported bool   `json:"hook_supported"`
	HookStatus    string `json:"hook_status"`
}

// OnboardingRunnersStatus reports local CLI runners and ~/.vernier/runners.yaml status.
type OnboardingRunnersStatus struct {
	ConfigPath         string                 `json:"config_path"`
	ConfigExists       bool                   `json:"config_exists"`
	Configured         bool                   `json:"configured"`
	DefaultProfile     string                 `json:"default_profile,omitempty"`
	DetectedCount      int                    `json:"detected_count"`
	RecommendedProfile string                 `json:"recommended_profile,omitempty"`
	Runners            []OnboardingRunnerItem `json:"runners"`
}

// OnboardingRepoStatus reports read-only readiness signals for the currently open repository.
type OnboardingRepoStatus struct {
	RepoInitialized    bool     `json:"repo_initialized"`
	IsGitRepo          bool     `json:"is_git_repo"`
	RepoName           string   `json:"repo_name"`
	RepoPath           string   `json:"repo_path,omitempty"`
	IsDemo             bool     `json:"is_demo"`
	HasVernierDir      bool     `json:"has_vernier_dir"`
	HasC4Architecture  bool     `json:"has_c4_architecture"`
	HasADRs            bool     `json:"has_adrs"`
	HasOpenSpec        bool     `json:"has_openspec"`
	HasHooks           bool     `json:"has_hooks"`
	DetectedLanguages  []string `json:"detected_languages"`
	DetectedComponents int      `json:"detected_components"`
	RecommendedMode    string   `json:"recommended_mode"`
	NeedsOnboarding    bool     `json:"needs_onboarding"`
	Dismissed          bool     `json:"dismissed"`
}

// OnboardingPrepareTaskStatus reports whether the first-run project preparation task exists.
type OnboardingPrepareTaskStatus struct {
	Exists  bool   `json:"exists"`
	Status  string `json:"status"`
	TaskID  string `json:"task_id,omitempty"`
	TaskKey string `json:"task_key,omitempty"`
	Title   string `json:"title,omitempty"`
}

// OnboardingStatusResponse is returned by GET /api/onboarding/status.
type OnboardingStatusResponse struct {
	Ready           bool                        `json:"ready"`
	NeedsOnboarding bool                        `json:"needs_onboarding"`
	ControlLevel    string                      `json:"control_level,omitempty"`
	CLI             OnboardingCLIStatus         `json:"cli"`
	Skills          OnboardingSkillsStatus      `json:"skills"`
	Runners         OnboardingRunnersStatus     `json:"runners"`
	Repo            OnboardingRepoStatus        `json:"repo"`
	PrepareTask     OnboardingPrepareTaskStatus `json:"prepare_task"`
}

// OnboardingSetupSkillsRequest is the payload for POST /api/onboarding/setup-skills.
type OnboardingSetupSkillsRequest struct {
	Force            bool   `json:"force,omitempty" doc:"Overwrite locally modified skill files when drifted"`
	SeedRunners      *bool  `json:"seed_runners,omitempty" doc:"Seed ~/.vernier/runners.yaml with detected local runners (default true)"`
	DefaultProfile   string `json:"default_profile,omitempty" doc:"Optional preferred default runner profile (codex, claude, agy, gemini)"`
	OverwriteRunners bool   `json:"overwrite_runners,omitempty" doc:"Allow updating existing runner profile entries when seeding"`
}

// OnboardingWrittenFile reports the outcome for one managed skill or rule file.
type OnboardingWrittenFile struct {
	Env           string `json:"env"`
	Kind          string `json:"kind"`
	Path          string `json:"path"`
	Status        string `json:"status"`
	LocalConflict bool   `json:"local_conflict,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

// OnboardingSetupSkillsResponse is returned by POST /api/onboarding/setup-skills.
type OnboardingSetupSkillsResponse struct {
	OK             bool                     `json:"ok"`
	Files          []OnboardingWrittenFile  `json:"files"`
	WrittenCount   int                      `json:"written_count"`
	DriftedCount   int                      `json:"drifted_count"`
	RunnersPath    string                   `json:"runners_path,omitempty"`
	RunnersAction  string                   `json:"runners_action"`
	SeededProfiles []string                 `json:"seeded_profiles"`
	Status         OnboardingStatusResponse `json:"status"`
}

// OnboardingInitRepoRequest is the payload for POST /api/onboarding/init-repo.
type OnboardingInitRepoRequest struct {
	Mode            string `json:"mode,omitempty" doc:"Initialization mode: local_only (via .git/info/exclude) or tracked"`
	DryRun          bool   `json:"dry_run,omitempty" doc:"When true, returns exact planned files and previews without writing to disk"`
	BootstrapC4     *bool  `json:"bootstrap_c4,omitempty" doc:"Generate draft openspec/architecture.yaml via deterministic code scan when absent (default true)"`
	IncludeGitHooks bool   `json:"include_git_hooks,omitempty" doc:"Also preview or install managed pre-commit and pre-push git hooks"`
}

// OnboardingInitAction describes one file planned or modified by POST /api/onboarding/init-repo.
type OnboardingInitAction struct {
	Path    string `json:"path"`
	Action  string `json:"action"`
	Tracked bool   `json:"tracked"`
	Preview string `json:"preview,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// OnboardingInitRepoResponse is returned by POST /api/onboarding/init-repo.
type OnboardingInitRepoResponse struct {
	OK                bool                                 `json:"ok"`
	Mode              string                               `json:"mode"`
	DryRun            bool                                 `json:"dry_run"`
	RepoPath          string                               `json:"repo_path"`
	GitignoreImpact   string                               `json:"gitignore_impact"`
	ExcludedPaths     []string                             `json:"excluded_paths"`
	DetectedLanguages []string                             `json:"detected_languages"`
	Components        []openspec.BootstrapComponentSummary `json:"components"`
	Actions           []OnboardingInitAction               `json:"actions"`
	CreatedFiles      []string                             `json:"created_files"`
	UpdatedFiles      []string                             `json:"updated_files"`
	Status            OnboardingStatusResponse             `json:"status"`
}

// OnboardingPrepareProjectRequest is the payload for POST /api/onboarding/prepare-project.
type OnboardingPrepareProjectRequest struct {
	Title string `json:"title,omitempty" doc:"Optional custom task title"`
}

// OnboardingPreparePart describes one planned part of the first-run analysis task.
type OnboardingPreparePart struct {
	Key   string   `json:"key"`
	Text  string   `json:"text"`
	Paths []string `json:"paths"`
}

// OnboardingPrepareProjectResponse is returned by POST /api/onboarding/prepare-project.
type OnboardingPrepareProjectResponse struct {
	Created bool                     `json:"created"`
	TaskID  string                   `json:"task_id"`
	TaskKey string                   `json:"task_key"`
	Title   string                   `json:"title"`
	Status  string                   `json:"status"`
	Parts   []OnboardingPreparePart  `json:"parts"`
	State   OnboardingStatusResponse `json:"status_snapshot"`
}

// OnboardingDismissRequest is the payload for POST /api/onboarding/dismiss.
type OnboardingDismissRequest struct {
	Dismissed bool `json:"dismissed" doc:"Set true to hide onboarding prompts for the current repository"`
}

// OnboardingDismissResponse is returned by POST /api/onboarding/dismiss.
type OnboardingDismissResponse struct {
	OK        bool                     `json:"ok"`
	Dismissed bool                     `json:"dismissed"`
	Status    OnboardingStatusResponse `json:"status"`
}

type onboardingRuntime struct {
	mu           sync.RWMutex
	homeDir      func() (string, error)
	lookPath     func(string) (string, error)
	probeVersion func(context.Context, string) string
}

var appOnboardingRuntimes sync.Map // map[*App]*onboardingRuntime

func (a *App) onboardingEnv() *onboardingRuntime {
	if v, ok := appOnboardingRuntimes.Load(a); ok {
		return v.(*onboardingRuntime)
	}
	rt := &onboardingRuntime{
		homeDir:      os.UserHomeDir,
		lookPath:     exec.LookPath,
		probeVersion: defaultOnboardingProbeVersion,
	}
	actual, _ := appOnboardingRuntimes.LoadOrStore(a, rt)
	return actual.(*onboardingRuntime)
}

func (rt *onboardingRuntime) snapshot() (func() (string, error), func(string) (string, error), func(context.Context, string) string) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	homeFn := rt.homeDir
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	lookFn := rt.lookPath
	if lookFn == nil {
		lookFn = exec.LookPath
	}
	probeFn := rt.probeVersion
	if probeFn == nil {
		probeFn = defaultOnboardingProbeVersion
	}
	return homeFn, lookFn, probeFn
}
