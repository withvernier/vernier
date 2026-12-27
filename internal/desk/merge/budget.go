package merge

import (
	"runtime"
	"time"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/eval"
)

const DefaultMergeBudget = 300 * time.Second

// DefaultMergeGoMaxProcs bounds default CPU parallelism for background prewarm
// A4 merge checks unless GOMAXPROCS or VRN_EVAL_GOMAXPROCS is explicitly set.
const DefaultMergeGoMaxProcs = 2

// AdaptiveMergeGoMaxProcs computes a recommended Go parallelism level for
// callers that opt into scaling foreground merge checks above DefaultMergeGoMaxProcs.
// Background prewarmers stay capped at DefaultMergeGoMaxProcs (2).
func AdaptiveMergeGoMaxProcs(cancelable bool) int {
	if cancelable {
		return DefaultMergeGoMaxProcs
	}
	return max(DefaultMergeGoMaxProcs, runtime.NumCPU()/2)
}

// Single and batch merge each materialize one final tree and check one suite.
// Preserve the old outer limit for policies without explicit durations. When a
// budget is supplied, even rules retaining their default need time to finish.
func OperationBudget(policy mergepolicy.Policy, derivedCommandTimeout time.Duration) time.Duration {
	explicit := policy.ChecksTimeout != 0
	checks := policy.ChecksTimeout.Duration()
	if checks == 0 {
		checks = eval.DefaultTimeout
	}
	total := checks + 30*time.Second
	for _, rule := range policy.DerivedArtifacts {
		d := rule.TimeoutSec.Duration()
		if d == 0 {
			d = derivedCommandTimeout
		} else {
			explicit = true
		}
		total += d
	}
	if !explicit {
		return DefaultMergeBudget
	}
	return max(DefaultMergeBudget, total)
}
