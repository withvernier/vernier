package merge

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/runtimeconfig"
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

func effectiveGitConfig() runtimeconfig.Git {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Git
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		LookupEnv: filteredGitMergeEnvLookup,
	}); err == nil {
		return snap.Config.Git
	}
	return runtimeconfig.Git{}
}

func filteredGitMergeEnvLookup(key string) (string, bool) {
	if key != EnvStructuralMerge && key != EnvMergirafBin {
		return "", false
	}
	prefix := key + "="
	for _, entry := range os.Environ() {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			if strings.TrimSpace(val) == "" {
				return "", false
			}
			return val, true
		}
	}
	return "", false
}

// IsStructuralMergeEnabled reports whether structural 3-way merge is explicitly enabled.
func IsStructuralMergeEnabled(envLookup func(string) string) bool {
	if envLookup == nil {
		return effectiveGitConfig().StructuralMerge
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

// ResolveOptInStructuralMergerFromConfig resolves the opt-in mergiraf merger from typed runtimeconfig.Git.
// It returns nil when StructuralMerge is disabled or the binary cannot be found.
func ResolveOptInStructuralMergerFromConfig(
	cfg runtimeconfig.Git,
	lookPath func(string) (string, error),
) *StructuralMerger {
	if !cfg.StructuralMerge {
		return nil
	}
	return resolveStructuralMergerBinary(cfg.MergirafBin, lookPath)
}

func resolveStructuralMergerBinary(rawBin string, lookPath func(string) (string, error)) *StructuralMerger {
	customLookPath := lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin := strings.TrimSpace(rawBin)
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

// ResolveOptInStructuralMerger resolves the opt-in mergiraf merger from envLookup (or runtimeconfig when nil) and PATH.
// It returns nil when VRN_STRUCTURAL_MERGE is disabled or the binary cannot be found.
func ResolveOptInStructuralMerger(
	envLookup func(string) string,
	lookPath func(string) (string, error),
) *StructuralMerger {
	if envLookup == nil {
		return ResolveOptInStructuralMergerFromConfig(effectiveGitConfig(), lookPath)
	}
	if !IsStructuralMergeEnabled(envLookup) {
		return nil
	}
	return resolveStructuralMergerBinary(envLookup(EnvMergirafBin), lookPath)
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
	merger := ResolveOptInStructuralMergerFromConfig(effectiveGitConfig(), exec.LookPath)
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

	var (
		stagesLoaded bool
		stagesOK     bool
		stagesByPath map[string]mergeTreeConflictStages
	)
	loadStages := func() (map[string]mergeTreeConflictStages, bool) {
		if !stagesLoaded {
			stagesByPath, stagesOK = r.readMergeTreeConflictStages(ctx, targetSHA, sourceSHA, conflictTreeOID, conflictPaths)
			stagesLoaded = true
		}
		return stagesByPath, stagesOK
	}

	inputs := make([]mergeTreeConflictStages, len(conflictPaths))
	for i, relPath := range conflictPaths {
		stages, resolvable, infraErr := r.resolveConflictBlobInputs(ctx, baseSHA, targetSHA, sourceSHA, relPath, loadStages)
		if !resolvable {
			return "", structuralResolveOutcome{infraErr: infraErr}
		}
		inputs[i] = stages
	}

	resolved := make([]resolvedTreeBlob, 0, len(conflictPaths))
	for i, relPath := range conflictPaths {
		item, resolvedOK, infraErr := r.resolveOneConflictBlob(ctx, relPath, inputs[i], resolver)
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

type mergeTreeStageBlob struct {
	mode string
	oid  string
}

type mergeTreeConflictStages struct {
	base   mergeTreeStageBlob
	ours   mergeTreeStageBlob
	theirs mergeTreeStageBlob
	has1   bool
	has2   bool
	has3   bool
}

func (s mergeTreeConflictStages) isThreeWayRegularBlob() bool {
	return s.has1 && s.has2 && s.has3 &&
		isRegularBlobMode(s.base.mode) &&
		isRegularBlobMode(s.ours.mode) &&
		isRegularBlobMode(s.theirs.mode) &&
		s.ours.mode == s.theirs.mode
}

func isRegularBlobMode(mode string) bool {
	return mode == "100644" || mode == "100755"
}

// resolveConflictBlobInputs resolves the 3-way base/ours/theirs blob entries for relPath.
// When relPath is missing from any commit tree (such as after a rename), it falls back to
// git merge-tree conflict stages and refuses to synthesize an empty base if stage 1 is absent.
func (r Engine) resolveConflictBlobInputs(
	ctx context.Context,
	baseSHA, targetSHA, sourceSHA, relPath string,
	loadStages func() (map[string]mergeTreeConflictStages, bool),
) (mergeTreeConflictStages, bool, bool) {
	oursMode, oursOID, oursFound, oursOK := r.readTreeBlobEntry(ctx, targetSHA, relPath)
	theirsMode, theirsOID, theirsFound, theirsOK := r.readTreeBlobEntry(ctx, sourceSHA, relPath)
	if !oursOK || !theirsOK {
		return mergeTreeConflictStages{}, false, true
	}
	if oursFound && theirsFound && oursMode != theirsMode {
		return mergeTreeConflictStages{}, false, false
	}
	baseMode, baseOID, baseFound, baseOK := r.readTreeBlobEntry(ctx, baseSHA, relPath)
	if !baseOK {
		return mergeTreeConflictStages{}, false, true
	}
	if oursFound && theirsFound && baseFound {
		return mergeTreeConflictStages{
			base:   mergeTreeStageBlob{mode: baseMode, oid: baseOID},
			ours:   mergeTreeStageBlob{mode: oursMode, oid: oursOID},
			theirs: mergeTreeStageBlob{mode: theirsMode, oid: theirsOID},
			has1:   true,
			has2:   true,
			has3:   true,
		}, true, false
	}

	stagesByPath, ok := loadStages()
	if !ok {
		return mergeTreeConflictStages{}, false, true
	}
	stageEntry, ok := stagesByPath[relPath]
	if !ok {
		return mergeTreeConflictStages{}, false, true
	}
	if !stageEntry.isThreeWayRegularBlob() {
		return mergeTreeConflictStages{}, false, false
	}
	return stageEntry, true, false
}

func (r Engine) readMergeTreeConflictStages(
	ctx context.Context,
	targetSHA, sourceSHA, expectedTreeOID string,
	conflictPaths []string,
) (map[string]mergeTreeConflictStages, bool) {
	args, err := r.isolatedMergeConfigArgs(ctx)
	if err != nil {
		return nil, false
	}
	args = append(args, "merge-tree", "--write-tree", "--no-messages", "-z", targetSHA, sourceSHA)

	cmd := r.Command(ctx, args...)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := gitcmd.CommandOutput(ctx, cmd)
	if err == nil {
		return nil, false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return nil, false
	}
	return parseMergeTreeConflictStages(out, expectedTreeOID, conflictPaths)
}

func parseMergeTreeConflictStages(
	out []byte,
	expectedTreeOID string,
	conflictPaths []string,
) (map[string]mergeTreeConflictStages, bool) {
	parts := bytes.Split(out, []byte{0})
	if len(parts) == 0 || string(parts[0]) != expectedTreeOID {
		return nil, false
	}
	stagesByPath := make(map[string]mergeTreeConflictStages, len(conflictPaths))
	for _, raw := range parts[1:] {
		if len(raw) == 0 {
			continue
		}
		path, stage, blob, ok := parseMergeTreeStageEntry(string(raw))
		if !ok {
			return nil, false
		}
		entry := stagesByPath[path]
		if !assignMergeTreeStage(&entry, stage, blob) {
			return nil, false
		}
		stagesByPath[path] = entry
	}
	if len(stagesByPath) != len(conflictPaths) {
		return nil, false
	}
	for _, relPath := range conflictPaths {
		if _, ok := stagesByPath[relPath]; !ok {
			return nil, false
		}
	}
	return stagesByPath, true
}

func parseMergeTreeStageEntry(raw string) (path, stage string, blob mergeTreeStageBlob, ok bool) {
	meta, path, splitOK := strings.Cut(raw, "\t")
	if !splitOK || path == "" {
		return "", "", mergeTreeStageBlob{}, false
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 {
		return "", "", mergeTreeStageBlob{}, false
	}
	mode, oid, stage := fields[0], fields[1], fields[2]
	if !gitcmd.SHAPattern.MatchString(oid) {
		return "", "", mergeTreeStageBlob{}, false
	}
	return path, stage, mergeTreeStageBlob{mode: mode, oid: oid}, true
}

func assignMergeTreeStage(entry *mergeTreeConflictStages, stage string, blob mergeTreeStageBlob) bool {
	switch stage {
	case "1":
		if entry.has1 {
			return false
		}
		entry.base = blob
		entry.has1 = true
		return true
	case "2":
		if entry.has2 {
			return false
		}
		entry.ours = blob
		entry.has2 = true
		return true
	case "3":
		if entry.has3 {
			return false
		}
		entry.theirs = blob
		entry.has3 = true
		return true
	default:
		return false
	}
}

func (r Engine) resolveOneConflictBlob(
	ctx context.Context,
	relPath string,
	stages mergeTreeConflictStages,
	resolver StructuralResolver,
) (resolvedTreeBlob, bool, bool) {
	baseBytes, err := r.Raw(ctx, "cat-file", "blob", stages.base.oid)
	if err != nil {
		return resolvedTreeBlob{}, false, true
	}
	oursBytes, err := r.Raw(ctx, "cat-file", "blob", stages.ours.oid)
	if err != nil {
		return resolvedTreeBlob{}, false, true
	}
	theirsBytes, err := r.Raw(ctx, "cat-file", "blob", stages.theirs.oid)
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
	return resolvedTreeBlob{path: relPath, mode: stages.ours.mode, content: res.Content}, true, false
}

func isStructuralInfraFallback(reason string) bool {
	switch reason {
	case FallbackTimeout, FallbackError, FallbackInvalidOutput, FallbackUnavailable:
		return true
	default:
		return false
	}
}
