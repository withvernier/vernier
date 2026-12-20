package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/onboarding"
	"vernier/internal/gitcheck"
)

func initOnboardingTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
		}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/onboarding\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "go.mod", "main.go")
	run("commit", "-m", "initial commit")
	return dir
}

func onboardingGitStatusShort(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "status", "--short")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git status failed: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func newTestOnboardingApp(t *testing.T, repoDir, homeDir string, bins map[string]string) (*App, http.Handler) {
	t.Helper()
	app := &App{
		authRoot: t.TempDir(),
		project:  "proj",
		repos: map[string]gitcheck.Repository{
			"proj": {Key: "proj", Path: repoDir, Branch: "main"},
		},
	}
	rt := &app.onboardingProbes
	rt.HomeDir = func() (string, error) { return homeDir, nil }
	rt.LookPath = func(name string) (string, error) {
		if p, ok := bins[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	rt.ProbeVersion = func(_ context.Context, bin string) string {
		return filepath.Base(bin) + " 1.0.0"
	}
	app.coordination().SetCoordinatorConfigDir(t.TempDir())
	return app, app.Handler(testHost)
}

func callOnboardingEndpoint(h http.Handler, app *App, method, path, body, role string) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != "" {
		rdr = bytes.NewReader([]byte(body))
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	if method == http.MethodPost {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
	}
	switch role {
	case "operator":
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	case "agent":
		req.Header.Set("X-VRN-Actor", "agent")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOnboardingEndpointsRejectAgentAndUnauthenticated(t *testing.T) {
	home := t.TempDir()
	repo := initOnboardingTestGitRepo(t)
	app, h := newTestOnboardingApp(t, repo, home, map[string]string{"codex": "/usr/bin/codex"})

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/onboarding/status", ""},
		{http.MethodPost, "/api/onboarding/setup-skills", `{}`},
		{http.MethodPost, "/api/onboarding/init-repo", `{"mode":"local_only","dry_run":true}`},
		{http.MethodPost, "/api/onboarding/prepare-project", `{}`},
		{http.MethodPost, "/api/onboarding/dismiss", `{"dismissed":true}`},
	}

	for _, role := range []string{"agent", "anonymous"} {
		for _, tc := range cases {
			rec := callOnboardingEndpoint(h, app, tc.method, tc.path, tc.body, role)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s (%s): got HTTP %d, want 403 body=%s", tc.method, tc.path, role, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s %s (%s): expected application/problem+json, got %q", tc.method, tc.path, role, ct)
			}
		}
	}

	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("rejected calls must not touch HOME, got entries=%v err=%v", entries, err)
	}
	if st := onboardingGitStatusShort(t, repo); st != "" {
		t.Fatalf("rejected calls must not touch repo, got git status:\n%s", st)
	}
}

func TestOnboardingStatusReadOnlyNeverMutatesDisk(t *testing.T) {
	home := t.TempDir()
	repo := initOnboardingTestGitRepo(t)
	app, h := newTestOnboardingApp(t, repo, home, map[string]string{
		"codex":  "/opt/bin/codex",
		"claude": "/opt/bin/claude",
	})

	rec := callOnboardingEndpoint(h, app, http.MethodGet, "/api/onboarding/status", "", "operator")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/onboarding/status HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var st onboarding.OnboardingStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Ready || !st.NeedsOnboarding {
		t.Fatalf("expected ready=false needs_onboarding=true for bare repo + fresh home, got %+v", st)
	}
	if st.CLI.CLIInPath || st.CLI.InstallHint == "" {
		t.Fatalf("expected cli_in_path=false with install_hint, got %+v", st.CLI)
	}
	if st.Skills.Status != "missing" || st.Skills.SkillsInstalled || st.Skills.SkillsDrifted || len(st.Skills.Tools) != 3 {
		t.Fatalf("unexpected skills status: %+v", st.Skills)
	}
	if st.Runners.ConfigExists || st.Runners.DetectedCount != 2 || st.Runners.RecommendedProfile != "codex" {
		t.Fatalf("unexpected runners status: %+v", st.Runners)
	}
	runners := make(map[string]onboarding.OnboardingRunnerItem)
	for _, runner := range st.Runners.Runners {
		runners[runner.ID] = runner
	}
	if len(runners) != 4 || len(st.Runners.Runners) != 4 {
		t.Fatalf("expected four distinct runners: %+v", st.Runners.Runners)
	}
	for _, id := range []string{"codex", "claude"} {
		r := runners[id]
		if !r.Available || r.ResolvedPath != "/opt/bin/"+id || r.Version != id+" 1.0.0" {
			t.Fatalf("unexpected %s probe: %+v", id, r)
		}
	}
	for _, id := range []string{"agy", "gemini"} {
		r, found := runners[id]
		if !found || r.Available || r.Version != "" || r.ResolvedPath != "" {
			t.Fatalf("unexpected %s probe: %+v", id, r)
		}
	}
	if st.Repo.RepoInitialized || !st.Repo.IsGitRepo || st.Repo.IsDemo || st.Repo.RecommendedMode != onboarding.ModeLocalOnly || !st.Repo.NeedsOnboarding {
		t.Fatalf("unexpected repo status: %+v", st.Repo)
	}
	if !slices.Contains(st.Repo.DetectedLanguages, "go") {
		t.Fatalf("expected go in detected_languages, got %v", st.Repo.DetectedLanguages)
	}

	// Strictly read-only: zero files created in HOME or repo.
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("GET /api/onboarding/status wrote to HOME: entries=%v err=%v", entries, err)
	}
	if gs := onboardingGitStatusShort(t, repo); gs != "" {
		t.Fatalf("GET /api/onboarding/status dirtied repo: %s", gs)
	}
}

func TestOnboardingInitRepoDryRunLocalOnlyAndTracked(t *testing.T) {
	home := t.TempDir()
	repo1 := initOnboardingTestGitRepo(t)
	teamGitignore := "dist/\n"
	if err := os.WriteFile(filepath.Join(repo1, ".gitignore"), []byte(teamGitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", repo1, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "add", ".gitignore")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add .gitignore: %v %s", err, out)
	}
	cmd = exec.CommandContext(t.Context(), "git", "-C", repo1, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "add gitignore")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit .gitignore: %v %s", err, out)
	}

	app1, h1 := newTestOnboardingApp(t, repo1, home, map[string]string{"vrn": "/usr/local/bin/vrn"})

	// 1. Dry-run preview: ZERO disk writes.
	recDry := callOnboardingEndpoint(h1, app1, http.MethodPost, "/api/onboarding/init-repo", `{"mode":"local_only","dry_run":true}`, "operator")
	if recDry.Code != http.StatusOK {
		t.Fatalf("dry-run init-repo HTTP %d: %s", recDry.Code, recDry.Body.String())
	}
	var dryResp onboarding.OnboardingInitRepoResponse
	if err := json.Unmarshal(recDry.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("decode dryResp: %v", err)
	}
	if cli := dryResp.Status.CLI; !cli.CLIInPath || cli.CLIPath == "" || cli.AgentInPath || cli.InstallHint != "" {
		t.Fatalf("unexpected CLI detection: %+v", cli)
	}
	if !dryResp.DryRun || dryResp.Mode != onboarding.ModeLocalOnly || dryResp.GitignoreImpact != "none" {
		t.Fatalf("unexpected dryResp: %+v", dryResp)
	}
	if !slices.Contains(dryResp.CreatedFiles, "openspec/architecture.yaml") || !slices.Contains(dryResp.ExcludedPaths, "openspec/") {
		t.Fatalf("expected planned openspec files and excludes, got created=%v excluded=%v", dryResp.CreatedFiles, dryResp.ExcludedPaths)
	}
	if _, err := os.Stat(filepath.Join(repo1, "openspec")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create openspec/, err=%v", err)
	}
	if gs := onboardingGitStatusShort(t, repo1); gs != "" {
		t.Fatalf("dry-run must leave git status clean, got:\n%s", gs)
	}

	// 2. Apply local_only: excludes Vernier files via .git/info/exclude and keeps git status 100% clean.
	recLocal := callOnboardingEndpoint(h1, app1, http.MethodPost, "/api/onboarding/init-repo", `{"mode":"local_only","dry_run":false}`, "operator")
	if recLocal.Code != http.StatusOK {
		t.Fatalf("apply local_only HTTP %d: %s", recLocal.Code, recLocal.Body.String())
	}
	var localResp onboarding.OnboardingInitRepoResponse
	if err := json.Unmarshal(recLocal.Body.Bytes(), &localResp); err != nil {
		t.Fatalf("decode localResp: %v", err)
	}
	if localResp.DryRun || localResp.GitignoreImpact != "none" || !localResp.Status.Repo.RepoInitialized || !localResp.Status.Repo.HasC4Architecture {
		t.Fatalf("expected initialized repo in status, got %+v", localResp.Status.Repo)
	}
	if rawGI, err := os.ReadFile(filepath.Join(repo1, ".gitignore")); err != nil || string(rawGI) != teamGitignore {
		t.Fatalf("local_only must not modify .gitignore: got=%q err=%v", string(rawGI), err)
	}
	if gs := onboardingGitStatusShort(t, repo1); gs != "" {
		t.Fatalf("local_only must leave git status 100%% clean, got:\n%s", gs)
	}

	// 3. Apply tracked in fresh repo: creates openspec/, docs/adr/README.md, and .gitignore.
	repo2 := initOnboardingTestGitRepo(t)
	app2, h2 := newTestOnboardingApp(t, repo2, home, map[string]string{"vrn": "/usr/local/bin/vrn"})
	recTracked := callOnboardingEndpoint(h2, app2, http.MethodPost, "/api/onboarding/init-repo", `{"mode":"tracked","dry_run":false}`, "operator")
	if recTracked.Code != http.StatusOK {
		t.Fatalf("apply tracked HTTP %d: %s", recTracked.Code, recTracked.Body.String())
	}
	var trackedResp onboarding.OnboardingInitRepoResponse
	if err := json.Unmarshal(recTracked.Body.Bytes(), &trackedResp); err != nil {
		t.Fatalf("decode trackedResp: %v", err)
	}
	if trackedResp.Mode != onboarding.ModeTracked || trackedResp.GitignoreImpact == "none" {
		t.Fatalf("unexpected trackedResp: %+v", trackedResp)
	}
	for _, rel := range []string{"openspec/config.yaml", "openspec/architecture.yaml", "docs/adr/README.md", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(repo2, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected tracked file %s: %v", rel, err)
		}
	}
	if !trackedResp.Status.Repo.HasADRs || !trackedResp.Status.Repo.HasOpenSpec {
		t.Fatalf("expected HasADRs & HasOpenSpec true after tracked init, got %+v", trackedResp.Status.Repo)
	}
}

func TestOnboardingSetupSkillsAndNonDestructiveRunnersSeed(t *testing.T) {
	home := t.TempDir()
	repo := initOnboardingTestGitRepo(t)
	app, h := newTestOnboardingApp(t, repo, home, map[string]string{
		"codex":  "/opt/bin/codex",
		"claude": "/opt/bin/claude",
	})

	// Pre-populate a custom runner profile in ~/.vernier/runners.yaml to ensure non-destructive merge.
	runnersPath := filepath.Join(home, ".vernier", "runners.yaml")
	customCfg := coordinator.RunnersConfig{
		Profiles: map[string]coordinator.RunnerProfile{
			"custom-bot": {Label: "My Custom Bot", Binary: "my-bot", Parser: coordinator.ParserText, PromptMode: coordinator.PromptModeStdin},
		},
	}
	if err := coordinator.SaveRunnersConfig(runnersPath, customCfg); err != nil {
		t.Fatalf("seed custom runners.yaml: %v", err)
	}

	rec := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/setup-skills", `{}`, "operator")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/onboarding/setup-skills HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resp onboarding.OnboardingSetupSkillsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode setup response: %v", err)
	}
	if !resp.OK || resp.WrittenCount == 0 || resp.DriftedCount != 0 {
		t.Fatalf("unexpected setup response: %+v", resp)
	}
	if resp.RunnersAction != "merged" || !slices.Contains(resp.SeededProfiles, "codex") || !slices.Contains(resp.SeededProfiles, "claude") {
		t.Fatalf("expected merged runners with codex & claude, got action=%q seeded=%v", resp.RunnersAction, resp.SeededProfiles)
	}
	if resp.Status.Skills.Status != "fresh" || !resp.Status.Skills.SkillsInstalled || resp.Status.Skills.SkillsDrifted {
		t.Fatalf("expected fresh skills after setup, got %+v", resp.Status.Skills)
	}

	tools := map[string]bool{}
	for _, tool := range resp.Status.Skills.Tools {
		if tool.Status != "fresh" || !tool.Installed || tool.Drifted || tool.FilesTotal == 0 || tool.FilesFresh != tool.FilesTotal {
			t.Fatalf("expected fresh skills for %s: %+v", tool.Tool, tool)
		}
		tools[tool.Tool] = true
	}
	if len(tools) != 3 || !tools["claude"] || !tools["agy"] || !tools["codex"] {
		t.Fatalf("unexpected Desk setup targets: %v", tools)
	}

	// Verify runners.yaml preserved custom-bot AND has 0600 permissions.
	info, err := os.Stat(runnersPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected runners.yaml mode 0600, err=%v mode=%v", err, info.Mode().Perm())
	}
	loaded, err := coordinator.LoadRunnersConfig(coordinator.LoadOptions{ConfigDir: filepath.Join(home, ".vernier")})
	if err != nil {
		t.Fatalf("LoadRunnersConfig: %v", err)
	}
	if _, ok := loaded.Profiles["custom-bot"]; !ok {
		t.Fatalf("custom-bot profile was clobbered: %+v", loaded.Profiles)
	}
	if loaded.DefaultProfile != "codex" {
		t.Fatalf("expected default_profile=codex, got %q", loaded.DefaultProfile)
	}

	// Drift both tools. A locally changed Claude skill must also be repaired.
	skillFile := filepath.Join(home, ".codex", "skills", "vernier", "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# local drift\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	claudeSkill := filepath.Join(home, ".claude", "skills", "vernier", "SKILL.md")
	before, err := os.ReadFile(claudeSkill)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeSkill, []byte("# locally edited Claude skill\n"), 0644); err != nil {
		t.Fatal(err)
	}
	recDrift := callOnboardingEndpoint(h, app, http.MethodGet, "/api/onboarding/status", "", "operator")
	var driftedSt onboarding.OnboardingStatusResponse
	if err := json.Unmarshal(recDrift.Body.Bytes(), &driftedSt); err != nil {
		t.Fatal(err)
	}
	if !driftedSt.Skills.SkillsDrifted || driftedSt.Skills.Status != "drifted" || driftedSt.Ready {
		t.Fatalf("expected drifted status after edit, got %+v", driftedSt.Skills)
	}

	for _, name := range []string{"claude", "codex"} {
		if !slices.ContainsFunc(driftedSt.Skills.Tools, func(tool onboarding.OnboardingSkillToolStatus) bool {
			return tool.Tool == name && tool.Status == "drifted" && tool.Drifted && tool.FilesDrifted == 1
		}) {
			t.Fatalf("expected drift in %s: %+v", name, driftedSt.Skills.Tools)
		}
	}
	recFix := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/setup-skills", `{"force":true}`, "operator")
	if recFix.Code != http.StatusOK {
		t.Fatalf("force setup-skills HTTP %d: %s", recFix.Code, recFix.Body.String())
	}
	var fixedResp onboarding.OnboardingSetupSkillsResponse
	if err := json.Unmarshal(recFix.Body.Bytes(), &fixedResp); err != nil {
		t.Fatal(err)
	}
	if restored, err := os.ReadFile(claudeSkill); err != nil || !bytes.Equal(restored, before) {
		t.Fatalf("Claude skill not restored: %v", err)
	}
	if fixedResp.Status.Skills.SkillsDrifted || fixedResp.Status.Skills.Status != "fresh" {
		t.Fatalf("expected fresh after force sync, got %+v", fixedResp.Status.Skills)
	}
}

func TestOnboardingPrepareProjectIdempotentAndDismiss(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := initOnboardingTestGitRepo(t)
	root := newTempDeskDir(t, "vrn-onboard-")
	app, err := OpenProject(t.Context(), root, repo, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	defer app.Close()

	rt := &app.onboardingProbes
	rt.HomeDir = func() (string, error) { return home, nil }
	rt.LookPath = func(name string) (string, error) {
		if name == "codex" {
			return "/opt/bin/codex", nil
		}
		return "", errors.New("not found")
	}
	rt.ProbeVersion = func(context.Context, string) string { return "1.0.0" }
	h := app.Handler(testHost)

	// 1. First prepare-project creates a structured 3-part task.
	rec1 := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/prepare-project", `{}`, "operator")
	if rec1.Code != http.StatusOK {
		t.Fatalf("first prepare-project HTTP %d: %s", rec1.Code, rec1.Body.String())
	}
	var p1 onboarding.OnboardingPrepareProjectResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("decode p1: %v", err)
	}
	if !p1.Created || p1.TaskID == "" || !strings.HasPrefix(p1.TaskKey, "VRN-") || p1.Status != "open" || len(p1.Parts) != 3 {
		t.Fatalf("unexpected first prepare-project response: %+v", p1)
	}
	if !p1.State.PrepareTask.Exists || p1.State.PrepareTask.TaskKey != p1.TaskKey {
		t.Fatalf("expected status snapshot to reflect prepare task, got %+v", p1.State.PrepareTask)
	}

	// 2. Second prepare-project is strictly idempotent (no duplicate created).
	rec2 := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/prepare-project", `{}`, "operator")
	if rec2.Code != http.StatusOK {
		t.Fatalf("second prepare-project HTTP %d: %s", rec2.Code, rec2.Body.String())
	}
	var p2 onboarding.OnboardingPrepareProjectResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &p2); err != nil {
		t.Fatalf("decode p2: %v", err)
	}
	if p2.Created || p2.TaskID != p1.TaskID || p2.TaskKey != p1.TaskKey {
		t.Fatalf("expected idempotent return of %s, got %+v", p1.TaskKey, p2)
	}

	// 3. Dismiss onboarding for this repo and verify persisted state flips needs_onboarding.
	recDis := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/dismiss", `{"dismissed":true}`, "operator")
	if recDis.Code != http.StatusOK {
		t.Fatalf("dismiss HTTP %d: %s", recDis.Code, recDis.Body.String())
	}
	var disResp onboarding.OnboardingDismissResponse
	if err := json.Unmarshal(recDis.Body.Bytes(), &disResp); err != nil {
		t.Fatalf("decode dismiss: %v", err)
	}
	if !disResp.OK || !disResp.Dismissed || !disResp.Status.Repo.Dismissed || disResp.Status.NeedsOnboarding {
		t.Fatalf("expected dismissed=true and needs_onboarding=false, got %+v", disResp)
	}
}

func TestOnboardingValidationMapsToBadRequest(t *testing.T) {
	app, h := newTestOnboardingApp(t, t.TempDir(), t.TempDir(), nil)
	rec := callOnboardingEndpoint(h, app, http.MethodPost, "/api/onboarding/init-repo", `{"mode":"invalid","dry_run":true}`, "operator")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "local_only") {
		t.Fatalf("invalid mode should return a validation problem: HTTP %d: %s", rec.Code, rec.Body.String())
	}
}
