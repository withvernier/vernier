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
	"unicode/utf8"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	// IntegrityUntrustedExternal marks all plugin tool/source outputs under 2D IFC.
	IntegrityUntrustedExternal = string(security.TrustUntrustedExternal)
	// PromptSurfaceDynamicTailOnly confines plugin outputs to the dynamic prompt tail (INV-002).
	PromptSurfaceDynamicTailOnly = "dynamic_tail_only"

	CallerRoleAgent    = "agent"
	CallerRoleOperator = "operator"
)

var (
	// ErrWriteToolApprovalRequired indicates an agent attempted to invoke a write tool without a valid 64-hex bound approval digest.
	ErrWriteToolApprovalRequired = errors.New("plugins: write tool requires human_direct bound approval digest")
	// ErrToolNotFound indicates the requested tool is absent from the plugin's pinned schema.
	ErrToolNotFound = errors.New("plugins: tool not found in pinned schema")
	// ErrInvalidToolOutput indicates a plugin violated the tools.provide or source.provide response contract.
	ErrInvalidToolOutput = errors.New("plugins: invalid tool or source output")
)

// ToolCallOutcome is the 2D IFC-quarantined result of invoking a plugin tool.
type ToolCallOutcome struct {
	PluginID      string         `json:"plugin_id"`
	ToolName      string         `json:"tool_name"`
	ReadOnly      bool           `json:"read_only"`
	Content       string         `json:"content"`
	Structured    map[string]any `json:"structured,omitempty"`
	Truncated     bool           `json:"truncated,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
	Integrity     string         `json:"integrity"`
	PromptSurface string         `json:"prompt_surface"`
}

// SourceListOutcome is the 2D IFC-quarantined result of source/list.
type SourceListOutcome struct {
	PluginID      string                 `json:"plugin_id"`
	Items         []pluginapi.SourceItem `json:"items"`
	NextCursor    string                 `json:"next_cursor,omitempty"`
	Warnings      []string               `json:"warnings,omitempty"`
	Integrity     string                 `json:"integrity"`
	PromptSurface string                 `json:"prompt_surface"`
}

// SourceFetchOutcome is the 2D IFC-quarantined result of source/fetch.
type SourceFetchOutcome struct {
	PluginID      string               `json:"plugin_id"`
	Item          pluginapi.SourceItem `json:"item"`
	Content       string               `json:"content,omitempty"`
	File          *pluginapi.FileRef   `json:"file,omitempty"`
	Truncated     bool                 `json:"truncated,omitempty"`
	Warnings      []string             `json:"warnings,omitempty"`
	Integrity     string               `json:"integrity"`
	PromptSurface string               `json:"prompt_surface"`
}

type pinnedToolCatalog struct {
	schemaSHA256 string
	specs        []pluginapi.PluginToolSpec
	byName       map[string]pluginapi.PluginToolSpec
}

// ToolsBridge mediates agent and operator calls to tools.provide and source.provide
// plugins with tool-schema rug-pull pinning, write-tool bound-approval gating,
// and mandatory 2D IFC egress quarantine (untrusted_external + dynamic_tail_only).
type ToolsBridge struct {
	registry *Registry
	mu       sync.Mutex
	pinned   map[string]pinnedToolCatalog
}

// NewToolsBridge constructs a ToolsBridge wrapping reg.
func NewToolsBridge(reg *Registry) (*ToolsBridge, error) {
	if reg == nil {
		return nil, errors.New("plugins tools bridge: registry is required")
	}
	return &ToolsBridge{registry: reg, pinned: make(map[string]pinnedToolCatalog)}, nil
}

func (b *ToolsBridge) checkReady() error {
	if b == nil || b.registry == nil {
		return errors.New("plugins tools bridge: nil bridge or registry")
	}
	return nil
}

// ListTools fetches tools/list from pluginID, validates the specs, computes
// CanonicalToolSpecsSHA256, and verifies against the plugin's pinned ToolSchemaSHA256
// via VerifyToolSchemaPin. On schema drift, the plugin is marked paused_drift fail-closed.
func (b *ToolsBridge) ListTools(ctx context.Context, pluginID string) ([]pluginapi.PluginToolSpec, string, error) {
	if err := b.checkReady(); err != nil {
		return nil, "", err
	}
	id := strings.TrimSpace(pluginID)
	expectedSchemaSHA, err := b.pinnedToolSchemaHash(id, pluginapi.CapabilityToolsProvide)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(expectedSchemaSHA) == "" {
		b.evictPinned(id)
		return nil, "", fmt.Errorf("%w: %s missing tool_schema_sha256 pin", ErrUntrustedPlugin, id)
	}

	var res pluginapi.ToolsListResult
	if err := b.withCapabilityWorker(ctx, id, pluginapi.CapabilityToolsProvide, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodToolsList, nil, &res)
	}); err != nil {
		return nil, "", err
	}
	schemaSHA, err := pluginapi.CanonicalToolSpecsSHA256(res.Tools)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrInvalidToolOutput, err)
	}
	if err := VerifyToolSchemaPin(schemaSHA, expectedSchemaSHA); err != nil {
		b.evictPinned(id)
		if errors.Is(err, ErrSchemaDrift) {
			b.registry.markDrift(id, err)
		}
		return nil, "", err
	}

	catalog := buildPinnedCatalog(schemaSHA, res.Tools)
	b.mu.Lock()
	b.pinned[id] = catalog
	b.mu.Unlock()
	return cloneToolSpecs(catalog.specs), schemaSHA, nil
}

// CallTool invokes a pinned tool on pluginID, enforcing the agent write-tool
// BoundApprovalDigest gate and 2D IFC egress quarantine on all returned content.
func (b *ToolsBridge) CallTool(ctx context.Context, pluginID string, params pluginapi.ToolCallParams) (ToolCallOutcome, error) {
	if err := b.checkReady(); err != nil {
		return ToolCallOutcome{}, err
	}
	id := strings.TrimSpace(pluginID)
	if err := params.Validate(); err != nil {
		return ToolCallOutcome{}, err
	}
	spec, err := b.resolvePinnedTool(ctx, id, params.Name)
	if err != nil {
		return ToolCallOutcome{}, err
	}
	normParams, err := enforceWriteToolGate(spec, params)
	if err != nil {
		return ToolCallOutcome{}, err
	}

	var res pluginapi.ToolCallResult
	if err := b.withCapabilityWorker(ctx, id, pluginapi.CapabilityToolsProvide, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodToolsCall, normParams, &res)
	}); err != nil {
		return ToolCallOutcome{}, err
	}

	content, truncated, capWarnings := capUTF8Output(res.Content, pluginapi.MaxToolOutputBytes)
	cleanContent, contentWarnings := SanitizeEgressText(content)
	cleanStructured, structWarnings := sanitizeStructuredMap(res.Structured)
	allWarnings := slices.Concat(sanitizeWarningSlice(res.Warnings), capWarnings, contentWarnings, structWarnings)

	return ToolCallOutcome{
		PluginID: id, ToolName: spec.Name, ReadOnly: spec.ReadOnly,
		Content: cleanContent, Structured: cleanStructured, Truncated: res.Truncated || truncated,
		Warnings: dedupeStrings(allWarnings), Integrity: IntegrityUntrustedExternal, PromptSurface: PromptSurfaceDynamicTailOnly,
	}, nil
}

// ListSources invokes source/list on pluginID with URI validation, item caps,
// and mandatory 2D IFC egress quarantine.
func (b *ToolsBridge) ListSources(ctx context.Context, pluginID string, params pluginapi.SourceListParams) (SourceListOutcome, error) {
	if err := b.checkReady(); err != nil {
		return SourceListOutcome{}, err
	}
	id := strings.TrimSpace(pluginID)
	if params.Prefix != "" {
		if err := pluginapi.ValidateSourceURI(params.Prefix); err != nil {
			return SourceListOutcome{}, err
		}
	}
	if params.Limit < 0 {
		return SourceListOutcome{}, fmt.Errorf("%w: negative limit %d", pluginapi.ErrInvalidSourceRequest, params.Limit)
	}
	if params.Limit == 0 || params.Limit > pluginapi.MaxSourceItems {
		params.Limit = pluginapi.MaxSourceItems
	}
	if err := params.Validate(); err != nil {
		return SourceListOutcome{}, err
	}

	var res pluginapi.SourceListResult
	if err := b.withCapabilityWorker(ctx, id, pluginapi.CapabilitySourceProvide, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodSourceList, params, &res)
	}); err != nil {
		return SourceListOutcome{}, err
	}
	if err := res.Validate(); err != nil {
		return SourceListOutcome{}, fmt.Errorf("%w: %w", ErrInvalidToolOutput, err)
	}

	items := make([]pluginapi.SourceItem, len(res.Items))
	var warnings []string
	for i, item := range res.Items {
		cleanItem, itemWarnings := sanitizeSourceItem(item)
		items[i] = cleanItem
		warnings = append(warnings, itemWarnings...)
	}
	cleanCursor, cursorWarnings := SanitizeEgressText(res.NextCursor)
	warnings = append(warnings, cursorWarnings...)

	return SourceListOutcome{
		PluginID: id, Items: items, NextCursor: cleanCursor, Warnings: dedupeStrings(warnings),
		Integrity: IntegrityUntrustedExternal, PromptSurface: PromptSurfaceDynamicTailOnly,
	}, nil
}

// FetchSource invokes source/fetch on pluginID with mandatory URI validation,
// size capping, and 2D IFC egress quarantine.
func (b *ToolsBridge) FetchSource(ctx context.Context, pluginID string, params pluginapi.SourceFetchParams) (SourceFetchOutcome, error) {
	if err := b.checkReady(); err != nil {
		return SourceFetchOutcome{}, err
	}
	id := strings.TrimSpace(pluginID)
	if err := pluginapi.ValidateSourceURI(params.URI); err != nil {
		return SourceFetchOutcome{}, err
	}
	if params.MaxBytes < 0 {
		return SourceFetchOutcome{}, fmt.Errorf("%w: negative max_bytes %d", pluginapi.ErrInvalidSourceRequest, params.MaxBytes)
	}
	if params.MaxBytes == 0 || params.MaxBytes > pluginapi.MaxToolOutputBytes {
		params.MaxBytes = pluginapi.MaxToolOutputBytes
	}

	var res pluginapi.SourceFetchResult
	if err := b.withCapabilityWorker(ctx, id, pluginapi.CapabilitySourceProvide, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodSourceFetch, params, &res)
	}); err != nil {
		return SourceFetchOutcome{}, err
	}
	if res.Item.URI == "" {
		res.Item.URI = params.URI
	}
	if err := res.Validate(); err != nil {
		return SourceFetchOutcome{}, fmt.Errorf("%w: %w", ErrInvalidToolOutput, err)
	}
	if res.File != nil && res.File.SizeBytes > params.MaxBytes {
		return SourceFetchOutcome{}, fmt.Errorf("%w: file size %d exceeds max_bytes %d", ErrInvalidToolOutput, res.File.SizeBytes, params.MaxBytes)
	}

	boundedContent, truncated, capWarnings := capUTF8Output(res.Content, int(params.MaxBytes))
	cleanContent, contentWarnings := SanitizeEgressText(boundedContent)
	cleanItem, itemWarnings := sanitizeSourceItem(res.Item)
	allWarnings := slices.Concat(sanitizeWarningSlice(res.Warnings), capWarnings, contentWarnings, itemWarnings)

	return SourceFetchOutcome{
		PluginID: id, Item: cleanItem, Content: cleanContent, File: res.File, Truncated: truncated,
		Warnings: dedupeStrings(allWarnings), Integrity: IntegrityUntrustedExternal, PromptSurface: PromptSurfaceDynamicTailOnly,
	}, nil
}

func (b *ToolsBridge) resolvePinnedTool(ctx context.Context, pluginID, toolName string) (pluginapi.PluginToolSpec, error) {
	expectedSchemaSHA, err := b.pinnedToolSchemaHash(pluginID, pluginapi.CapabilityToolsProvide)
	if err != nil {
		return pluginapi.PluginToolSpec{}, err
	}
	if strings.TrimSpace(expectedSchemaSHA) == "" {
		b.evictPinned(pluginID)
		return pluginapi.PluginToolSpec{}, fmt.Errorf("%w: %s missing tool_schema_sha256 pin", ErrUntrustedPlugin, pluginID)
	}

	b.mu.Lock()
	catalog, cached := b.pinned[pluginID]
	b.mu.Unlock()

	if !cached || VerifyToolSchemaPin(catalog.schemaSHA256, expectedSchemaSHA) != nil {
		if _, _, err := b.ListTools(ctx, pluginID); err != nil {
			return pluginapi.PluginToolSpec{}, err
		}
		b.mu.Lock()
		catalog, cached = b.pinned[pluginID]
		b.mu.Unlock()
		if !cached {
			return pluginapi.PluginToolSpec{}, fmt.Errorf("%w: %s/%s", ErrToolNotFound, pluginID, toolName)
		}
	}

	spec, ok := catalog.byName[toolName]
	if !ok {
		return pluginapi.PluginToolSpec{}, fmt.Errorf("%w: %s/%s", ErrToolNotFound, pluginID, toolName)
	}
	return spec, nil
}

func enforceWriteToolGate(spec pluginapi.PluginToolSpec, params pluginapi.ToolCallParams) (pluginapi.ToolCallParams, error) {
	role := strings.ToLower(strings.TrimSpace(params.CallerRole))
	if role == "" {
		role = CallerRoleAgent
	}
	if role != CallerRoleAgent && role != CallerRoleOperator {
		return pluginapi.ToolCallParams{}, fmt.Errorf("%w: unsupported caller_role %q", ErrWriteToolApprovalRequired, params.CallerRole)
	}
	digest := strings.ToLower(strings.TrimSpace(params.BoundApprovalDigest))
	if !spec.ReadOnly && role == CallerRoleAgent {
		if !isValidSHA256Hex(digest) {
			return pluginapi.ToolCallParams{}, fmt.Errorf("%w: tool %q requires 64-hex bound_approval_digest", ErrWriteToolApprovalRequired, spec.Name)
		}
	}
	out := params
	out.CallerRole = role
	out.BoundApprovalDigest = digest
	return out, nil
}

func (b *ToolsBridge) pinnedToolSchemaHash(id string, cap pluginapi.Capability) (string, error) {
	r := b.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, err := r.entryLocked(id)
	if err != nil {
		return "", err
	}
	if entry.state == PluginStatePausedDrift {
		return "", fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	}
	if !entry.enabled {
		return "", fmt.Errorf("%w: %s", ErrPluginDisabled, id)
	}
	if entry.pin == nil {
		return "", fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	}
	if entry.discovered.Manifest == nil || !slices.Contains(entry.discovered.Manifest.Capabilities, cap) {
		return "", fmt.Errorf("%w: %s (%s)", ErrCapabilityUnavailable, id, cap)
	}
	return entry.pin.ToolSchemaSHA256, nil
}

func (b *ToolsBridge) withCapabilityWorker(
	ctx context.Context,
	id string,
	cap pluginapi.Capability,
	fn func(ctx context.Context, w *managedWorker) error,
) error {
	pool, err := b.prepareCapabilityPool(id, cap)
	if err != nil {
		return err
	}
	start := time.Now()
	callErr := pool.WithWorker(ctx, fn)
	if errors.Is(callErr, ErrPinMismatch) || errors.Is(callErr, ErrSchemaDrift) || errors.Is(callErr, ErrUnsafeBinary) {
		b.evictPinned(id)
		b.registry.markDrift(id, callErr)
		return callErr
	}
	b.registry.recordTelemetry(id, time.Since(start).Milliseconds(), pool.SandboxMode(), callErr)
	return callErr
}

func (b *ToolsBridge) prepareCapabilityPool(id string, cap pluginapi.Capability) (*Pool, error) {
	r := b.registry
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	var binPath, expectedSHA string
	switch {
	case err != nil:
	case entry.state == PluginStatePausedDrift:
		err = fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	case !entry.enabled:
		err = fmt.Errorf("%w: %s", ErrPluginDisabled, id)
	case entry.pin == nil:
		err = fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	case entry.discovered.Manifest == nil || !slices.Contains(entry.discovered.Manifest.Capabilities, cap):
		err = fmt.Errorf("%w: %s (%s)", ErrCapabilityUnavailable, id, cap)
	default:
		binPath, expectedSHA = entry.discovered.BinaryPath, entry.pin.BinarySHA256
	}
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := VerifyPinnedBinary(binPath, expectedSHA); err != nil {
		b.evictPinned(id)
		r.markDrift(id, err)
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry.state == PluginStatePausedDrift {
		return nil, fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	}
	if entry.pool != nil {
		return entry.pool, nil
	}
	pool, err := NewPool(PoolConfig{
		Mode: r.opts.DefaultPoolMode, IdleTTL: r.opts.IdleTTL, MaxConcurrency: r.opts.MaxConcurrency,
		StartupTimeout: r.opts.StartupTimeout, RequestTimeout: r.opts.RequestTimeout, ShutdownGrace: r.opts.ShutdownGrace,
		Spawn: func(spawnCtx context.Context) (*managedWorker, error) { return r.spawnToolsBridgeWorker(spawnCtx, id) },
	})
	if err != nil {
		return nil, err
	}
	entry.pool = pool
	return pool, nil
}

func (r *Registry) spawnToolsBridgeWorker(ctx context.Context, id string) (*managedWorker, error) {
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
		return nil, fmt.Errorf("plugins tools bridge: mkdir scratch root: %w", err)
	}
	workerScratch, err := os.MkdirTemp(r.opts.ScratchRoot, "tools-worker-*")
	if err != nil {
		return nil, fmt.Errorf("plugins tools bridge: mkdir worker scratch: %w", err)
	}
	var args []string
	if r.opts.ExtraArgsForPlugin != nil {
		args = r.opts.ExtraArgsForPlugin(disc)
	}
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: id, BinaryPath: disc.BinaryPath, Args: args, ScratchDir: workerScratch,
		ExpectedSHA256: pin.BinarySHA256, RequirePin: true, Sandbox: r.buildSandboxSpec(disc, workerScratch),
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
	if err == nil && r.opts.ToolSchemaHashFunc != nil && pin.ToolSchemaSHA256 != "" {
		err = r.verifyInitSchemaPin(initRes, pin)
	}
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(workerScratch)
		return nil, err
	}
	return &managedWorker{proc: proc, client: client, scratchDir: workerScratch, initResult: initRes}, nil
}

func (b *ToolsBridge) evictPinned(id string) {
	b.mu.Lock()
	delete(b.pinned, id)
	b.mu.Unlock()
}

func buildPinnedCatalog(schemaSHA string, specs []pluginapi.PluginToolSpec) pinnedToolCatalog {
	cloned := cloneToolSpecs(specs)
	slices.SortFunc(cloned, func(a, b pluginapi.PluginToolSpec) int {
		return cmp.Compare(a.Name, b.Name)
	})
	byName := make(map[string]pluginapi.PluginToolSpec, len(cloned))
	for _, spec := range cloned {
		byName[spec.Name] = spec
	}
	return pinnedToolCatalog{schemaSHA256: schemaSHA, specs: cloned, byName: byName}
}

func cloneToolSpecs(specs []pluginapi.PluginToolSpec) []pluginapi.PluginToolSpec {
	out := make([]pluginapi.PluginToolSpec, len(specs))
	for i, s := range specs {
		out[i] = s
		if s.InputSchema != nil {
			out[i].InputSchema = maps.Clone(s.InputSchema)
		}
	}
	return out
}

func capUTF8Output(s string, maxBytes int) (string, bool, []string) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false, nil
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true, []string{fmt.Sprintf("egress: output truncated to %d bytes", maxBytes)}
}

func sanitizeStructuredMap(m map[string]any) (map[string]any, []string) {
	if len(m) == 0 {
		return nil, nil
	}
	var warnings []string
	out := make(map[string]any, len(m))
	for k, v := range m {
		ck, kw := SanitizeEgressText(k)
		warnings = append(warnings, kw...)
		cv, vw := sanitizeStructuredValue(v)
		warnings = append(warnings, vw...)
		out[ck] = cv
	}
	return out, dedupeStrings(warnings)
}

func sanitizeStructuredValue(v any) (any, []string) {
	switch typed := v.(type) {
	case string:
		return SanitizeEgressText(typed)
	case map[string]any:
		return sanitizeStructuredMap(typed)
	case []any:
		out := make([]any, len(typed))
		var warnings []string
		for i, elem := range typed {
			cv, ew := sanitizeStructuredValue(elem)
			out[i] = cv
			warnings = append(warnings, ew...)
		}
		return out, dedupeStrings(warnings)
	default:
		return v, nil
	}
}

func sanitizeSourceItem(item pluginapi.SourceItem) (pluginapi.SourceItem, []string) {
	var warnings []string
	clean := func(s string) string {
		c, w := SanitizeEgressText(s)
		warnings = append(warnings, w...)
		return c
	}
	item.URI = clean(item.URI)
	item.Title = clean(item.Title)
	item.MIMEType = clean(item.MIMEType)
	item.UpdatedAt = clean(item.UpdatedAt)
	item.Digest = clean(item.Digest)
	return item, dedupeStrings(warnings)
}

func sanitizeWarningSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, w := range in {
		clean, extra := SanitizeEgressText(w)
		if clean != "" {
			out = append(out, clean)
		}
		out = append(out, extra...)
	}
	return dedupeStrings(out)
}
