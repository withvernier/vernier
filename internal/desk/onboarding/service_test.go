package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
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

func onboardingGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newOnboardingGitService(t *testing.T) *Service {
	t.Helper()
	home, repo := t.TempDir(), t.TempDir()
	onboardingGit(t, repo, "init", "-q", "--template=")
	return &Service{
		RepoPath: repo,
		Probes: Probes{
			HomeDir:  func() (string, error) { return home, nil },
			LookPath: func(string) (string, error) { return "", os.ErrNotExist },
		},
	}
}

func writeOnboardingFixture(t *testing.T, repo, rel, content string) {
	t.Helper()
	if err := atomicWriteOnboardingFile(filepath.Join(repo, rel), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOnboardingRepoStatusShadowMode(t *testing.T) {
	service := newOnboardingGitService(t)
	writeOnboardingFixture(t, service.RepoPath, "openspec/config.yaml", onboardingDefaultOpenSpecConfig)
	for _, tc := range []struct {
		name, exclude string
		shadow        bool
	}{
		{"unmanaged rules", "openspec/\ndocs/adr/\n", false},
		{"incomplete", onboardingShadowBegin + "\nopenspec/\n", false},
		{"reversed", onboardingShadowEnd + "\n" + onboardingShadowBegin, false},
		{"comment", "# example " + onboardingShadowBegin + "\n" + onboardingShadowEnd, false},
		{"managed", "*.bak\r\n# >>> vernier shadow >>>\r\nopenspec/\r\n# <<< vernier shadow <<<", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeOnboardingFixture(t, service.RepoPath, ".git/info/exclude", tc.exclude)
			st, err := service.Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			repo := st.Repo
			if !repo.IsGitRepo || !repo.RepoInitialized || repo.ShadowMode != tc.shadow || repo.ShadowKnowledgeReady {
				t.Fatalf("unexpected repository status: %+v", repo)
			}
			if repo.NeedsOnboarding != tc.shadow || (repo.RecommendedMode == ModeLocalOnly) != tc.shadow {
				t.Fatalf("unexpected onboarding recommendation: %+v", repo)
			}
		})
	}
}

func TestOnboardingShadowUsesGitCommonDir(t *testing.T) {
	service := newOnboardingGitService(t)
	common := filepath.Join(t.TempDir(), "git-data")
	onboardingGit(t, service.RepoPath, "init", "-q", "--template=", "--separate-git-dir="+common)
	path := filepath.Join(common, "info", "exclude")
	if _, err := planOrMergeShadowExcludeFile(path, false); err != nil {
		t.Fatal(err)
	}
	st, err := service.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Repo.ShadowMode || st.Repo.ShadowKnowledgeReady {
		t.Fatalf("expected the managed block in the external Git directory: %+v", st.Repo)
	}
}

func writeShadowKnowledge(t *testing.T, repo string) {
	t.Helper()
	for path, content := range map[string]string{
		".git/info/exclude": onboardingShadowBegin + "\nopenspec/\ndocs/adr/\n" + onboardingShadowEnd + "\n",
		"go.mod":            "module example.org/app\n",
		"core/core.go":      "package core\nfunc Ready() bool { return true }\n",
		"core/core_test.go": "package core\nimport \"testing\"\nfunc TestReady(t *testing.T) { if !Ready() { t.Fatal(\"not ready\") } }\n",
		"api/api.go":        "package api\n",
		"openspec/architecture.yaml": `system: {id: app, name: App}
people: [{id: user, name: User}]
external: [{id: db, name: Database}]
containers: [{id: server, name: Server}]
components:
  - {id: core, name: Core, container: server, code: [core], capabilities: [health]}
  - {id: api, name: API, container: server, code: [api], capabilities: [health]}
relations:
  - {from: user, to: server, label: Checks health}
traces:
  - {component: core, file: core/core.go, symbol: Ready, test: core/core_test.go#TestReady}
`,
		"docs/adr/ADR-0001-health.md": `---
status: accepted
affects_c4: [core, api]
capabilities: [health]
---
# ADR-0001: Report service health
`,
		"openspec/specs/health/spec.md": `## Requirements
### Requirement: Readiness
The service SHALL report its readiness.
#### Scenario: Healthy service
- **WHEN** a caller checks health
- **THEN** the service reports ready
` + "- Test: `core/core_test.go#TestReady`\n",
	} {
		writeOnboardingFixture(t, repo, path, content)
	}
}

func TestOnboardingShadowKnowledgeReadyWithoutCommit(t *testing.T) {
	service := newOnboardingGitService(t)
	tasks := &memoryTasks{}
	service.Tasks = tasks
	repo := service.RepoPath
	writeShadowKnowledge(t, repo)
	before := onboardingGit(t, repo, "status", "--porcelain", "--untracked-files=all")
	if strings.Contains(before, "openspec/") || strings.Contains(before, "docs/adr/") {
		t.Fatalf("expected locally excluded knowledge files, got %s", before)
	}
	st, err := service.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Ready || !st.NeedsOnboarding || st.Repo.NeedsOnboarding || !st.Repo.ShadowKnowledgeReady {
		t.Fatalf("local knowledge should be ready before skill setup: repo=%+v skills=%s", st.Repo, st.Skills.Status)
	}
	setup, err := service.SetupSkills(t.Context(), OnboardingSetupSkillsRequest{SeedRunners: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	st = setup.Status
	if !st.Ready || st.NeedsOnboarding || st.Repo.NeedsOnboarding || !st.Repo.ShadowKnowledgeReady {
		t.Fatalf("valid local knowledge should be ready: repo=%+v skills=%s", st.Repo, st.Skills.Status)
	}
	raw, err := json.Marshal(st.Repo)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["shadow_mode"]) != "true" || string(fields["shadow_knowledge_ready"]) != "true" {
		t.Fatalf("missing shadow readiness in JSON: %s", raw)
	}
	if st.PrepareTask.Exists || tasks.created != 0 {
		t.Fatalf("unexpected preparation task: %+v", st.PrepareTask)
	}
	if after := onboardingGit(t, repo, "status", "--porcelain", "--untracked-files=all"); after != before {
		t.Fatalf("status changed the working tree from %q to %q", before, after)
	}
	if commits := onboardingGit(t, repo, "rev-list", "--all", "--count"); commits != "0" {
		t.Fatalf("unexpected commit count %s", commits)
	}

	// A README still counts as a file in the ADR directory, but carries no decision.
	adr := filepath.Join(repo, "docs/adr/ADR-0001-health.md")
	if err := os.Rename(adr, filepath.Join(repo, "docs/adr/README.md")); err != nil {
		t.Fatal(err)
	}
	st, err = service.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Ready || !st.NeedsOnboarding || st.Repo.ShadowKnowledgeReady || !st.Repo.NeedsOnboarding {
		t.Fatalf("removing the only decision should invalidate readiness: %+v", st.Repo)
	}
}

func TestOnboardingShadowRejectsInvalidKnowledge(t *testing.T) {
	for _, tc := range []struct{ name, path, content string }{
		{"invalid C4", "openspec/architecture.yaml", "components: []\n"},
		{"missing requirements", "openspec/specs/health/spec.md", "# Health\n"},
		{"invalid ADR", "docs/adr/ADR-0001-health.md", "# Missing metadata\n"},
		{"incomplete change", "openspec/changes/health-check/proposal.md", "# Draft\n"},
		{"undeclared dependency", "api/api.go", "package api\nimport \"example.org/app/core\"\nvar Ready = core.Ready\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newOnboardingGitService(t)
			writeShadowKnowledge(t, service.RepoPath)
			writeOnboardingFixture(t, service.RepoPath, tc.path, tc.content)
			st, err := service.Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !st.Repo.ShadowMode || st.Repo.ShadowKnowledgeReady || !st.Repo.NeedsOnboarding || st.Ready {
				t.Fatalf("expected incomplete shadow knowledge: %+v", st.Repo)
			}
		})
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
