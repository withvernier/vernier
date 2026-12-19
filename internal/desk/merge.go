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

func repoMergeGate(repoPath string) chan struct{} {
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
	return ch
}

func lockRepoMerge(ctx context.Context, repoPath string) (func(), error) {
	ch := repoMergeGate(repoPath)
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
	ctx, cancel := a.mergeContext(ctx)
	defer cancel()
	var pins cleanupPins
	if input.CleanupWorktree {
		pins = captureCleanupPins(ctx, a.repos[a.project].Path)
	}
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
	a.previews.stopBranch(input.Source)
	resp := mergeResponse{Merged: true, Verified: verified, Mode: mode}
	if input.CleanupWorktree {
		if repo, ok := a.repos[a.project]; ok {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 15*time.Second)
			defer cleanCancel()
			if unlock, lockErr := lockRepoMerge(cleanCtx, repo.Path); lockErr == nil {
				resp.CleanedWorktree, resp.CleanedBranch, resp.CleanupWarning = a.cleanupMergedWorktree(cleanCtx, repo.Path, input.Source, input.Target, pins.forSource(input.Source, input.SHA, input.SyncHead))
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
	prep, err := a.prepareMerge(ctx, input, repo)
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

	receipt, err := a.applyPendingMerge(ctx, repo, input, prep)
	if err != nil {
		return nil, "", err
	}
	mode := firstNonEmptyTrimmed(receipt.plan.MergeMode, gitcheck.MergeModeFastForward)
	a.recordReviewedMerge(ctx, repo, receipt.plan, mode, receipt.primaryTaskID, receipt.requests)
	return receipt.requests, mode, nil
}

type mergeReceipt struct {
	plan          gitcheck.Integration
	requests      []int64
	primaryTaskID string
}

// Both mailbox and pair callers hold the repository lock until logging.
// Git refs and local policy can change without advancing the Desk revision.
func (a *App) applyPendingMerge(ctx context.Context, repo gitcheck.Repository, input mergeRequest, prep preparedMergeWithPins) (mergeReceipt, error) {
	data, snap, err := a.mergeSnapshot(ctx, input.Rev)
	if err != nil {
		return mergeReceipt{}, mapMergeTimeoutErr(ctx, err)
	}
	plan, suite, err := a.revalidatePreparedPlan(ctx, repo, data, snap, input, prep)
	if err != nil {
		return mergeReceipt{}, err
	}
	if suite.id == "" {
		if suite, err = integrationSuite(ctx, repo, plan, data); err != nil {
			return mergeReceipt{}, err
		}
	}
	requests, task, err := a.pendingMergeRequests(ctx, repo, input.Rev, plan.Commits, prep.expectedReqs)
	if err != nil {
		return mergeReceipt{}, mapMergeTimeoutErr(ctx, err)
	}
	if err := applyReviewedMerge(ctx, repo, plan, suite, prep.preparedMergeResult); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return mergeReceipt{}, mapMergeTimeoutErr(ctx, err)
		}
		return mergeReceipt{}, a.attachMergeFailureArtifact(ctx, repo, plan, data, mergeProblem(err))
	}
	return mergeReceipt{plan: plan, requests: requests, primaryTaskID: task}, nil
}

func mapMergeTimeoutErr(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
	}
	return err
}

func applyReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, suite mergeSuite, prep preparedMergeResult) error {
	if prep.derivedResolved != nil {
		return applyDerivedResolvedMerge(ctx, repo, matched, suite.id, prep.derivedResolved)
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return repo.ApplyVerified(ctx, matched, suite.id, prep.verified)
	}
	if _, err := suite.fastForwardProof(ctx, repo, matched, prep.ffProof); err != nil {
		return err
	}
	return repo.Integrate(ctx, matched)
}

func (a *App) prepareMerge(ctx context.Context, input mergeRequest, repo gitcheck.Repository) (preparedMergeWithPins, error) {
	var empty preparedMergeWithPins
	repo.Branch = firstNonEmptyTrimmed(input.Target, repo.Branch)
	rules, ruleErr := approvedDerivedArtifactRules(repo)
	if ruleErr != nil {
		return empty, ruleErr
	}
	derivedRules, derivedErr := loadDerivedMergeRules(ctx, repo, input.TargetHead)
	data, snap, err := a.mergeSnapshot(ctx, input.Rev)
	if err != nil {
		return empty, err
	}
	for _, p := range a.integrations(ctx, data) {
		if !input.matches(p) {
			continue
		}
		prep, err := pinMergePlan(snap, input.Rev, p)
		if err != nil {
			return empty, err
		}
		hasDerivedPolicy := len(derivedRules) > 0 || len(rules) > 0 || derivedErr != nil
		if hasDerivedPolicy && len(p.Conflicts) > 0 && p.SyncHead == "" && p.MergeBlocked == "" &&
			len(p.Warnings) == 1 && len(p.Commits) > 0 && p.Commits[0] == p.SHA {
			if derivedErr != nil {
				return empty, problem(derivedErr.Error())
			}
			if _, ok := matchDerivedConflictRules(p.Conflicts, derivedRules); ok {
				prep.preparedMergeResult, err = prepareDerivedConflictMerge(ctx, repo, p, input, data, derivedRules, rules)
				prep.derivedConflicts = sortedStringSlice(p.Conflicts)
				return prep, a.attachMergeFailureArtifact(ctx, repo, p, data, err)
			}
			return prep, nil
		}
		if p.UpdateCheckout != input.UpdateCheckout {
			return empty, nil
		}
		if !p.CanMerge || len(p.Warnings) > 0 || p.MergeBlocked != "" {
			return prep, nil
		}
		prep.preparedMergeResult, prep.upgradedFFToThreeWay, err = prepareCleanDerivedPlan(ctx, repo, p, data, prep.preparedMergeResult, rules)
		return prep, a.attachMergeFailureArtifact(ctx, repo, p, data, err)
	}
	return empty, nil
}

func prepareCleanDerivedPlan(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, data json.RawMessage, prep preparedMergeResult, rules []DerivedArtifactRule) (preparedMergeResult, bool, error) {
	var empty preparedMergeResult
	transform := derivedTreeTransform(repo, rules)
	if p.MergeMode == gitcheck.MergeModeThreeWay {
		suite, err := integrationSuite(ctx, repo, p, data)
		if err != nil {
			return empty, false, err
		}
		v, err := repo.CheckIntegrationWithTransform(ctx, p, suite.id, transform, suite.run(repo))
		if err != nil {
			return empty, false, mergeProblem(err)
		}
		prep.suite, prep.verified = suite, v
		return prep, false, nil
	}
	triggered, sourceTree, err := planTriggersDerivedRules(ctx, repo, p, rules)
	if err != nil {
		return empty, false, problem(err.Error())
	}
	if triggered && p.SyncHead != "" {
		nextTree, err := materializeDerivedArtifacts(ctx, repo, p.TargetHead, sourceTree, rules)
		if err != nil {
			return empty, false, problem(err.Error())
		}
		if nextTree != sourceTree {
			return empty, false, problem("Материализация derived_artifacts требует слияния без syncHead или через пакетное слияние.")
		}
	}
	if !triggered || p.SyncHead != "" {
		suite, proof, err := verifyFastForwardSuite(ctx, repo, p, data)
		if err != nil {
			return empty, false, err
		}
		prep.suite, prep.ffProof = suite, proof
		return prep, false, nil
	}
	suite, err := integrationSuite(ctx, repo, p, data)
	if err != nil {
		return empty, false, err
	}
	v, err := repo.CheckFastForwardWithTransform(ctx, p, suite.id, transform, suite.run(repo))
	if err != nil {
		return empty, false, mergeProblem(err)
	}
	prep.plan.MergeMode = gitcheck.MergeModeThreeWay
	prep.suite, prep.verified = suite, v
	return prep, true, nil
}

func prepareDerivedConflictMerge(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, input mergeRequest, data json.RawMessage, derivedRules []derivedMergeRule, artifactRules []DerivedArtifactRule) (preparedMergeResult, error) {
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
	if !suite.confirms(proof, finalTreeOID) {
		return empty, problem("Нет подтверждения обязательных проверок итогового дерева.")
	}
	return preparedMergeResult{
		preparedMerge: preparedMerge{plan: resolved, suite: suite, hasPlan: true},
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
