package main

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
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/skills"
)

func TestDoctorReadyAndDegraded(t *testing.T) {
	repo := initGitRepo(t)
	seedReflexionCatalog(t, repo)
	t.Setenv("HOME", t.TempDir())
	t.Chdir(repo)

	// 1. Healthy desk + local repo environment.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" || r.Header.Get("X-VRN-Desk") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo-proj",
			"data":    map[string]any{"rev": 42},
		})
	}))
	defer srv.Close()
	_, portStr, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	port, _ := strconv.Atoi(portStr)

	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", strconv.Itoa(port), "doctor"}, nil, &out); err != nil {
		t.Fatalf("doctor failed: %v", err)
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks struct {
			Desk struct {
				OK      bool
				Project string
				Rev     int64
			} `json:"desk"`
			Git struct {
				OK      bool
				Version string
			} `json:"git"`
			Worktrees struct {
				OK    bool
				Count int
			} `json:"worktrees"`
			OpenSpec struct {
				OK          bool
				Specs, ADRs int
			} `json:"openspec"`
			Hooks     struct{ OK bool } `json:"hooks"`
			Codex     struct{ OK bool } `json:"codex_rules"`
			Freshness struct{ OK bool } `json:"binary_freshness"`
			Latency   struct {
				OK        bool   `json:"ok"`
				LatencyMS int64  `json:"latency_ms"`
				Error     string `json:"error"`
			} `json:"hook_latency"`
		} `json:"checks"`
		Brownfield map[string]any `json:"brownfield"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	if !report.Checks.Desk.OK || report.Checks.Desk.Project != "demo-proj" || report.Checks.Desk.Rev != 42 {
		t.Fatalf("unexpected desk check: %+v", report.Checks.Desk)
	}
	if !report.Checks.Git.OK || !strings.Contains(report.Checks.Git.Version, "git version") {
		t.Fatalf("unexpected git check: %+v", report.Checks.Git)
	}
	if !report.Checks.Worktrees.OK || report.Checks.Worktrees.Count < 1 {
		t.Fatalf("unexpected worktrees check: %+v", report.Checks.Worktrees)
	}
	if !report.Checks.OpenSpec.OK || report.Checks.OpenSpec.Specs == 0 || report.Checks.OpenSpec.ADRs == 0 {
		t.Fatalf("unexpected openspec check: %+v", report.Checks.OpenSpec)
	}
	if !report.Checks.Latency.OK || report.Checks.Latency.LatencyMS < 0 {
		t.Fatalf("unexpected hook_latency check: %+v", report.Checks.Latency)
	}
	if report.Brownfield != nil {
		t.Fatalf("brownfield section must be omitted without -brownfield flag")
	}

	// 2. Degraded mode: closed desk port still returns valid diagnostic JSON with ok=false.
	srv.Close()
	out.Reset()
	if err := run(t.Context(), []string{"-port", strconv.Itoa(port), "doctor"}, nil, &out); err != nil {
		t.Fatalf("degraded doctor must return JSON without error, got %v", err)
	}
	var degraded struct {
		OK     bool `json:"ok"`
		Checks struct {
			Desk struct{ OK bool } `json:"desk"`
			Git  struct{ OK bool } `json:"git"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &degraded); err != nil {
		t.Fatalf("invalid degraded json: %v", err)
	}
	if degraded.OK || degraded.Checks.Desk.OK || !degraded.Checks.Git.OK {
		t.Fatalf("unexpected degraded report: %+v", degraded)
	}

	// 3. Rejects unexpected positional arguments.
	out.Reset()
	if err := run(t.Context(), []string{"-port", strconv.Itoa(port), "doctor", "extra"}, nil, &out); err == nil {
		t.Fatal("expected usage error for extra args")
	}
}

func TestDoctorHooksCodexRulesAndDriftReadOnly(t *testing.T) {
	repo := initGitRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(repo)

	if _, err := runInitCLI(t, "--git-hooks"); err != nil {
		t.Fatalf("init failed: %v", err)
	}
	if _, err := runSetupCLI(t); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", "1", "doctor"}, nil, &out); err != nil {
		t.Fatalf("doctor failed: %v", err)
	}

	var rep doctorHookReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid doctor JSON %q: %v", out.String(), err)
	}
	if !rep.Checks.Hooks.OK || !rep.Checks.Hooks.Files.Agy.OK || !rep.Checks.Hooks.Files.Codex.OK {
		t.Fatalf("expected hooks check ok after init, got %+v", rep.Checks.Hooks)
	}
	if !rep.Checks.CodexRules.OK || !rep.Checks.CodexRules.Rules.OK || !rep.Checks.CodexRules.Rules.AllowsCtxAgent {
		t.Fatalf("expected codex_rules ok after setup, got %+v", rep.Checks.CodexRules)
	}
	skillFiles, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	wantAgySkills := 0
	for _, rel := range skillFiles {
		if rel == "SKILL.md" || ((strings.HasPrefix(rel, "references/") || strings.HasPrefix(rel, "recipes/")) && strings.HasSuffix(rel, ".md")) {
			wantAgySkills++
		}
	}
	wantSkillEntries := wantAgySkills + len(skillFiles)
	if len(rep.Checks.CodexRules.Skills) != wantSkillEntries {
		t.Fatalf("expected %d skill entries (agy+codex), got %d: %+v", wantSkillEntries, len(rep.Checks.CodexRules.Skills), rep.Checks.CodexRules.Skills)
	}
	for _, sk := range rep.Checks.CodexRules.Skills {
		if !sk.OK || sk.Status != "ok" {
			t.Fatalf("expected skill ok, got %+v", sk)
		}
	}
	if !rep.Checks.Freshness.OK || rep.Checks.Freshness.Status != "external_repo" {
		t.Fatalf("expected external_repo binary freshness ok, got %+v", rep.Checks.Freshness)
	}
	if !rep.Checks.Latency.OK || rep.Checks.Latency.ThresholdMS != hookLatencyWarnThresholdMS {
		t.Fatalf("unexpected hook_latency: %+v", rep.Checks.Latency)
	}

	// Introduce skill drift and invalid hook JSON; doctor must report both without mutating files.
	assertDoctorReportsDriftWithoutWriting(t, home, repo, &rep)
}

type doctorHookReport struct {
	Checks struct {
		Hooks struct {
			OK    bool `json:"ok"`
			Files struct {
				Agy struct {
					OK     bool
					Status string
				} `json:"agy"`
				Codex struct {
					OK     bool
					Status string
				} `json:"codex"`
			} `json:"files"`
		} `json:"hooks"`
		CodexRules struct {
			OK    bool `json:"ok"`
			Rules struct {
				OK             bool   `json:"ok"`
				Status         string `json:"status"`
				AllowsCtxAgent bool   `json:"allows_ctx_agent"`
			} `json:"rules"`
			Skills []struct {
				Env            string `json:"env"`
				Kind           string `json:"kind"`
				OK             bool   `json:"ok"`
				Status         string `json:"status"`
				ExpectedSHA256 string `json:"expected_sha256"`
				ActualSHA256   string `json:"actual_sha256"`
			} `json:"skills"`
		} `json:"codex_rules"`
		Freshness struct {
			OK     bool   `json:"ok"`
			Status string `json:"status"`
		} `json:"binary_freshness"`
		Latency struct {
			OK          bool  `json:"ok"`
			LatencyMS   int64 `json:"latency_ms"`
			ThresholdMS int64 `json:"threshold_ms"`
		} `json:"hook_latency"`
	} `json:"checks"`
}

func assertDoctorReportsDriftWithoutWriting(t *testing.T, home, repo string, rep *doctorHookReport) {
	t.Helper()
	agySkillPath := filepath.Join(home, ".gemini/config/skills/vernier/SKILL.md")
	driftContent := "# custom local drift\n"
	if err := os.WriteFile(agySkillPath, []byte(driftContent), 0o644); err != nil {
		t.Fatal(err)
	}
	codexHookPath := filepath.Join(repo, ".codex/hooks.json")
	brokenHook := "{broken"
	if err := os.WriteFile(codexHookPath, []byte(brokenHook), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", "1", "doctor"}, nil, &out); err != nil {
		t.Fatalf("doctor on drifted env failed: %v", err)
	}
	if err := json.Unmarshal(out.Bytes(), rep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if rep.Checks.Hooks.OK || rep.Checks.Hooks.Files.Codex.Status != "invalid_json" {
		t.Fatalf("expected codex hook invalid_json, got %+v", rep.Checks.Hooks)
	}
	if rep.Checks.CodexRules.OK {
		t.Fatalf("expected codex_rules ok=false on skill drift, got %+v", rep.Checks.CodexRules)
	}
	foundDrift := false
	for _, sk := range rep.Checks.CodexRules.Skills {
		if sk.Env == "agy" && sk.Status == "drifted" && sk.ExpectedSHA256 != sk.ActualSHA256 {
			foundDrift = true
		}
	}
	if !foundDrift {
		t.Fatalf("expected drifted agy skill in report, got %+v", rep.Checks.CodexRules.Skills)
	}
	// Verify read-only guarantee: neither file was modified.
	if got, _ := os.ReadFile(agySkillPath); string(got) != driftContent {
		t.Fatalf("doctor mutated drifted skill file")
	}
	if got, _ := os.ReadFile(codexHookPath); string(got) != brokenHook {
		t.Fatalf("doctor mutated broken hook file")
	}
}

func TestDoctorBinaryFreshnessAndHookLatency(t *testing.T) {
	// 1. Binary freshness against Go sources.
	srcRepo := t.TempDir()
	goDir := filepath.Join(srcRepo, "cmd/vrn-agent")
	if err := os.MkdirAll(goDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(goDir, "main.go")
	if err := os.WriteFile(srcFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcTime := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(srcFile, srcTime, srcTime); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(t.TempDir(), "vrn-agent")
	if err := os.WriteFile(fakeBin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Older binary -> stale.
	oldBinTime := srcTime.Add(-5 * time.Minute)
	if err := os.Chtimes(fakeBin, oldBinTime, oldBinTime); err != nil {
		t.Fatal(err)
	}
	staleObj, staleOK := checkBinaryFreshness(t.Context(), srcRepo, false, fakeBin)
	if staleOK || staleObj["stale"] != true || staleObj["status"] != "stale" {
		t.Fatalf("expected stale binary report, got ok=%v obj=%+v", staleOK, staleObj)
	}

	// Newer binary -> fresh.
	newBinTime := srcTime.Add(5 * time.Minute)
	if err := os.Chtimes(fakeBin, newBinTime, newBinTime); err != nil {
		t.Fatal(err)
	}
	freshObj, freshOK := checkBinaryFreshness(t.Context(), srcRepo, false, fakeBin)
	if !freshOK || freshObj["stale"] != false || freshObj["status"] != "fresh" {
		t.Fatalf("expected fresh binary report, got ok=%v obj=%+v", freshOK, freshObj)
	}

	// 2. Hook latency thresholds (fast, slow warning, error).
	fastObj, fastOK := checkHookLatency(t.Context(), fakeBin, func(ctx context.Context) error { return nil })
	if !fastOK || fastObj["warning"] != false || fastObj["status"] != "ok" {
		t.Fatalf("expected fast ok latency, got ok=%v obj=%+v", fastOK, fastObj)
	}

	slowObj, slowOK := checkHookLatency(t.Context(), fakeBin, func(ctx context.Context) error {
		time.Sleep(270 * time.Millisecond)
		return nil
	})
	if !slowOK || slowObj["warning"] != true || slowObj["status"] != "slow" {
		t.Fatalf("expected slow warning latency, got ok=%v obj=%+v", slowOK, slowObj)
	}

	errObj, errOK := checkHookLatency(t.Context(), fakeBin, func(ctx context.Context) error {
		return errors.New("probe failed")
	})
	if errOK || errObj["status"] != "error" {
		t.Fatalf("expected error latency report, got ok=%v obj=%+v", errOK, errObj)
	}
}

func TestDoctorBrownfieldWithoutOpenSpec(t *testing.T) {
	repo := initGitRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg/service.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src/index.ts"), []byte("export const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".agents/hooks.json"), []byte(`{"hooks":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Make one git commit to test commit_count.
	gitEnv := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + repo, "LC_ALL=C",
		"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}

	t.Chdir(repo)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", "1", "doctor", "-brownfield"}, nil, &out); err != nil {
		t.Fatalf("doctor -brownfield failed: %v", err)
	}

	var rep struct {
		Brownfield struct {
			Ready                bool     `json:"ready"`
			HasGit               bool     `json:"has_git"`
			CommitCount          int      `json:"commit_count"`
			HasOpenSpecDir       bool     `json:"has_openspec_dir"`
			OpenSpecValid        bool     `json:"openspec_valid"`
			CodeDirs             []string `json:"code_dirs"`
			Languages            []string `json:"languages"`
			ExistingAgentConfigs []string `json:"existing_agent_configs"`
			MissingArtifacts     []string `json:"missing_artifacts"`
			Recommendations      []string `json:"recommendations"`
		} `json:"brownfield"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}

	bf := rep.Brownfield
	if bf.Ready || !bf.HasGit || bf.CommitCount != 1 || bf.HasOpenSpecDir || bf.OpenSpecValid {
		t.Fatalf("unexpected brownfield summary: %+v", bf)
	}
	if !slices.Contains(bf.CodeDirs, "pkg") || !slices.Contains(bf.CodeDirs, "src") {
		t.Fatalf("expected code_dirs pkg and src, got %v", bf.CodeDirs)
	}
	if !slices.Contains(bf.Languages, "go") || !slices.Contains(bf.Languages, "typescript") {
		t.Fatalf("expected languages go and typescript, got %v", bf.Languages)
	}
	if !slices.Contains(bf.ExistingAgentConfigs, ".agents/hooks.json") {
		t.Fatalf("expected existing agent config .agents/hooks.json, got %v", bf.ExistingAgentConfigs)
	}
	for _, wantMissing := range []string{"openspec/", "openspec/config.yaml", "openspec/architecture.yaml", "openspec/specs/", "docs/adr/"} {
		if !slices.Contains(bf.MissingArtifacts, wantMissing) {
			t.Fatalf("missing_artifacts must contain %q, got %v", wantMissing, bf.MissingArtifacts)
		}
	}
	if len(bf.Recommendations) == 0 {
		t.Fatal("expected non-empty recommendations for brownfield repo")
	}

	// Strictly read-only: openspec/ must NOT have been created.
	if _, err := os.Stat(filepath.Join(repo, "openspec")); !os.IsNotExist(err) {
		t.Fatalf("doctor -brownfield must not create openspec/")
	}
}

func TestDoctorBrownfieldWithValidOpenSpec(t *testing.T) {
	t.Chdir("../..")

	var out bytes.Buffer
	if err := run(t.Context(), []string{"-port", "1", "doctor", "-brownfield"}, nil, &out); err != nil {
		t.Fatalf("doctor -brownfield failed: %v", err)
	}

	var rep struct {
		Brownfield struct {
			Ready            bool     `json:"ready"`
			HasOpenSpecDir   bool     `json:"has_openspec_dir"`
			HasConfigYAML    bool     `json:"has_config_yaml"`
			HasArchYAML      bool     `json:"has_architecture_yaml"`
			OpenSpecValid    bool     `json:"openspec_valid"`
			SpecCount        int      `json:"spec_count"`
			ADRCount         int      `json:"adr_count"`
			MissingArtifacts []string `json:"missing_artifacts"`
			Recommendations  []string `json:"recommendations"`
		} `json:"brownfield"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	bf := rep.Brownfield
	if !bf.Ready || !bf.HasOpenSpecDir || !bf.HasConfigYAML || !bf.HasArchYAML || !bf.OpenSpecValid {
		t.Fatalf("expected ready openspec brownfield report, got %+v", bf)
	}
	if bf.SpecCount == 0 || bf.ADRCount == 0 {
		t.Fatalf("expected positive spec and ADR counts, got %+v", bf)
	}
	if len(bf.MissingArtifacts) != 0 || len(bf.Recommendations) != 0 {
		t.Fatalf("expected no false onboarding gaps, got missing=%v recs=%v", bf.MissingArtifacts, bf.Recommendations)
	}
}
