package hooks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/hook"
)

type rewriteOriginRoundTripper struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt rewriteOriginRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func newRemoteDeskClient(t *testing.T, srv *httptest.Server, bearer string) deskclient.Client {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{
		Transport: rewriteOriginRoundTripper{
			target: target,
			base:   srv.Client().Transport,
		},
	}
	return deskclient.Client{
		Origin: "https://desk.remote.test",
		Actor:  "agent",
		Bearer: bearer,
		HTTP:   httpClient,
	}
}

func initHookGitWorktree(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	runGit("commit", "--allow-empty", "-m", "init")
	runGit("checkout", "-b", "feat/vrn-943")
	return dir, runGit("rev-parse", "HEAD")
}

type remoteLeaseServerState struct {
	mu              sync.Mutex
	bindingCalls    int
	checkWriteCalls int
	rev             int64
	tainted         bool
	now             *time.Time
}

func newRemoteLeaseMockServer(t *testing.T, workDir, headSHA string, secret []byte, st *remoteLeaseServerState) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		switch r.URL.Path {
		case "/api/hook/binding":
			st.bindingCalls++
			lease := hook.PolicyLease{
				RunID:        1246,
				TaskKey:      "VRN-943",
				PartKey:      "R1",
				PlanVersion:  1,
				Phase:        string(hook.PhaseImplement),
				AllowedPaths: []string{"internal/hook/"},
				Rev:          st.rev,
				TaintBlocked: st.tainted,
				IssuedAt:     st.now.Unix(),
				ExpiresAt:    st.now.Add(45 * time.Second).Unix(),
			}
			sig, err := hook.SignPolicyLease(lease, secret)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			item := map[string]any{
				"run_id": 1246, "task_id": "task-943", "task_key": "VRN-943", "task_number": 943,
				"part": "R1", "plan": 1, "phase": "implement", "verdict": "approve", "part_state": "missing",
				"allowed_paths": []string{"internal/hook/"}, "tainted": st.tainted,
				"worktree_path": workDir, "branch": "feat/vrn-943", "base_sha": headSHA, "holder": "worker-943",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":              st.rev,
				"project":          "demo",
				"repo_root":        "/srv/vernier/nonexistent-server-repo.git",
				"binding":          item,
				"bindings":         []any{item},
				"policy_lease":     lease,
				"policy_lease_sig": sig,
				"lease_key_id":     hook.PolicyLeaseKeyID(secret),
			})
		case "/api/check-write":
			st.checkWriteCalls++
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "tainted or unexpected remote check-write"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRemotePreToolCheckWithSignedPolicyLeaseZeroWANRTT(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "test-remote-lease-secret")

	workDir, headSHA := initHookGitWorktree(t)
	if err := os.MkdirAll(filepath.Join(workDir, "internal", "hook"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "internal", "hook", "lease.go"), []byte("package hook\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(workDir, "internal", "hook", "escape.go")); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_766_100_000, 0).UTC()
	origNow := policyLeaseNow
	policyLeaseNow = func() time.Time { return now }
	t.Cleanup(func() { policyLeaseNow = origNow })

	st := &remoteLeaseServerState{rev: 10, now: &now}
	srv := newRemoteLeaseMockServer(t, workDir, headSHA, []byte("test-remote-lease-secret"), st)
	c := newRemoteDeskClient(t, srv, "vrn_agt_token")
	t.Cleanup(func() { InvalidatePolicyLeaseCache(c.Origin, workDir) })

	// 1. First call fetches /api/hook/binding once, caches signed lease, and authorizes locally (0 /api/check-write calls).
	res, err := PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(workDir, "internal/hook/lease.go")},
	})
	if err != nil || !res.Allowed || st.bindingCalls != 1 || st.checkWriteCalls != 0 {
		t.Fatalf("first remote write: res=%+v err=%v calls=(%d,%d)", res, err, st.bindingCalls, st.checkWriteCalls)
	}

	// 2. Subsequent calls hit cached lease with 0 WAN RTT (allowed, out-of-scope, symlink escape).
	res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "write_file", FilePaths: []string{"internal/hook/new_file.go"},
	})
	if err != nil || !res.Allowed {
		t.Fatalf("cached allowed write failed: res=%+v err=%v", res, err)
	}
	res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "write_file", FilePaths: []string{"internal/desk/forbidden.go"},
	})
	if err != nil || res.Allowed {
		t.Fatalf("cached out-of-scope write should be denied: res=%+v err=%v", res, err)
	}
	res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"internal/hook/escape.go"},
	})
	if err != nil || res.Allowed {
		t.Fatalf("cached symlink escape should be denied: res=%+v err=%v", res, err)
	}
	if st.bindingCalls != 1 || st.checkWriteCalls != 0 {
		t.Fatalf("expected 0 extra WAN RTT on cache hits, got calls=(%d,%d)", st.bindingCalls, st.checkWriteCalls)
	}

	// 3. Auto-invalidation on rev change and TTL expiry (>45s) refresh from server.
	InvalidatePolicyLeaseOnRev(c.Origin, workDir, st.rev+1)
	if _, ok := LookupCachedPolicyLease(c, workDir, "", "", 0); ok {
		t.Fatal("expected cache eviction after rev change")
	}
	res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"internal/hook/lease.go"},
	})
	if err != nil || !res.Allowed || st.bindingCalls != 2 {
		t.Fatalf("refresh after rev invalidation failed: res=%+v err=%v bindingCalls=%d", res, err, st.bindingCalls)
	}
	now = now.Add(46 * time.Second)
	res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"internal/hook/lease.go"},
	})
	if err != nil || !res.Allowed || st.bindingCalls != 3 {
		t.Fatalf("refresh after TTL expiry failed: res=%+v err=%v bindingCalls=%d", res, err, st.bindingCalls)
	}
}

func TestRemotePreToolCheckFallbackSendsRelativePathsAndRemoteClient(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "")

	workDir, headSHA := initHookGitWorktree(t)
	subDir := filepath.Join(workDir, "internal", "hook")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var gotReq struct {
		Paths        []string `json:"paths"`
		RemoteClient bool     `json:"remote_client"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hook/binding":
			item := map[string]any{
				"run_id": 77, "task_id": "task-77", "task_key": "VRN-77", "task_number": 77,
				"part": "R1", "plan": 1, "phase": "implement", "verdict": "approve", "part_state": "missing",
				"allowed_paths": []string{"internal/hook/"}, "worktree_path": workDir,
				"branch": "feat/vrn-943", "base_sha": headSHA, "holder": "worker-77",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev": 5, "project": "demo", "repo_root": "/srv/nonexistent", "binding": item, "bindings": []any{item},
			})
		case "/api/check-write":
			_ = json.NewDecoder(r.Body).Decode(&gotReq)
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "rev": 5, "run": 77, "part": "R1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// No lease secret and no bearer -> falls back to POST /api/check-write with relative paths + remote_client=true.
	c := newRemoteDeskClient(t, srv, "")
	res, err := PreToolCheck(t.Context(), c, subDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "write_file", FilePaths: []string{"new_file.go"},
	})
	if err != nil || !res.Allowed {
		t.Fatalf("remote fallback check-write failed: res=%+v err=%v", res, err)
	}
	if !gotReq.RemoteClient || len(gotReq.Paths) != 1 || gotReq.Paths[0] != "internal/hook/new_file.go" {
		t.Fatalf("unexpected remote check-write request: %+v", gotReq)
	}
}

func TestEffectiveHookTelemetryTimeout(t *testing.T) {
	t.Parallel()
	if got := effectiveHookTelemetryTimeout("http://127.0.0.1:8791"); got != 400*time.Millisecond {
		t.Fatalf("loopback telemetry timeout = %v, want 400ms", got)
	}
	if got := effectiveHookTelemetryTimeout("http://localhost:8791"); got != 400*time.Millisecond {
		t.Fatalf("localhost telemetry timeout = %v, want 400ms", got)
	}
	if got := effectiveHookTelemetryTimeout("https://desk.example.com"); got != 3*time.Second {
		t.Fatalf("remote telemetry timeout = %v, want 3s", got)
	}
}

func TestRemoteHooksPreserveProjectPrefixOnBindingAndTelemetry(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "")

	workDir, headSHA := initHookGitWorktree(t)
	if err := os.MkdirAll(filepath.Join(workDir, "internal", "hook"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "internal", "hook", "ok.go"), []byte("package hook\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const bearerTok = "vrn_agt_myproj_token"
	now := time.Unix(1_766_200_000, 0).UTC()
	origNow := policyLeaseNow
	policyLeaseNow = func() time.Time { return now }
	t.Cleanup(func() { policyLeaseNow = origNow })

	var mu sync.Mutex
	var seenBindingPath, seenTelemetryPath, seenBindingAuth, seenTelemetryAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/p/myproj/api/hook/binding":
			seenBindingPath = r.URL.Path
			seenBindingAuth = r.Header.Get("Authorization")
			secret := hook.DeriveBearerLeaseSecret(bearerTok)
			lease := hook.PolicyLease{
				RunID:        2001,
				TaskKey:      "VRN-947",
				PartKey:      "R1",
				PlanVersion:  1,
				Phase:        string(hook.PhaseImplement),
				AllowedPaths: []string{"internal/hook/"},
				Rev:          12,
				TaintBlocked: false,
				IssuedAt:     now.Unix(),
				ExpiresAt:    now.Add(45 * time.Second).Unix(),
			}
			sig, err := hook.SignPolicyLease(lease, secret)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			item := map[string]any{
				"run_id": 2001, "task_id": "task-947", "task_key": "VRN-947", "task_number": 947,
				"part": "R1", "plan": 1, "phase": "implement", "verdict": "approve", "part_state": "missing",
				"allowed_paths": []string{"internal/hook/"}, "worktree_path": workDir,
				"branch": "feat/vrn-943", "base_sha": headSHA, "holder": "worker-947",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":              12,
				"project":          "myproj",
				"repo_root":        "/srv/nonexistent",
				"binding":          item,
				"bindings":         []any{item},
				"policy_lease":     lease,
				"policy_lease_sig": sig,
				"lease_key_id":     "bearer-derived",
			})
		case "/p/myproj/api/telemetry/event":
			seenTelemetryPath = r.URL.Path
			seenTelemetryAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	c := newRemoteDeskClient(t, srv, bearerTok)
	c.BaseURL = "https://desk.remote.test/p/myproj"
	c.ProjectID = "myproj"
	c.Remote = true
	t.Cleanup(func() { InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), workDir) })

	res, err := PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event:     hook.EventPreTool,
		ToolName:  "edit_file",
		FilePaths: []string{filepath.Join(workDir, "internal/hook/ok.go")},
	})
	if err != nil || !res.Allowed {
		t.Fatalf("PreToolCheck with /p/myproj failed: res=%+v err=%v", res, err)
	}

	ReportHookBlockTelemetry(t.Context(), c, hook.HarnessCodex, &RunBinding{
		TaskKey: "VRN-947", Part: "R1", RunID: 2001, Repo: "myproj",
	}, "", "", 0, workDir, hook.HookEvent{
		Event:     hook.EventPreTool,
		ToolName:  "write_file",
		FilePaths: []string{"internal/desk/blocked.go"},
	}, hook.LifecycleResult{Allowed: false, Reason: "вне области"})

	mu.Lock()
	defer mu.Unlock()
	if seenBindingPath != "/p/myproj/api/hook/binding" || seenBindingAuth != "Bearer "+bearerTok {
		t.Fatalf("binding request = (%q, %q), want (/p/myproj/api/hook/binding, Bearer %s)", seenBindingPath, seenBindingAuth, bearerTok)
	}
	if seenTelemetryPath != "/p/myproj/api/telemetry/event" || seenTelemetryAuth != "Bearer "+bearerTok {
		t.Fatalf("telemetry request = (%q, %q), want (/p/myproj/api/telemetry/event, Bearer %s)", seenTelemetryPath, seenTelemetryAuth, bearerTok)
	}
}

func TestPolicyLeaseCacheSignedPhaseAndDualKeyInvalidation(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "signed-phase-secret")

	now := time.Unix(1_766_400_000, 0).UTC()
	origNow := policyLeaseNow
	policyLeaseNow = func() time.Time { return now }
	t.Cleanup(func() { policyLeaseNow = origNow })

	secret := []byte("signed-phase-secret")
	c := deskclient.Client{Origin: "https://desk.remote.test", Remote: true}

	t.Run("tampered cached phase rejected and review phase enforces read-only", func(t *testing.T) {
		workDir, headSHA := initHookGitWorktree(t)
		subDir := filepath.Join(workDir, "internal", "hook")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), workDir) })

		lease := hook.PolicyLease{
			RunID:        3001,
			TaskKey:      "VRN-954",
			PartKey:      "R1",
			PlanVersion:  1,
			Phase:        string(hook.PhaseReview),
			AllowedPaths: []string{"internal/hook/"},
			Rev:          77,
			IssuedAt:     now.Unix(),
			ExpiresAt:    now.Add(45 * time.Second).Unix(),
		}
		sig, err := hook.SignPolicyLease(lease, secret)
		if err != nil {
			t.Fatal(err)
		}
		bound := &RunBinding{
			Rev: 77, TaskID: "task-954", TaskKey: "VRN-954", Plan: 1, Part: "R1",
			RunID: 3001, Repo: "demo", Root: workDir, Branch: "feat/vrn-954", HeadSHA: headSHA,
		}
		StoreCachedPolicyLease(t.Context(), c, subDir, bound, string(hook.PhaseReview), &lease, sig, "k1")

		cached, ok := LookupCachedPolicyLease(c, workDir, "", "", 0)
		if !ok || cached.Phase != string(hook.PhaseReview) || cached.Lease.Phase != string(hook.PhaseReview) {
			t.Fatalf("expected review phase cached lease, got ok=%v cached=%+v", ok, cached)
		}
		res := remotePreToolCheckWithLease(subDir, cached, hook.HookEvent{
			Event:   hook.EventPreTool,
			Command: "touch internal/hook/x.go",
		})
		if res.Allowed {
			t.Fatal("review phase lease must deny mutating shell commands")
		}

		// Tampering outer Phase field on disk/memory must invalidate cache entry.
		key := policyLeaseCacheKey(c.EffectiveBaseURL(), workDir)
		policyLeaseCacheMu.Lock()
		tampered := policyLeaseCache[key]
		tampered.Phase = string(hook.PhaseImplement)
		policyLeaseCache[key] = tampered
		policyLeaseCacheMu.Unlock()
		if _, ok := LookupCachedPolicyLease(c, subDir, "", "", 0); ok {
			t.Fatal("expected tampered outer Phase to be rejected and evicted")
		}
	})

	t.Run("rev invalidation evicts both workDir and localRoot keys", func(t *testing.T) {
		rootDir := t.TempDir()
		subDir := filepath.Join(rootDir, "sub")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), subDir)
			InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), rootDir)
		})

		lease := hook.PolicyLease{
			RunID:        3002,
			TaskKey:      "VRN-954",
			PartKey:      "R1",
			PlanVersion:  1,
			Phase:        string(hook.PhaseImplement),
			AllowedPaths: []string{"sub/"},
			Rev:          88,
			IssuedAt:     now.Unix(),
			ExpiresAt:    now.Add(45 * time.Second).Unix(),
		}
		sig, err := hook.SignPolicyLease(lease, secret)
		if err != nil {
			t.Fatal(err)
		}
		bound := &RunBinding{
			Rev: 88, TaskID: "task-954", TaskKey: "VRN-954", Plan: 1, Part: "R1",
			RunID: 3002, Repo: "demo", Root: rootDir, Branch: "feat/vrn-954",
		}
		StoreCachedPolicyLease(t.Context(), c, subDir, bound, string(hook.PhaseImplement), &lease, sig, "k1")

		if _, ok := LookupCachedPolicyLease(c, subDir, "", "", 0); !ok {
			t.Fatal("expected cache hit for subDir")
		}
		if _, ok := LookupCachedPolicyLease(c, rootDir, "", "", 0); !ok {
			t.Fatal("expected cache hit for rootDir")
		}

		// Invalidating via subDir must also evict rootDir (both memory and disk).
		InvalidatePolicyLeaseOnRev(c.EffectiveBaseURL(), subDir, 89)
		if _, ok := LookupCachedPolicyLease(c, subDir, "", "", 0); ok {
			t.Fatal("expected subDir evicted after rev bump")
		}
		if _, ok := LookupCachedPolicyLease(c, rootDir, "", "", 0); ok {
			t.Fatal("expected rootDir evicted after rev bump via subDir")
		}
	})
}

func TestStructuralLeaseFingerprintNoiseIsolationSSEAndHoldFailClosed(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "structural-client-secret")
	workDir, headSHA := initHookGitWorktree(t)
	if err := os.MkdirAll(filepath.Join(workDir, "internal", "hook"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "internal", "hook", "ok.go"), []byte("package hook\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_766_500_000, 0).UTC()
	origNow := policyLeaseNow
	policyLeaseNow = func() time.Time { return now }
	t.Cleanup(func() { policyLeaseNow = origNow })

	secret := []byte("structural-client-secret")
	var mu sync.Mutex
	rev, holdActive := int64(100), false
	var seenQueryFPs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/hook/binding" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if qfp := r.URL.Query().Get("lease_fingerprint"); qfp != "" {
			seenQueryFPs = append(seenQueryFPs, qfp)
		}
		lease := hook.PolicyLease{
			RunID: 2169, TaskID: "task-1223", TaskKey: "VRN-1223", PartKey: "R1", PlanVersion: 2,
			Phase: string(hook.PhaseImplement), CriticalStatus: "approved", HoldActive: holdActive,
			AllowedPaths: []string{"internal/hook/"}, Rev: rev,
			IssuedAt: now.Unix(), ExpiresAt: now.Add(45 * time.Second).Unix(),
		}
		fp, _ := lease.ComputeFingerprint()
		lease.LeaseFingerprint = fp
		sig, _ := hook.SignPolicyLease(lease, secret)
		w.Header().Set("X-VRN-Lease-Fingerprint", fp)
		item := map[string]any{
			"run_id": 2169, "task_id": "task-1223", "task_key": "VRN-1223", "task_number": 1223,
			"part": "R1", "plan": 2, "phase": "implement", "verdict": "approve", "part_state": "missing",
			"critical_status": "approved", "hold_active": holdActive, "lease_fingerprint": fp,
			"allowed_paths": []string{"internal/hook/"}, "worktree_path": workDir,
			"branch": "feat/vrn-943", "base_sha": headSHA, "holder": "worker-r1",
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rev": rev, "project": "demo", "repo_root": "/srv/nonexistent",
			"binding": item, "bindings": []any{item}, "lease_fingerprint": fp,
			"policy_lease": lease, "policy_lease_sig": sig, "lease_key_id": "k1",
		})
	}))
	t.Cleanup(srv.Close)

	c := newRemoteDeskClient(t, srv, "vrn_agt_tok")
	t.Cleanup(func() { InvalidatePolicyLeaseCache(c.EffectiveBaseURL(), workDir) })

	// 1. Fetch & cache structural lease; identical fingerprint survives unrelated rev noise.
	res, err := PreToolCheck(t.Context(), c, workDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"internal/hook/ok.go"},
	})
	if err != nil || !res.Allowed {
		t.Fatalf("initial write failed: res=%+v err=%v", res, err)
	}
	cached, ok := LookupCachedPolicyLease(c, workDir, "", "", 0)
	if !ok || cached.Lease.LeaseFingerprint == "" {
		t.Fatalf("expected cached structural lease, got ok=%v cached=%+v", ok, cached)
	}
	if InvalidatePolicyLeaseOnFingerprint(c.EffectiveBaseURL(), workDir, 2169, cached.Lease.LeaseFingerprint) {
		t.Fatal("same structural fingerprint must NOT evict cache on unrelated rev noise")
	}
	// 2. SSE invalidation for hold_active evicts cache immediately; next PreToolCheck blocks fail-closed.
	mu.Lock()
	rev, holdActive = 105, true
	mu.Unlock()
	if !ApplyPolicyLeaseInvalidationEvent(c.EffectiveBaseURL(), workDir, 2169, "next-fp", "hold_active") {
		t.Fatal("expected SSE hold_active event to evict cached lease")
	}
	if _, ok := LookupCachedPolicyLease(c, workDir, "", "", 0); ok {
		t.Fatal("cache must be empty after SSE invalidation")
	}
	for _, ev := range []hook.HookEvent{
		{Event: hook.EventPreTool, ToolName: "write_file", FilePaths: []string{"internal/hook/ok.go"}},
		{Event: hook.EventPreTool, ToolName: "run_command", Command: "touch internal/hook/ok.go"},
	} {
		res, err = PreToolCheck(t.Context(), c, workDir, "", "", "", 0, ev)
		if err != nil || res.Allowed || hook.ClassifyDenyCode(res.Reason) != hook.RuleRunHoldActive {
			t.Fatalf("ev=%+v expected hold_active deny fail-closed, got res=%+v err=%v", ev, res, err)
		}
	}
	if _, ok := LookupCachedPolicyLease(c, workDir, "", "", 0); ok {
		t.Fatal("held lease must never be cached")
	}
}
