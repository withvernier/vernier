package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/pkg/pluginapi"
)

const (
	sensorTestTreeA = "1111111111111111111111111111111111111111"
	sensorTestTreeB = "2222222222222222222222222222222222222222"
	sensorTestBaseA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sensorTestBaseB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func shaHex(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

type fakeSensorInvoker struct {
	mu      sync.Mutex
	digests map[string][2]string
	fn      func(ctx context.Context, pluginID string, params pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error)
}

func newFakeSensorInvoker(fn func(ctx context.Context, pluginID string, params pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error)) *fakeSensorInvoker {
	return &fakeSensorInvoker{digests: make(map[string][2]string), fn: fn}
}

func (f *fakeSensorInvoker) setDigest(pluginID, pluginSHA, configSHA string) {
	f.mu.Lock()
	f.digests[pluginID] = [2]string{pluginSHA, configSHA}
	f.mu.Unlock()
}

func (f *fakeSensorInvoker) ResolveSensor(pluginID string) (string, string, error) {
	f.mu.Lock()
	pair, ok := f.digests[pluginID]
	f.mu.Unlock()
	if !ok {
		return "", "", fmt.Errorf("%w: %s", ErrPluginNotFound, pluginID)
	}
	return pair[0], pair[1], nil
}

func (f *fakeSensorInvoker) InvokeSensor(ctx context.Context, pluginID string, params pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
	return f.fn(ctx, pluginID, params)
}

func TestSensorRunnerMonotonicA0AndEnforcement(t *testing.T) {
	defer goleak.VerifyNone(t)
	snapDir := t.TempDir()

	inv := newFakeSensorInvoker(func(_ context.Context, pluginID string, _ pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
		switch pluginID {
		case "sensor.pass":
			return pluginapi.SensorCheckResult{Passed: true, Summary: "ok"}, nil
		case "sensor.fail":
			return pluginapi.SensorCheckResult{
				Passed: false, Summary: "blocked",
				Diagnostics: []pluginapi.SensorDiagnostic{{Path: "main.go", Line: 1, Severity: pluginapi.SensorSeverityError, RuleID: "r.fail", Message: "violation"}},
			}, nil
		default:
			return pluginapi.SensorCheckResult{}, errors.New("boom")
		}
	})
	for _, id := range []string{"sensor.pass", "sensor.fail", "sensor.err"} {
		inv.setDigest(id, shaHex("bin-"+id), shaHex("cfg-"+id))
	}

	runner, err := NewSensorRunner(inv, SensorRunnerOptions{})
	if err != nil {
		t.Fatalf("NewSensorRunner: %v", err)
	}

	blk, adv := pluginapi.SensorEnforcementBlocking, pluginapi.SensorEnforcementAdvisory
	cases := []struct {
		name            string
		coreA0          bool
		sensors         []SensorSpec
		wantAllBlocking bool
		wantA0Final     bool
	}{
		{"core_true_blocking_pass", true, []SensorSpec{{PluginID: "sensor.pass", Enforcement: blk}}, true, true},
		{"core_true_blocking_fail", true, []SensorSpec{{PluginID: "sensor.pass", Enforcement: blk}, {PluginID: "sensor.fail", Enforcement: blk}}, false, false},
		{"core_false_blocking_pass_never_weakens_a0", false, []SensorSpec{{PluginID: "sensor.pass", Enforcement: blk}}, true, false},
		{"core_false_zero_sensors", false, nil, true, false},
		{"core_true_advisory_fail_and_err_do_not_block", true, []SensorSpec{{PluginID: "sensor.pass", Enforcement: blk}, {PluginID: "sensor.fail", Enforcement: adv}, {PluginID: "sensor.err", Enforcement: adv}}, true, true},
		{"default_empty_enforcement_is_blocking", true, []SensorSpec{{PluginID: "sensor.fail"}}, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := runner.Run(context.Background(), SensorRunRequest{
				CoreA0: tc.coreA0, Mode: pluginapi.SensorModeDiff, TreeSHA: sensorTestTreeA, BaseSHA: sensorTestBaseA,
				SnapshotDir: snapDir, Sensors: tc.sensors,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if rep.AllBlockingSensorsPassed != tc.wantAllBlocking || rep.A0Final != tc.wantA0Final || !isValidSHA256Hex(rep.SensorEvidenceSHA256) {
				t.Fatalf("got (allBlocking=%v, a0Final=%v, sha=%q), want (%v, %v)", rep.AllBlockingSensorsPassed, rep.A0Final, rep.SensorEvidenceSHA256, tc.wantAllBlocking, tc.wantA0Final)
			}
		})
	}
}

func TestSensorRunnerFailClosedOnErrorTimeoutInvalidAndPanic(t *testing.T) {
	defer goleak.VerifyNone(t)
	snapDir := t.TempDir()
	cache := NewMemorySensorCache(32)

	inv := newFakeSensorInvoker(func(ctx context.Context, pluginID string, _ pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
		switch pluginID {
		case "s.timeout":
			<-ctx.Done()
			return pluginapi.SensorCheckResult{}, ctx.Err()
		case "s.over500":
			diags := make([]pluginapi.SensorDiagnostic, pluginapi.MaxSensorDiagnostics+1)
			for i := range diags {
				diags[i] = pluginapi.SensorDiagnostic{Path: "a.go", Line: i + 1, Severity: pluginapi.SensorSeverityWarning, RuleID: "r1", Message: "m"}
			}
			return pluginapi.SensorCheckResult{Passed: false, Diagnostics: diags}, nil
		case "s.traversal":
			return pluginapi.SensorCheckResult{Passed: false, Diagnostics: []pluginapi.SensorDiagnostic{{Path: "../../etc/passwd", Severity: pluginapi.SensorSeverityError, RuleID: "r1", Message: "m"}}}, nil
		case "s.contradict":
			return pluginapi.SensorCheckResult{Passed: true, Diagnostics: []pluginapi.SensorDiagnostic{{Path: "ok.go", Severity: pluginapi.SensorSeverityError, RuleID: "r1", Message: "m"}}}, nil
		case "s.panic":
			panic("unexpected sensor panic")
		default:
			return pluginapi.SensorCheckResult{}, errors.New("transport failed")
		}
	})
	for _, id := range []string{"s.timeout", "s.over500", "s.traversal", "s.contradict", "s.panic", "s.err"} {
		inv.setDigest(id, shaHex("bin-"+id), shaHex("cfg-"+id))
	}

	runner, err := NewSensorRunner(inv, SensorRunnerOptions{Cache: cache, DefaultTimeout: 80 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewSensorRunner: %v", err)
	}

	for _, id := range []string{"s.timeout", "s.over500", "s.traversal", "s.contradict", "s.panic", "s.err", "s.missing"} {
		rep, err := runner.Run(context.Background(), SensorRunRequest{
			CoreA0: true, Mode: pluginapi.SensorModeFull, TreeSHA: sensorTestTreeA, SnapshotDir: snapDir,
			Sensors: []SensorSpec{{PluginID: id, Enforcement: pluginapi.SensorEnforcementBlocking, Timeout: 60 * time.Millisecond}},
		})
		if err != nil || rep.A0Final || rep.AllBlockingSensorsPassed || len(rep.Outcomes) != 1 {
			t.Fatalf("%s did not fail closed: (%+v, %v)", id, rep, err)
		}
		out := rep.Outcomes[0]
		if out.Status != pluginapi.SensorStatusError || out.Passed || out.Error == "" || (id == "s.timeout" && !out.TimedOut) {
			t.Fatalf("%s outcome = %+v", id, out)
		}
	}
	if cache.Len() != 0 {
		t.Fatalf("failed/invalid sensor results must never be cached, got cache.Len()=%d", cache.Len())
	}

	rep, err := runner.Run(context.Background(), SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeFull, TreeSHA: sensorTestTreeA, SnapshotDir: snapDir,
		Sensors: []SensorSpec{{PluginID: "s.err", PluginSHA256: shaHex("wrong-pin")}},
	})
	if err != nil || rep.A0Final || !strings.Contains(rep.Outcomes[0].Error, ErrSensorPinMismatch.Error()) {
		t.Fatalf("pin mismatch = (%+v, %v)", rep, err)
	}

	if badRep, err := runner.Run(context.Background(), SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeFull, TreeSHA: sensorTestTreeA, SnapshotDir: snapDir,
		Sensors: []SensorSpec{{PluginID: "s.err"}, {PluginID: "s.err"}},
	}); !errors.Is(err, ErrInvalidSensorRequest) || badRep.A0Final {
		t.Fatalf("duplicate sensor = (%+v, %v), want ErrInvalidSensorRequest", badRep, err)
	}
}

func TestSensorCacheKey5TupleAndConcurrentRace(t *testing.T) {
	defer goleak.VerifyNone(t)
	snapDir := t.TempDir()
	cache := NewMemorySensorCache(8)

	var invocations atomic.Int32
	inv := newFakeSensorInvoker(func(_ context.Context, _ string, p pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
		invocations.Add(1)
		return pluginapi.SensorCheckResult{
			Passed: true, Summary: fmt.Sprintf("checked %s:%s", p.Mode, p.TreeSHA[:8]),
			Diagnostics: []pluginapi.SensorDiagnostic{{Path: "pkg/a.go", Line: 3, Severity: pluginapi.SensorSeverityInfo, RuleID: "info.1", Message: "ok"}},
		}, nil
	})
	binV1, binV2, cfgV1, cfgV2 := shaHex("bin-v1"), shaHex("bin-v2"), shaHex("cfg-v1"), shaHex("cfg-v2")
	inv.setDigest("sensor.cache", binV1, cfgV1)

	runner, err := NewSensorRunner(inv, SensorRunnerOptions{Cache: cache, MaxConcurrency: 4})
	if err != nil {
		t.Fatalf("NewSensorRunner: %v", err)
	}

	run := func(mode pluginapi.SensorMode, tree, base string) SensorReport {
		t.Helper()
		rep, err := runner.Run(context.Background(), SensorRunRequest{
			CoreA0: true, Mode: mode, TreeSHA: tree, BaseSHA: base, SnapshotDir: snapDir,
			Sensors: []SensorSpec{{PluginID: "sensor.cache"}},
		})
		if err != nil || !rep.A0Final {
			t.Fatalf("Run(%s,%s,%s) = (%+v, %v)", mode, tree, base, rep, err)
		}
		return rep
	}

	first := run(pluginapi.SensorModeDiff, sensorTestTreeA, sensorTestBaseA)
	second := run(pluginapi.SensorModeDiff, sensorTestTreeA, sensorTestBaseA)
	if first.Outcomes[0].Cached || !second.Outcomes[0].Cached || invocations.Load() != 1 || first.SensorEvidenceSHA256 != second.SensorEvidenceSHA256 {
		t.Fatalf("cache hit failed: cached=(%v,%v) calls=%d sha=(%s,%s)", first.Outcomes[0].Cached, second.Outcomes[0].Cached, invocations.Load(), first.SensorEvidenceSHA256, second.SensorEvidenceSHA256)
	}

	// Mutating any of (mode, tree_sha, base_sha, plugin_sha256, config_sha256) must miss cache.
	_ = run(pluginapi.SensorModeFull, sensorTestTreeA, sensorTestBaseA)
	_ = run(pluginapi.SensorModeDiff, sensorTestTreeB, sensorTestBaseA)
	_ = run(pluginapi.SensorModeDiff, sensorTestTreeA, sensorTestBaseB)
	inv.setDigest("sensor.cache", binV2, cfgV1)
	_ = run(pluginapi.SensorModeDiff, sensorTestTreeA, sensorTestBaseA)
	inv.setDigest("sensor.cache", binV2, cfgV2)
	_ = run(pluginapi.SensorModeDiff, sensorTestTreeA, sensorTestBaseA)
	if invocations.Load() != 6 {
		t.Fatalf("expected 6 total invocations across 5 key-dimension mutations, got %d", invocations.Load())
	}

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tree := sensorTestTreeA
			if idx%2 == 1 {
				tree = sensorTestTreeB
			}
			rep := run(pluginapi.SensorModeDiff, tree, sensorTestBaseA)
			if len(rep.Outcomes) == 1 && len(rep.Outcomes[0].Diagnostics) > 0 {
				rep.Outcomes[0].Diagnostics[0].Message = "mutated-by-caller"
			}
		}(i)
	}
	wg.Wait()
}

func TestSensorCanonicalEvidenceSHA256AndEgressSanitization(t *testing.T) {
	defer goleak.VerifyNone(t)
	tok := testSyntheticGitHubPAT()

	var flipOrder atomic.Bool
	inv := newFakeSensorInvoker(func(_ context.Context, pluginID string, _ pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
		d1 := pluginapi.SensorDiagnostic{Path: "b.go", Line: 20, Severity: pluginapi.SensorSeverityWarning, RuleID: "r.b", Message: "warn\u202E token=" + tok, Snippet: "secret=" + tok}
		d2 := pluginapi.SensorDiagnostic{Path: "a.go", Line: 5, Severity: pluginapi.SensorSeverityInfo, RuleID: "r.a", Message: "info\u200B ok"}
		diags := []pluginapi.SensorDiagnostic{d1, d2}
		if flipOrder.Load() {
			diags = []pluginapi.SensorDiagnostic{d2, d1}
		}
		return pluginapi.SensorCheckResult{Passed: true, Summary: pluginID + " summary\u202E token=" + tok, Diagnostics: diags, DurationMS: 42}, nil
	})
	inv.setDigest("sensor.alpha", shaHex("bin-a"), shaHex("cfg-a"))
	inv.setDigest("sensor.beta", shaHex("bin-b"), shaHex("cfg-b"))

	runner, err := NewSensorRunner(inv, SensorRunnerOptions{})
	if err != nil {
		t.Fatalf("NewSensorRunner: %v", err)
	}

	rep1, err := runner.Run(context.Background(), SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeDiff, TreeSHA: sensorTestTreeA, BaseSHA: sensorTestBaseA, SnapshotDir: t.TempDir(),
		Sensors: []SensorSpec{{PluginID: "sensor.alpha"}, {PluginID: "sensor.beta"}},
	})
	if err != nil {
		t.Fatalf("Run 1: %v", err)
	}

	flipOrder.Store(true)
	rep2, err := runner.Run(context.Background(), SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeDiff, TreeSHA: sensorTestTreeA, BaseSHA: sensorTestBaseA, SnapshotDir: t.TempDir(),
		Sensors: []SensorSpec{{PluginID: "sensor.beta"}, {PluginID: "sensor.alpha"}},
	})
	if err != nil || rep1.SensorEvidenceSHA256 != rep2.SensorEvidenceSHA256 {
		t.Fatalf("evidence hash not order/snapshot independent: (%s, %s, %v)", rep1.SensorEvidenceSHA256, rep2.SensorEvidenceSHA256, err)
	}
	if recomputed, err := ComputeSensorEvidenceSHA256(rep1); err != nil || recomputed != rep1.SensorEvidenceSHA256 {
		t.Fatalf("ComputeSensorEvidenceSHA256 = (%s, %v), want %s", recomputed, err, rep1.SensorEvidenceSHA256)
	}

	out := rep1.Outcomes[0]
	if strings.Contains(out.Summary, tok) || strings.Contains(out.Summary, "\u202E") || len(out.Warnings) == 0 {
		t.Fatalf("summary egress sanitization failed: %+v", out)
	}
	for _, d := range out.Diagnostics {
		if strings.Contains(d.Message, tok) || strings.Contains(d.Snippet, tok) || strings.Contains(d.Message, "\u202E") || strings.Contains(d.Message, "\u200B") {
			t.Fatalf("diagnostic egress sanitization failed: %+v", d)
		}
	}

	repCoreFalse, err := runner.Run(context.Background(), SensorRunRequest{
		CoreA0: false, Mode: pluginapi.SensorModeDiff, TreeSHA: sensorTestTreeA, BaseSHA: sensorTestBaseA, SnapshotDir: t.TempDir(),
		Sensors: []SensorSpec{{PluginID: "sensor.alpha"}, {PluginID: "sensor.beta"}},
	})
	if err != nil || repCoreFalse.A0Final || repCoreFalse.SensorEvidenceSHA256 == rep1.SensorEvidenceSHA256 {
		t.Fatalf("expected different evidence hash when CoreA0=false: %+v", repCoreFalse)
	}

	hNil, _ := ComputeSensorConfigSHA256(nil)
	hEmpty, _ := ComputeSensorConfigSHA256(map[string]any{})
	hA, _ := ComputeSensorConfigSHA256(map[string]any{"b": 2, "a": 1})
	hB, _ := ComputeSensorConfigSHA256(map[string]any{"a": 1, "b": 2})
	if hNil != hEmpty || hA != hB || hNil == hA {
		t.Fatalf("ComputeSensorConfigSHA256 mismatch: nil=%s empty=%s a=%s b=%s", hNil, hEmpty, hA, hB)
	}
}

func TestRegistryEndToEndSensorOutOfProcessTimeoutAndDrift(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "sensor")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest := testSensorManifest()
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath := filepath.Join(pluginDir, "vrn-plugin-sensor")
	copyTestBinary(t, os.Args[0], binPath)

	reg, err := NewRegistry(RegistryOptions{
		Discover: DiscoverOptions{PluginsDir: filepath.Join(root, "plugins"), DisableSystemDir: true, DisableUserDir: true},
		PinStore: NewPinStore(filepath.Join(root, "pins.json")), ShutdownGrace: 250 * time.Millisecond, DefaultPoolMode: PoolModeOneshot,
		ExtraArgsForPlugin: func(DiscoveredPlugin) []string {
			return []string{"-test.run=^TestSensorHelperProcess$", "--", "--vrn-sensor-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer func() { _ = reg.Shutdown(ctx) }()

	binSum, _ := ComputeFileSHA256(binPath)
	schemaSum, _ := ComputeToolSchemaSHA256(manifest)
	if err := reg.Trust(manifest.ID, TrustPin{PluginID: manifest.ID, Version: manifest.Version, BinarySHA256: binSum, ToolSchemaSHA256: schemaSum}); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if err := reg.Enable(manifest.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	snapDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(snapDir, "target.txt"), []byte("clean-code\n"), 0o644); err != nil {
		t.Fatalf("write snapshot file: %v", err)
	}

	cache := NewMemorySensorCache(16)
	specs := reg.EnabledSensorSpecs(pluginapi.SensorEnforcementBlocking)
	if len(specs) != 1 || specs[0].PluginID != manifest.ID {
		t.Fatalf("EnabledSensorSpecs = %+v", specs)
	}

	// 1) Clean pass reading snapshot_dir inside OS sandbox + cache hit on second run.
	req := SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeDiff, TreeSHA: sensorTestTreeA, BaseSHA: sensorTestBaseA,
		SnapshotDir: snapDir, ChangedFiles: []string{"target.txt"}, Sensors: specs,
	}
	rep1, err := reg.RunSensors(ctx, req, SensorRunnerOptions{Cache: cache})
	if err != nil || !rep1.A0Final || rep1.Outcomes[0].Cached {
		t.Fatalf("RunSensors pass 1 = (%+v, %v)", rep1, err)
	}
	rep2, err := reg.RunSensors(ctx, req, SensorRunnerOptions{Cache: cache})
	if err != nil || !rep2.A0Final || !rep2.Outcomes[0].Cached || rep1.SensorEvidenceSHA256 != rep2.SensorEvidenceSHA256 {
		t.Fatalf("RunSensors cached pass 2 = (%+v, %v)", rep2, err)
	}

	// 2) UpdateConfig changes config_sha256 -> cache miss -> sensor blocks on forbidden token.
	if err := reg.UpdateConfig(manifest.ID, map[string]any{"forbid": "clean-code"}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	repFail, err := reg.RunSensors(ctx, req, SensorRunnerOptions{Cache: cache})
	if err != nil || repFail.A0Final || repFail.AllBlockingSensorsPassed || repFail.Outcomes[0].Cached || len(repFail.Outcomes[0].Diagnostics) != 1 {
		t.Fatalf("RunSensors blocking fail = (%+v, %v)", repFail, err)
	}

	// 3) Out-of-process timeout -> fail closed + clean process group termination.
	if err := reg.UpdateConfig(manifest.ID, map[string]any{"behavior": "hang"}); err != nil {
		t.Fatalf("UpdateConfig hang: %v", err)
	}
	repTimeout, err := reg.RunSensors(ctx, SensorRunRequest{
		CoreA0: true, Mode: pluginapi.SensorModeFull, TreeSHA: sensorTestTreeB, SnapshotDir: snapDir,
		Sensors: []SensorSpec{{PluginID: manifest.ID, Enforcement: pluginapi.SensorEnforcementBlocking, Timeout: 250 * time.Millisecond}},
	}, SensorRunnerOptions{Cache: cache})
	if err != nil || repTimeout.A0Final || !repTimeout.Outcomes[0].TimedOut || repTimeout.Outcomes[0].Status != pluginapi.SensorStatusError {
		t.Fatalf("RunSensors timeout = (%+v, %v)", repTimeout, err)
	}

	// 4) Binary tamper on disk -> ResolveSensor catches drift BEFORE cache lookup.
	if err := reg.UpdateConfig(manifest.ID, map[string]any{"behavior": "normal", "forbid": "FORBIDDEN"}); err != nil {
		t.Fatalf("UpdateConfig normal: %v", err)
	}
	f, err := os.OpenFile(binPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open binary to tamper: %v", err)
	}
	_, _ = f.WriteString("\x00tamper")
	_ = f.Close()

	repDrift, err := reg.RunSensors(ctx, req, SensorRunnerOptions{Cache: cache})
	if err != nil || repDrift.A0Final || repDrift.Outcomes[0].Status != pluginapi.SensorStatusError || repDrift.Outcomes[0].Cached {
		t.Fatalf("RunSensors after tamper = (%+v, %v)", repDrift, err)
	}
	if st, _ := reg.Get(manifest.ID); st.State != PluginStatePausedDrift || st.Enabled {
		t.Fatalf("status after tamper = %+v, want paused_drift + disabled", st)
	}
}

func testSensorManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vernier.sensor.demo",
		Name: "Demo A0 Sensor", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{pluginapi.CapabilitySensorV1},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "forbid", Type: pluginapi.FieldTypeString, Default: "FORBIDDEN"},
				{Name: "behavior", Type: pluginapi.FieldTypeString, Default: "normal", Enum: []string{"normal", "hang"}},
			},
		},
	}
}

// TestSensorHelperProcess serves as an out-of-process sensor.v1 plugin when invoked
// with --vrn-sensor-helper. During normal `go test` runs it returns immediately.
func TestSensorHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-sensor-helper") {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	var forbid, behavior string
	srv, err := pluginapi.NewServer(testSensorManifest(), pluginapi.ServerOptions{
		OnInitialize: func(_ context.Context, init pluginapi.InitContext) error {
			forbid, _ = init.Config["forbid"].(string)
			behavior, _ = init.Config["behavior"].(string)
			return nil
		},
	})
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle(pluginapi.MethodSensorCheck, func(ctx context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseSensorCheckParams(raw)
		if err != nil {
			return nil, err
		}
		if behavior == "hang" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		content, err := os.ReadFile(filepath.Join(params.SnapshotDir, "target.txt"))
		if err != nil {
			return nil, err
		}
		if forbid != "" && strings.Contains(string(content), forbid) {
			return pluginapi.SensorCheckResult{
				Passed: false, Summary: "forbidden pattern detected",
				Diagnostics: []pluginapi.SensorDiagnostic{{Path: "target.txt", Line: 1, Severity: pluginapi.SensorSeverityError, RuleID: "demo.forbid", Message: "matched forbidden pattern"}},
			}, nil
		}
		return pluginapi.SensorCheckResult{Passed: true, Summary: "snapshot clean"}, nil
	})
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
