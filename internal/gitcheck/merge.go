package gitcheck

import (
	"context"

	"vernier/internal/gitcheck/merge"
)

const (
	DivergenceSynced         = merge.DivergenceSynced
	DivergenceNonFastForward = merge.DivergenceNonFastForward
	DivergenceConflict       = merge.DivergenceConflict
	DivergenceUnverified     = merge.DivergenceUnverified

	MergeModeFastForward = merge.MergeModeFastForward
	MergeModeThreeWay    = merge.MergeModeThreeWay
)

// Divergence describes branch relation to the target branch tip.
type Divergence = merge.Divergence

// Candidate identifies one accepted branch commit eligible for integration.
type Candidate = merge.Candidate

// AcceptedPairRange pins the verified linear commit chain for one accepted pair candidate.
type AcceptedPairRange = merge.AcceptedPairRange

// Integration describes the computed merge plan for one source branch.
type Integration = merge.Integration

// IntegrationProof carries verification evidence for a merged tree.
type IntegrationProof = merge.IntegrationProof

// VerifiedIntegration binds an approved integration plan to its verified commit and tree.
type VerifiedIntegration = merge.VerifiedIntegration

// IntegrationCheck evaluates a candidate merge commit before publication.
type IntegrationCheck = merge.IntegrationCheck

// TreeTransform transforms a merge tree OID before commit creation.
type TreeTransform = merge.TreeTransform

// PatchHint describes a read-only heuristic match found via git patch-id --stable.
type PatchHint = merge.PatchHint

// BatchConflict records a branch that cannot be combined into a contactless batch merge.
type BatchConflict = merge.BatchConflict

// BatchCompatibility describes the maximal conflict-free subset of accepted merge plans.
type BatchCompatibility = merge.BatchCompatibility

// VerifiedBatchIntegration binds a verified contactless batch merge commit to its source plans.
type VerifiedBatchIntegration = merge.VerifiedBatchIntegration

func (r Repository) merge() merge.Engine {
	return merge.Engine{Repo: r.cmd()}
}

// CheckDivergence inspects the relation between targetSHA and branch/branchSHA.
func (r Repository) CheckDivergence(ctx context.Context, targetSHA, branch, branchSHA string) Divergence {
	return r.merge().CheckDivergence(ctx, targetSHA, branch, branchSHA)
}

// CheckCandidate validates a candidate branch tip against accepted commits and target divergence.
func (r Repository) CheckCandidate(ctx context.Context, branch, tip string, accepted map[string]bool, submitting bool) (Divergence, error) {
	return r.merge().CheckCandidate(ctx, branch, tip, accepted, submitting)
}

// VerifiedStack checks whether id is a deterministic, content-free Vernier stack v1 join of accepted or target tips.
func (r Repository) VerifiedStack(ctx context.Context, id, target string, accepted map[string]bool) bool {
	return r.merge().VerifiedStack(ctx, id, target, accepted)
}

// StillCurrent reports whether a previously computed divergence snapshot is still current.
func (r Repository) StillCurrent(ctx context.Context, d Divergence) bool {
	return r.merge().StillCurrent(ctx, d)
}

// CommitPatchID computes the stable git patch-id for one commit.
func (r Repository) CommitPatchID(ctx context.Context, sha string) (string, error) {
	return r.merge().CommitPatchID(ctx, sha)
}

// FindPatchMatch scans recent target commits for a patch-id matching acceptedSHA.
func (r Repository) FindPatchMatch(ctx context.Context, acceptedSHA, targetHead string, maxScan int) *PatchHint {
	return r.merge().FindPatchMatch(ctx, acceptedSHA, targetHead, maxScan)
}

// Integrations evaluates pending accepted candidates against the current target branch.
func (r Repository) Integrations(ctx context.Context, pending map[string]*Candidate, blocked map[string]string) []Integration {
	return r.merge().Integrations(ctx, pending, blocked)
}

// CheckIntegration builds and verifies an integration candidate without updating target refs.
func (r Repository) CheckIntegration(ctx context.Context, p Integration, checks string, run IntegrationCheck) (VerifiedIntegration, error) {
	return r.merge().CheckIntegration(ctx, p, checks, run)
}

// ApplyVerified publishes a previously verified integration commit to the target branch.
func (r Repository) ApplyVerified(ctx context.Context, p Integration, checks string, v VerifiedIntegration) error {
	return r.merge().ApplyVerified(ctx, p, checks, v)
}

// CheckoutTarget switches the main checkout to the repository target branch if clean.
func (r Repository) CheckoutTarget(ctx context.Context) (bool, error) {
	return r.merge().CheckoutTarget(ctx)
}

// Integrate merges plan via fast-forward or three-way merge depending on plan mode.
func (r Repository) Integrate(ctx context.Context, plan Integration) error {
	return r.merge().Integrate(ctx, plan)
}

// MergeThreeWay performs a contactless merge-tree three-way merge and updates the target ref.
func (r Repository) MergeThreeWay(ctx context.Context, plan Integration) error {
	return r.merge().MergeThreeWay(ctx, plan)
}

// CheckIntegrationWithTransform builds, transforms, and verifies a single integration candidate.
func (r Repository) CheckIntegrationWithTransform(ctx context.Context, p Integration, checks string, transform TreeTransform, run IntegrationCheck) (VerifiedIntegration, error) {
	return r.merge().CheckIntegrationWithTransform(ctx, p, checks, transform, run)
}

// VerifyTreeOID confirms treeOID exists as a tree object in this repository.
func (r Repository) VerifyTreeOID(ctx context.Context, treeOID string) error {
	return r.merge().VerifyTreeOID(ctx, treeOID)
}

// CommonDir resolves the absolute Git common directory for this repository.
func (r Repository) CommonDir(ctx context.Context) (string, error) {
	return r.cmd().CommonDir(ctx)
}

// TreeDiffPaths returns sorted repository-relative paths changed between two tree-ishes.
func (r Repository) TreeDiffPaths(ctx context.Context, fromTreeish, toTreeish string) ([]string, error) {
	return r.merge().TreeDiffPaths(ctx, fromTreeish, toTreeish)
}

// PublishVerifiedTree writes verified tree changes into workDir and confirms the resulting tree OID.
func (r Repository) PublishVerifiedTree(ctx context.Context, baseTreeOID, expectedTreeOID, workDir string, changedPaths []string) error {
	return r.merge().PublishVerifiedTree(ctx, baseTreeOID, expectedTreeOID, workDir, changedPaths)
}

// CheckBatchCompatibility computes the maximal conflict-free subset of plans via contactless merge-tree.
func (r Repository) CheckBatchCompatibility(ctx context.Context, targetHead string, plans []Integration) BatchCompatibility {
	return r.merge().CheckBatchCompatibility(ctx, targetHead, plans)
}

// CheckBatchIntegration verifies a multi-branch contactless batch merge without mutating refs.
func (r Repository) CheckBatchIntegration(ctx context.Context, targetHead string, plans []Integration, checks string, run IntegrationCheck) (VerifiedBatchIntegration, BatchCompatibility, error) {
	return r.merge().CheckBatchIntegration(ctx, targetHead, plans, checks, run)
}

// CheckBatchIntegrationWithTransform builds, transforms, and verifies a contactless batch merge.
func (r Repository) CheckBatchIntegrationWithTransform(ctx context.Context, targetHead string, plans []Integration, checks string, transform TreeTransform, run IntegrationCheck) (VerifiedBatchIntegration, BatchCompatibility, error) {
	return r.merge().CheckBatchIntegrationWithTransform(ctx, targetHead, plans, checks, transform, run)
}

// CheckFastForwardWithTransform transforms and verifies a single fast-forward plan.
func (r Repository) CheckFastForwardWithTransform(ctx context.Context, p Integration, checks string, transform TreeTransform, run IntegrationCheck) (VerifiedIntegration, error) {
	return r.merge().CheckFastForwardWithTransform(ctx, p, checks, transform, run)
}

// ApplyVerifiedBatch atomically publishes a verified batch merge commit to the target branch.
func (r Repository) ApplyVerifiedBatch(ctx context.Context, v VerifiedBatchIntegration, checks string) error {
	return r.merge().ApplyVerifiedBatch(ctx, v, checks)
}

// CheckBatchCompatibilityDryRun computes cached read-only batch merge compatibility.
func (r Repository) CheckBatchCompatibilityDryRun(ctx context.Context, targetHead string, plans []Integration) BatchCompatibility {
	return r.merge().CheckBatchCompatibilityDryRun(ctx, targetHead, plans)
}

// AnnotateBatchCompatibility annotates each mergeable plan with batch dry-run compatibility metadata.
func (r Repository) AnnotateBatchCompatibility(ctx context.Context, plans []Integration) {
	r.merge().AnnotateBatchCompatibility(ctx, plans)
}
