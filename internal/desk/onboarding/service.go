// Package onboarding owns first-run diagnostics and explicit setup operations.
// Its host supplies the project, the task workflow and live runner settings.
package onboarding

import (
	"context"
	"os"
	"os/exec"
)

// ValidationError denotes an invalid setup request. The transport maps it to
// its own client error without exposing unrelated failures.
type ValidationError string

func (e ValidationError) Error() string { return string(e) }

// PrepareTaskCreator is the only access onboarding has to the task workflow.
type PrepareTaskCreator interface {
	Find(ctx context.Context) OnboardingPrepareTaskStatus
	Create(ctx context.Context, title, body string, parts []OnboardingPreparePart) (string, error)
}

// RunnerCatalog bridges the host's fallback directory and config cache.
type RunnerCatalog interface {
	ConfigDir() string
	Reload()
}

// Probes are per-service overrides. Zero values use the local environment.
type Probes struct {
	HomeDir      func() (string, error)
	LookPath     func(string) (string, error)
	ProbeVersion func(context.Context, string) string
}

func (p Probes) resolve() (func() (string, error), func(string) (string, error), func(context.Context, string) string) {
	if p.HomeDir == nil {
		p.HomeDir = os.UserHomeDir
	}
	if p.LookPath == nil {
		p.LookPath = exec.LookPath
	}
	if p.ProbeVersion == nil {
		p.ProbeVersion = defaultOnboardingProbeVersion
	}
	return p.HomeDir, p.LookPath, p.ProbeVersion
}

// Service is scoped to one project and does not own any shared resources.
type Service struct {
	Project      string
	RepoPath     string
	Demo         bool
	Probes       Probes
	Tasks        PrepareTaskCreator
	Runners      RunnerCatalog
	ControlLevel func(context.Context) string
}

func (a *Service) runnerDir() string {
	if a.Runners == nil {
		return ""
	}
	return a.Runners.ConfigDir()
}
