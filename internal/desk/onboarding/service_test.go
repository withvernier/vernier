package onboarding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type memoryTasks struct {
	current OnboardingPrepareTaskStatus
	created int
	body    string
	parts   []OnboardingPreparePart
	err     error
}

func (m *memoryTasks) Find(context.Context) OnboardingPrepareTaskStatus { return m.current }

func (m *memoryTasks) Create(_ context.Context, title, body string, parts []OnboardingPreparePart) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	m.created++
	m.body = body
	m.parts = parts
	m.current = OnboardingPrepareTaskStatus{
		Exists: true, Status: "open", TaskID: "task", TaskKey: "VRN-17", Title: title,
	}
	return m.current.TaskID, nil
}

func TestOnboardingPrepareThroughTaskPort(t *testing.T) {
	home := t.TempDir()
	tasks := &memoryTasks{}
	service := Service{
		Project: "sample", Tasks: tasks,
		Probes: Probes{
			HomeDir:  func() (string, error) { return home, nil },
			LookPath: func(string) (string, error) { return "", os.ErrNotExist },
		},
		ControlLevel: func(context.Context) string { return "A1" },
	}
	first, err := service.PrepareProject(t.Context(), OnboardingPrepareProjectRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.Title != PrepareDefaultTitle || first.TaskKey != "VRN-17" ||
		first.State.PrepareTask != tasks.current || first.State.ControlLevel != "A1" || !strings.Contains(tasks.body, PrepareMarker) {
		t.Fatalf("unexpected first task: %+v", first)
	}
	if len(tasks.parts) != 3 {
		t.Fatalf("expected 3 task parts, got %v", tasks.parts)
	}
	for i, path := range []string{"openspec/architecture.yaml", "docs/adr/", "openspec/specs/"} {
		if !slices.Equal(tasks.parts[i].Paths, []string{path}) {
			t.Fatalf("part %d paths: %v", i, tasks.parts[i].Paths)
		}
	}
	second, err := service.PrepareProject(t.Context(), OnboardingPrepareProjectRequest{Title: "Other"})
	if err != nil || second.Created || second.TaskID != first.TaskID || tasks.created != 1 {
		t.Fatalf("repeat preparation: %+v, %v", second, err)
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatalf("unexpected writes: %v %v", files, err)
	}
}

func TestOnboardingFailuresRemainTyped(t *testing.T) {
	service := Service{Demo: true}
	var invalid ValidationError
	if _, err := service.InitRepo(t.Context(), OnboardingInitRepoRequest{Mode: ModeTracked}); !errors.As(err, &invalid) {
		t.Fatalf("demo setup: %v", err)
	}
	if _, err := service.PrepareProject(t.Context(), OnboardingPrepareProjectRequest{}); !errors.As(err, &invalid) {
		t.Fatalf("missing task store: %v", err)
	}
	unavailable := errors.New("task store unavailable")
	service.Tasks = &memoryTasks{err: unavailable}
	if _, err := service.PrepareProject(t.Context(), OnboardingPrepareProjectRequest{}); !errors.Is(err, unavailable) {
		t.Fatalf("lost task failure: %v", err)
	}
}

type runnerConfig struct {
	dir     string
	reloads int
}

func (r *runnerConfig) ConfigDir() string { return r.dir }
func (r *runnerConfig) Reload()           { r.reloads++ }

func TestOnboardingReloadOnlyAfterRunnerConfigChange(t *testing.T) {
	catalog := &runnerConfig{dir: t.TempDir()}
	service := Service{Runners: catalog}
	path := service.onboardingRunnersConfigPath("")
	if filepath.Dir(path) != catalog.dir {
		t.Fatalf("unexpected config path %s", path)
	}
	lookup := func(name string) (string, error) {
		if name == "codex" {
			return "/tools/codex", nil
		}
		return "", os.ErrNotExist
	}
	for _, want := range []string{"created", "unchanged"} {
		action, _, err := service.seedRunnersConfig(path, "", false, lookup)
		if err != nil || action != want || catalog.reloads != 1 {
			t.Fatalf("want %s and one reload, got %s, %d, %v", want, action, catalog.reloads, err)
		}
	}
}
