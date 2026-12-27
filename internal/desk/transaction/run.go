package transaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

import "vernier/internal/gitcheck"

func (w Work) CheckStartAdmission(c Command, cand dbgen.RunGetStartCandidateRow) ([]string, error) {
	plan, repo := int(cand.PlanRev), cand.Repo
	scope, err := DecodeRunPaths(cand.Paths)
	if err != nil {
		return nil, err
	}
	depends, err := DecodeRunPaths(cand.Depends)
	if err != nil {
		return nil, err
	}
	allowed, err := w.hasTaskAuthority(cand.OwnerID, cand.Reviewer)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, problem("Нет полномочий на запуск этой задачи")
	}
	if c.Plan > 0 && c.Plan != plan {
		return nil, stale
	}
	if repo == "" || w.Services.Project != repo {
		return nil, problem("Нужна задача с кодом рабочего проекта")
	}
	if err := w.checkDependencies(c.Task, plan, c.Part, depends); err != nil {
		return nil, err
	}
	return scope, nil
}

func (w Work) startRun(c Command) (int64, error) {
	if err := ensureTaskOpenForWork(w.Context, w.Tx, c.Task); err != nil {
		return 0, err
	}
	if err := w.CheckCritical(c.Task, c.Part); err != nil {
		return 0, err
	}
	holder, err := ParseHolder(c.Holder, true)
	if err != nil {
		return 0, err
	}
	q := dbgen.New(w.Tx)
	cand, err := q.RunGetStartCandidate(w.Context, dbgen.RunGetStartCandidateParams{
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return 0, err
	}
	plan, repo := int(cand.PlanRev), cand.Repo
	scope, err := w.CheckStartAdmission(c, cand)
	if err != nil {
		return 0, err
	}
	r, ok := w.Services.RepoForBranch(repo, cand.TargetBranch)
	if !ok {
		return 0, problem(c.Part + ": репозиторий не подключен на сервере.")
	}
	pf := ActionPreflightFromContext(w.Context)
	isRemote := isRemoteStartCommand(c)
	var sha string
	if pf.matchesStart(c, plan, repo, scope) {
		sha, err = pf.head, pf.headErr
	} else if isRemote {
		sha, err = verifyRemoteStartCommit(w.Context, r, c)
	} else {
		sha, err = r.WorktreeHead(w.Context, c.Root, c.Branch)
	}
	if err != nil {
		return 0, problem(err.Error())
	}
	if sha != c.SHA {
		return 0, stale
	}
	// Serialized per repository via pg_advisory_xact_lock(hashtext(repo)).
	if err := w.CheckOverlap(repo, c.Part, scope, 0, schedule.RepoDerivedPaths(w.Context, schedule.Repo{Path: r.Path, Branch: r.Branch})...); err != nil {
		return 0, err
	}
	if err := w.CheckStartOccupation(q, c, holder); err != nil {
		return 0, err
	}
	if err := checkCandidateForCommand(w, c, r, scope, false, isRemote, ""); err != nil {
		return 0, err
	}
	var inheritTainted bool
	var inheritSource string
	var inheritTaintedAt *time.Time
	prev, prevErr := q.RunGetLatestEndedTaint(w.Context, dbgen.RunGetLatestEndedTaintParams{
		TaskID: c.Task,
		Part:   c.Part,
	})
	if prevErr != nil && !errors.Is(prevErr, pgx.ErrNoRows) {
		return 0, prevErr
	}
	if prevErr == nil {
		prevTaint := security.TaintState{
			Tainted:    prev.Tainted,
			Source:     prev.TaintSource,
			TaintedAt:  prev.TaintedAt,
			EndorsedAt: prev.TaintEndorsedAt,
			EndorsedBy: prev.TaintEndorsedBy,
		}
		if prevTaint.IsActiveTaint() {
			inheritTainted = true
			inheritSource = prevTaint.Source
			inheritTaintedAt = prevTaint.TaintedAt
			if inheritTaintedAt == nil {
				now := time.Now().UTC()
				inheritTaintedAt = &now
			}
		}
	}
	id, err := q.RunInsertWithTaint(w.Context, dbgen.RunInsertWithTaintParams{
		TaskID:      c.Task,
		PlanRev:     int32(plan),
		Part:        c.Part,
		Root:        c.Root,
		Branch:      c.Branch,
		BaseSha:     sha,
		Holder:      holder,
		Tainted:     inheritTainted,
		TaintSource: inheritSource,
		TaintedAt:   inheritTaintedAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, problem("Часть, рабочий каталог или ветка уже заняты. Проверьте next")
	}
	return id, err
}

func (w Work) CheckStartOccupation(q *dbgen.Queries, c Command, holder string) error {
	if strings.TrimSpace(c.Holder) != "" && holder != "agent" {
		busy, err := q.RunFindBusyByHolder(w.Context, holder)
		if err == nil {
			return problem(fmt.Sprintf("%s: исполнитель %s занят активным запуском VRN-%d %s. Завершите или остановите текущий запуск.", c.Part, holder, RunTaskNumber(busy.Number), busy.Part))
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	occ, err := q.RunFindActiveOccupation(w.Context, dbgen.RunFindActiveOccupationParams{
		TaskID: c.Task,
		Part:   c.Part,
		Root:   c.Root,
		Branch: c.Branch,
	})
	if err == nil {
		occNumber := RunTaskNumber(occ.Number)
		switch {
		case occ.Root == c.Root:
			return problem(fmt.Sprintf("%s: рабочий каталог занят активным запуском VRN-%d %s (владелец: %s). Проверьте next.", c.Part, occNumber, occ.Part, occ.Holder))
		case occ.Branch == c.Branch:
			return problem(fmt.Sprintf("%s: ветка %s занята активным запуском VRN-%d %s (владелец: %s). Проверьте next.", c.Part, c.Branch, occNumber, occ.Part, occ.Holder))
		default:
			return problem(fmt.Sprintf("%s: часть уже занята активным запуском VRN-%d %s (владелец: %s). Проверьте next.", c.Part, occNumber, occ.Part, occ.Holder))
		}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

func (w Work) checkDependencies(task string, plan int, part string, depends []string) error {
	q := dbgen.New(w.Tx)
	for _, raw := range depends {
		dep := strings.ToUpper(strings.TrimSpace(raw))
		switch {
		case planning.IsPart(dep):
			state, err := q.RunGetPartState(w.Context, dbgen.RunGetPartStateParams{
				TaskID:  task,
				PlanRev: int32(plan),
				Part:    dep,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return problem(fmt.Sprintf("%s: зависимость %s не найдена в утверждённом плане.", part, dep))
			}
			if err != nil {
				return err
			}
			if state != "accepted" {
				return problem(fmt.Sprintf("%s: зависимость %s ещё не принята (статус: %s). Дождитесь приёмки %s.", part, dep, state, dep))
			}
		case planning.IsTaskPart(dep):
			taskKey, depPart, _ := strings.Cut(dep, ":")
			num, ok := planning.ParseTaskNumber(taskKey)
			if !ok {
				return problem(fmt.Sprintf("%s: некорректная зависимость %q.", part, raw))
			}
			state, err := q.RunGetCrossTaskPartState(w.Context, dbgen.RunGetCrossTaskPartStateParams{
				Part:       depPart,
				TaskNumber: int32(num),
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return problem(fmt.Sprintf("%s: зависимость %s ещё не принята. Дождитесь приёмки %s.", part, dep, dep))
			}
			if err != nil {
				return err
			}
			if state != "accepted" {
				return problem(fmt.Sprintf("%s: зависимость %s ещё не принята (статус: %s). Дождитесь приёмки %s.", part, dep, state, dep))
			}
		case planning.IsTask(dep):
			num, ok := planning.ParseTaskNumber(dep)
			if !ok {
				return problem(fmt.Sprintf("%s: некорректная зависимость %q.", part, raw))
			}
			taskNum := int32(num)
			state, err := q.RunGetTaskProgressState(w.Context, &taskNum)
			if errors.Is(err, pgx.ErrNoRows) {
				return problem(fmt.Sprintf("%s: зависимость %s не найдена. Дождитесь завершения %s.", part, dep, dep))
			}
			if err != nil {
				return err
			}
			if state != "evidence_complete" {
				return problem(fmt.Sprintf("%s: зависимость %s ещё не завершена (статус: %s). Дождитесь завершения %s.", part, dep, state, dep))
			}
		default:
			return problem(fmt.Sprintf("%s: некорректная зависимость %q.", part, raw))
		}
	}
	return nil
}

func (w Work) CheckOverlap(repo, part string, scope []string, excludeRun int64, derived ...string) error {
	if len(scope) == 0 {
		return nil
	}
	rows, err := dbgen.New(w.Tx).RunListActiveScopesByRepo(w.Context, dbgen.RunListActiveScopesByRepoParams{
		Repo: repo,
		ID:   excludeRun,
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		paths, err := DecodeRunPaths(row.Paths)
		if err != nil {
			return err
		}
		if overlap := schedule.NonDerivedOverlappingPaths(scope, paths, derived); len(overlap) > 0 {
			return problem(fmt.Sprintf("%s: путь %s занят активным запуском VRN-%d %s (владелец: %s). Дождитесь окончания запуска или уточните пути плана.", part, FormatOverlapPaths(overlap), RunTaskNumber(row.Number), row.Part, row.Holder))
		}
	}
	return nil
}

type runScope struct {
	plan                                           int
	updatedRev                                     int64
	repo, root, branch, targetBranch, base, holder string
	holdActive                                     bool
	paths                                          []string
}

// activeRunBinding resolves and validates DB-side run ownership, checkout coordinates,
// and critical gate without running any Git subprocesses.
func (w Work) activeRunBinding(c Command) (runScope, error) {
	row, err := dbgen.New(w.Tx).RunGetActiveBinding(w.Context, dbgen.RunGetActiveBindingParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return runScope{}, err
	}
	paths, err := DecodeRunPaths(row.Paths)
	if err != nil {
		return runScope{}, err
	}
	b := runScope{
		plan:         int(row.PlanRev),
		updatedRev:   row.UpdatedRev,
		repo:         row.Repo,
		root:         row.Root,
		branch:       row.Branch,
		targetBranch: row.TargetBranch,
		base:         row.BaseSha,
		holder:       row.Holder,
		holdActive:   row.HoldActive,
		paths:        paths,
	}
	if holder := strings.TrimSpace(c.Holder); holder != "" && holder != b.holder {
		return b, problem(c.Part + ": запуск принадлежит другому исполнителю. Проверьте next.")
	}
	if b.repo == "" || w.Services.Project != b.repo || b.root != c.Root || b.branch != c.Branch {
		return b, problem(c.Part + ": проверьте проект, рабочий каталог и ветку запуска через next.")
	}
	return b, nil
}

// Both the editor preflight and final submission resolve the same current binding.
func (w Work) activeRun(c Command) (runScope, error) {
	b, err := w.activeRunBinding(c)
	if err != nil {
		return b, err
	}
	if err = w.CheckCritical(c.Task, c.Part); err != nil {
		return b, err
	}
	if b.holdActive {
		return b, deskkit.Forbidden(c.Part+": запуск удерживается оператором (hold_active); дождитесь снятия hold.", ErrRunHeld)
	}
	if pf := ActionPreflightFromContext(w.Context); pf.matchesSubmit(c, b) {
		if pf.headErr != nil {
			if pf.remote {
				return b, pf.headErr
			}
			return b, problem(c.Part + ": " + pf.headErr.Error() + ". Проверьте next.")
		}
		if pf.head != c.SHA || !pf.contains {
			return b, problem(c.Part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
		}
		return b, nil
	}
	if isRemoteSubmitCommand(c) {
		r, ok := w.Services.RepoForBranch(b.repo, b.targetBranch)
		if !ok {
			return b, problem(c.Part + ": репозиторий не подключен на сервере.")
		}
		if _, err := verifyRemoteRunSubmitCommit(w.Context, r, b, c.Run, c.Part, c.SHA, commandRemoteRef(c)); err != nil {
			return b, err
		}
		return b, nil
	}
	if err := w.Services.verifyRunWorktreeHead(w.Context, b, c.Part, c.SHA); err != nil {
		return b, err
	}
	return b, nil
}

func (w Work) checkRun(c Command) error {
	if c.Run == 0 {
		if w.Services.Project == "" {
			return nil
		}
		repo, err := dbgen.New(w.Tx).RunGetTaskRepo(w.Context, c.Task)
		if err != nil {
			return err
		}
		if repo != "" {
			return problem(c.Part + ": для кода нужен действующий запуск. Сверьте next и передайте -run.")
		}
		return nil
	}
	b, err := w.activeRun(c)
	if err != nil {
		return err
	}
	r, ok := w.Services.RepoForBranch(b.repo, b.targetBranch)
	if !ok {
		return problem(c.Part + ": репозиторий не подключен на сервере.")
	}
	var diffErr error
	if pf := ActionPreflightFromContext(w.Context); pf.matchesSubmit(c, b) && pf.diffChecked {
		diffErr = pf.diffErr
	} else {
		diffErr = r.CheckDiff(w.Context, b.base, c.SHA, b.paths)
	}
	if diffErr != nil {
		return problem(c.Part + ": " + diffErr.Error() + ". Исправьте изменения или согласуйте новый план.")
	}
	return checkCandidateForCommand(w, c, r, b.paths, true, isRemoteSubmitCommand(c), commandRemoteRef(c))
}

func (w Work) endRun(c Command, request int64) error {
	if c.Run <= 0 {
		return problem("Укажите номер запуска")
	}
	q := dbgen.New(w.Tx)
	curHolder, err := q.RunLockActiveHolder(w.Context, dbgen.RunLockActiveHolderParams{
		ID:     c.Run,
		TaskID: c.Task,
	})
	if err != nil {
		return err
	}
	if holder := strings.TrimSpace(c.Holder); holder != "" && holder != curHolder {
		return problem("Завершить запуск может только его текущий владелец")
	}
	meta, metaErr := q.RunSnapshotGetRunMeta(w.Context, c.Run)
	if _, err := q.RunEnd(w.Context, dbgen.RunEndParams{
		RequestID: request,
		ID:        c.Run,
		TaskID:    c.Task,
	}); err != nil {
		return err
	}
	if err := q.RunCancelPendingHandoffs(w.Context, c.Run); err != nil {
		return err
	}
	if metaErr == nil {
		runID := c.Run
		candidates := w.liveSnapshotCleanupCandidates(meta)
		if len(candidates) > 0 {
			if !deferPostCommit(w.Context, func(postCtx context.Context) {
				cleanupLiveSnapshotRefCandidates(postCtx, runID, candidates)
			}) {
				cleanupLiveSnapshotRefCandidates(w.Context, runID, candidates)
			}
		}
	}
	return nil
}

type postCommitHooksKey struct{}

// PostCommitHooks collects side effects (such as Git ref cleanup) that must run
// after the enclosing PostgreSQL transaction commits rather than while holding DB locks.
type PostCommitHooks struct {
	fns []func(context.Context)
}

func WithPostCommitHooks(ctx context.Context) (context.Context, *PostCommitHooks) {
	h := &PostCommitHooks{}
	return context.WithValue(ctx, postCommitHooksKey{}, h), h
}

func (h *PostCommitHooks) Reset() {
	if h == nil {
		return
	}
	h.fns = h.fns[:0]
}

func (h *PostCommitHooks) Run(ctx context.Context) {
	if h == nil {
		return
	}
	for _, fn := range h.fns {
		if fn != nil {
			fn(ctx)
		}
	}
}

func deferPostCommit(ctx context.Context, fn func(context.Context)) bool {
	h, _ := ctx.Value(postCommitHooksKey{}).(*PostCommitHooks)
	if h == nil {
		return false
	}
	h.fns = append(h.fns, fn)
	return true
}

func (w Work) liveSnapshotCleanupCandidates(meta dbgen.RunSnapshotGetRunMetaRow) []string {
	var candidates []string
	if w.Services != nil && meta.Repo != "" && meta.Repo != "none" {
		if r, ok := w.Services.RepoForBranch(meta.Repo, meta.TargetBranch); ok && strings.TrimSpace(r.Path) != "" {
			candidates = append(candidates, strings.TrimSpace(r.Path))
		} else if r, ok := w.Services.Repos[meta.Repo]; ok && strings.TrimSpace(r.Path) != "" {
			candidates = append(candidates, strings.TrimSpace(r.Path))
		}
	}
	if root := strings.TrimSpace(meta.Root); root != "" && (len(candidates) == 0 || candidates[0] != root) {
		candidates = append(candidates, root)
	}
	return candidates
}

// cleanupLiveSnapshotRefCandidates deterministically removes refs/vernier/live/<run_id> when a run ends
// without touching refs/vernier/runs/<run_id> or immutable review_request_git_snapshot rows.
func cleanupLiveSnapshotRefCandidates(parentCtx context.Context, runID int64, candidates []string) {
	if runID <= 0 || len(candidates) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
	defer cancel()
	for _, dir := range candidates {
		if err := gitcheck.DefaultSnapshotBackend.CleanupLiveSnapshotRef(ctx, dir, runID); err == nil {
			return
		}
	}
}
