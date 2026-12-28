package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"vernier/pkg/pluginapi"
)

// PoolMode selects how a Pool manages worker process lifetimes.
type PoolMode string

const (
	PoolModeOneshot PoolMode = "oneshot"
	PoolModePooled  PoolMode = "pooled"

	defaultPoolIdleTTL        = 60 * time.Second
	defaultPoolMaxConcurrency = 4
	maxPoolConcurrency        = 16
	defaultPoolStartupTimeout = 15 * time.Second
	defaultPoolRequestTimeout = 30 * time.Second
)

// ErrPoolClosed indicates the worker pool has been closed and no longer accepts calls.
var ErrPoolClosed = errors.New("plugins: worker pool closed")

type managedWorker struct {
	proc       *ChildProcess
	client     *Client
	scratchDir string
	initResult pluginapi.InitializeResult
	cleanup    func()
	closeOnce  sync.Once
}

func (w *managedWorker) exited() bool {
	if w == nil || w.client == nil {
		return true
	}
	var procDone <-chan struct{}
	if w.proc != nil {
		procDone = w.proc.Done()
	}
	select {
	case <-w.client.Done():
		return true
	case <-procDone:
		return true
	default:
		return false
	}
}

func (w *managedWorker) pid() int {
	if w != nil && w.proc != nil {
		return w.proc.PID()
	}
	return 0
}
func (w *managedWorker) sandboxMode() SandboxMode {
	if w != nil && w.proc != nil {
		return w.proc.SandboxMode()
	}
	return SandboxModeNone
}

func (w *managedWorker) shutdown(ctx context.Context, grace time.Duration) error {
	if w == nil {
		return nil
	}
	var closeErr error
	w.closeOnce.Do(func() {
		grace = cmp.Or(max(grace, 0), DefaultShutdownGrace)
		if w.client != nil && !w.exited() {
			baseCtx := ctx
			if baseCtx == nil || baseCtx.Err() != nil {
				baseCtx = context.Background()
			}
			shutCtx, cancel := context.WithTimeout(baseCtx, max(min(grace/2, 500*time.Millisecond), 200*time.Millisecond))
			_, _ = w.client.Shutdown(shutCtx)
			cancel()
		}
		if w.client != nil {
			closeErr = w.client.Close()
		} else if w.proc != nil {
			closeErr = w.proc.Close()
		}
		if w.cleanup != nil {
			w.cleanup()
		}
		if w.scratchDir != "" {
			_ = os.RemoveAll(w.scratchDir)
		}
	})
	return closeErr
}

// PoolConfig configures oneshot or idle-reaped pooled plugin worker execution.
type PoolConfig struct {
	Mode                                                   PoolMode
	IdleTTL, StartupTimeout, RequestTimeout, ShutdownGrace time.Duration
	MaxConcurrency                                         int64
	Spawn                                                  func(ctx context.Context) (*managedWorker, error)
}

// Pool manages oneshot or lazily-pooled plugin workers with bounded concurrency
// and generation-tagged idle reaping (0 MB idle).
type Pool struct {
	cfg         PoolConfig
	sem         *semaphore.Weighted
	lifeCtx     context.Context
	lifeCancel  context.CancelFunc
	startMu, mu sync.Mutex
	closed      bool
	worker      *managedWorker
	inFlight    int
	idleTimer   *time.Timer
	lastSandbox SandboxMode
}

// NewPool constructs a Pool without starting any plugin subprocess.
func NewPool(cfg PoolConfig) (*Pool, error) {
	if cfg.Spawn == nil {
		return nil, errors.New("plugins pool: Spawn callback is required")
	}
	cfg.Mode = cmp.Or(cfg.Mode, PoolModePooled)
	if cfg.Mode != PoolModeOneshot && cfg.Mode != PoolModePooled {
		return nil, fmt.Errorf("plugins pool: unsupported mode %q", cfg.Mode)
	}
	cfg.MaxConcurrency = min(cmp.Or(max(cfg.MaxConcurrency, 0), int64(defaultPoolMaxConcurrency)), maxPoolConcurrency)
	cfg.IdleTTL = cmp.Or(max(cfg.IdleTTL, 0), defaultPoolIdleTTL)
	cfg.StartupTimeout = cmp.Or(max(cfg.StartupTimeout, 0), defaultPoolStartupTimeout)
	cfg.RequestTimeout = cmp.Or(max(cfg.RequestTimeout, 0), defaultPoolRequestTimeout)
	cfg.ShutdownGrace = cmp.Or(max(cfg.ShutdownGrace, 0), DefaultShutdownGrace)

	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &Pool{cfg: cfg, sem: semaphore.NewWeighted(cfg.MaxConcurrency), lifeCtx: lifeCtx, lifeCancel: lifeCancel}, nil
}

// Call invokes a JSON-RPC method on a worker managed by this pool.
func (p *Pool) Call(ctx context.Context, method string, params any, out any) error {
	return p.WithWorker(ctx, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, method, params, out)
	})
}

// WithWorker acquires a live worker (spawning lazily if needed), executes fn
// with bounded concurrency and request timeout, and handles cleanup/idle reaping.
func (p *Pool) WithWorker(ctx context.Context, fn func(ctx context.Context, w *managedWorker) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := p.checkOpen(); err != nil {
		return err
	}
	if err := p.sem.Acquire(ctx, 1); err != nil {
		return err
	}
	defer p.sem.Release(1)

	callCtx, cancel := p.withRequestTimeout(ctx)
	defer cancel()
	if p.cfg.Mode == PoolModeOneshot {
		return p.runOneshot(callCtx, fn)
	}
	return p.runPooled(callCtx, fn)
}

// Active reports whether the pool currently holds a live pooled worker or in-flight calls.
func (p *Pool) Active() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inFlight > 0 || (p.worker != nil && !p.worker.exited())
}

// ActivePID returns the PID of the currently running pooled worker, or 0 if idle.
func (p *Pool) ActivePID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.worker != nil && !p.worker.exited() {
		return p.worker.pid()
	}
	return 0
}

// SandboxMode returns the last observed OS sandbox mode for workers spawned by this pool.
func (p *Pool) SandboxMode() SandboxMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.worker != nil {
		return p.worker.sandboxMode()
	}
	return p.lastSandbox
}

// Close cancels pending startup, stops any idle timer, and cleanly terminates any active worker.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	p.closed = true
	p.stopTimerLocked()
	p.lifeCancel()
	p.mu.Unlock()

	p.startMu.Lock()
	p.mu.Lock()
	w := p.worker
	p.worker = nil
	p.stopTimerLocked()
	p.mu.Unlock()
	p.startMu.Unlock()
	return w.shutdown(ctx, p.cfg.ShutdownGrace)
}

func (p *Pool) runOneshot(ctx context.Context, fn func(ctx context.Context, w *managedWorker) error) error {
	w, err := p.spawnWorker(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = w.shutdown(context.Background(), p.cfg.ShutdownGrace) }()
	p.mu.Lock()
	p.lastSandbox = w.sandboxMode()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return ErrPoolClosed
	}
	return fn(ctx, w)
}

func (p *Pool) runPooled(ctx context.Context, fn func(ctx context.Context, w *managedWorker) error) error {
	w, err := p.acquirePooled(ctx)
	if err != nil {
		return err
	}
	callErr := fn(ctx, w)
	broken := w.exited() || errors.Is(callErr, ErrTransportClosed) || errors.Is(callErr, ErrProtocol)
	p.releasePooled(w, broken)
	return callErr
}

func (p *Pool) acquirePooled(ctx context.Context) (*managedWorker, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.startMu.Lock()
	defer p.startMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolClosed
	}
	if p.worker != nil && !p.worker.exited() {
		p.stopTimerLocked()
		p.inFlight++
		w := p.worker
		p.mu.Unlock()
		return w, nil
	}
	stale := p.worker
	p.worker = nil
	p.stopTimerLocked()
	p.mu.Unlock()
	if stale != nil {
		_ = stale.shutdown(context.Background(), p.cfg.ShutdownGrace)
	}

	w, err := p.spawnWorker(ctx)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = w.shutdown(context.Background(), p.cfg.ShutdownGrace)
		return nil, ErrPoolClosed
	}
	p.worker, p.lastSandbox, p.inFlight = w, w.sandboxMode(), p.inFlight+1
	p.mu.Unlock()
	return w, nil
}

func (p *Pool) releasePooled(gen *managedWorker, broken bool) {
	var toShutdown *managedWorker
	p.mu.Lock()
	p.inFlight = max(0, p.inFlight-1)
	if broken && p.worker == gen {
		p.stopTimerLocked()
		p.worker, toShutdown = nil, gen
	} else if p.inFlight == 0 && !p.closed && p.worker == gen && !gen.exited() {
		p.stopTimerLocked()
		p.idleTimer = time.AfterFunc(p.cfg.IdleTTL, func() { p.reapIfIdle(gen) })
	}
	p.mu.Unlock()
	if toShutdown != nil {
		_ = toShutdown.shutdown(context.Background(), p.cfg.ShutdownGrace)
	}
}

func (p *Pool) reapIfIdle(gen *managedWorker) {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	if p.closed || p.inFlight != 0 || p.worker != gen {
		p.mu.Unlock()
		return
	}
	p.stopTimerLocked()
	p.worker = nil
	p.mu.Unlock()
	_ = gen.shutdown(context.Background(), p.cfg.ShutdownGrace)
}

func (p *Pool) spawnWorker(ctx context.Context) (*managedWorker, error) {
	if p.lifeCtx.Err() != nil {
		return nil, ErrPoolClosed
	}
	startupCtx, cancelStartup := context.WithTimeout(ctx, p.cfg.StartupTimeout)
	defer cancelStartup()
	workerCtx, cancelWorker := context.WithCancel(p.lifeCtx)
	stopCancel := context.AfterFunc(startupCtx, cancelWorker)
	w, err := p.cfg.Spawn(workerCtx)
	disarmed := stopCancel()
	if err != nil || !disarmed || w == nil || w.client == nil {
		cancelWorker()
		_ = w.shutdown(context.Background(), p.cfg.ShutdownGrace)
		if p.lifeCtx.Err() != nil {
			return nil, ErrPoolClosed
		}
		if err != nil {
			return nil, err
		}
		if !disarmed {
			return nil, startupCtx.Err()
		}
		return nil, errors.New("plugins pool: Spawn returned nil worker or client")
	}
	prevCleanup := w.cleanup
	w.cleanup = func() {
		cancelWorker()
		if prevCleanup != nil {
			prevCleanup()
		}
	}
	return w, nil
}

func (p *Pool) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); p.cfg.RequestTimeout <= 0 || (ok && time.Until(deadline) <= p.cfg.RequestTimeout) {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, p.cfg.RequestTimeout)
}
func (p *Pool) checkOpen() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	return nil
}
func (p *Pool) stopTimerLocked() {
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
}

func (r *Registry) spawnPluginWorker(ctx context.Context, id string) (*managedWorker, error) {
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
		return nil, fmt.Errorf("plugins registry: mkdir scratch root: %w", err)
	}
	workerScratch, err := os.MkdirTemp(r.opts.ScratchRoot, "worker-*")
	if err != nil {
		return nil, fmt.Errorf("plugins registry: mkdir worker scratch: %w", err)
	}
	var args []string
	if r.opts.ExtraArgsForPlugin != nil {
		args = r.opts.ExtraArgsForPlugin(disc)
	}
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: id, BinaryPath: disc.BinaryPath, Args: args, ScratchDir: workerScratch,
		ExpectedSHA256: pin.BinarySHA256, RequirePin: true, Sandbox: r.buildSandboxSpecWithConfig(disc, workerScratch, cfgCopy),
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
		ProtocolVersion: pluginapi.ProtocolVersion, PluginID: id, Config: cfgCopy, TempDir: workerScratch, HostInfo: r.opts.HostInfo,
	})
	if err == nil {
		err = r.verifyInitSchemaPin(initRes, pin)
	}
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(workerScratch)
		return nil, err
	}
	return &managedWorker{proc: proc, client: client, scratchDir: workerScratch, initResult: initRes}, nil
}

func (r *Registry) buildSandboxSpec(disc DiscoveredPlugin, workerScratch string) *SandboxSpec {
	return r.buildSandboxSpecWithConfig(disc, workerScratch, r.configCopy(disc.ID))
}

func (r *Registry) buildSandboxSpecWithConfig(disc DiscoveredPlugin, workerScratch string, cfg map[string]any) *SandboxSpec {
	if r.opts.DisableSandbox {
		return nil
	}
	spec := &SandboxSpec{PluginDir: disc.PluginDir, ScratchDir: workerScratch, NetworkMode: "none"}
	if allowed := sandboxAllowedHosts(disc.Manifest, cfg); len(allowed) > 0 {
		spec.NetworkMode, spec.AllowedHosts = "allowlist_https", allowed
	}
	return spec
}

func (r *Registry) configCopy(id string) map[string]any {
	if r == nil || id == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	if !ok || len(entry.config) == 0 {
		return nil
	}
	return maps.Clone(entry.config)
}

func sandboxAllowedHosts(manifest *pluginapi.Manifest, cfg map[string]any) []string {
	if manifest == nil {
		return nil
	}
	var allowed []string
	seen := make(map[string]struct{}, len(manifest.Permissions.Network)+2)
	for _, rawHost := range manifest.Permissions.Network {
		host := strings.TrimSpace(rawHost)
		key := strings.ToLower(host)
		if host == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		allowed = append(allowed, host)
	}
	effectiveCfg := manifest.ConfigSchema.ApplyDefaults(cfg)
	for _, field := range manifest.ConfigSchema.Fields {
		if field.Type != pluginapi.FieldTypeURL || field.Secret {
			continue
		}
		raw, ok := effectiveCfg[field.Name].(string)
		if !ok {
			continue
		}
		host, ok := extractAllowedHostFromURL(raw)
		if !ok {
			continue
		}
		if _, dup := seen[host]; dup {
			continue
		}
		seen[host] = struct{}{}
		allowed = append(allowed, host)
	}
	return allowed
}

func extractAllowedHostFromURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "?#%\\\r\n\t\x00 ") {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || strings.ContainsAny(host, "/*?#@ \t\r\n\x00\\") {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && (host == "127.0.0.1" || host == "::1")) {
		return "", false
	}
	return host, true
}

func (r *Registry) verifyInitSchemaPin(initRes pluginapi.InitializeResult, pin TrustPin) error {
	if pin.ToolSchemaSHA256 == "" {
		return nil
	}
	hashFn := r.opts.ToolSchemaHashFunc
	if hashFn == nil {
		if slices.Contains(initRes.Manifest.Capabilities, pluginapi.CapabilityToolsProvide) {
			if pin.ConfigSchemaSHA256 == "" {
				return nil
			}
			gotCfg, err := ComputeConfigSchemaSHA256(initRes.Manifest)
			if err != nil {
				return err
			}
			return VerifyToolSchemaPin(gotCfg, pin.ConfigSchemaSHA256)
		}
		hashFn = func(res pluginapi.InitializeResult) (string, error) { return ComputeToolSchemaSHA256(res.Manifest) }
	}
	gotHash, err := hashFn(initRes)
	if err != nil {
		return err
	}
	return VerifyToolSchemaPin(gotHash, pin.ToolSchemaSHA256)
}
