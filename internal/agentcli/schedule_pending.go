package agentcli

import (
	"context"

	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type scheduleStackBase = schedule.StackBase
type scheduleUnblockHint = schedule.UnblockHint
type targetHeadCache = schedule.TargetHeadCache

func stackBaseForPart(ctx context.Context, s state, t task, p part) *scheduleStackBase {
	return schedule.StackBaseForPart(ctx, toScheduleSnapshot(s), toScheduleTask(t), toSchedulePartSpec(p))
}

func checkPartPathDrift(ctx context.Context, s state, t task, p part, stackBase *scheduleStackBase, headCache targetHeadCache) *scheduleReason {
	return schedule.CheckPartPathDrift(ctx, toScheduleSnapshot(s), toScheduleTask(t), toSchedulePartSpec(p), stackBase, headCache)
}

func formatPathDriftList(drifts []gitcheck.PathDrift) string {
	return schedule.FormatPathDriftList(drifts)
}

func formatPathDriftMessage(t task, p part, rev int64, drifts []gitcheck.PathDrift) string {
	return schedule.FormatPathDriftMessage(toScheduleTask(t), toSchedulePartSpec(p), rev, drifts)
}

func lookupPart(t task, key string) part {
	for _, p := range t.Parts {
		if p.Key == key {
			return p
		}
	}
	return part{Key: key}
}
