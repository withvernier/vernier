package agentcli

import (
	"context"
	"errors"
	"strings"

	"vernier/internal/schedule"
)

type scheduleReport = schedule.Report
type schedulePart = schedule.Part
type scheduleActive = schedule.Active
type scheduleHolder = schedule.Holder
type scheduleReason = schedule.Reason
type scheduleWaiting = schedule.Waiting

// buildSchedule delegates to the shared MWIS scheduler in internal/schedule.
func buildSchedule(s state, requestedHolder string) scheduleReport {
	return buildScheduleContext(context.Background(), s, requestedHolder)
}

func buildScheduleContext(ctx context.Context, s state, requestedHolder string) scheduleReport {
	snap := toScheduleSnapshot(s)
	snap.LoadRepoDerivedPaths(ctx)
	opts := schedule.Options{
		WorkingCopy: func(ctx context.Context, _ schedule.Snapshot, t schedule.Task) (string, string, error) {
			orig, err := s.lookup(t.Key())
			if err != nil {
				return "", "", err
			}
			checkout, err := workingCopy(ctx, s, orig)
			if err != nil {
				return "", "", err
			}
			branch, _ := checkout["branch"].(string)
			head, _ := checkout["head"].(string)
			if branch == "" || head == "" {
				return "", "", errors.New("требуется локальная ветка с коммитом")
			}
			return branch, head, nil
		},
	}
	return schedule.Build(ctx, snap, requestedHolder, opts)
}

func partOrder(key string) int {
	return schedule.PartOrder(key)
}

func collectScheduleActiveRuns(tasks []task) ([]scheduleActive, []scheduleHolder, map[[2]string]scheduleActive, map[string]scheduleActive) {
	converted := make([]schedule.Task, 0, len(tasks))
	for _, t := range tasks {
		converted = append(converted, toScheduleTask(t))
	}
	return schedule.CollectActiveRuns(converted)
}

func toScheduleSnapshot(s state) schedule.Snapshot {
	repos := make(map[string]schedule.Repo, len(s.Repos))
	for k, v := range s.Repos {
		repos[k] = schedule.Repo{Path: v.Path, Branch: v.Branch}
	}
	tasks := make([]schedule.Task, 0, len(s.Data.Tasks))
	for _, t := range s.Data.Tasks {
		tasks = append(tasks, toScheduleTask(t))
	}
	return schedule.Snapshot{
		Rev:          s.Data.Rev,
		ActiveBranch: strings.TrimSpace(s.ActiveBranch),
		Repos:        repos,
		Tasks:        tasks,
	}
}

func toScheduleTask(t task) schedule.Task {
	runs := make([]schedule.Run, 0, len(t.Runs))
	for _, u := range t.Runs {
		runs = append(runs, schedule.Run{
			ID:     u.ID,
			Plan:   u.Plan,
			Part:   u.Part,
			Root:   u.Root,
			Branch: u.Branch,
			Base:   u.Base,
			Holder: u.Holder,
		})
	}
	parts := make([]schedule.PartSpec, 0, len(t.Parts))
	for _, p := range t.Parts {
		parts = append(parts, toSchedulePartSpec(p))
	}
	history := make([]schedule.Review, 0, len(t.History))
	for _, r := range t.History {
		var co *schedule.Checkout
		if r.Checkout != nil {
			co = &schedule.Checkout{
				Run:    r.Checkout.Run,
				Branch: r.Checkout.Branch,
				Base:   r.Checkout.Base,
				Holder: r.Checkout.Holder,
			}
		}
		history = append(history, schedule.Review{
			OpenSpec: r.OpenSpec,
			Commits:  r.Commits,
			Checkout: co,
			ID:       r.ID,
			Plan:     r.Plan,
			Key:      r.Key,
			Decision: r.Decision,
		})
	}
	return schedule.Task{
		ID:       t.ID,
		Title:    t.Title,
		Priority: t.Priority,
		Kind:     t.Kind,
		Repo:     t.Repo,
		Branch:   t.Branch,
		Parent:   t.Parent,
		State:    t.State,
		Verdict:  t.Verdict,
		Number:   t.Number,
		Plan:     t.Plan,
		Request:  t.Request,
		Runs:     runs,
		Parts:    parts,
		History:  history,
	}
}

func toSchedulePartSpec(p part) schedule.PartSpec {
	var crit *schedule.CriticalRef
	if p.Critical != nil {
		crit = &schedule.CriticalRef{
			Letter: p.Critical.Letter,
			Status: p.Critical.Status,
		}
	}
	return schedule.PartSpec{
		Critical: crit,
		Key:      p.Key,
		Paths:    p.Paths,
		Depends:  p.Depends,
		Version:  p.Version,
		Text:     p.Text,
		State:    p.State,
		Request:  p.Request,
		Commits:  p.Commits,
		Due:      p.Due,
	}
}
