package merge

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// EnvStructuralMerge opts in to structural 3-way conflict resolution via mergiraf.
	// Disabled by default; accepted truthy values are 1, true, yes, and on (case-insensitive).
	EnvStructuralMerge = "VRN_STRUCTURAL_MERGE"

	// EnvMergirafBin optionally overrides the mergiraf executable path when opt-in is enabled.
	EnvMergirafBin = "VRN_MERGIRAF_BIN"
)

// StructuralResolver abstracts fail-safe per-file structural 3-way conflict resolution.
type StructuralResolver interface {
	Available() bool
	SupportsPath(relPath string) bool
	TryResolveFile(ctx context.Context, relPath string, base, ours, theirs []byte) (StructuralMergeResult, error)
}

// StructuralMergeSnapshot holds point-in-time atomic counters for structural merge attempts.
type StructuralMergeSnapshot struct {
	Attempts  int64 `json:"attempts"`
	Resolved  int64 `json:"resolved"`
	Fallbacks int64 `json:"fallbacks"`
	Errors    int64 `json:"errors"`
}

// StructuralMergeMetrics tracks thread-safe atomic counters for structural merge attempts.
type StructuralMergeMetrics struct {
	attempts  atomic.Int64
	resolved  atomic.Int64
	fallbacks atomic.Int64
	errors    atomic.Int64
}

var defaultStructuralMergeMetrics = NewStructuralMergeMetrics()

// NewStructuralMergeMetrics constructs an isolated metrics registry for structural merges.
func NewStructuralMergeMetrics() *StructuralMergeMetrics {
	return &StructuralMergeMetrics{}
}

// DefaultStructuralMergeMetrics returns the package-level metrics registry.
func DefaultStructuralMergeMetrics() *StructuralMergeMetrics {
	return defaultStructuralMergeMetrics
}

// Snapshot returns an atomic copy of all structural merge counters.
func (m *StructuralMergeMetrics) Snapshot() StructuralMergeSnapshot {
	if m == nil {
		return StructuralMergeSnapshot{}
	}
	return StructuralMergeSnapshot{
		Attempts:  m.attempts.Load(),
		Resolved:  m.resolved.Load(),
		Fallbacks: m.fallbacks.Load(),
		Errors:    m.errors.Load(),
	}
}

// ResetForTest zeroes all counters in the registry.
func (m *StructuralMergeMetrics) ResetForTest() {
	if m == nil {
		return
	}
	m.attempts.Store(0)
	m.resolved.Store(0)
	m.fallbacks.Store(0)
	m.errors.Store(0)
}

// RecordAttempt increments the structural merge attempt counter.
func (m *StructuralMergeMetrics) RecordAttempt() {
	if m != nil {
		m.attempts.Add(1)
	}
}

// RecordResolved increments the successful structural merge counter.
func (m *StructuralMergeMetrics) RecordResolved() {
	if m != nil {
		m.resolved.Add(1)
	}
}

// RecordFallback increments the fail-closed fallback counter.
func (m *StructuralMergeMetrics) RecordFallback() {
	if m != nil {
		m.fallbacks.Add(1)
	}
}

// RecordError increments the infrastructure or timeout error counter.
func (m *StructuralMergeMetrics) RecordError() {
	if m != nil {
		m.errors.Add(1)
	}
}

// IsStructuralMergeEnabled reports whether EnvStructuralMerge is explicitly enabled.
func IsStructuralMergeEnabled(envLookup func(string) string) bool {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	switch strings.ToLower(strings.TrimSpace(envLookup(EnvStructuralMerge))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// NewMergirafMerger creates an enabled mergiraf StructuralMerger with default extensions
// and a bounded execution timeout.
func NewMergirafMerger(binary string, timeout time.Duration) *StructuralMerger {
	cfg := DefaultStructuralMergeConfig()
	if trimmed := strings.TrimSpace(binary); trimmed != "" {
		cfg.Binary = trimmed
	}
	if timeout > 0 {
		cfg.Timeout = timeout
	}
	cfg.Enabled = true
	return NewStructuralMerger(cfg)
}

// ResolveOptInStructuralMerger resolves the opt-in mergiraf merger from environment and PATH.
// It returns nil when VRN_STRUCTURAL_MERGE is disabled or the binary cannot be found.
func ResolveOptInStructuralMerger(
	envLookup func(string) string,
	lookPath func(string) (string, error),
) *StructuralMerger {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	if !IsStructuralMergeEnabled(envLookup) {
		return nil
	}
	customLookPath := lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin := strings.TrimSpace(envLookup(EnvMergirafBin))
	if bin == "" {
		bin = StructuralToolMergiraf
	}
	resolvedPath, err := lookPath(bin)
	if err != nil {
		return nil
	}
	resolvedPath = strings.TrimSpace(resolvedPath)
	if resolvedPath == "" {
		return nil
	}
	merger := NewMergirafMerger(resolvedPath, DefaultStructuralMergeTimeout)
	if customLookPath != nil {
		merger.lookPath = func(file string) (string, error) {
			if file == resolvedPath {
				return resolvedPath, nil
			}
			return customLookPath(file)
		}
	}
	return merger
}

type structuralMergerCtxKey struct{}
type structuralMetricsCtxKey struct{}

type structuralMergerOverride struct {
	resolver StructuralResolver
}

// WithStructuralMerger attaches a per-call StructuralResolver override to ctx.
// Passing nil explicitly disables structural resolution for that call.
func WithStructuralMerger(ctx context.Context, resolver StructuralResolver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, structuralMergerCtxKey{}, structuralMergerOverride{resolver: resolver})
}

// WithStructuralMergeMetrics attaches an isolated StructuralMergeMetrics registry to ctx.
func WithStructuralMergeMetrics(ctx context.Context, metrics *StructuralMergeMetrics) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, structuralMetricsCtxKey{}, metrics)
}

func (r Engine) effectiveStructuralMerger(ctx context.Context) StructuralResolver {
	if ctx != nil {
		if override, ok := ctx.Value(structuralMergerCtxKey{}).(structuralMergerOverride); ok {
			return normalizeStructuralResolver(override.resolver)
		}
	}
	merger := ResolveOptInStructuralMerger(os.Getenv, exec.LookPath)
	if merger == nil {
		return nil
	}
	return merger
}

func effectiveStructuralMergeMetrics(ctx context.Context) *StructuralMergeMetrics {
	if ctx != nil {
		if m, ok := ctx.Value(structuralMetricsCtxKey{}).(*StructuralMergeMetrics); ok && m != nil {
			return m
		}
	}
	return DefaultStructuralMergeMetrics()
}

func normalizeStructuralResolver(resolver StructuralResolver) StructuralResolver {
	if resolver == nil {
		return nil
	}
	if sm, ok := resolver.(*StructuralMerger); ok && sm == nil {
		return nil
	}
	return resolver
}

type structuralResolveOutcome struct {
	resolved bool
	infraErr bool
}

func (r Engine) attemptStructuralResolve(
	ctx context.Context,
	targetSHA, sourceSHA string,
	mergeTreeOut []byte,
	resolver StructuralResolver,
	metrics *StructuralMergeMetrics,
) (string, bool) {
	resolver = normalizeStructuralResolver(resolver)
	if resolver == nil {
		return "", false
	}
	if sm, ok := resolver.(*StructuralMerger); ok && !sm.Enabled() {
		return "", false
	}
	metrics.RecordAttempt()

	conflictTreeOID, conflictPaths, ok := parseMergeTreeConflictOutput(mergeTreeOut)
	if !ok {
		metrics.RecordFallback()
		metrics.RecordError()
		return "", false
	}

	resolvedOID, outcome := r.tryStructuralResolveTree(ctx, targetSHA, sourceSHA, conflictTreeOID, conflictPaths, resolver)
	if outcome.resolved {
		metrics.RecordResolved()
		return resolvedOID, true
	}
	metrics.RecordFallback()
	if outcome.infraErr {
		metrics.RecordError()
	}
	return "", false
}

func (r Engine) tryStructuralResolveTree(
	ctx context.Context,
	targetSHA, sourceSHA, conflictTreeOID string,
	conflictPaths []string,
	resolver StructuralResolver,
) (string, structuralResolveOutcome) {
	if resolver == nil || len(conflictPaths) == 0 {
		return "", structuralResolveOutcome{}
	}
	if !resolver.Available() {
		return "", structuralResolveOutcome{infraErr: true}
	}
	for _, relPath := range conflictPaths {
		if !safeStructuralRelPath(relPath) || !resolver.SupportsPath(relPath) {
			return "", structuralResolveOutcome{}
		}
	}
	baseSHA, ok := r.uniqueMergeBase(ctx, targetSHA, sourceSHA)
	if !ok {
		return "", structuralResolveOutcome{}
	}

	resolved := make([]resolvedTreeBlob, 0, len(conflictPaths))
	for _, relPath := range conflictPaths {
		item, resolvedOK, infraErr := r.resolveOneConflictBlob(ctx, baseSHA, targetSHA, sourceSHA, relPath, resolver)
		if !resolvedOK {
			return "", structuralResolveOutcome{infraErr: infraErr}
		}
		resolved = append(resolved, item)
	}
	treeOID, ok := r.writeResolvedMergeTree(ctx, conflictTreeOID, resolved)
	if !ok {
		return "", structuralResolveOutcome{infraErr: true}
	}
	return treeOID, structuralResolveOutcome{resolved: true}
}

func (r Engine) resolveOneConflictBlob(
	ctx context.Context,
	baseSHA, targetSHA, sourceSHA, relPath string,
	resolver StructuralResolver,
) (resolvedTreeBlob, bool, bool) {
	oursMode, oursOID, oursFound, oursOK := r.readTreeBlobEntry(ctx, targetSHA, relPath)
	theirsMode, theirsOID, theirsFound, theirsOK := r.readTreeBlobEntry(ctx, sourceSHA, relPath)
	if !oursOK || !theirsOK {
		return resolvedTreeBlob{}, false, true
	}
	if !oursFound || !theirsFound || oursMode != theirsMode {
		return resolvedTreeBlob{}, false, false
	}
	_, baseOID, baseFound, baseOK := r.readTreeBlobEntry(ctx, baseSHA, relPath)
	if !baseOK {
		return resolvedTreeBlob{}, false, true
	}

	var baseBytes []byte
	if baseFound {
		var err error
		baseBytes, err = r.Raw(ctx, "cat-file", "blob", baseOID)
		if err != nil {
			return resolvedTreeBlob{}, false, true
		}
	}
	oursBytes, err := r.Raw(ctx, "cat-file", "blob", oursOID)
	if err != nil {
		return resolvedTreeBlob{}, false, true
	}
	theirsBytes, err := r.Raw(ctx, "cat-file", "blob", theirsOID)
	if err != nil {
		return resolvedTreeBlob{}, false, true
	}

	res, err := resolver.TryResolveFile(ctx, relPath, baseBytes, oursBytes, theirsBytes)
	if err != nil {
		return resolvedTreeBlob{}, false, true
	}
	if !res.Resolved {
		return resolvedTreeBlob{}, false, isStructuralInfraFallback(res.FallbackReason)
	}
	if !validateStructuralOutput(res.Content, baseBytes, oursBytes, theirsBytes) {
		return resolvedTreeBlob{}, false, true
	}
	return resolvedTreeBlob{path: relPath, mode: oursMode, content: res.Content}, true, false
}

func isStructuralInfraFallback(reason string) bool {
	switch reason {
	case FallbackTimeout, FallbackError, FallbackInvalidOutput, FallbackUnavailable:
		return true
	default:
		return false
	}
}
