// Package factsheet builds a fast, diff-first Commit Fact Sheet summarizing
// unwired symbols/routes/SQL, package impact vs evaluation coverage, public
// surface and side-effect deltas, and contradictions in commit/submit claims.
package factsheet

import "time"

const (
	// DefaultTimeout is the hard fail-open time cap for Build.
	DefaultTimeout = 1500 * time.Millisecond
	// MaxSurfaceDelta bounds the number of detailed public surface entries returned.
	MaxSurfaceDelta = 30
)

// EvalOutcomeInput describes one evaluation command or package run recorded for a commit.
type EvalOutcomeInput struct {
	Command      string   `json:"command,omitempty"`
	Packages     []string `json:"packages,omitempty"`
	Passed       bool     `json:"passed"`
	TestsRun     int      `json:"tests_run,omitempty"`
	TestsPassed  int      `json:"tests_passed,omitempty"`
	TestsFailed  int      `json:"tests_failed,omitempty"`
	TestsSkipped int      `json:"tests_skipped,omitempty"`
}

// Input configures Commit Fact Sheet construction for a base..head commit range.
type Input struct {
	RepoDir      string             `json:"repo_dir"`
	BaseSHA      string             `json:"base_sha"`
	HeadSHA      string             `json:"head_sha"`
	Body         string             `json:"body,omitempty"`
	EvalOutcomes []EvalOutcomeInput `json:"eval_outcomes,omitempty"`
	Provenance   *ProvenanceInput   `json:"provenance,omitempty"`
	Timeout      time.Duration      `json:"timeout,omitempty"`
}

// FactSheet is the structured diff-first verification report for a commit range.
type FactSheet struct {
	BaseSHA          string            `json:"base_sha"`
	HeadSHA          string            `json:"head_sha"`
	DurationMs       int64             `json:"duration_ms"`
	Incomplete       bool              `json:"incomplete,omitempty"`
	IncompleteReason string            `json:"incomplete_reason,omitempty"`
	Summary          Summary           `json:"summary"`
	UnwiredExports   []UnwiredExport   `json:"unwired_exports,omitempty"`
	UnwiredRoutes    []UnwiredRoute    `json:"unwired_routes,omitempty"`
	UnwiredSQL       []UnwiredSQL      `json:"unwired_sql,omitempty"`
	ImpactEval       ImpactEvalReport  `json:"impact_eval"`
	Surface          SurfaceDelta      `json:"surface"`
	SideEffects      []SideEffectHit   `json:"side_effects,omitempty"`
	Claims           []ClaimMismatch   `json:"claims,omitempty"`
	Provenance       *ProvenanceReport `json:"provenance,omitempty"`
}

// Summary holds aggregate counters across all Commit Fact Sheet sections.
type Summary struct {
	FilesChanged        int `json:"files_changed"`
	FilesAdded          int `json:"files_added"`
	FilesModified       int `json:"files_modified"`
	FilesDeleted        int `json:"files_deleted"`
	UnwiredExports      int `json:"unwired_exports"`
	TestOnlyExports     int `json:"test_only_exports"`
	UnwiredRoutes       int `json:"unwired_routes"`
	UnwiredSQL          int `json:"unwired_sql"`
	UnevaluatedPkgs     int `json:"unevaluated_packages"`
	SurfaceChanges      int `json:"surface_changes"`
	SideEffectHits      int `json:"side_effect_hits"`
	ClaimMismatches     int `json:"claim_mismatches"`
	UnobservedDiffFiles int `json:"unobserved_diff_files,omitempty"`
}

// UnwiredExport reports a newly exported symbol with zero production callers.
type UnwiredExport struct {
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Symbol   string `json:"symbol"`
	Kind     string `json:"kind"`
	Status   string `json:"status"` // "unwired" or "test_only"
	ProdRefs int    `json:"prod_refs"`
	TestRefs int    `json:"test_refs"`
}

// UnwiredRoute reports a newly registered HTTP route with zero production clients.
type UnwiredRoute struct {
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

// UnwiredSQL reports a newly added SQL table or sqlc query with zero production references.
type UnwiredSQL struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind"` // "sql_table" or "sqlc_query"
	Name string `json:"name"`
}

// ManifestDelta summarizes dependency or toolchain changes in go.mod or package.json.
type ManifestDelta struct {
	File         string   `json:"file"`
	ModuleWide   bool     `json:"module_wide,omitempty"`
	AddedDeps    []string `json:"added_deps,omitempty"`
	RemovedDeps  []string `json:"removed_deps,omitempty"`
	ChangedDeps  []string `json:"changed_deps,omitempty"`
	AffectedPkgs []string `json:"affected_pkgs,omitempty"`
}

// ImpactEvalReport compares changed and downstream packages against recorded evaluations.
type ImpactEvalReport struct {
	ChangedPackages               []string        `json:"changed_packages,omitempty"`
	DownstreamPackages            []string        `json:"downstream_packages,omitempty"`
	EvaluatedPackages             []string        `json:"evaluated_packages,omitempty"`
	UnevaluatedChangedPackages    []string        `json:"unevaluated_changed_packages,omitempty"`
	UnevaluatedDownstreamPackages []string        `json:"unevaluated_downstream_packages,omitempty"`
	ManifestDeltas                []ManifestDelta `json:"manifest_deltas,omitempty"`
	ManifestChangesUnevaluated    []string        `json:"manifest_changes_unevaluated,omitempty"`
}

// SurfaceChange describes one exported symbol addition, removal, or signature change.
type SurfaceChange struct {
	File            string `json:"file"`
	Symbol          string `json:"symbol"`
	Kind            string `json:"kind"`
	Change          string `json:"change"` // "added", "removed", or "signature_changed"
	BeforeSignature string `json:"before_signature,omitempty"`
	AfterSignature  string `json:"after_signature,omitempty"`
	Line            int    `json:"line,omitempty"`
}

// SurfaceDelta captures public API changes, new external imports, and manifest deltas.
type SurfaceDelta struct {
	Changes              []SurfaceChange `json:"changes,omitempty"`
	TotalChanges         int             `json:"total_changes"`
	Truncated            bool            `json:"truncated,omitempty"`
	HasBreaking          bool            `json:"has_breaking,omitempty"`
	AddedExternalImports []string        `json:"added_external_imports,omitempty"`
	ManifestDeltas       []ManifestDelta `json:"manifest_deltas,omitempty"`
}

// SideEffectHit records a newly added production line introducing an I/O or process side effect.
type SideEffectHit struct {
	Category string `json:"category"` // "env", "exec", "fs", or "net"
	File     string `json:"file"`
	Line     int    `json:"line"`
	Pattern  string `json:"pattern"`
	Snippet  string `json:"snippet,omitempty"`
}

// ClaimMismatch records a contradiction between the submission body and commit facts.
type ClaimMismatch struct {
	Kind   string `json:"kind"`
	Claim  string `json:"claim"`
	Detail string `json:"detail"`
}
