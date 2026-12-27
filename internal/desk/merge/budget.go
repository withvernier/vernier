package merge

import (
	"time"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/eval"
)

const DefaultMergeBudget = 300 * time.Second

// DefaultMergeGoMaxProcs bounds default CPU parallelism for A4 merge checks
// unless GOMAXPROCS or VRN_EVAL_GOMAXPROCS is explicitly configured.
const DefaultMergeGoMaxProcs = 2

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
