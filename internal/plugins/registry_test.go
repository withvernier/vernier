package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sony/gobreaker/v2"
	"go.uber.org/goleak"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

func testSyntheticGitHubPAT() string { return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4" }

func TestPoolOneshotAndPooledIdleReaping(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	t.Run("oneshot", func(t *testing.T) {
		var scratches []string
		pool, err := NewPool(PoolConfig{
			Mode: PoolModeOneshot, MaxConcurrency: 2, ShutdownGrace: 250 * time.Millisecond,
			Spawn: func(sCtx context.Context) (*managedWorker, error) {
				w, err := spawnRegistryHelperWorker(sCtx, t.TempDir())
				if err == nil {
					scratches = append(scratches, w.scratchDir)
				}
				return w, err
			},
		})
		if err != nil {
			t.Fatalf("NewPool oneshot: %v", err)
		}
		defer func() { _ = pool.Close(ctx) }()

		pid1, pid2 := callTestPID(t, ctx, pool), callTestPID(t, ctx, pool)
		if pid1 == 0 || pid2 == 0 || pid1 == pid2 || pool.Active() || pool.ActivePID() != 0 {
			t.Fatalf("oneshot PIDs=(%d,%d) active=%v activePID=%d", pid1, pid2, pool.Active(), pool.ActivePID())
		}
		for _, dir := range scratches {
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("oneshot scratch dir %s not cleaned up: %v", dir, err)
			}
		}
	})

	t.Run("pooled_idle_reap_and_crash_evict", func(t *testing.T) {
		pool, err := NewPool(PoolConfig{
			Mode: PoolModePooled, IdleTTL: 120 * time.Millisecond, MaxConcurrency: 2, ShutdownGrace: 250 * time.Millisecond,
			Spawn: func(sCtx context.Context) (*managedWorker, error) {
				return spawnRegistryHelperWorker(sCtx, t.TempDir())
			},
		})
		if err != nil {
			t.Fatalf("NewPool pooled: %v", err)
		}
		defer func() { _ = pool.Close(ctx) }()

		pid1, pid2 := callTestPID(t, ctx, pool), callTestPID(t, ctx, pool)
		if pid1 == 0 || pid1 != pid2 {
			t.Fatalf("pooled worker not reused: pid1=%d pid2=%d", pid1, pid2)
		}
		waitUntil(t, 2*time.Second, func() bool { return pool.ActivePID() == 0 && !processGroupAlive(pid1) })

		pid3 := callTestPID(t, ctx, pool)
		if pid3 == 0 || pid3 == pid1 {
			t.Fatalf("expected respawned PID after idle reap: pid1=%d pid3=%d", pid1, pid3)
		}
		if err := pool.Call(ctx, "test/crash", nil, nil); err == nil {
			t.Fatal("expected error from crashing worker call")
		}
		pid4 := callTestPID(t, ctx, pool)
		if pid4 == 0 || pid4 == pid3 {
			t.Fatalf("expected respawned PID after crash eviction: pid3=%d pid4=%d", pid3, pid4)
		}
	})
}

func TestDaemonHealthRestartCircuitBreakerAndStop(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	t.Run("health_and_crash_restart", func(t *testing.T) {
		var spawns atomic.Int32
		d, err := NewDaemon(DaemonConfig{
			HealthInterval: 40 * time.Millisecond, HealthTimeout: 500 * time.Millisecond,
			MaxConsecutiveHealthFailures: 2, MinBackoff: 20 * time.Millisecond, MaxBackoff: 80 * time.Millisecond,
			BreakerFailureThreshold: 5, ShutdownGrace: 200 * time.Millisecond,
			Spawn: func(sCtx context.Context) (*managedWorker, error) {
				spawns.Add(1)
				return spawnRegistryHelperWorker(sCtx, t.TempDir())
			},
		})
		if err != nil || d.Start(ctx) != nil {
			t.Fatalf("NewDaemon/Start: %v", err)
		}
		defer func() { _ = d.Stop(ctx) }()

		waitUntil(t, 2*time.Second, func() bool { return d.State() == DaemonStateReady && d.ActivePID() > 0 })
		pid1 := d.ActivePID()
		_ = d.Call(ctx, "test/crash", nil, nil)
		waitUntil(t, 3*time.Second, func() bool {
			pid := d.ActivePID()
			return pid > 0 && pid != pid1 && d.State() == DaemonStateReady
		})
		if spawns.Load() < 2 {
			t.Fatalf("expected daemon restart, spawns=%d", spawns.Load())
		}
		if err := d.Stop(ctx); err != nil || d.State() != DaemonStateStopped {
			t.Fatalf("Stop = (%v, state=%q)", err, d.State())
		}
	})

	t.Run("circuit_breaker_open_and_recovery", func(t *testing.T) {
		var failSpawn atomic.Bool
		failSpawn.Store(true)
		d, err := NewDaemon(DaemonConfig{
			HealthInterval: 30 * time.Millisecond, HealthTimeout: 500 * time.Millisecond,
			MinBackoff: 15 * time.Millisecond, MaxBackoff: 40 * time.Millisecond,
			BreakerFailureThreshold: 2, BreakerCooldown: 140 * time.Millisecond, ShutdownGrace: 200 * time.Millisecond,
			Spawn: func(sCtx context.Context) (*managedWorker, error) {
				if failSpawn.Load() {
					return nil, errors.New("simulated spawn failure")
				}
				return spawnRegistryHelperWorker(sCtx, t.TempDir())
			},
		})
		if err != nil || d.Start(ctx) != nil {
			t.Fatalf("NewDaemon/Start breaker: %v", err)
		}
		defer func() { _ = d.Stop(ctx) }()

		waitUntil(t, 2*time.Second, func() bool {
			return d.BreakerState() == gobreaker.StateOpen && d.State() == DaemonStateDegradedOpen
		})
		if err := d.Call(ctx, "test/pid", nil, nil); !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("Call while open = %v, want ErrCircuitOpen", err)
		}
		failSpawn.Store(false)
		waitUntil(t, 3*time.Second, func() bool {
			return d.BreakerState() == gobreaker.StateClosed && d.State() == DaemonStateReady && d.ActivePID() > 0
		})
		var pidOut struct {
			PID int `json:"pid"`
		}
		if err := d.Call(ctx, "test/pid", nil, &pidOut); err != nil || pidOut.PID == 0 {
			t.Fatalf("Call after recovery = (%+v, %v)", pidOut, err)
		}
	})
}

func TestGateStagingSanitizationAndOutboundSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)
	tok := testSyntheticGitHubPAT()

	scratch := t.TempDir()
	ref, cleanup, err := StageInputFile(scratch, "../docs/report.pdf", []byte("pdf-bytes"), "application/pdf")
	if err != nil {
		t.Fatalf("StageInputFile: %v", err)
	}
	if fi, err := os.Stat(ref.Path); err != nil || fi.Mode().Perm() != 0o400 {
		t.Fatalf("staged file mode = (%v, %v), want 0400", fi, err)
	}
	if got, err := ref.ReadAllVerified(filepath.Join(scratch, "in"), 1024); err != nil || string(got) != "pdf-bytes" {
		t.Fatalf("ReadAllVerified = (%q, %v)", got, err)
	}
	cleanup()
	if _, err := os.Stat(ref.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file not removed after cleanup: %v", err)
	}

	doc := &pluginapi.DocumentExtractResult{
		Title:    "Spec\u202E Title",
		Markdown: "Body\u200B token=" + tok,
		Sections: []pluginapi.DocumentSection{{Heading: "Sec\U000E0041", Content: "secret=" + tok}},
	}
	if warns := SanitizeDocumentResult(doc); len(warns) == 0 || strings.Contains(doc.Title, "\u202E") || strings.Contains(doc.Markdown, tok) || strings.Contains(doc.Sections[0].Content, tok) {
		t.Fatalf("SanitizeDocumentResult failed: doc=%+v warns=%v", doc, warns)
	}

	papers := []pluginapi.ResearchPaper{{Title: "Paper\u200B", Abstract: "token=" + tok, Authors: []string{"Alice\u202E"}}}
	if warns := SanitizeResearchPapers(papers); len(warns) == 0 || strings.Contains(papers[0].Title, "\u200B") || strings.Contains(papers[0].Abstract, tok) || strings.Contains(papers[0].Authors[0], "\u202E") {
		t.Fatalf("SanitizeResearchPapers failed: papers=%+v warns=%v", papers, warns)
	}

	if err := CheckOutboundCommentSafe("Looks good, tests pass."); err != nil {
		t.Fatalf("CheckOutboundCommentSafe clean: %v", err)
	}
	if err := CheckOutboundCommentSafe("token=" + tok); !errors.Is(err, ErrOutboundSecretBlocked) || strings.Contains(err.Error(), tok) {
		t.Fatalf("CheckOutboundCommentSafe secret = %v, want ErrOutboundSecretBlocked without raw token", err)
	}
}

func TestRegistryEndToEndLifecycleAndDriftFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tok := testSyntheticGitHubPAT()

	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "suite")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest := testSuiteManifest()
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath := filepath.Join(pluginDir, "vrn-plugin-suite")
	copyTestBinary(t, os.Args[0], binPath)

	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 7)
	}
	cipher, _ := security.NewSecretCipher(security.SecretKey{ID: "k1", Key: rawKey})
	box, _ := NewSecretBox(cipher)

	reg, err := NewRegistry(RegistryOptions{
		Discover: DiscoverOptions{PluginsDir: filepath.Join(root, "plugins"), DisableSystemDir: true, DisableUserDir: true},
		PinStore: NewPinStore(filepath.Join(root, "pins.json")), SecretBox: box, ProjectID: "proj-1",
		DefaultPoolMode: PoolModePooled, IdleTTL: 5 * time.Second, ShutdownGrace: 300 * time.Millisecond,
		ExtraArgsForPlugin: func(DiscoveredPlugin) []string {
			return []string{"-test.run=^TestRegistryHelperProcess$", "--", "--vrn-registry-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer func() { _ = reg.Shutdown(ctx) }()

	if st, ok := reg.Get(manifest.ID); !ok || st.State != PluginStatePendingApproval {
		t.Fatalf("initial status = (%+v, %v), want pending_operator_approval", st, ok)
	}
	if err := reg.Enable(manifest.ID); !errors.Is(err, ErrUntrustedPlugin) {
		t.Fatalf("Enable before Trust = %v, want ErrUntrustedPlugin", err)
	}
	if err := reg.UpdateConfig(manifest.ID, map[string]any{"api_token": "plain"}); !errors.Is(err, pluginapi.ErrInvalidConfig) {
		t.Fatalf("UpdateConfig secret in config = %v, want ErrInvalidConfig", err)
	}
	if err := reg.SetSecret("proj-1", manifest.ID, "api_token", "jira-secret-token-value"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	if secList, err := reg.ListSecretStatus(manifest.ID); err != nil || len(secList) != 1 || !secList[0].Configured {
		t.Fatalf("ListSecretStatus = (%+v, %v)", secList, err)
	}
	if err := reg.UpdateConfig(manifest.ID, map[string]any{"mode": "strict"}); err != nil {
		t.Fatalf("UpdateConfig valid: %v", err)
	}

	binSum, _ := ComputeFileSHA256(binPath)
	schemaSum, _ := ComputeToolSchemaSHA256(manifest)
	if err := reg.Trust(manifest.ID, TrustPin{PluginID: manifest.ID, Version: manifest.Version, BinarySHA256: binSum, ToolSchemaSHA256: schemaSum}); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if err := reg.Enable(manifest.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if h, err := reg.TestHealth(ctx, manifest.ID); err != nil || h.Status != pluginapi.HealthStatusOK {
		t.Fatalf("TestHealth = (%+v, %v)", h, err)
	}

	docRes, err := reg.ExtractDocument(ctx, "design.pdf", []byte("hello-doc"), 4096)
	if err != nil || !strings.Contains(docRes.Markdown, "hello-doc") || strings.Contains(docRes.Markdown, tok) || strings.Contains(docRes.Title, "\u202E") {
		t.Fatalf("ExtractDocument = (%+v, %v)", docRes, err)
	}
	if searchRes, err := reg.SearchResearch(ctx, pluginapi.ResearchSearchParams{Query: "ifc"}); err != nil || len(searchRes.Papers) != 1 || strings.Contains(searchRes.Papers[0].Abstract, tok) {
		t.Fatalf("SearchResearch = (%+v, %v)", searchRes, err)
	}
	if fetchRes, err := reg.FetchResearch(ctx, pluginapi.ResearchFetchParams{PaperID: "p1"}); err != nil || strings.Contains(fetchRes.Paper.Abstract, tok) {
		t.Fatalf("FetchResearch = (%+v, %v)", fetchRes, err)
	}
	if _, err := reg.PublishComment(ctx, "VRN-1", "token="+tok, "k1"); !errors.Is(err, ErrOutboundSecretBlocked) {
		t.Fatalf("PublishComment with secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if pubRes, err := reg.PublishComment(ctx, "VRN-1", "clean review body", "k2"); err != nil || pubRes.CommentID != "cmt-ok" {
		t.Fatalf("PublishComment clean = (%+v, %v)", pubRes, err)
	}

	// Tamper binary on disk -> next call fails closed and transitions state to paused_drift.
	f, err := os.OpenFile(binPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open binary to tamper: %v", err)
	}
	_, _ = f.WriteString("\x00tamper")
	_ = f.Close()

	if _, err := reg.TestHealth(ctx, manifest.ID); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("TestHealth after tamper = %v, want ErrPinMismatch", err)
	}
	if st, _ := reg.Get(manifest.ID); st.State != PluginStatePausedDrift || st.Enabled {
		t.Fatalf("status after tamper = %+v, want paused_drift + disabled", st)
	}
	if err := reg.Enable(manifest.ID); !errors.Is(err, ErrPluginDrifted) {
		t.Fatalf("Enable while drifted = %v, want ErrPluginDrifted", err)
	}
	if err := reg.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func spawnRegistryHelperWorker(ctx context.Context, scratchDir string) (*managedWorker, error) {
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: "vernier.suite", BinaryPath: os.Args[0],
		Args:          []string{"-test.run=^TestRegistryHelperProcess$", "--", "--vrn-registry-helper"},
		ScratchDir:    scratchDir,
		ShutdownGrace: 200 * time.Millisecond,
	})
	if err != nil {
		return nil, err
	}
	client := NewProcessClient(proc)
	initRes, err := client.Initialize(ctx, pluginapi.InitializeParams{PluginID: "vernier.suite", TempDir: scratchDir})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &managedWorker{proc: proc, client: client, scratchDir: scratchDir, initResult: initRes}, nil
}

func callTestPID(t *testing.T, ctx context.Context, pool *Pool) int {
	t.Helper()
	var out struct {
		PID int `json:"pid"`
	}
	if err := pool.Call(ctx, "test/pid", nil, &out); err != nil {
		t.Fatalf("test/pid: %v", err)
	}
	return out.PID
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("condition not satisfied within %s", timeout)
}

func copyTestBinary(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open src binary: %v", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create dst binary: %v", err)
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil || clErr != nil {
		t.Fatalf("copy binary: %v / %v", cpErr, clErr)
	}
}

func testSuiteManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vernier.suite",
		Name: "Registry Test Suite Plugin", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{
			pluginapi.CapabilityDocumentExtract, pluginapi.CapabilityResearchSearch, pluginapi.CapabilityCommentPublish,
		},
		Permissions: pluginapi.Permissions{
			FileAccess: []string{pluginapi.FileAccessReadOnlyRef}, Secrets: []string{"api_token"},
		},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "mode", Type: pluginapi.FieldTypeString, Default: "normal"},
				{Name: "api_token", Type: pluginapi.FieldTypeString, Secret: true},
			},
		},
	}
}

// TestRegistryHelperProcess serves as an out-of-process pluginapi.Server when invoked
// with --vrn-registry-helper. During normal `go test` runs it returns immediately.
func TestRegistryHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-registry-helper") {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	tok := testSyntheticGitHubPAT()
	fdSecrets, _ := ReadSecretsFD3()
	srv, err := pluginapi.NewServer(testSuiteManifest())
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle("test/pid", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]int{"pid": os.Getpid()}, nil
	})
	_ = srv.Handle("test/crash", func(_ context.Context, _ json.RawMessage) (any, error) { os.Exit(1); return nil, nil })
	_ = srv.Handle(pluginapi.MethodDocumentExtract, func(_ context.Context, raw json.RawMessage) (any, error) {
		var in pluginapi.DocumentExtractParams
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		data, err := in.File.ReadAllVerified("", in.MaxBytes)
		if err != nil {
			return nil, err
		}
		return pluginapi.DocumentExtractResult{Title: "Extracted\u202E", Markdown: fmt.Sprintf("content=%s token=%s", string(data), tok)}, nil
	})
	_ = srv.Handle(pluginapi.MethodResearchSearch, func(_ context.Context, raw json.RawMessage) (any, error) {
		var in pluginapi.ResearchSearchParams
		_ = json.Unmarshal(raw, &in)
		return pluginapi.ResearchSearchResult{
			Query:  in.Query,
			Papers: []pluginapi.ResearchPaper{{PaperID: "p1", Source: "arxiv", Title: "IFC\u200B Paper", Abstract: "token=" + tok}},
		}, nil
	})
	_ = srv.Handle(pluginapi.MethodResearchFetch, func(_ context.Context, raw json.RawMessage) (any, error) {
		var in pluginapi.ResearchFetchParams
		_ = json.Unmarshal(raw, &in)
		return pluginapi.ResearchFetchResult{
			Paper: pluginapi.ResearchPaper{PaperID: in.PaperID, Source: "arxiv", Title: "IFC\u200B Paper", Abstract: "token=" + tok},
		}, nil
	})
	_ = srv.Handle(pluginapi.MethodCommentPublish, func(_ context.Context, _ json.RawMessage) (any, error) {
		if fdSecrets["api_token"] != "jira-secret-token-value" {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "missing fd:3 api_token")
		}
		return pluginapi.CommentPublishResult{CommentID: "cmt-ok", URL: "https://jira.example/VRN-1"}, nil
	})
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
