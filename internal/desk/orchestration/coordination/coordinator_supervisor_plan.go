package coordination

import (
	"context"
	"fmt"
	"slices"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/locale"
	"vernier/internal/schedule"
)

func collectDispatchCandidates(
	ctx context.Context, q *dbgen.Queries, compatible []schedule.Part, tasks []schedule.Task,
	taskByKey map[string]schedule.Task, project string,
) ([]schedule.Part, error) {
	planning := coord.CollectNeedsPlanParts(tasks, project)
	if len(planning) == 0 {
		return compatible, nil
	}
	// The engine also publishes the original scheduling report to other consumers.
	candidates := slices.Clone(compatible)
	for _, part := range planning {
		// A manual plan or question can arrive after the schedule snapshot was read.
		done, err := planningTaskHasOutcome(ctx, q, taskByKey[part.Task].ID)
		if err != nil {
			return nil, err
		}
		if !done {
			candidates = append(candidates, part)
		}
	}
	return candidates, nil
}

func (s *DeskCoordinatorSupervisor) launchPlanDispatch(ctx context.Context, launch preparedDispatchLaunch) error {
	spec := launch.spec
	d := spec.dispatch
	done, err := planningTaskHasOutcome(ctx, launch.q, spec.taskID)
	if err != nil {
		return err
	}
	if done {
		return deskkit.Stale
	}
	spec.holder, err = deskkit.ParseHolder(d.Holder, true)
	if err != nil {
		return err
	}
	ragQuery := coord.BuildPromptRAGQuery(d.TaskTitle, "", nil)
	ragSnippets := coord.CollectPromptRAGSnippets(ctx, s.ragRetriever(), ragQuery, coord.DefaultPromptRAGMaxBytes)
	spec.prompt, err = coordinator.BuildPlanPromptWithRedactions(coordinator.PlanPromptInput{
		TaskKey: d.TaskKey, TaskTitle: d.TaskTitle, DeskRev: d.TriggerRev,
		RAGContext: ragSnippets, Locale: locale.FromContext(ctx),
	}, s.app.OperatorToken(), s.app.ConnectorToken())
	if err != nil {
		return err
	}
	spec.allowedPaths = nil
	spec.dispatch.Paths = nil
	if spec.isolation != nil {
		isolation := *spec.isolation
		isolation.Access = "ro"
		spec.isolation = &isolation
	}
	return s.launchDispatchProcess(ctx, launch.q, spec, nil)
}

func (s *DeskCoordinatorSupervisor) launchDispatchProcess(
	ctx context.Context, q *dbgen.Queries, spec managedDispatchSpec, resumeMeta *resumeFallbackMeta,
) error {
	logStream, logPath, err := s.logs.Open(spec.dispatch.ID)
	if err != nil {
		return err
	}
	spec.logStream = logStream
	ad, err := s.launchManagedDispatch(spec)
	if err != nil {
		s.logs.CloseStream(spec.dispatch.ID)
		logStream.Close()
		s.recordLaunchBreakerFailure(err)
		return err
	}
	ad.resumeMeta = resumeMeta
	return s.activateDispatch(ctx, q, ad, logPath)
}

func (spec managedDispatchSpec) processDir() string {
	if coordinator.IsPlanDispatch(spec.dispatch.PartKey) {
		return spec.repoPath
	}
	return spec.wtPath
}

func (s *DeskCoordinatorSupervisor) cleanupDispatchFastFailure(ad *ActiveDispatch, res coordinator.RunResult, status string, maxTimedOut bool) {
	if ad == nil {
		return
	}
	if !coordinator.IsPlanDispatch(ad.partKey) {
		if !CoordinatorWorktrees().CleanupFastFailure(res, status, maxTimedOut, ad.resumed, s.fastFailCleanupWindow(), ad.repoPath, ad.worktreePath, ad.branch, ad.baseSHA) {
			s.recycleFinishedDispatchWorktree(ad, status)
		}
	}
	s.pruneOrphanWorktreesForRepo(ad.repoPath)
}

func (s *DeskCoordinatorSupervisor) verifyPlanOutcome(taskID string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	done, err := planningTaskHasOutcome(ctx, dbgen.New(s.app.DB), taskID)
	if err != nil {
		return coordinator.DispatchFailed, fmt.Sprintf("could not verify planning outcome: %v", err)
	}
	if done {
		return coordinator.DispatchCompleted, ""
	}
	return coordinator.DispatchFailed, "exited_without_plan: process exited with code 0 without a plan or an open question"
}

func planningTaskHasOutcome(ctx context.Context, q *dbgen.Queries, taskID string) (bool, error) {
	task, err := q.WorkGetTaskForCloseByID(ctx, taskID)
	if err != nil {
		return false, err
	}
	if task.WorkState != "needs_plan" || task.ClosedStatus != "" {
		return true, nil
	}
	return hasOpenPlanningQuestion(ctx, q, taskID)
}

func hasOpenPlanningQuestion(ctx context.Context, q *dbgen.Queries, taskID string) (bool, error) {
	questions, err := q.HandoffListOpenPublicQuestions(ctx, taskID)
	return len(questions) > 0, err
}
