package onboarding

import (
	"bufio"
	"context"
	"os"
	"strings"

	"vernier/internal/openspec"
)

// Linked worktrees share the exclude file in Git's common directory.
func hasOnboardingShadowBlock(ctx context.Context, repoPath string) bool {
	path, err := resolveOnboardingGitExclude(ctx, repoPath)
	if err != nil || !regularFileExists(path) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	begun := false
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		switch strings.TrimSpace(lines.Text()) {
		case onboardingShadowBegin:
			begun = true
		case onboardingShadowEnd:
			if begun {
				return true
			}
		}
	}
	return false
}

// shadowKnowledgeReady runs the spec and reflexion checks on local files.
// A scaffold with empty specs or just an ADR README is not ready.
func shadowKnowledgeReady(ctx context.Context, repoPath string) bool {
	catalog, err := openspec.Load(repoPath)
	if err != nil || len(catalog.Specs) == 0 || len(catalog.ADRs) == 0 {
		return false
	}
	if _, err := openspec.ValidateAcceptedADRPaths(repoPath, catalog.ADRs); err != nil {
		return false
	}
	// Load validates the baseline. Validate active changes separately as in spec validate.
	bundles := make([]openspec.Bundle, 0, len(catalog.Changes))
	for _, name := range catalog.Changes {
		if ctx.Err() != nil {
			return false
		}
		bundle, err := openspec.Change(repoPath, name, "")
		if err != nil || openspec.ValidateBundleTests(repoPath, bundle) != nil {
			return false
		}
		bundles = append(bundles, bundle)
	}
	if _, err := openspec.ValidateCatalogInvariants(repoPath, catalog, bundles); err != nil || ctx.Err() != nil {
		return false
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return false
	}
	defer root.Close()
	report, err := openspec.CheckReflexionFS(root.FS(), catalog.Architecture)
	return err == nil && report.OK
}
