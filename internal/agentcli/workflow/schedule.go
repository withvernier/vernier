package workflow

import (
	"context"
	"errors"
	"os"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type ScheduleReport = schedule.Report
type SchedulePart = schedule.Part
type ScheduleActive = schedule.Active
type ScheduleHolder = schedule.Holder
type ScheduleReason = schedule.Reason
type ScheduleWaiting = schedule.Waiting
type ScheduleStackBase = schedule.StackBase
type TargetHeadCache = schedule.TargetHeadCache

func WorkingCopy(ctx context.Context, s deskclient.State, t deskclient.Task) (deskclient.Object, error) {
	info, _, err := WorkingCopyChanges(ctx, s, t)
	return info, err
}

func WorkingCopyForOrigin(ctx context.Context, origin string, s deskclient.State, t deskclient.Task) (deskclient.Object, error) {
	info, _, err := WorkingCopyChangesForOrigin(ctx, origin, s, t)
	return info, err
}

func WorkingCopyChanges(ctx context.Context, s deskclient.State, t deskclient.Task) (deskclient.Object, []string, error) {
	return WorkingCopyChangesForOrigin(ctx, "", s, t)
}

func WorkingCopyChangesForOrigin(ctx context.Context, origin string, s deskclient.State, t deskclient.Task) (deskclient.Object, []string, error) {
	repo := s.Repos[t.Repo]
	remote := IsRemoteOrigin(origin)
	if s.Project == "" || s.Project != t.Repo || t.Branch == "" || (!remote && repo.Path == "") {
		return nil, nil, errors.New("проверьте проект и целевую ветку задачи")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	if remote {
		if ResolveLocalRepoRootContext(ctx, repo.Path, cwd, true) == "" {
			return nil, nil, errors.New("текущий каталог не является локальным Git-репозиторием")
		}
		return InspectLocalCheckoutChanges(ctx, cwd)
	}
	return InspectCheckoutChanges(ctx, repo.Path, cwd)
}

// BuildSchedule delegates to the shared MWIS scheduler in internal/schedule.
func BuildSchedule(s deskclient.State, requestedHolder string) ScheduleReport {
	return BuildScheduleContext(context.Background(), s, requestedHolder)
}

func BuildScheduleForOrigin(origin string, s deskclient.State, requestedHolder string) ScheduleReport {
	return BuildScheduleContextForOrigin(context.Background(), origin, s, requestedHolder)
}

func BuildScheduleContext(ctx context.Context, s deskclient.State, requestedHolder string) ScheduleReport {
	return BuildScheduleContextForOrigin(ctx, "", s, requestedHolder)
}

func BuildScheduleContextForOrigin(ctx context.Context, origin string, s deskclient.State, requestedHolder string) ScheduleReport {
	remote := IsRemoteOrigin(origin)
	localState := s
	if remote {
		cwd, _ := os.Getwd()
		localState = ResolveStateForRemoteContext(ctx, s, cwd, true)
	}
	snap := ToScheduleSnapshot(localState)
	snap.LoadRepoDerivedPaths(ctx)
	opts := schedule.Options{
		WorkingCopy: func(ctx context.Context, _ schedule.Snapshot, t schedule.Task) (string, string, error) {
			orig, err := localState.Lookup(t.Key())
			if err != nil {
				return "", "", err
			}
			checkout, err := WorkingCopyForOrigin(ctx, origin, localState, orig)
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

func PartOrder(key string) int {
	return schedule.PartOrder(key)
}

func SchedulePriority(raw string) int {
	return schedule.Priority(raw)
}

func CollectScheduleActiveRuns(tasks []deskclient.Task) ([]ScheduleActive, []ScheduleHolder, map[[2]string]ScheduleActive, map[string]ScheduleActive) {
	converted := make([]schedule.Task, 0, len(tasks))
	for _, t := range tasks {
		converted = append(converted, ToScheduleTask(t))
	}
	return schedule.CollectActiveRuns(converted)
}

func StackBaseForPart(ctx context.Context, s deskclient.State, t deskclient.Task, p deskclient.Part) *ScheduleStackBase {
	snap := ToScheduleSnapshot(s)
	st := toScheduleTaskWithPrefix(t, snap.TaskPrefix)
	if st.Repo != "" {
		if branch := strings.TrimSpace(st.Branch); branch != "" {
			if repo, ok := snap.Repos[st.Repo]; ok {
				repo.Branch = branch
				snap.Repos[st.Repo] = repo
			}
		}
	}
	snap.LoadRepoDerivedPaths(ctx)
	return schedule.StackBaseForPart(ctx, snap, st, ToSchedulePartSpec(p))
}

func CheckPartPathDrift(ctx context.Context, s deskclient.State, t deskclient.Task, p deskclient.Part, stackBase *ScheduleStackBase, headCache TargetHeadCache) *ScheduleReason {
	snap := ToScheduleSnapshot(s)
	return schedule.CheckPartPathDrift(ctx, snap, toScheduleTaskWithPrefix(t, snap.TaskPrefix), ToSchedulePartSpec(p), stackBase, headCache)
}

func FormatPathDriftList(drifts []gitcheck.PathDrift) string {
	return schedule.FormatPathDriftList(drifts)
}

func FormatPathDriftMessage(t deskclient.Task, p deskclient.Part, rev int64, drifts []gitcheck.PathDrift) string {
	return schedule.FormatPathDriftMessage(ToScheduleTask(t), ToSchedulePartSpec(p), rev, drifts)
}

func LookupPart(t deskclient.Task, key string) deskclient.Part {
	for _, p := range t.Parts {
		if p.Key == key {
			return p
		}
	}
	return deskclient.Part{Key: key}
}

func ToScheduleSnapshot(s deskclient.State) schedule.Snapshot {
	taskPrefix := schedule.NormalizeTaskPrefix(s.TaskPrefix)
	repos := make(map[string]schedule.Repo, len(s.Repos))
	for k, v := range s.Repos {
		repos[k] = schedule.Repo{Path: v.Path, Branch: v.Branch}
	}
	tasks := make([]schedule.Task, 0, len(s.Data.Tasks))
	for _, t := range s.Data.Tasks {
		tasks = append(tasks, toScheduleTaskWithPrefix(t, taskPrefix))
	}
	return schedule.Snapshot{
		Rev:          s.Data.Rev,
		ActiveBranch: strings.TrimSpace(s.ActiveBranch),
		TaskPrefix:   taskPrefix,
		Repos:        repos,
		Tasks:        tasks,
	}
}

func toScheduleTaskWithPrefix(t deskclient.Task, fallbackPrefix string) schedule.Task {
	st := ToScheduleTask(t)
	if strings.TrimSpace(st.TaskPrefix) == "" {
		st.TaskPrefix = fallbackPrefix
	} else {
		st.TaskPrefix = schedule.NormalizeTaskPrefix(st.TaskPrefix)
	}
	return st
}

func ToScheduleTask(t deskclient.Task) schedule.Task {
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
		parts = append(parts, ToSchedulePartSpec(p))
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
		ID:         t.ID,
		Title:      t.Title,
		Priority:   t.Priority,
		TaskPrefix: t.TaskPrefix,
		Kind:       t.Kind,
		Repo:       t.Repo,
		Branch:     t.Branch,
		Parent:     t.Parent,
		State:      t.State,
		Verdict:    t.Verdict,
		Number:     t.Number,
		Plan:       t.Plan,
		Request:    t.Request,
		Runs:       runs,
		Parts:      parts,
		History:    history,
	}
}

func ToSchedulePartSpec(p deskclient.Part) schedule.PartSpec {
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
