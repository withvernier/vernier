package merge

import (
	"context"
	"errors"
	"math"
	"path"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

const (
	// RiskLevelLow indicates a batch is safe to merge together without splitting.
	RiskLevelLow = "low"
	// RiskLevelElevated indicates moderate blast radius or sensitive touch points.
	RiskLevelElevated = "elevated"
	// RiskLevelHigh indicates high failure or regression risk for a combined batch.
	RiskLevelHigh = "high"

	defaultMaxBatchRisk      = 0.60
	defaultMaxBatchFiles     = 30
	defaultMaxBatchSize      = 6
	defaultElevatedThreshold = 0.35
	defaultHighThreshold     = 0.65

	riskFileScale     = 30.0
	riskPackageScale  = 8.0
	riskHighFileScale = 3.0
	riskBatchScale    = 10.0
	riskOverlapScale  = 2.0

	riskWeightFiles    = 0.28
	riskWeightPackages = 0.20
	riskWeightHighRisk = 0.40
	riskWeightSize     = 0.07
	riskWeightOverlap  = 0.05
)

var (
	// ErrNilBisectProbe is returned when BisectBatch is called without a probe function.
	ErrNilBisectProbe = errors.New("bisect probe function is required")
	// ErrBisectProbeLimit is returned when BisectOptions.MaxProbes is exhausted.
	ErrBisectProbeLimit = errors.New("bisect probe limit exceeded")
)

// DefaultHighRiskZones returns path zones that elevate batch merge risk.
func DefaultHighRiskZones() []string {
	return []string{
		"openspec/",
		"docs/adr/",
		"sql/migrations/",
		"security/",
		"eval/",
		"transaction/",
		"testguard/",
	}
}

// BatchPlan associates an integration plan with its changed repository paths
// for batch-level risk diagnostics and safe sub-batch partitioning.
type BatchPlan struct {
	Plan  gitcheck.Integration `json:"plan"`
	Files []string             `json:"files,omitempty"`
}

// BatchRiskConfig controls batch-level risk scoring and sub-batch partitioning limits.
type BatchRiskConfig struct {
	MaxBatchRisk      float64  `json:"maxBatchRisk,omitempty"`
	MaxBatchFiles     int      `json:"maxBatchFiles,omitempty"`
	MaxBatchSize      int      `json:"maxBatchSize,omitempty"`
	ElevatedThreshold float64  `json:"elevatedThreshold,omitempty"`
	HighThreshold     float64  `json:"highThreshold,omitempty"`
	HighRiskZones     []string `json:"highRiskZones,omitempty"`
}

// DefaultBatchRiskConfig returns conservative BLRD thresholds for merge batching.
func DefaultBatchRiskConfig() BatchRiskConfig {
	return BatchRiskConfig{
		MaxBatchRisk:      defaultMaxBatchRisk,
		MaxBatchFiles:     defaultMaxBatchFiles,
		MaxBatchSize:      defaultMaxBatchSize,
		ElevatedThreshold: defaultElevatedThreshold,
		HighThreshold:     defaultHighThreshold,
		HighRiskZones:     DefaultHighRiskZones(),
	}
}

func (c BatchRiskConfig) normalized() BatchRiskConfig {
	out := c
	if out.MaxBatchRisk <= 0 {
		out.MaxBatchRisk = defaultMaxBatchRisk
	}
	if out.MaxBatchRisk > 1 {
		out.MaxBatchRisk = 1
	}
	if out.MaxBatchFiles <= 0 {
		out.MaxBatchFiles = defaultMaxBatchFiles
	}
	if out.MaxBatchSize <= 0 {
		out.MaxBatchSize = defaultMaxBatchSize
	}
	if out.ElevatedThreshold <= 0 {
		out.ElevatedThreshold = defaultElevatedThreshold
	}
	if out.HighThreshold <= 0 {
		out.HighThreshold = defaultHighThreshold
	}
	if out.HighThreshold < out.ElevatedThreshold {
		out.HighThreshold = out.ElevatedThreshold
	}
	rawZones := out.HighRiskZones
	if len(rawZones) == 0 {
		rawZones = DefaultHighRiskZones()
	}
	zones := make([]string, 0, len(rawZones))
	for _, z := range rawZones {
		nz := normalizeZone(z)
		if nz != "" && !slices.Contains(zones, nz) {
			zones = append(zones, nz)
		}
	}
	out.HighRiskZones = zones
	return out
}

// BatchRiskProfile summarizes batch-level risk diagnostics (BLRD) across a set of plans.
type BatchRiskProfile struct {
	BatchSize        int      `json:"batchSize"`
	TotalFiles       int      `json:"totalFiles"`
	DistinctPackages int      `json:"distinctPackages"`
	HighRiskFiles    int      `json:"highRiskFiles"`
	OverlapFiles     int      `json:"overlapFiles"`
	HighRiskPaths    []string `json:"highRiskPaths,omitempty"`
	RiskScore        float64  `json:"riskScore"`
	RiskLevel        string   `json:"riskLevel"`
}

// SafeSubBatch is one deterministic, order-preserving partition of a merge batch.
type SafeSubBatch struct {
	Index        int              `json:"index"`
	Plans        []BatchPlan      `json:"plans"`
	Risk         BatchRiskProfile `json:"risk"`
	ExceedsLimit bool             `json:"exceedsLimit,omitempty"`
}

// EvaluateBatchRisk computes the normalized BLRD profile for plans under cfg.
func EvaluateBatchRisk(plans []BatchPlan, cfg BatchRiskConfig) BatchRiskProfile {
	normCfg := cfg.normalized()
	profile := BatchRiskProfile{
		BatchSize: len(plans),
		RiskLevel: RiskLevelLow,
	}
	if len(plans) == 0 {
		return profile
	}

	fileOwners := make(map[string]int)
	packages := make(map[string]struct{})
	highRiskSet := make(map[string]struct{})

	for _, bp := range plans {
		seenInPlan := make(map[string]struct{}, len(bp.Files))
		for _, raw := range bp.Files {
			clean := normalizeRepoPath(raw)
			if clean == "" {
				continue
			}
			if _, dup := seenInPlan[clean]; dup {
				continue
			}
			seenInPlan[clean] = struct{}{}
			fileOwners[clean]++
			packages[packageOfPath(clean)] = struct{}{}
			if isHighRiskPath(clean, normCfg.HighRiskZones) {
				highRiskSet[clean] = struct{}{}
			}
		}
	}

	profile.TotalFiles = len(fileOwners)
	profile.DistinctPackages = len(packages)
	profile.HighRiskFiles = len(highRiskSet)
	for _, count := range fileOwners {
		if count > 1 {
			profile.OverlapFiles++
		}
	}
	if len(highRiskSet) > 0 {
		profile.HighRiskPaths = make([]string, 0, len(highRiskSet))
		for p := range highRiskSet {
			profile.HighRiskPaths = append(profile.HighRiskPaths, p)
		}
		slices.Sort(profile.HighRiskPaths)
	}

	score := riskWeightFiles*clamp01(float64(profile.TotalFiles)/riskFileScale) +
		riskWeightPackages*clamp01(float64(profile.DistinctPackages)/riskPackageScale) +
		riskWeightHighRisk*clamp01(float64(profile.HighRiskFiles)/riskHighFileScale) +
		riskWeightSize*clamp01(float64(profile.BatchSize)/riskBatchScale) +
		riskWeightOverlap*clamp01(float64(profile.OverlapFiles)/riskOverlapScale)
	profile.RiskScore = math.Round(clamp01(score)*10000) / 10000

	switch {
	case profile.RiskScore >= normCfg.HighThreshold:
		profile.RiskLevel = RiskLevelHigh
	case profile.RiskScore >= normCfg.ElevatedThreshold:
		profile.RiskLevel = RiskLevelElevated
	default:
		profile.RiskLevel = RiskLevelLow
	}
	return profile
}

// PartitionSafeBatches deterministically splits plans into priority-preserving sub-batches
// bounded by cfg.MaxBatchRisk, cfg.MaxBatchFiles, and cfg.MaxBatchSize. A single candidate
// is never split; if it exceeds limits on its own, its sub-batch is flagged ExceedsLimit.
func PartitionSafeBatches(plans []BatchPlan, cfg BatchRiskConfig) []SafeSubBatch {
	if len(plans) == 0 {
		return nil
	}
	normCfg := cfg.normalized()
	var batches []SafeSubBatch
	current := make([]BatchPlan, 0, min(len(plans), normCfg.MaxBatchSize))

	flush := func() {
		if len(current) == 0 {
			return
		}
		chunk := cloneBatchPlans(current)
		risk := EvaluateBatchRisk(chunk, normCfg)
		batches = append(batches, SafeSubBatch{
			Index:        len(batches),
			Plans:        chunk,
			Risk:         risk,
			ExceedsLimit: exceedsBatchLimits(len(chunk), risk, normCfg),
		})
		current = current[:0]
	}

	for _, bp := range plans {
		if len(current) == 0 {
			current = append(current, bp)
			continue
		}
		if len(current)+1 > normCfg.MaxBatchSize {
			flush()
			current = append(current, bp)
			continue
		}
		candidate := append(current, bp)
		risk := EvaluateBatchRisk(candidate, normCfg)
		if exceedsBatchLimits(len(candidate), risk, normCfg) {
			flush()
			current = append(current, bp)
			continue
		}
		current = candidate
	}
	flush()
	return batches
}

func exceedsBatchLimits(size int, risk BatchRiskProfile, cfg BatchRiskConfig) bool {
	return size > cfg.MaxBatchSize ||
		risk.TotalFiles > cfg.MaxBatchFiles ||
		risk.RiskScore > cfg.MaxBatchRisk
}

func cloneBatchPlans(plans []BatchPlan) []BatchPlan {
	out := make([]BatchPlan, len(plans))
	for i, p := range plans {
		out[i] = BatchPlan{
			Plan:  p.Plan,
			Files: slices.Clone(p.Files),
		}
	}
	return out
}

func normalizeRepoPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.HasPrefix(s, "./") || strings.HasPrefix(s, "/") {
		s = strings.TrimPrefix(s, "./")
		s = strings.TrimPrefix(s, "/")
	}
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func normalizeZone(raw string) string {
	cleaned := normalizeRepoPath(raw)
	if cleaned == "" {
		return ""
	}
	return strings.ToLower(cleaned) + "/"
}

func packageOfPath(cleanPath string) string {
	dir := path.Dir(cleanPath)
	if dir == "" {
		return "."
	}
	return dir
}

func isHighRiskPath(cleanPath string, zones []string) bool {
	lower := strings.ToLower(cleanPath)
	for _, zone := range zones {
		if strings.HasPrefix(lower, zone) || strings.Contains(lower, "/"+zone) {
			return true
		}
	}
	return false
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// BisectProbe verifies whether a candidate subset passes checks (true) or fails (false).
// A non-nil error indicates cancellation or an operational error and stops bisection.
type BisectProbe[T any] func(ctx context.Context, subset []T) (bool, error)

// BisectOptions configures speculative binary batch bisection.
type BisectOptions struct {
	// InitialFailed skips probing the whole batch when the caller already observed it fail.
	InitialFailed bool
	// MaxProbes bounds the number of probe calls (0 means unlimited).
	MaxProbes int
}

// BisectResult holds the deterministic classification produced by BisectBatch.
type BisectResult[T any] struct {
	// Passed holds candidates proven healthy and ready to merge, in original order.
	// Whenever Passed is non-empty, probe(ctx, Passed) is guaranteed to have returned true.
	Passed []T
	// Culprits holds individually failing candidates, in original order.
	Culprits []T
	// Sequential holds individually passing sub-batches whose combination failed
	// due to an interaction conflict and should be merged sequentially.
	Sequential [][]T
	// InteractionConflict reports that individually passing subsets failed when
	// combined into a single batch.
	InteractionConflict bool
	// ProbeCount is the total number of probe executions performed.
	ProbeCount int
}

// BisectBatch runs deterministic speculative binary bisection (SubmitQueue / Delta Debugging)
// over an ordered batch of candidates to isolate failing culprits in O(log N) probes while
// verifying that the final combined Passed set passes probe before returning it.
func BisectBatch[T any](
	ctx context.Context,
	candidates []T,
	probe BisectProbe[T],
	opts BisectOptions,
) (BisectResult[T], error) {
	var res BisectResult[T]
	if len(candidates) == 0 {
		return res, nil
	}
	if probe == nil {
		return res, ErrNilBisectProbe
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	b := &batchBisector[T]{
		ctx:   ctx,
		probe: probe,
		opts:  opts,
		res:   &res,
	}
	if !opts.InitialFailed {
		ok, err := b.runProbe(candidates)
		if err != nil {
			return res, err
		}
		if ok {
			res.Passed = slices.Clone(candidates)
			return res, nil
		}
	}
	if err := b.bisectFailing(candidates); err != nil {
		return res, err
	}
	if err := b.verifyPassedChunks(); err != nil {
		return res, err
	}
	return res, nil
}

type batchBisector[T any] struct {
	ctx          context.Context
	probe        BisectProbe[T]
	opts         BisectOptions
	res          *BisectResult[T]
	passedChunks [][]T
}

func (b *batchBisector[T]) runProbe(subset []T) (bool, error) {
	if err := b.ctx.Err(); err != nil {
		return false, err
	}
	if b.opts.MaxProbes > 0 && b.res.ProbeCount >= b.opts.MaxProbes {
		return false, ErrBisectProbeLimit
	}
	b.res.ProbeCount++
	ok, err := b.probe(b.ctx, slices.Clone(subset))
	if err != nil {
		return false, err
	}
	if ctxErr := b.ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	return ok, nil
}

func (b *batchBisector[T]) bisectFailing(subset []T) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	if len(subset) == 0 {
		return nil
	}
	if len(subset) == 1 {
		b.res.Culprits = append(b.res.Culprits, subset[0])
		return nil
	}

	mid := len(subset) / 2
	left := subset[:mid]
	right := subset[mid:]

	leftOK, err := b.runProbe(left)
	if err != nil {
		return err
	}
	rightOK, err := b.runProbe(right)
	if err != nil {
		return err
	}

	switch {
	case leftOK && rightOK:
		b.res.InteractionConflict = true
		b.res.Sequential = append(b.res.Sequential, slices.Clone(left), slices.Clone(right))
		return nil
	case leftOK && !rightOK:
		b.passedChunks = append(b.passedChunks, slices.Clone(left))
		return b.bisectFailing(right)
	case !leftOK && rightOK:
		if err := b.bisectFailing(left); err != nil {
			return err
		}
		b.passedChunks = append(b.passedChunks, slices.Clone(right))
		return nil
	default:
		if err := b.bisectFailing(left); err != nil {
			return err
		}
		return b.bisectFailing(right)
	}
}

func (b *batchBisector[T]) verifyPassedChunks() error {
	switch len(b.passedChunks) {
	case 0:
		b.res.Passed = nil
		return nil
	case 1:
		b.res.Passed = b.passedChunks[0]
		return nil
	default:
		combined := flattenChunks(b.passedChunks)
		ok, err := b.runProbe(combined)
		if err != nil {
			b.res.Passed = nil
			return err
		}
		if ok {
			b.res.Passed = combined
			return nil
		}
		b.res.Passed = nil
		b.res.InteractionConflict = true
		return b.bisectConflictingChunks(b.passedChunks)
	}
}

func (b *batchBisector[T]) bisectConflictingChunks(chunks [][]T) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	switch len(chunks) {
	case 0:
		return nil
	case 1:
		b.res.Sequential = append(b.res.Sequential, slices.Clone(chunks[0]))
		return nil
	case 2:
		b.res.Sequential = append(b.res.Sequential, slices.Clone(chunks[0]), slices.Clone(chunks[1]))
		return nil
	}

	mid := len(chunks) / 2
	leftChunks := chunks[:mid]
	rightChunks := chunks[mid:]

	leftFlat, leftOK, err := b.probeChunkGroup(leftChunks)
	if err != nil {
		return err
	}
	rightFlat, rightOK, err := b.probeChunkGroup(rightChunks)
	if err != nil {
		return err
	}

	switch {
	case leftOK && rightOK:
		b.res.Sequential = append(b.res.Sequential, leftFlat, rightFlat)
		return nil
	case leftOK && !rightOK:
		b.res.Sequential = append(b.res.Sequential, leftFlat)
		return b.bisectConflictingChunks(rightChunks)
	case !leftOK && rightOK:
		if err := b.bisectConflictingChunks(leftChunks); err != nil {
			return err
		}
		b.res.Sequential = append(b.res.Sequential, rightFlat)
		return nil
	default:
		if err := b.bisectConflictingChunks(leftChunks); err != nil {
			return err
		}
		return b.bisectConflictingChunks(rightChunks)
	}
}

func (b *batchBisector[T]) probeChunkGroup(chunks [][]T) ([]T, bool, error) {
	if len(chunks) == 1 {
		return slices.Clone(chunks[0]), true, nil
	}
	combined := flattenChunks(chunks)
	ok, err := b.runProbe(combined)
	if err != nil {
		return nil, false, err
	}
	return combined, ok, nil
}

func flattenChunks[T any](chunks [][]T) []T {
	total := 0
	for _, chunk := range chunks {
		total += len(chunk)
	}
	out := make([]T, 0, total)
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out
}
