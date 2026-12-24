package integration

import (
	"context"

	"vernier/internal/gitcheck"
)

// withMergeMigrationGuard checks the candidate commit after any tree transformation.
func withMergeMigrationGuard(repo gitcheck.Repository, run gitcheck.IntegrationCheck) gitcheck.IntegrationCheck {
	return func(ctx context.Context, commit string) (gitcheck.IntegrationProof, error) {
		if err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo.Path, commit); err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		return run(ctx, commit)
	}
}

func checkFastForwardMergeMigrations(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, suite mergeSuite, proof gitcheck.IntegrationProof) error {
	proof, err := suite.FastForwardProof(ctx, repo, plan, proof)
	if err != nil {
		return err
	}
	return gitcheck.CheckDuplicateExtraMigrations(ctx, repo.Path, proof.Tree)
}

func applyBatchWithMigrationGuard(ctx context.Context, repo gitcheck.Repository, verified gitcheck.VerifiedBatchIntegration, checks string) error {
	if err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo.Path, verified.Tree()); err != nil {
		return err
	}
	return repo.ApplyVerifiedBatch(ctx, verified, checks)
}
