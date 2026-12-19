package agentcli

import "vernier/internal/agentcli/workflow"

func isBoundProjectWorktree(workDir string) bool {
	return workflow.IsBoundProjectWorktree(workDir, hookUserHomeDir)
}
