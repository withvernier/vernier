package desk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gofrs/flock"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type mergeRequest struct {
	Background      bool   `json:"background,omitempty" required:"false"`
	CommandID       string `json:"command_id,omitempty" required:"false"`
	Rev             int64  `json:"rev" required:"false"`
	Repo            string `json:"repo" required:"false"`
	Source          string `json:"source" required:"false"`
	Target          string `json:"target" required:"false"`
	SHA             string `json:"sha" required:"false"`
	TargetHead      string `json:"targetHead" required:"false"`
	SyncHead        string `json:"syncHead" required:"false"`
	UpdateCheckout  bool   `json:"updateCheckout" required:"false"`
	Confirm         bool   `json:"confirm_l4" required:"false"`
	CleanupWorktree bool   `json:"cleanup_worktree,omitempty" required:"false"`
}

type mergeResponse struct {
	Pending         bool   `json:"pending,omitempty"`
	Merged          bool   `json:"merged"`
	Verified        bool   `json:"verified"`
	Mode            string `json:"mode,omitempty"`
	CleanedWorktree string `json:"cleaned_worktree,omitempty"`
	CleanedBranch   string `json:"cleaned_branch,omitempty"`
	CleanupWarning  string `json:"cleanup_warning,omitempty"`
}

// repoMergeLocks serializes Git ref integrations per repository in Go so slow Git I/O
// never needs to hold a PostgreSQL desk_meta FOR UPDATE lock across subprocesses.
var repoMergeLocks struct {
	mu    sync.Mutex
	locks map[string]chan struct{}
}

func lockRepoMerge(ctx context.Context, repoPath string) (func(), error) {
	repoMergeLocks.mu.Lock()
	if repoMergeLocks.locks == nil {
		repoMergeLocks.locks = make(map[string]chan struct{})
	}
	ch, ok := repoMergeLocks.locks[repoPath]
	if !ok {
		ch = make(chan struct{}, 1)
		repoMergeLocks.locks[repoPath] = ch
	}
	repoMergeLocks.mu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Only the project mailbox exposes this operation. The agent action endpoint has no merge command.
func (a *App) mergeFromMail(ctx context.Context, input mergeRequest) (mergeResponse, error) {
	if !input.confirmed() {
		return mergeResponse{}, huma.Error400BadRequest("Подтвердите обе ветки и версию в письме слияния.")
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	requests, mode, err := a.mergeReviewed(ctx, input)
	if err != nil {
		return mergeResponse{}, err
	}
	// Git and PostgreSQL cannot commit atomically. The watcher retries missing proofs.
	verified := false
	err = a.observeGit(ctx)
	if err == nil {
		verified, err = dbgen.New(a.db).MergeVerifyGitProofCount(ctx, dbgen.MergeVerifyGitProofCountParams{
			Repo:          input.Repo,
			Branch:        input.Target,
			ExpectedCount: int64(len(requests)),
			RequestIds:    requests,
		})
	}
	if err != nil {
		log.Printf("Ожидается сверка Git после слияния: %T", err)
	}
	resp := mergeResponse{Merged: true, Verified: verified, Mode: mode}
	if input.CleanupWorktree {
		if repo, ok := a.repos[a.project]; ok {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 15*time.Second)
			defer cleanCancel()
			if unlock, lockErr := lockRepoMerge(cleanCtx, repo.Path); lockErr == nil {
				resp.CleanedWorktree, resp.CleanedBranch, resp.CleanupWarning = a.cleanupMergedWorktree(cleanCtx, repo.Path, input.Source, input.Target)
				unlock()
			} else {
				resp.CleanupWarning = "Не удалось получить блокировку репозитория для очистки worktree: " + lockErr.Error()
			}
		}
	}
	a.triggerMergePrewarm("merge", "")
	return resp, nil
}

func (a *App) mergeReviewed(ctx context.Context, input mergeRequest) ([]int64, string, error) {
	repo, err := a.resolveMergeTargetRepo(ctx, input.Repo, input.Target)
	if err != nil {
		return nil, "", err
	}
	if !input.Confirm {
		return nil, "", problem("Подтвердите слияние в Почте.")
	}
	prep, err := a.prepareMergeWithDerived(ctx, input, repo)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	unlock, err := lockRepoMerge(ctx, repo.Path)
	if err != nil {
		return nil, "", mapMergeTimeoutErr(ctx, err)
	}
	defer unlock()

	var data json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&data); err != nil {
		return nil, "", mapMergeTimeoutErr(ctx, err)
	}
	var meta struct{ Rev int64 }
	if json.Unmarshal(data, &meta) != nil || meta.Rev != input.Rev {
		return nil, "", stale
	}

	matched, suite, err := a.matchReviewedPlan(ctx, data, input, meta.Rev, prep)
	if err != nil {
		return nil, "", err
	}
	if suite.id == "" {
		if suite, err = integrationSuite(ctx, repo, matched, data); err != nil {
			return nil, "", err
		}
	}
	requests, primaryTaskID, err := a.pendingMergeRequests(ctx, repo, input.Rev, matched.Commits)
	if err != nil {
		return nil, "", mapMergeTimeoutErr(ctx, err)
	}
	if err := applyReviewedMerge(ctx, repo, matched, suite, prep); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "", problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
		}
		return nil, "", a.attachMergeFailureArtifact(ctx, repo, matched, data, mergeProblem(err))
	}
	mode := gitcheck.MergeModeFastForward
	if matched.MergeMode != "" {
		mode = matched.MergeMode
	}
	a.recordReviewedMerge(ctx, repo, matched, mode, primaryTaskID, requests)
	return requests, mode, nil
}

func mapMergeTimeoutErr(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
	}
	return err
}

func (a *App) matchReviewedPlan(ctx context.Context, data json.RawMessage, input mergeRequest, rev int64, prep preparedMergeResult) (gitcheck.Integration, mergeSuite, error) {
	if prep.hasPlan && prep.rev == rev && prep.plan.Target == input.Target {
		p := prep.plan
		if len(p.Warnings) > 0 {
			return gitcheck.Integration{}, mergeSuite{}, problem(p.Warnings[0])
		}
		if p.MergeBlocked != "" {
			return gitcheck.Integration{}, mergeSuite{}, problem(p.MergeBlocked)
		}
		if !p.CanMerge {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		return p, prep.suite, nil
	}
	for _, plan := range a.integrations(ctx, data) {
		if plan.Target != input.Target || plan.SHA != input.SHA || plan.TargetHead != input.TargetHead || plan.Source != input.Source || plan.SyncHead != input.SyncHead {
			continue
		}
		if plan.UpdateCheckout != input.UpdateCheckout {
			return gitcheck.Integration{}, mergeSuite{}, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
		}
		if len(plan.Warnings) > 0 {
			return gitcheck.Integration{}, mergeSuite{}, problem(plan.Warnings[0])
		}
		if plan.MergeBlocked != "" {
			return gitcheck.Integration{}, mergeSuite{}, problem(plan.MergeBlocked)
		}
		if !plan.CanMerge {
			return gitcheck.Integration{}, mergeSuite{}, stale
		}
		return plan, mergeSuite{}, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return gitcheck.Integration{}, mergeSuite{}, problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
	}
	return gitcheck.Integration{}, mergeSuite{}, problem("Состав слияния или ветки изменились. Обновите письмо и сверьте Git.")
}

func applyReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, suite mergeSuite, prep preparedMergeResult) error {
	if prep.derivedResolved != nil {
		return applyDerivedResolvedMerge(ctx, repo, matched, suite.id, prep.derivedResolved)
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return repo.ApplyVerified(ctx, matched, suite.id, prep.verified)
	}
	tip := matched.SHA
	if matched.SyncHead != "" {
		tip = matched.SyncHead
	}
	tipTree, treeErr := repo.CommitTreeSHA(ctx, tip)
	if treeErr != nil || tipTree == "" {
		return errors.New("Не удалось определить tree_sha итогового коммита.")
	}
	proof := prep.ffProof
	if !proof.Passed || proof.Checks != suite.id || proof.Tree != tipTree {
		var err error
		if proof, err = suite.run(repo)(ctx, tip); err != nil {
			return err
		}
		if !proof.Passed || proof.Checks != suite.id || proof.Tree != tipTree {
			return errors.New("Нет подтверждения обязательных проверок итогового дерева.")
		}
	}
	return repo.Integrate(ctx, matched)
}

func (a *App) prepareMergeWithDerived(ctx context.Context, input mergeRequest, repo gitcheck.Repository) (preparedMergeResult, error) {
	rules, ruleErr := approvedDerivedArtifactRules(repo)
	if ruleErr != nil {
		return preparedMergeResult{}, ruleErr
	}
	derivedRules, derivedErr := loadDerivedMergeRules(ctx, repo, input.TargetHead)
	if len(rules) == 0 && len(derivedRules) == 0 && derivedErr == nil {
		pm, err := a.prepareMerge(ctx, input, repo)
		if pm.hasPlan && pm.plan.Target != input.Target {
			pm = preparedMerge{}
		}
		return preparedMergeResult{preparedMerge: pm}, err
	}
	var empty preparedMergeResult
	var data json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&data); err != nil {
		return empty, err
	}
	var meta struct{ Rev int64 }
	if json.Unmarshal(data, &meta) != nil || meta.Rev != input.Rev {
		return empty, stale
	}
	for _, p := range a.integrations(ctx, data) {
		if p.Target != input.Target || p.SHA != input.SHA || p.TargetHead != input.TargetHead || p.Source != input.Source || p.SyncHead != input.SyncHead {
			continue
		}
		prep := preparedMergeResult{preparedMerge: preparedMerge{rev: meta.Rev, plan: p, hasPlan: true}}
		if len(p.Conflicts) > 0 && p.SyncHead == "" && p.MergeBlocked == "" && len(p.Warnings) == 1 && len(p.Commits) > 0 && p.Commits[0] == p.SHA {
			if derivedErr != nil {
				return empty, problem(derivedErr.Error())
			}
			if _, ok := matchDerivedConflictRules(p.Conflicts, derivedRules); ok {
				res, err := prepareDerivedConflictMerge(ctx, repo, p, input, data, meta.Rev, derivedRules, rules)
				return res, a.attachMergeFailureArtifact(ctx, repo, p, data, err)
			}
			return prep, nil
		}
		if p.UpdateCheckout != input.UpdateCheckout {
			return empty, nil
		}
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" {
			return prep, nil
		}
		res, err := prepareCleanDerivedPlan(ctx, repo, p, data, prep, rules)
		return res, a.attachMergeFailureArtifact(ctx, repo, p, data, err)
	}
	return empty, nil
}

func prepareCleanDerivedPlan(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, data json.RawMessage, prep preparedMergeResult, rules []DerivedArtifactRule) (preparedMergeResult, error) {
	var empty preparedMergeResult
	transform := derivedTreeTransform(repo, rules)
	if p.MergeMode == gitcheck.MergeModeThreeWay {
		suite, err := integrationSuite(ctx, repo, p, data)
		if err != nil {
			return empty, err
		}
		var v gitcheck.VerifiedIntegration
		if transform != nil {
			v, err = repo.CheckIntegrationWithTransform(ctx, p, suite.id, transform, suite.run(repo))
		} else {
			v, err = repo.CheckIntegration(ctx, p, suite.id, suite.run(repo))
		}
		if err != nil {
			return empty, mergeProblem(err)
		}
		prep.suite, prep.verified = suite, v
		return prep, nil
	}
	triggered, sourceTree, err := planTriggersDerivedRules(ctx, repo, p, rules)
	if err != nil {
		return empty, problem(err.Error())
	}
	if !triggered {
		suite, proof, err := verifyFastForwardSuite(ctx, repo, p, data)
		if err != nil {
			return empty, err
		}
		prep.suite, prep.ffProof = suite, proof
		return prep, nil
	}
	if p.SyncHead != "" {
		nextTree, err := materializeDerivedArtifacts(ctx, repo, p.TargetHead, sourceTree, rules)
		if err != nil {
			return empty, problem(err.Error())
		}
		if nextTree != sourceTree {
			return empty, problem("Материализация derived_artifacts требует слияния без syncHead или через пакетное слияние.")
		}
		suite, proof, err := verifyFastForwardSuite(ctx, repo, p, data)
		if err != nil {
			return empty, err
		}
		prep.suite, prep.ffProof = suite, proof
		return prep, nil
	}
	suite, err := integrationSuite(ctx, repo, p, data)
	if err != nil {
		return empty, err
	}
	v, err := repo.CheckFastForwardWithTransform(ctx, p, suite.id, transform, suite.run(repo))
	if err != nil {
		return empty, mergeProblem(err)
	}
	prep.plan.MergeMode = gitcheck.MergeModeThreeWay
	prep.suite, prep.verified = suite, v
	return prep, nil
}

func prepareDerivedConflictMerge(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, input mergeRequest, data json.RawMessage, rev int64, derivedRules []derivedMergeRule, artifactRules []DerivedArtifactRule) (preparedMergeResult, error) {
	var empty preparedMergeResult
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return empty, problem(err.Error())
	}
	if checkout != input.UpdateCheckout {
		return empty, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	resolved := p
	resolved.Conflicts, resolved.Warnings = nil, nil
	resolved.MergeMode, resolved.UpdateCheckout, resolved.CanMerge = gitcheck.MergeModeThreeWay, checkout, true
	suite, err := integrationSuite(ctx, repo, resolved, data)
	if err != nil {
		return empty, err
	}
	commitSHA, finalTreeOID, err := resolveDerivedThreeWayConflict(ctx, repo, resolved, derivedRules, artifactRules)
	if err != nil {
		return empty, problem(err.Error())
	}
	proof, err := suite.run(repo)(ctx, commitSHA)
	if err != nil {
		return empty, mergeProblem(err)
	}
	if !proof.Passed || proof.Tree != finalTreeOID || proof.Checks != suite.id {
		return empty, problem("Нет подтверждения обязательных проверок итогового дерева.")
	}
	return preparedMergeResult{
		preparedMerge: preparedMerge{rev: rev, plan: resolved, suite: suite, hasPlan: true},
		derivedResolved: &resolvedDerivedMerge{
			repo: repo, source: resolved.Source, targetHead: resolved.TargetHead,
			sha: resolved.SHA, commit: commitSHA, tree: finalTreeOID,
			checks: suite.id, checkout: resolved.UpdateCheckout,
		},
	}, nil
}

func createDerivedMergeCommit(ctx context.Context, repo gitcheck.Repository, treeOID string, plan gitcheck.Integration) (string, error) {
	authorName := strings.TrimSpace(os.Getenv("GIT_AUTHOR_NAME"))
	if authorName == "" {
		authorName = "Vernier Desk"
	}
	authorEmail := strings.TrimSpace(os.Getenv("GIT_AUTHOR_EMAIL"))
	if authorEmail == "" {
		authorEmail = "vrn-desk@local"
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo.Path,
		"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false", "-c", "core.fsmonitor=false",
		"-c", "user.name="+authorName, "-c", "user.email="+authorEmail,
		"commit-tree", treeOID, "-p", plan.TargetHead, "-p", plan.SHA,
		"-m", fmt.Sprintf("CTX: merge %s into %s", plan.Source, plan.Target),
	)
	cmd.Env = scratchGitEnv("", "", "")
	out, err := cmd.Output()
	commitSHA := strings.TrimSpace(string(out))
	if err != nil || !isValidHexSHA40(commitSHA) {
		return "", errors.New("не удалось создать merge-коммит для derived_paths")
	}
	return commitSHA, nil
}

func applyDerivedResolvedMerge(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, checks string, v *resolvedDerivedMerge) error {
	if v == nil || repo != v.repo || p.Source != v.source || p.TargetHead != v.targetHead || p.SHA != v.sha ||
		p.UpdateCheckout != v.checkout || p.SyncHead != "" || !p.CanMerge ||
		p.MergeMode != gitcheck.MergeModeThreeWay || checks == "" || checks != v.checks {
		return errors.New("изменились данные слияния или обязательные проверки")
	}
	lockPath, err := repo.MergeLockPath(ctx)
	if err != nil {
		return err
	}
	fl := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := fl.TryLockContext(ctx, 20*time.Millisecond)
	if err != nil || !locked {
		_ = fl.Close()
		return errors.New("не удалось захватить блокировку слияния")
	}
	defer func() { _ = fl.Unlock() }()

	if head, err := repo.Head(ctx, p.Target); err != nil || head != p.TargetHead {
		return fmt.Errorf("ветка %s изменилась. Обновите письмо", p.Target)
	}
	if head, err := repo.Head(ctx, p.Source); err != nil || head != p.SHA {
		return fmt.Errorf("ветка %s изменилась. Обновите письмо", p.Source)
	}
	if tree, err := repo.CommitTreeSHA(ctx, v.commit); err != nil || tree != v.tree {
		return errors.New("проверенное дерево слияния недоступно")
	}
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return err
	}
	if checkout != p.UpdateCheckout {
		return errors.New("рабочая копия изменилась. Обновите письмо")
	}
	return updateDerivedTargetRef(ctx, repo, p, v.commit)
}

func updateDerivedTargetRef(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, newHead string) (result error) {
	if p.UpdateCheckout {
		cmd := exec.CommandContext(ctx, "git", "-C", repo.Path,
			"-c", "core.fsmonitor=false", "-c", "submodule.recurse=false",
			"merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-edit", "--no-stat", newHead)
		cmd.Env = scratchGitEnv("", "", "")
		if err := cmd.Run(); err != nil {
			return errors.New("Git отклонил обновление рабочей копии. Проверьте незакоммиченные файлы и локальные хуки")
		}
		if tip, err := repo.Head(ctx, p.Target); err != nil || tip != newHead {
			return errors.New("не удалось подтвердить вершину целевой ветки")
		}
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo.Path, "update-ref", "--stdin", "--no-deref", "-m", "CTX: 3-way merge "+p.Source)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = time.Second
	failed := errors.New("Git отклонил обновление ветки. Проверьте вершины веток и локальные хуки")
	in, err := cmd.StdinPipe()
	if err != nil {
		return failed
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		in.Close()
		return failed
	}
	unconfirmed := errors.New("Git не подтвердил обновление ветки. Выполните сверку")
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil && result == nil {
			result = unconfirmed
		}
	}()
	reply := bufio.NewScanner(out)
	_, err = fmt.Fprintf(in, "start\nverify refs/heads/%s %s\nupdate refs/heads/%s %s %s\nprepare\n", p.Source, p.SHA, p.Target, newHead, p.TargetHead)
	if err != nil || !reply.Scan() || reply.Text() != "start: ok" || !reply.Scan() || reply.Text() != "prepare: ok" {
		return failed
	}
	if _, err := fmt.Fprintln(in, "commit"); err != nil || !reply.Scan() || reply.Text() != "commit: ok" {
		return unconfirmed
	}
	return nil
}

// Recheck the revision and accepted requests under a short FOR SHARE transaction.
// This synchronizes with FOR UPDATE mutations without blocking checkWrite or running Git under the database lock.
func (a *App) pendingMergeRequests(ctx context.Context, repo gitcheck.Repository, expectedRev int64, commits []string) ([]int64, string, error) {
	var requests []int64
	var primaryTaskID string
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.LockDeskRevForShare(ctx)
		if e != nil {
			return e
		}
		if rev != expectedRev {
			return stale
		}
		rows, e := q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo:    repo.Key,
			Branch:  repo.Branch,
			Commits: commits,
		})
		if e != nil {
			return e
		}
		for _, r := range rows {
			requests = append(requests, r.RequestID)
			if primaryTaskID == "" {
				primaryTaskID = r.TaskID
			}
		}
		if len(requests) == 0 {
			return stale
		}
		return nil
	})
	return requests, primaryTaskID, err
}

func (a *App) recordReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, mode, primaryTaskID string, requests []int64) {
	mergeKind := "ff"
	if mode == gitcheck.MergeModeThreeWay {
		mergeKind = "three_way"
	}
	sourceSHA := matched.SHA
	if matched.SyncHead != "" {
		sourceSHA = matched.SyncHead
	}
	appliedSHA, headErr := repo.Head(ctx, repo.Branch)
	if headErr != nil || appliedSHA == "" {
		appliedSHA = sourceSHA
	}
	var taskArg *string
	if primaryTaskID != "" {
		taskArg = &primaryTaskID
	}
	var reqArg *int64
	if len(requests) > 0 {
		id := requests[0]
		reqArg = &id
	}
	if logErr := dbgen.New(a.db).MergeInsertHarnessLog(ctx, dbgen.MergeInsertHarnessLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: appliedSHA,
		SourceSha:  sourceSHA,
		MergeKind:  mergeKind,
		TaskID:     taskArg,
		RequestID:  reqArg,
	}); logErr != nil {
		log.Printf("Не удалось записать harness_merge_log: %v", logErr)
	}
}

func (a *App) revertAutoMerge(ctx context.Context, targetBranch, preMergeSHA, mergedSHA string) (string, error) {
	repo, err := a.resolveMergeTargetRepo(ctx, a.project, targetBranch)
	if err != nil {
		return "", problem("Проверьте проект и целевую ветку для отката авто-слияния.")
	}
	if !isValidHexSHA40(preMergeSHA) || !isValidHexSHA40(mergedSHA) {
		return "", problem("Некорректные SHA коммитов для отката авто-слияния.")
	}
	unlock, err := lockRepoMerge(ctx, repo.Path)
	if err != nil {
		return "", mapMergeTimeoutErr(ctx, err)
	}
	defer unlock()
	head, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return "", problem("Не удалось прочитать текущую вершину ветки: " + err.Error())
	}
	revertedSHA, err := revertAutoMergeGit(ctx, repo, head, preMergeSHA, mergedSHA)
	if err != nil {
		return "", problem(err.Error())
	}
	_ = a.observeGit(ctx)
	return revertedSHA, nil
}
