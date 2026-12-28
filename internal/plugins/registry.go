package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

// PluginState describes the operational and trust state of a registered plugin.
type PluginState string

const (
	PluginStatePendingApproval PluginState = "pending_operator_approval"
	PluginStateDisabled        PluginState = "disabled"
	PluginStateReady           PluginState = "ready"
	PluginStateDegradedOpen    PluginState = "degraded_open"
	PluginStatePausedDrift     PluginState = "paused_drift"
)

var (
	ErrPluginNotFound        = errors.New("plugins: plugin not found")
	ErrPluginNotExecutable   = errors.New("plugins: plugin has no executable binary")
	ErrPluginDisabled        = errors.New("plugins: plugin is disabled")
	ErrPluginDrifted         = errors.New("plugins: plugin paused due to hash drift")
	ErrCapabilityUnavailable = errors.New("plugins: no enabled plugin for capability")
	ErrSecretBoxUnavailable  = errors.New("plugins: secret box not configured")
)

// SecretStatus reports metadata for one secret key without exposing plaintext or ciphertext.
type SecretStatus struct {
	Key        string     `json:"key"`
	Configured bool       `json:"configured"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

// PluginStatus captures non-surveillance runtime status and telemetry for one plugin (ADR-0048).
type PluginStatus struct {
	ID               string                 `json:"id"`
	Name             string                 `json:"name,omitempty"`
	Version          string                 `json:"version,omitempty"`
	Origin           Origin                 `json:"origin"`
	Capabilities     []pluginapi.Capability `json:"capabilities,omitempty"`
	Executable       bool                   `json:"executable"`
	Trusted          bool                   `json:"trusted"`
	Enabled          bool                   `json:"enabled"`
	State            PluginState            `json:"state"`
	LatencyMS        int64                  `json:"latency_ms,omitempty"`
	LastUsedAt       *time.Time             `json:"last_used_at,omitempty"`
	SandboxMode      SandboxMode            `json:"sandbox_mode,omitempty"`
	LastError        string                 `json:"last_error,omitempty"`
	BinarySHA256       string                 `json:"binary_sha256,omitempty"`
	ConfigSchemaSHA256 string                 `json:"config_schema_sha256,omitempty"`
	ToolSchemaSHA256   string                 `json:"tool_schema_sha256,omitempty"`
}

// RegistryOptions configures plugin discovery, pinning, secrets, sandboxing, and worker pools.
type RegistryOptions struct {
	Discover                                               DiscoverOptions
	PinStore                                               *PinStore
	SecretBox                                              *SecretBox
	ScratchRoot, ProjectID                                 string
	HostInfo                                               *pluginapi.HostInfo
	RequireOSSandbox, DisableSandbox                       bool
	DefaultPoolMode                                        PoolMode
	IdleTTL, StartupTimeout, RequestTimeout, ShutdownGrace time.Duration
	MaxConcurrency                                         int64
	ExtraArgsForPlugin                                     func(p DiscoveredPlugin) []string
	ToolSchemaHashFunc                                     func(initRes pluginapi.InitializeResult) (string, error)
}

type storedSecret struct {
	encrypted security.EncryptedSecret
	updatedAt time.Time
}

type pluginEntry struct {
	discovered  DiscoveredPlugin
	pin         *TrustPin
	enabled     bool
	state       PluginState
	config      map[string]any
	secrets     map[string]map[string]storedSecret
	pool        *Pool
	latencyMS   int64
	lastUsedAt  *time.Time
	sandboxMode SandboxMode
	lastError   string
}

// Registry is the top-level Vernier plugin host managing discovery, trust pinning,
// schema-validated config, AEAD secrets, lifecycle pools, and IFC-gated capability dispatch.
type Registry struct {
	opts         RegistryOptions
	ownedScratch bool
	mu           sync.Mutex
	entries      map[string]*pluginEntry
	pins         map[string]TrustPin
}

// NewRegistry creates a Registry, loads persisted trust pins, and runs initial discovery.
func NewRegistry(opts RegistryOptions) (*Registry, error) {
	opts.DefaultPoolMode = cmp.Or(opts.DefaultPoolMode, PoolModePooled)
	if opts.HostInfo == nil {
		opts.HostInfo = &pluginapi.HostInfo{Name: "vernier", Version: "1"}
	}
	ownedScratch := false
	if strings.TrimSpace(opts.ScratchRoot) == "" {
		dir, err := os.MkdirTemp("", "vrn-plugins-scratch-*")
		if err != nil {
			return nil, fmt.Errorf("plugins registry: create scratch root: %w", err)
		}
		opts.ScratchRoot, ownedScratch = dir, true
	}
	pins := map[string]TrustPin{}
	if opts.PinStore != nil {
		var err error
		if pins, err = opts.PinStore.LoadPins(); err != nil {
			cleanupOwnedScratch(ownedScratch, opts.ScratchRoot)
			return nil, err
		}
	}
	r := &Registry{opts: opts, ownedScratch: ownedScratch, entries: map[string]*pluginEntry{}, pins: pins}
	if _, err := r.Discover(); err != nil {
		cleanupOwnedScratch(ownedScratch, opts.ScratchRoot)
		return nil, err
	}
	return r, nil
}

// Discover scans configured plugin locations and refreshes registry entries while preserving state.
func (r *Registry) Discover() ([]PluginStatus, error) {
	found, err := Discover(r.opts.Discover)
	if err != nil {
		return nil, err
	}
	var pinsCopy map[string]TrustPin
	var poolsToClose []*Pool
	pinsDirty := false
	r.mu.Lock()
	for _, item := range found {
		entry, exists := r.entries[item.ID]
		if exists {
			if item.Executable || !entry.discovered.Executable {
				entry.discovered = item
			}
		} else {
			entry = &pluginEntry{discovered: item, config: map[string]any{}, secrets: map[string]map[string]storedSecret{}, state: PluginStatePendingApproval}
			if pin, ok := r.pins[item.ID]; ok {
				pCopy := pin
				entry.pin, entry.state = &pCopy, PluginStateDisabled
			}
			r.entries[item.ID] = entry
		}
		if r.refreshBundledPinLocked(entry, item) {
			pinsDirty = true
			if pool := detachPoolLocked(entry); pool != nil {
				poolsToClose = append(poolsToClose, pool)
			}
		}
	}
	if pinsDirty && r.opts.PinStore != nil {
		pinsCopy = maps.Clone(r.pins)
	}
	r.mu.Unlock()
	for _, pool := range poolsToClose {
		_ = closePoolIfAny(pool)
	}
	if pinsCopy != nil {
		if err := r.opts.PinStore.SavePins(pinsCopy); err != nil {
			return nil, err
		}
	}
	return r.List(), nil
}

func (r *Registry) refreshBundledPinLocked(entry *pluginEntry, item DiscoveredPlugin) bool {
	if item.Origin != OriginBundled || !item.Executable || item.BundledVerifiedSHA256 == "" {
		return false
	}
	existingPin, hasPin := r.pins[item.ID]
	if !hasPin || strings.EqualFold(existingPin.BinarySHA256, item.BundledVerifiedSHA256) {
		return false
	}
	updated := TrustPin{
		PluginID:           item.ID,
		Version:            cmp.Or(item.Version, existingPin.Version),
		BinarySHA256:       strings.ToLower(item.BundledVerifiedSHA256),
		ConfigSchemaSHA256: existingPin.ConfigSchemaSHA256,
		ToolSchemaSHA256:   existingPin.ToolSchemaSHA256,
		PermissionsDigest:  existingPin.PermissionsDigest,
	}
	if item.Manifest != nil {
		if sum, err := ComputeConfigSchemaSHA256(*item.Manifest); err == nil {
			updated.ConfigSchemaSHA256 = sum
			if !slices.Contains(item.Manifest.Capabilities, pluginapi.CapabilityToolsProvide) {
				updated.ToolSchemaSHA256 = sum
			}
		}
		if permSum, err := ComputePermissionsDigest(item.Manifest.Permissions); err == nil {
			updated.PermissionsDigest = permSum
		}
	}
	if err := updated.Validate(); err != nil {
		return false
	}
	pCopy := updated
	r.pins[item.ID], entry.pin, entry.lastError = updated, &pCopy, ""
	if entry.state == PluginStatePausedDrift {
		entry.state = PluginStateDisabled
		if entry.enabled {
			entry.state = PluginStateReady
		}
	}
	return true
}

// List returns a deterministic snapshot of all known plugins.
func (r *Registry) List() []PluginStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]PluginStatus, 0, len(r.entries))
	for _, entry := range r.entries {
		out = append(out, snapshotEntry(entry))
	}
	slices.SortFunc(out, func(a, b PluginStatus) int {
		return cmp.Or(cmp.Compare(originRank(a.Origin), originRank(b.Origin)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Get returns the current status snapshot for plugin id.
func (r *Registry) Get(id string) (PluginStatus, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.entries[strings.TrimSpace(id)]; ok {
		return snapshotEntry(entry), true
	}
	return PluginStatus{}, false
}

// Trust records and persists an operator-approved TrustPin after verifying the binary digest.
func (r *Registry) Trust(id string, pin TrustPin) error {
	id = strings.TrimSpace(id)
	pin.PluginID = cmp.Or(strings.TrimSpace(pin.PluginID), id)
	pin.BinarySHA256 = strings.ToLower(strings.TrimSpace(pin.BinarySHA256))
	pin.ConfigSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ConfigSchemaSHA256))
	pin.ToolSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ToolSchemaSHA256))
	pin.PermissionsDigest = strings.ToLower(strings.TrimSpace(pin.PermissionsDigest))
	if err := pin.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	binPath, executable := entry.discovered.BinaryPath, entry.discovered.Executable
	r.mu.Unlock()
	if executable {
		if err := VerifyPinnedBinary(binPath, pin.BinarySHA256); err != nil {
			return err
		}
	}
	r.mu.Lock()
	pCopy := pin
	r.pins[id], entry.pin, entry.lastError = pin, &pCopy, ""
	if entry.state == PluginStatePendingApproval || entry.state == PluginStatePausedDrift {
		entry.state = PluginStateDisabled
		if entry.enabled {
			entry.state = PluginStateReady
		}
	}
	pinsCopy := maps.Clone(r.pins)
	r.mu.Unlock()
	if r.opts.PinStore != nil {
		return r.opts.PinStore.SavePins(pinsCopy)
	}
	return nil
}

// Enable activates a trusted, executable plugin after verifying its binary pin.
func (r *Registry) Enable(id string) error {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	var binPath, expectedSHA string
	switch {
	case err != nil:
	case !entry.discovered.Executable || entry.discovered.BinaryPath == "":
		err = fmt.Errorf("%w: %s", ErrPluginNotExecutable, id)
	case entry.state == PluginStatePausedDrift:
		err = fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	case entry.pin == nil:
		err = fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	default:
		binPath, expectedSHA = entry.discovered.BinaryPath, entry.pin.BinarySHA256
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err := VerifyPinnedBinary(binPath, expectedSHA); err != nil {
		r.markDrift(id, err)
		return err
	}
	r.mu.Lock()
	entry.enabled, entry.state, entry.lastError = true, PluginStateReady, ""
	r.mu.Unlock()
	return nil
}

// Disable deactivates a plugin and cleanly shuts down any active worker pool.
func (r *Registry) Disable(id string) error {
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	entry.enabled = false
	if entry.state != PluginStatePausedDrift {
		entry.state = PluginStatePendingApproval
		if entry.pin != nil {
			entry.state = PluginStateDisabled
		}
	}
	pool := detachPoolLocked(entry)
	r.mu.Unlock()
	return closePoolIfAny(pool)
}

// UpdateConfig validates cfg against manifest.ConfigSchema and restarts any warm worker.
func (r *Registry) UpdateConfig(id string, cfg map[string]any) error {
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	var manifest *pluginapi.Manifest
	var secretPlain map[string]string
	if err == nil {
		manifest = entry.discovered.Manifest
		secretPlain, err = r.openSecretsLocked(r.opts.ProjectID, entry)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	defer clear(secretPlain)
	if manifest != nil {
		if err := manifest.ConfigSchema.ValidateConfig(cfg, secretPlain); err != nil {
			return err
		}
	}
	cloned := maps.Clone(cfg)
	if cloned == nil {
		cloned = map[string]any{}
	}
	r.mu.Lock()
	entry.config = cloned
	pool := detachPoolLocked(entry)
	r.mu.Unlock()
	_ = closePoolIfAny(pool)
	return nil
}

// SetSecret encrypts and stores a plugin secret via AEAD SecretBox bound to (projectID, id, key).
func (r *Registry) SetSecret(projectID, id, key, plaintext string) error {
	if r.opts.SecretBox == nil {
		return ErrSecretBoxUnavailable
	}
	id, key = strings.TrimSpace(id), strings.TrimSpace(key)
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	if err == nil {
		err = validateSecretField(entry.discovered.Manifest, key)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	sealed, err := r.opts.SecretBox.SealSecret(projectID, id, key, plaintext)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if entry.secrets[projectID] == nil {
		entry.secrets[projectID] = make(map[string]storedSecret)
	}
	entry.secrets[projectID][key] = storedSecret{encrypted: sealed, updatedAt: time.Now().UTC()}
	pool := detachPoolLocked(entry)
	r.mu.Unlock()
	_ = closePoolIfAny(pool)
	return nil
}

// DeleteSecret deletes a stored AEAD plugin secret for (projectID, id, key).
func (r *Registry) DeleteSecret(projectID, id, key string) error {
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	delete(entry.secrets[projectID], strings.TrimSpace(key))
	pool := detachPoolLocked(entry)
	r.mu.Unlock()
	_ = closePoolIfAny(pool)
	return nil
}

// ListSecretStatus returns configured metadata for every secret key declared by plugin id.
func (r *Registry) ListSecretStatus(id string) ([]SecretStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, err := r.entryLocked(id)
	if err != nil {
		return nil, err
	}
	projSecrets, keySet := entry.secrets[r.opts.ProjectID], map[string]struct{}{}
	if entry.discovered.Manifest != nil {
		for _, k := range entry.discovered.Manifest.SecretKeys() {
			keySet[k] = struct{}{}
		}
	}
	for k := range projSecrets {
		keySet[k] = struct{}{}
	}
	out := make([]SecretStatus, 0, len(keySet))
	for _, k := range slices.Sorted(maps.Keys(keySet)) {
		st := SecretStatus{Key: k}
		if stored, ok := projSecrets[k]; ok {
			ts := stored.updatedAt
			st.Configured, st.UpdatedAt = true, &ts
		}
		out = append(out, st)
	}
	return out, nil
}

// TestHealth verifies plugin integrity and runs a live plugin/health probe.
func (r *Registry) TestHealth(ctx context.Context, id string) (pluginapi.HealthResult, error) {
	var res pluginapi.HealthResult
	err := r.withPluginWorker(ctx, strings.TrimSpace(id), func(callCtx context.Context, w *managedWorker) error {
		var callErr error
		res, callErr = w.client.Health(callCtx)
		return callErr
	})
	return res, err
}

// Shutdown cleanly closes all active worker pools and cleans up owned scratch directories.
func (r *Registry) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	var pools []*Pool
	for _, entry := range r.entries {
		if pool := detachPoolLocked(entry); pool != nil {
			pools = append(pools, pool)
		}
	}
	r.mu.Unlock()
	var firstErr error
	for _, pool := range pools {
		if err := pool.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	cleanupOwnedScratch(r.ownedScratch, r.opts.ScratchRoot)
	return firstErr
}

func (r *Registry) entryLocked(id string) (*pluginEntry, error) {
	if entry, ok := r.entries[strings.TrimSpace(id)]; ok {
		return entry, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrPluginNotFound, strings.TrimSpace(id))
}

func (r *Registry) openSecretsLocked(projectID string, entry *pluginEntry) (map[string]string, error) {
	projSecrets := entry.secrets[projectID]
	if len(projSecrets) == 0 {
		return nil, nil
	}
	if r.opts.SecretBox == nil {
		return nil, ErrSecretBoxUnavailable
	}
	out := make(map[string]string, len(projSecrets))
	for k, stored := range projSecrets {
		plain, err := r.opts.SecretBox.OpenSecret(projectID, entry.discovered.ID, k, stored.encrypted)
		if err != nil {
			clear(out)
			return nil, err
		}
		out[k] = plain
	}
	return out, nil
}

func validateSecretField(manifest *pluginapi.Manifest, key string) error {
	if key == "" {
		return fmt.Errorf("%w: empty secret key", pluginapi.ErrInvalidConfig)
	}
	if manifest == nil || len(manifest.ConfigSchema.Fields) == 0 {
		return nil
	}
	for _, f := range manifest.ConfigSchema.Fields {
		if f.Name == key {
			if !f.Secret {
				return fmt.Errorf("%w: field %q is not a secret", pluginapi.ErrInvalidConfig, key)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: unknown secret key %q", pluginapi.ErrInvalidConfig, key)
}

func snapshotEntry(entry *pluginEntry) PluginStatus {
	st := PluginStatus{
		ID: entry.discovered.ID, Version: entry.discovered.Version, Origin: entry.discovered.Origin,
		Executable: entry.discovered.Executable, Trusted: entry.pin != nil, Enabled: entry.enabled,
		State: entry.state, LatencyMS: entry.latencyMS, SandboxMode: entry.sandboxMode, LastError: entry.lastError,
	}
	if entry.lastUsedAt != nil {
		ts := *entry.lastUsedAt
		st.LastUsedAt = &ts
	}
	if entry.discovered.Manifest != nil {
		st.Name, st.Capabilities = entry.discovered.Manifest.Name, slices.Clone(entry.discovered.Manifest.Capabilities)
	}
	if entry.pin != nil {
		st.BinarySHA256 = entry.pin.BinarySHA256
		st.ConfigSchemaSHA256 = entry.pin.ConfigSchemaSHA256
		st.ToolSchemaSHA256 = entry.pin.ToolSchemaSHA256
	}
	return st
}

func detachPoolLocked(entry *pluginEntry) *Pool { p := entry.pool; entry.pool = nil; return p }
func closePoolIfAny(pool *Pool) error {
	if pool != nil {
		return pool.Close(context.Background())
	}
	return nil
}
func cleanupOwnedScratch(owned bool, path string) {
	if owned && path != "" {
		_ = os.RemoveAll(path)
	}
}
