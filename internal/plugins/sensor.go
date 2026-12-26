package plugins

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"vernier/pkg/pluginapi"
)

const (
	defaultSensorTimeout        = 30 * time.Second
	defaultSensorMaxConcurrency = 4
	maxSensorConcurrency        = 16
	defaultSensorCacheSize      = 256
	sensorEvidenceSchemaVersion = "sensor.evidence.v1"
)

var (
	ErrInvalidSensorRequest  = errors.New("plugins: invalid sensor run request")
	ErrInvalidSensorCacheKey = errors.New("plugins: invalid sensor cache key")
	ErrSensorPinMismatch     = errors.New("plugins: sensor binary sha256 mismatch")
)

// SensorCacheKey identifies a cached sensor.v1 result across (mode, tree_sha, base_sha, plugin_sha256, config_sha256).
type SensorCacheKey struct {
	Mode         pluginapi.SensorMode `json:"mode"`
	TreeSHA      string               `json:"tree_sha"`
	BaseSHA      string               `json:"base_sha"`
	PluginSHA256 string               `json:"plugin_sha256"`
	ConfigSHA256 string               `json:"config_sha256"`
}

// Validate checks structural invariants of all 5 cache key dimensions.
func (k SensorCacheKey) Validate() error {
	p := pluginapi.SensorCheckParams{Mode: k.Mode, TreeSHA: k.TreeSHA, BaseSHA: k.BaseSHA, SnapshotDir: "/"}
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSensorCacheKey, err)
	}
	if !isValidSHA256Hex(k.PluginSHA256) || !isValidSHA256Hex(k.ConfigSHA256) {
		return fmt.Errorf("%w: invalid plugin_sha256 or config_sha256", ErrInvalidSensorCacheKey)
	}
	return nil
}

// String returns the canonical injective representation of the 5-tuple cache key.
func (k SensorCacheKey) String() string {
	return fmt.Sprintf("v1|mode=%s|tree=%s|base=%s|plugin=%s|config=%s",
		k.Mode, k.TreeSHA, k.BaseSHA, strings.ToLower(k.PluginSHA256), strings.ToLower(k.ConfigSHA256))
}

// Digest returns the lowercase hex SHA-256 of the canonical 5-tuple cache key.
func (k SensorCacheKey) Digest() string {
	sum := sha256.Sum256([]byte(k.String()))
	return hex.EncodeToString(sum[:])
}

// SensorCache persists deterministic sensor.v1 results keyed by SensorCacheKey.
type SensorCache interface {
	Get(ctx context.Context, key SensorCacheKey) (pluginapi.SensorCheckResult, bool, error)
	Put(ctx context.Context, key SensorCacheKey, result pluginapi.SensorCheckResult) error
}

// MemorySensorCache is a bounded, concurrency-safe in-memory SensorCache.
type MemorySensorCache struct {
	mu         sync.RWMutex
	maxEntries int
	order      []string
	entries    map[string]pluginapi.SensorCheckResult
}

// NewMemorySensorCache creates a bounded in-memory SensorCache.
func NewMemorySensorCache(maxEntries int) *MemorySensorCache {
	maxEntries = cmp.Or(max(maxEntries, 0), defaultSensorCacheSize)
	return &MemorySensorCache{maxEntries: maxEntries, entries: make(map[string]pluginapi.SensorCheckResult, min(maxEntries, 64))}
}

// Get returns a defensive copy of a cached SensorCheckResult if present.
func (c *MemorySensorCache) Get(_ context.Context, key SensorCacheKey) (pluginapi.SensorCheckResult, bool, error) {
	if err := key.Validate(); err != nil {
		return pluginapi.SensorCheckResult{}, false, err
	}
	c.mu.RLock()
	res, ok := c.entries[key.Digest()]
	c.mu.RUnlock()
	if !ok {
		return pluginapi.SensorCheckResult{}, false, nil
	}
	res.Diagnostics = slices.Clone(res.Diagnostics)
	return res, true, nil
}

// Put stores a defensive copy of a validated SensorCheckResult under key.
func (c *MemorySensorCache) Put(_ context.Context, key SensorCacheKey, result pluginapi.SensorCheckResult) error {
	if err := cmp.Or(key.Validate(), result.Validate()); err != nil {
		return err
	}
	digest := key.Digest()
	result.Diagnostics = slices.Clone(result.Diagnostics)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[digest]; !exists {
		if len(c.order) >= c.maxEntries {
			delete(c.entries, c.order[0])
			c.order = c.order[1:]
		}
		c.order = append(c.order, digest)
	}
	c.entries[digest] = result
	return nil
}

// Len returns the number of entries currently stored in the cache.
func (c *MemorySensorCache) Len() int { c.mu.RLock(); defer c.mu.RUnlock(); return len(c.entries) }

// SensorInvoker resolves sensor digests and executes sensor/check against a plugin.
type SensorInvoker interface {
	ResolveSensor(pluginID string) (pluginSHA256, configSHA256 string, err error)
	InvokeSensor(ctx context.Context, pluginID string, params pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error)
}

// SensorSpec identifies one sensor plugin and its enforcement policy for a run.
type SensorSpec struct {
	PluginID     string                      `json:"plugin_id"`
	Enforcement  pluginapi.SensorEnforcement `json:"enforcement,omitempty"`
	Timeout      time.Duration               `json:"timeout,omitempty"`
	PluginSHA256 string                      `json:"plugin_sha256,omitempty"`
	ConfigSHA256 string                      `json:"config_sha256,omitempty"`
}

// SensorRunRequest configures one monotonic A0 sensor verification pass.
type SensorRunRequest struct {
	CoreA0                        bool
	Mode                          pluginapi.SensorMode
	TreeSHA, BaseSHA, SnapshotDir string
	ChangedFiles                  []string
	Sensors                       []SensorSpec
}

// SensorOutcome captures the verified result (or fail-closed error) of one sensor.
type SensorOutcome struct {
	PluginID     string                       `json:"plugin_id"`
	PluginSHA256 string                       `json:"plugin_sha256,omitempty"`
	ConfigSHA256 string                       `json:"config_sha256,omitempty"`
	CacheKey     string                       `json:"cache_key,omitempty"`
	Enforcement  pluginapi.SensorEnforcement  `json:"enforcement"`
	Status       pluginapi.SensorStatus       `json:"status"`
	Passed       bool                         `json:"passed"`
	Cached       bool                         `json:"cached,omitempty"`
	TimedOut     bool                         `json:"timed_out,omitempty"`
	Summary      string                       `json:"summary,omitempty"`
	Diagnostics  []pluginapi.SensorDiagnostic `json:"diagnostics,omitempty"`
	Truncated    bool                         `json:"truncated,omitempty"`
	TotalCount   int                          `json:"total_count,omitempty"`
	DurationMS   int64                        `json:"duration_ms,omitempty"`
	Error        string                       `json:"error,omitempty"`
	Warnings     []string                     `json:"warnings,omitempty"`
}

// SensorReport is the aggregated, monotonically-evaluated A0 sensor report.
type SensorReport struct {
	Mode                     pluginapi.SensorMode `json:"mode"`
	TreeSHA                  string               `json:"tree_sha"`
	BaseSHA                  string               `json:"base_sha,omitempty"`
	CoreA0                   bool                 `json:"core_a0"`
	AllBlockingSensorsPassed bool                 `json:"all_blocking_sensors_passed"`
	A0Final                  bool                 `json:"a0_final"`
	Outcomes                 []SensorOutcome      `json:"outcomes,omitempty"`
	SensorEvidenceSHA256     string               `json:"sensor_evidence_sha256"`
}

// SensorRunnerOptions configures caching, timeout, and concurrency for SensorRunner.
type SensorRunnerOptions struct {
	Cache          SensorCache
	DefaultTimeout time.Duration
	MaxConcurrency int64
}

// SensorRunner executes sensor.v1 plugins with monotonic A0 strengthening, fail-closed semantics,
// 5-tuple caching, and canonical SensorEvidenceSHA256 calculation.
type SensorRunner struct {
	invoker        SensorInvoker
	cache          SensorCache
	defaultTimeout time.Duration
	sem            *semaphore.Weighted
}

// NewSensorRunner constructs a SensorRunner backed by invoker.
func NewSensorRunner(invoker SensorInvoker, opts SensorRunnerOptions) (*SensorRunner, error) {
	if invoker == nil {
		return nil, fmt.Errorf("%w: invoker is required", ErrInvalidSensorRequest)
	}
	timeout := cmp.Or(max(opts.DefaultTimeout, 0), defaultSensorTimeout)
	maxConc := min(cmp.Or(max(opts.MaxConcurrency, 0), int64(defaultSensorMaxConcurrency)), maxSensorConcurrency)
	return &SensorRunner{invoker: invoker, cache: opts.Cache, defaultTimeout: timeout, sem: semaphore.NewWeighted(maxConc)}, nil
}

// Run evaluates all requested sensors and computes A0_final = CoreA0 && AllBlockingSensorsPassed
// together with the canonical SensorEvidenceSHA256.
func (r *SensorRunner) Run(ctx context.Context, req SensorRunRequest) (SensorReport, error) {
	ctx = cmp.Or(ctx, context.Background())
	params, specs, err := normalizeRunRequest(req)
	if err != nil {
		return SensorReport{CoreA0: req.CoreA0, A0Final: false}, err
	}
	outcomes := make([]SensorOutcome, len(specs))
	var wg sync.WaitGroup
	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, sp SensorSpec) { defer wg.Done(); outcomes[idx] = r.runOneSensor(ctx, sp, params) }(i, spec)
	}
	wg.Wait()
	slices.SortFunc(outcomes, func(a, b SensorOutcome) int {
		return cmp.Or(cmp.Compare(a.PluginID, b.PluginID), cmp.Compare(a.PluginSHA256, b.PluginSHA256))
	})
	allBlockingPassed := !slices.ContainsFunc(outcomes, func(out SensorOutcome) bool {
		return out.Enforcement == pluginapi.SensorEnforcementBlocking && (!out.Passed || out.Status != pluginapi.SensorStatusPass)
	})
	report := SensorReport{
		Mode: params.Mode, TreeSHA: params.TreeSHA, BaseSHA: params.BaseSHA,
		CoreA0: req.CoreA0, AllBlockingSensorsPassed: allBlockingPassed,
		A0Final: req.CoreA0 && allBlockingPassed, Outcomes: outcomes,
	}
	digest, err := ComputeSensorEvidenceSHA256(report)
	if err != nil {
		report.A0Final = false
		return report, err
	}
	report.SensorEvidenceSHA256 = digest
	return report, nil
}

func (r *SensorRunner) runOneSensor(ctx context.Context, spec SensorSpec, params pluginapi.SensorCheckParams) SensorOutcome {
	start := time.Now()
	out := SensorOutcome{PluginID: spec.PluginID, Enforcement: spec.Enforcement, Status: pluginapi.SensorStatusError}
	pluginSHA, configSHA, err := resolveSensorDigests(r.invoker, spec)
	if err != nil {
		out.DurationMS, out.Error = time.Since(start).Milliseconds(), sanitizeSensorErr(err)
		return out
	}
	cacheKey := SensorCacheKey{Mode: params.Mode, TreeSHA: params.TreeSHA, BaseSHA: params.BaseSHA, PluginSHA256: pluginSHA, ConfigSHA256: configSHA}
	if err := cacheKey.Validate(); err != nil {
		out.DurationMS, out.Error = time.Since(start).Milliseconds(), sanitizeSensorErr(err)
		return out
	}
	out.PluginSHA256, out.ConfigSHA256, out.CacheKey = pluginSHA, configSHA, cacheKey.Digest()
	if r.cache != nil {
		if res, hit, getErr := r.cache.Get(ctx, cacheKey); getErr == nil && hit && res.Validate() == nil {
			finalizeSensorOutcome(&out, res, true, start)
			return out
		}
	}
	r.invokeLive(ctx, spec, params, cacheKey, &out, start)
	return out
}

func (r *SensorRunner) invokeLive(ctx context.Context, spec SensorSpec, params pluginapi.SensorCheckParams, key SensorCacheKey, out *SensorOutcome, start time.Time) {
	if err := r.sem.Acquire(ctx, 1); err != nil {
		out.DurationMS, out.TimedOut, out.Error = time.Since(start).Milliseconds(), errors.Is(err, context.DeadlineExceeded), sanitizeSensorErr(err)
		return
	}
	defer r.sem.Release(1)

	callCtx, cancel := context.WithTimeout(ctx, cmp.Or(max(spec.Timeout, 0), r.defaultTimeout))
	defer cancel()

	res, err := invokeSensorSafe(callCtx, r.invoker, spec.PluginID, params)
	if err != nil {
		out.DurationMS = time.Since(start).Milliseconds()
		out.TimedOut = errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded)
		out.Error = sanitizeSensorErr(err)
		return
	}
	if err := res.Validate(); err != nil {
		out.DurationMS, out.Error = time.Since(start).Milliseconds(), sanitizeSensorErr(err)
		return
	}
	finalizeSensorOutcome(out, res, false, start)
	if r.cache != nil {
		_ = r.cache.Put(ctx, key, pluginapi.SensorCheckResult{
			Passed: out.Passed, Summary: out.Summary, Diagnostics: out.Diagnostics,
			Truncated: out.Truncated, TotalCount: out.TotalCount, DurationMS: out.DurationMS,
		})
	}
}

func finalizeSensorOutcome(out *SensorOutcome, res pluginapi.SensorCheckResult, cached bool, start time.Time) {
	warns := SanitizeSensorResult(&res)
	SortSensorDiagnostics(res.Diagnostics)
	out.Passed, out.Cached, out.DurationMS = res.Passed, cached, time.Since(start).Milliseconds()
	out.Status = pluginapi.SensorStatusFail
	if res.Passed {
		out.Status = pluginapi.SensorStatusPass
	}
	out.Summary, out.Diagnostics, out.Truncated, out.TotalCount, out.Warnings = res.Summary, res.Diagnostics, res.Truncated, res.TotalCount, warns
}

func invokeSensorSafe(ctx context.Context, invoker SensorInvoker, pluginID string, params pluginapi.SensorCheckParams) (res pluginapi.SensorCheckResult, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			res, err = pluginapi.SensorCheckResult{}, fmt.Errorf("sensor %q panicked: %v", pluginID, rec)
		}
	}()
	return invoker.InvokeSensor(ctx, pluginID, params)
}

func resolveSensorDigests(invoker SensorInvoker, spec SensorSpec) (string, string, error) {
	pluginSHA, configSHA, err := invoker.ResolveSensor(spec.PluginID)
	if err != nil {
		return "", "", err
	}
	pluginSHA, configSHA = strings.ToLower(strings.TrimSpace(pluginSHA)), strings.ToLower(strings.TrimSpace(configSHA))
	if spec.PluginSHA256 != "" && subtle.ConstantTimeCompare([]byte(pluginSHA), []byte(strings.ToLower(strings.TrimSpace(spec.PluginSHA256)))) != 1 {
		return "", "", fmt.Errorf("%w: %s pin mismatch", ErrSensorPinMismatch, spec.PluginID)
	}
	if spec.ConfigSHA256 != "" && subtle.ConstantTimeCompare([]byte(configSHA), []byte(strings.ToLower(strings.TrimSpace(spec.ConfigSHA256)))) != 1 {
		return "", "", fmt.Errorf("%w: %s config digest mismatch", ErrSensorPinMismatch, spec.PluginID)
	}
	return pluginSHA, configSHA, nil
}

func normalizeRunRequest(req SensorRunRequest) (pluginapi.SensorCheckParams, []SensorSpec, error) {
	params := pluginapi.SensorCheckParams{
		Mode: req.Mode, TreeSHA: strings.ToLower(strings.TrimSpace(req.TreeSHA)),
		BaseSHA: strings.ToLower(strings.TrimSpace(req.BaseSHA)), SnapshotDir: req.SnapshotDir,
		ChangedFiles: slices.Clone(req.ChangedFiles),
	}
	if err := params.Validate(); err != nil {
		return pluginapi.SensorCheckParams{}, nil, fmt.Errorf("%w: %w", ErrInvalidSensorRequest, err)
	}
	seen := make(map[string]struct{}, len(req.Sensors))
	specs := make([]SensorSpec, 0, len(req.Sensors))
	for _, sp := range req.Sensors {
		sp.PluginID = strings.TrimSpace(sp.PluginID)
		if _, dup := seen[sp.PluginID]; sp.PluginID == "" || dup {
			return pluginapi.SensorCheckParams{}, nil, fmt.Errorf("%w: empty or duplicate sensor plugin_id %q", ErrInvalidSensorRequest, sp.PluginID)
		}
		seen[sp.PluginID] = struct{}{}
		sp.Enforcement = cmp.Or(sp.Enforcement, pluginapi.SensorEnforcementBlocking)
		if err := pluginapi.ValidateSensorEnforcement(sp.Enforcement); err != nil {
			return pluginapi.SensorCheckParams{}, nil, fmt.Errorf("%w: %w", ErrInvalidSensorRequest, err)
		}
		specs = append(specs, sp)
	}
	return params, specs, nil
}

// ComputeSensorConfigSHA256 returns the canonical SHA-256 digest of a sensor plugin's config.
func ComputeSensorConfigSHA256(cfg map[string]any) (string, error) {
	raw := []byte("{}")
	if len(cfg) > 0 {
		var err error
		if raw, err = json.Marshal(cfg); err != nil {
			return "", fmt.Errorf("marshal sensor config: %w", err)
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ComputeSensorEvidenceSHA256 computes a deterministic, order-independent SHA-256
// over semantic report fields (excluding volatile CacheKey, DurationMS, Cached, Warnings).
func ComputeSensorEvidenceSHA256(report SensorReport) (string, error) {
	outcomes := make([]SensorOutcome, 0, len(report.Outcomes))
	for _, out := range report.Outcomes {
		diags := slices.Clone(out.Diagnostics)
		SortSensorDiagnostics(diags)
		outcomes = append(outcomes, SensorOutcome{
			PluginID: out.PluginID, PluginSHA256: strings.ToLower(strings.TrimSpace(out.PluginSHA256)),
			ConfigSHA256: strings.ToLower(strings.TrimSpace(out.ConfigSHA256)), Enforcement: out.Enforcement,
			Status: out.Status, Passed: out.Passed, TimedOut: out.TimedOut, Summary: out.Summary,
			Error: out.Error, Truncated: out.Truncated, TotalCount: out.TotalCount, Diagnostics: diags,
		})
	}
	slices.SortFunc(outcomes, func(a, b SensorOutcome) int {
		return cmp.Or(cmp.Compare(a.PluginID, b.PluginID), cmp.Compare(a.PluginSHA256, b.PluginSHA256), cmp.Compare(a.ConfigSHA256, b.ConfigSHA256))
	})
	raw, err := json.Marshal(struct {
		SchemaVersion            string               `json:"schema_version"`
		Mode                     pluginapi.SensorMode `json:"mode"`
		TreeSHA                  string               `json:"tree_sha"`
		BaseSHA                  string               `json:"base_sha,omitempty"`
		CoreA0                   bool                 `json:"core_a0"`
		AllBlockingSensorsPassed bool                 `json:"all_blocking_sensors_passed"`
		A0Final                  bool                 `json:"a0_final"`
		Outcomes                 []SensorOutcome      `json:"outcomes"`
	}{
		SchemaVersion: sensorEvidenceSchemaVersion, Mode: report.Mode,
		TreeSHA: strings.ToLower(strings.TrimSpace(report.TreeSHA)), BaseSHA: strings.ToLower(strings.TrimSpace(report.BaseSHA)),
		CoreA0: report.CoreA0, AllBlockingSensorsPassed: report.AllBlockingSensorsPassed, A0Final: report.A0Final, Outcomes: outcomes,
	})
	if err != nil {
		return "", fmt.Errorf("marshal canonical sensor evidence: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// SanitizeSensorResult applies Vernier's untrusted-external egress gate to every free-text field.
func SanitizeSensorResult(res *pluginapi.SensorCheckResult) []string {
	if res == nil {
		return nil
	}
	var warnings []string
	sanitize := func(s *string) { clean, w := SanitizeEgressText(*s); *s = clean; warnings = append(warnings, w...) }
	sanitize(&res.Summary)
	for i := range res.Diagnostics {
		sanitize(&res.Diagnostics[i].Message)
		if strings.TrimSpace(res.Diagnostics[i].Message) == "" {
			res.Diagnostics[i].Message = "[REDACTED]"
		}
		sanitize(&res.Diagnostics[i].Snippet)
		sanitize(&res.Diagnostics[i].DocsURL)
	}
	return dedupeStrings(warnings)
}

// SortSensorDiagnostics orders diagnostics deterministically for stable evidence hashing.
func SortSensorDiagnostics(diags []pluginapi.SensorDiagnostic) {
	slices.SortFunc(diags, func(a, b pluginapi.SensorDiagnostic) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.EndLine, b.EndLine),
			cmp.Compare(a.Column, b.Column), cmp.Compare(a.EndColumn, b.EndColumn),
			cmp.Compare(a.Severity, b.Severity), cmp.Compare(a.RuleID, b.RuleID),
			cmp.Compare(a.Message, b.Message), cmp.Compare(a.Snippet, b.Snippet), cmp.Compare(a.DocsURL, b.DocsURL),
		)
	})
}

// ResolveSensor verifies trust, capability, and binary integrity for sensor plugin id.
func (r *Registry) ResolveSensor(id string) (string, string, error) {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	var binPath, expectedSHA string
	var effectiveCfg map[string]any
	switch {
	case err != nil:
	case entry.state == PluginStatePausedDrift:
		err = fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	case !entry.enabled:
		err = fmt.Errorf("%w: %s", ErrPluginDisabled, id)
	case entry.pin == nil:
		err = fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	case entry.discovered.Manifest == nil || !slices.Contains(entry.discovered.Manifest.Capabilities, pluginapi.CapabilitySensorV1):
		err = fmt.Errorf("%w: %s (%s)", ErrCapabilityUnavailable, id, pluginapi.CapabilitySensorV1)
	default:
		binPath, expectedSHA = entry.discovered.BinaryPath, entry.pin.BinarySHA256
		effectiveCfg = entry.discovered.Manifest.ConfigSchema.ApplyDefaults(maps.Clone(entry.config))
	}
	r.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	if err := VerifyPinnedBinary(binPath, expectedSHA); err != nil {
		r.markDrift(id, err)
		return "", "", err
	}
	cfgSHA, err := ComputeSensorConfigSHA256(effectiveCfg)
	return expectedSHA, cfgSHA, err
}

// InvokeSensor executes sensor/check against an isolated oneshot worker with read-only sandbox access to SnapshotDir.
func (r *Registry) InvokeSensor(ctx context.Context, id string, params pluginapi.SensorCheckParams) (pluginapi.SensorCheckResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.SensorCheckResult{}, err
	}
	id = strings.TrimSpace(id)
	if _, _, err := r.ResolveSensor(id); err != nil {
		return pluginapi.SensorCheckResult{}, err
	}
	start := time.Now()
	w, err := r.spawnSensorWorker(ctx, id, params.SnapshotDir)
	if err != nil {
		if errors.Is(err, ErrPinMismatch) || errors.Is(err, ErrSchemaDrift) || errors.Is(err, ErrUnsafeBinary) {
			r.markDrift(id, err)
		} else {
			r.recordTelemetry(id, time.Since(start).Milliseconds(), SandboxModeNone, err)
		}
		return pluginapi.SensorCheckResult{}, err
	}
	defer func() { _ = w.shutdown(context.Background(), r.opts.ShutdownGrace) }()

	var res pluginapi.SensorCheckResult
	callErr := w.client.Call(ctx, pluginapi.MethodSensorCheck, params, &res)
	r.recordTelemetry(id, time.Since(start).Milliseconds(), w.sandboxMode(), callErr)
	return res, callErr
}

func (r *Registry) spawnSensorWorker(ctx context.Context, id, snapshotDir string) (*managedWorker, error) {
	r.mu.Lock()
	entry, ok := r.entries[id]
	if !ok || entry.pin == nil {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	}
	disc, pin, cfgCopy := entry.discovered, *entry.pin, maps.Clone(entry.config)
	secretsPlain, err := r.openSecretsLocked(r.opts.ProjectID, entry)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer clear(secretsPlain)
	if err := os.MkdirAll(r.opts.ScratchRoot, 0o700); err != nil {
		return nil, fmt.Errorf("plugins sensor: mkdir scratch root: %w", err)
	}
	workerScratch, err := os.MkdirTemp(r.opts.ScratchRoot, "sensor-*")
	if err != nil {
		return nil, fmt.Errorf("plugins sensor: mkdir worker scratch: %w", err)
	}
	var args []string
	if r.opts.ExtraArgsForPlugin != nil {
		args = r.opts.ExtraArgsForPlugin(disc)
	}
	sandbox := r.buildSandboxSpec(disc, workerScratch)
	if sandbox != nil {
		sandbox.WorktreeRODir = snapshotDir
	}
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: id, BinaryPath: disc.BinaryPath, Args: args, ScratchDir: workerScratch,
		ExpectedSHA256: pin.BinarySHA256, RequirePin: true, Sandbox: sandbox,
		RequireOSSandbox: r.opts.RequireOSSandbox, Secrets: secretsPlain, ShutdownGrace: r.opts.ShutdownGrace,
	})
	if err != nil {
		_ = os.RemoveAll(workerScratch)
		return nil, err
	}
	client := NewProcessClient(proc)
	if disc.Manifest != nil {
		cfgCopy = disc.Manifest.ConfigSchema.ApplyDefaults(cfgCopy)
	}
	initRes, err := client.Initialize(ctx, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion, PluginID: id, Config: cfgCopy,
		WorkspaceDir: snapshotDir, TempDir: workerScratch, HostInfo: r.opts.HostInfo,
	})
	if err = cmp.Or(err, r.verifyInitSchemaPin(initRes, pin)); err != nil {
		_ = client.Close()
		_ = os.RemoveAll(workerScratch)
		return nil, err
	}
	return &managedWorker{proc: proc, client: client, scratchDir: workerScratch, initResult: initRes}, nil
}

// EnabledSensorSpecs returns deterministic SensorSpecs for all enabled, trusted sensor.v1 plugins.
func (r *Registry) EnabledSensorSpecs(defaultEnforcement pluginapi.SensorEnforcement) []SensorSpec {
	defaultEnforcement = cmp.Or(defaultEnforcement, pluginapi.SensorEnforcementBlocking)
	r.mu.Lock()
	defer r.mu.Unlock()
	var specs []SensorSpec
	for id, entry := range r.entries {
		if entry.enabled && entry.pin != nil && entry.state != PluginStatePausedDrift &&
			entry.discovered.Manifest != nil && slices.Contains(entry.discovered.Manifest.Capabilities, pluginapi.CapabilitySensorV1) {
			specs = append(specs, SensorSpec{PluginID: id, Enforcement: defaultEnforcement})
		}
	}
	slices.SortFunc(specs, func(a, b SensorSpec) int { return cmp.Compare(a.PluginID, b.PluginID) })
	return specs
}

// RunSensors runs a SensorRunRequest against trusted sensor.v1 plugins in Registry.
func (r *Registry) RunSensors(ctx context.Context, req SensorRunRequest, opts SensorRunnerOptions) (SensorReport, error) {
	runner, err := NewSensorRunner(r, opts)
	if err != nil {
		return SensorReport{CoreA0: req.CoreA0}, err
	}
	return runner.Run(ctx, req)
}

func sanitizeSensorErr(err error) string {
	clean, _ := SanitizeEgressText(err.Error())
	return clean
}
