package openspec

import "vernier/internal/openspec/bootstrap"

type (
	BootstrapOptions          = bootstrap.BootstrapOptions
	BootstrapStack            = bootstrap.BootstrapStack
	BootstrapComponentSummary = bootstrap.BootstrapComponentSummary
	BootstrapOversizedFile    = bootstrap.BootstrapOversizedFile
	BootstrapDebtReport       = bootstrap.BootstrapDebtReport
	BootstrapResult           = bootstrap.BootstrapResult
	starterPolicyDoc          = bootstrap.StarterPolicyDoc
	starterDerivedRule        = bootstrap.StarterDerivedRule
)

// BootstrapArchitecture deterministically scans dir without LLM calls and generates a valid
// draft openspec/architecture.yaml, a starter .vernier/policy.yaml, and a baseline debt report.
func BootstrapArchitecture(dir string, opts BootstrapOptions) (BootstrapResult, error) {
	return bootstrap.BootstrapArchitecture(dir, opts)
}
