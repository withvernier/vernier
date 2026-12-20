package agentcli

import (
	"context"

	"vernier/internal/agentcli/ops"
)

type InitOptions = ops.InitOptions

func RunInit(ctx context.Context, startDir string, opts InitOptions) (object, error) {
	return ops.RunInit(ctx, startDir, opts)
}

func ResolveProjectPort(repoDir string, explicitPort int, portFlagSet bool) int {
	return ops.ResolveProjectPort(repoDir, explicitPort, portFlagSet)
}

func runInit(ctx context.Context, startDir string, dryRun, localOnly, gitHooks bool) (object, error) {
	return RunInit(ctx, startDir, InitOptions{
		DryRun:    dryRun,
		LocalOnly: localOnly,
		GitHooks:  gitHooks,
	})
}
