package onboarding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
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

func TestOnboardingSeedRunnersConfigIncludesDetectedACPProfiles(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".vernier")
	path := filepath.Join(cfgDir, coordinator.RunnersConfigFilename)
	catalog := &runnerConfig{dir: cfgDir}

	bins := map[string]string{
		"agy":    "/tools/agy",
		"gemini": "/tools/gemini",
	}
	lookup := func(name string) (string, error) {
		if p, ok := bins[name]; ok {
			return p, nil
		}
		return "", os.ErrNotExist
	}

	service := Service{
		Runners: catalog,
		Probes: Probes{
			HomeDir:      func() (string, error) { return home, nil },
			LookPath:     lookup,
			ProbeVersion: func(context.Context, string) string { return "1.0.0" },
		},
	}

	action, seeded, err := service.seedRunnersConfig(path, "", false, lookup)
	if err != nil {
		t.Fatalf("seedRunnersConfig initial: %v", err)
	}
	wantInitial := []string{"agy", "gemini", "agy-acp", "gemini-acp"}
	if action != "created" || !slices.Equal(seeded, wantInitial) {
		t.Fatalf("expected created with %v, got action=%q seeded=%v", wantInitial, action, seeded)
	}

	loaded, err := coordinator.LoadRunnersConfig(coordinator.LoadOptions{ConfigDir: cfgDir})
	if err != nil {
		t.Fatalf("LoadRunnersConfig: %v", err)
	}
	if loaded.DefaultProfile != "agy" {
		t.Fatalf("expected base CLI profile agy as default before ACP profiles, got %q", loaded.DefaultProfile)
	}
	for _, id := range []string{"agy-acp", "gemini-acp"} {
		prof, ok := loaded.Profiles[id]
		if !ok || prof.Parser != coordinator.ParserACP || prof.PromptMode != coordinator.PromptModeACP {
			t.Fatalf("expected seeded ACP profile %q with acp parser/prompt_mode, got ok=%v prof=%+v", id, ok, prof)
		}
	}
	for _, absent := range []string{"claude-acp", "codex-acp", "opencode-acp"} {
		if _, ok := loaded.Profiles[absent]; ok {
			t.Fatalf("profile %q must not be seeded when binary is absent", absent)
		}
	}

	// Custom user edits to an ACP profile must be preserved when overwrite is false.
	customAgyACP := loaded.Profiles["agy-acp"]
	customAgyACP.Label = "Custom Agy ACP"
	loaded.Profiles["agy-acp"] = customAgyACP
	if err := coordinator.SaveRunnersConfig(path, loaded); err != nil {
		t.Fatalf("SaveRunnersConfig: %v", err)
	}

	bins["claude-agent-acp"] = "/tools/claude-agent-acp"
	bins["codex-acp"] = "/tools/codex-acp"
	bins["opencode"] = "/tools/opencode"

	action2, seeded2, err := service.seedRunnersConfig(path, "", false, lookup)
	if err != nil {
		t.Fatalf("seedRunnersConfig merge: %v", err)
	}
	wantMerged := []string{"claude-acp", "codex-acp", "opencode-acp"}
	if action2 != "merged" || !slices.Equal(seeded2, wantMerged) {
		t.Fatalf("expected merged with %v, got action=%q seeded=%v", wantMerged, action2, seeded2)
	}

	reloaded, err := coordinator.LoadRunnersConfig(coordinator.LoadOptions{ConfigDir: cfgDir})
	if err != nil {
		t.Fatalf("LoadRunnersConfig after merge: %v", err)
	}
	if reloaded.Profiles["agy-acp"].Label != "Custom Agy ACP" {
		t.Fatalf("existing agy-acp profile was overwritten: %+v", reloaded.Profiles["agy-acp"])
	}
	for _, id := range wantMerged {
		prof, ok := reloaded.Profiles[id]
		if !ok || prof.Parser != coordinator.ParserACP || prof.PromptMode != coordinator.PromptModeACP {
			t.Fatalf("expected newly detected ACP profile %q, got ok=%v prof=%+v", id, ok, prof)
		}
	}

	status, err := service.Status(t.Context())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	byID := make(map[string]OnboardingRunnerItem, len(status.Runners.Runners))
	for _, item := range status.Runners.Runners {
		byID[item.ID] = item
	}
	for _, id := range []string{"agy-acp", "gemini-acp", "claude-acp", "codex-acp", "opencode-acp"} {
		item, ok := byID[id]
		if !ok || !item.Available || !item.HookSupported || item.HookStatus != coordinator.HookStatusReady {
			t.Fatalf("status runner %q: expected available ready ACP runner, got ok=%v item=%+v", id, ok, item)
		}
	}
}
