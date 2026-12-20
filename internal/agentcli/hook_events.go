package agentcli

import (
	"context"

	"vernier/internal/agentcli/hooks"
	"vernier/internal/hook"
)

func (c client) hookPreToolCheck(ctx context.Context, workDir, taskFlag, partFlag, holderFlag string, runFlag int64, ev hook.HookEvent) (hook.LifecycleResult, error) {
	return hooks.PreToolCheck(ctx, c.deskVal(), workDir, taskFlag, partFlag, holderFlag, runFlag, ev)
}
