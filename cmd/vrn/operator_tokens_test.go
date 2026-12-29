package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func writeOperatorTokenFile(t *testing.T, dir, token string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "operator.token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatalf("write operator.token in %s: %v", dir, err)
	}
}

func stubLiveRuntimePorts(t *testing.T, records []deskclient.RuntimePortRecord) {
	t.Helper()
	prev := liveRuntimePortsFn
	liveRuntimePortsFn = func() []deskclient.RuntimePortRecord { return records }
	t.Cleanup(func() { liveRuntimePortsFn = prev })
}

func TestResolveLocalOperatorTokensPriorityAndTargetDataDir(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("VRN_OPERATOR_TOKEN", "")
	t.Setenv("VRN_DATA_DIR", "")

	explicitDir := filepath.Join(tmpHome, "explicit-data")
	targetDir := filepath.Join(tmpHome, "target-data")
	liveDir := filepath.Join(tmpHome, "live-data")
	otherPortDir := filepath.Join(tmpHome, "other-port-data")
	envDataDir := filepath.Join(tmpHome, "env-data")
	defaultDir := filepath.Join(tmpHome, ".vernier")
	shortDir := filepath.Join(tmpHome, "short-data")

	tokRaw := "raw-cli-token-0123456789abcdef0123456789abcdef"
	tokTarget := "target-token-0123456789abcdef0123456789abcdef0"
	tokEnv := "env-op-token-0123456789abcdef0123456789abcdef0"
	tokExplicit := "explicit-dir-token-0123456789abcdef0123456789a"
	tokTargetDir := "target-dir-token-0123456789abcdef0123456789abc"
	tokLive := "live-port-token-0123456789abcdef0123456789abcd"
	tokOtherPort := "other-port-token-0123456789abcdef0123456789abc"
	tokEnvDir := "env-dir-token-0123456789abcdef0123456789abcdef"
	tokDefault := "default-home-token-0123456789abcdef0123456789a"

	writeOperatorTokenFile(t, explicitDir, tokExplicit)
	writeOperatorTokenFile(t, targetDir, tokTargetDir)
	writeOperatorTokenFile(t, liveDir, tokLive)
	writeOperatorTokenFile(t, otherPortDir, tokOtherPort)
	writeOperatorTokenFile(t, envDataDir, tokEnvDir)
	writeOperatorTokenFile(t, defaultDir, tokDefault)
	writeOperatorTokenFile(t, shortDir, "too-short")

	stubLiveRuntimePorts(t, []deskclient.RuntimePortRecord{
		{Port: 18791, DataDir: otherPortDir},
		{Port: 18792, DataDir: liveDir},
		{Port: 18792, DataDir: shortDir},
	})

	env := &ctxRunEnv{
		rawToken: tokRaw,
		target: deskclient.TargetConfig{
			Token:   tokTarget,
			DataDir: targetDir,
		},
	}
	lookup := func(key string) (string, bool) {
		switch key {
		case "VRN_OPERATOR_TOKEN":
			return tokEnv, true
		case "VRN_DATA_DIR":
			return envDataDir, true
		default:
			return "", false
		}
	}

	got := resolveLocalOperatorTokens(env, 18792, explicitDir, lookup)
	want := []string{
		tokRaw,
		tokTarget,
		tokEnv,
		tokExplicit,
		tokTargetDir,
		tokLive,
		tokEnvDir,
		tokDefault,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("resolveLocalOperatorTokens mismatch:\n got: %v\nwant: %v", got, want)
	}
}

func TestOperatorTokenCandidatesFromLiveRuntimePorts(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("VRN_DATA_DIR", "")

	projectDir := filepath.Join(tmpHome, "projects", "alpha")
	otherDir := filepath.Join(tmpHome, "projects", "beta")
	defaultDir := filepath.Join(tmpHome, ".vernier")
	demoDir := filepath.Join(tmpHome, ".vernier-demo")

	tokProject := "project-alpha-token-0123456789abcdef0123456789"
	tokOther := "project-beta-token-0123456789abcdef01234567890"
	tokDefault := "default-work-token-0123456789abcdef01234567890"
	tokDemo := "default-demo-token-0123456789abcdef01234567890"

	writeOperatorTokenFile(t, projectDir, tokProject)
	writeOperatorTokenFile(t, otherDir, tokOther)
	writeOperatorTokenFile(t, defaultDir, tokDefault)
	writeOperatorTokenFile(t, demoDir, tokDemo)

	stubLiveRuntimePorts(t, []deskclient.RuntimePortRecord{
		{Port: 18798, DataDir: otherDir},
		{Port: 18799, DataDir: projectDir},
	})

	got := loadOperatorTokenCandidates(18799, "")
	want := []string{tokProject, tokDefault, tokDemo}
	if !slices.Equal(got, want) {
		t.Fatalf("loadOperatorTokenCandidates(18799) mismatch:\n got: %v\nwant: %v", got, want)
	}

	gotDemo := loadOperatorTokenCandidates(defaultDemoPort, "")
	wantDemo := []string{tokDemo, tokDefault}
	if !slices.Equal(gotDemo, wantDemo) {
		t.Fatalf("loadOperatorTokenCandidates(demo) mismatch:\n got: %v\nwant: %v", gotDemo, wantDemo)
	}
}

func TestPluginListMultiProjectDataDirToken(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("VRN_OPERATOR_TOKEN", "")
	t.Setenv("VRN_DATA_DIR", "")

	defaultDir := filepath.Join(tmpHome, ".vernier")
	projectDir := filepath.Join(tmpHome, "projects", "multi-repo")
	tokDefault := "default-project-token-0123456789abcdef01234567"
	tokProject := "multi-project-token-0123456789abcdef0123456789"
	writeOperatorTokenFile(t, defaultDir, tokDefault)
	writeOperatorTokenFile(t, projectDir, tokProject)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-VRN-Desk") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+tokProject {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"operator token required"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugins": []pluginInfo{{ID: "multi.sync", Version: "1.0.0", Origin: "custom", State: "running", Enabled: true}},
		})
	}))
	t.Cleanup(srv.Close)

	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatalf("parse test server port: %v", err)
	}

	t.Run("via_target_data_dir", func(t *testing.T) {
		stubLiveRuntimePorts(t, nil)
		var out bytes.Buffer
		env := &ctxRunEnv{
			ctx:  t.Context(),
			port: port,
			target: deskclient.TargetConfig{
				BaseURL: srv.URL,
				Origin:  srv.URL,
				Port:    port,
				DataDir: projectDir,
			},
			out: &out,
		}
		if err := runPluginList(env, []string{"--json"}); err != nil {
			t.Fatalf("runPluginList via target.DataDir failed: %v", err)
		}
		if !strings.Contains(out.String(), `"multi.sync"`) {
			t.Fatalf("expected plugin multi.sync in output, got: %s", out.String())
		}
	})

	t.Run("via_live_runtime_ports", func(t *testing.T) {
		stubLiveRuntimePorts(t, []deskclient.RuntimePortRecord{
			{Port: port, DataDir: projectDir},
		})
		var out bytes.Buffer
		env := &ctxRunEnv{
			ctx:          t.Context(),
			port:         port,
			portExplicit: true,
			target: deskclient.TargetConfig{
				BaseURL: srv.URL,
				Origin:  srv.URL,
				Port:    port,
			},
			out: &out,
		}
		if err := runPluginList(env, []string{"--json"}); err != nil {
			t.Fatalf("runPluginList via LiveRuntimePorts failed: %v", err)
		}
		if !strings.Contains(out.String(), `"multi.sync"`) {
			t.Fatalf("expected plugin multi.sync in output, got: %s", out.String())
		}
	})
}

func TestOperatorTokenTargetConfigSavesDataDir(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROFILE", "")
	t.Setenv("VRN_PORT", "")
	t.Setenv("VRN_TOKEN", "")
	t.Setenv("VRN_OPERATOR_TOKEN", "")

	repoDir := filepath.Join(tmpHome, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	projectDataDir := filepath.Join(tmpHome, ".vernier", "projects", "multi-proj")
	tokProject := "target-config-token-0123456789abcdef0123456789"
	writeOperatorTokenFile(t, projectDataDir, tokProject)

	portsDir := filepath.Join(tmpHome, ".vernier", "runtime", "ports")
	if err := os.MkdirAll(portsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := deskclient.RepoRootHash(repoDir)
	raw, err := json.Marshal(deskclient.RuntimePortRecord{
		Repo:        repoDir,
		RepoHash:    hash,
		Port:        18795,
		PID:         os.Getpid(),
		ProjectID:   "proj-multi-id",
		ProjectSlug: "multi-proj",
		DataDir:     projectDataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	target, err := deskclient.ResolveTarget(deskclient.TargetOptions{
		Project: "multi-proj",
		Actor:   "agent",
		CWD:     tmpHome,
	})
	if err != nil {
		t.Fatalf("ResolveTarget failed: %v", err)
	}
	if target.DataDir != projectDataDir {
		t.Fatalf("ResolveTarget DataDir = %q, want %q", target.DataDir, projectDataDir)
	}
	if target.Port != 18795 {
		t.Fatalf("ResolveTarget Port = %d, want 18795", target.Port)
	}

	localTarget := deskclient.LocalTargetConfig(18795, true, "", "", "operator")
	if localTarget.DataDir != projectDataDir {
		t.Fatalf("LocalTargetConfig DataDir = %q, want %q", localTarget.DataDir, projectDataDir)
	}
	if localTarget.Token != tokProject {
		t.Fatalf("LocalTargetConfig Token = %q, want %q", localTarget.Token, tokProject)
	}
}
