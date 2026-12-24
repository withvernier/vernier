package integration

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

	"github.com/gofrs/flock"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

type resolvedDerivedMerge struct {
	repo                                          gitcheck.Repository
	source, targetHead, sha, commit, tree, checks string
	checkout                                      bool
}

type preparedMergeResult struct {
	preparedMerge
	derivedResolved *resolvedDerivedMerge
}

type MergeRequest struct {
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

type MergeResponse struct {
	Pending         bool   `json:"pending,omitempty"`
	Merged          bool   `json:"merged"`
	Verified        bool   `json:"verified"`
	Mode            string `json:"mode,omitempty"`
	MergedSHA       string `json:"-"`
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

func RepoMergeGate(repoPath string) chan struct{} {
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

func LockRepoMerge(ctx context.Context, repoPath string) (func(), error) {
	ch := RepoMergeGate(repoPath)
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Only the project mailbox exposes this operation. The agent action endpoint has no merge command.
func (a *Service) MergeFromMail(ctx context.Context, input MergeRequest) (MergeResponse, error) {
	if !input.confirmed() {
		return MergeResponse{}, deskkit.BadRequest("Подтвердите обе ветки и версию в письме слияния.")
	}
	ctx, cancel := a.MergeContext(ctx)
	defer cancel()
	var pins merge.CleanupPins
	if input.CleanupWorktree {
		pins = merge.CaptureCleanupPins(ctx, a.Repos[a.Project].Path)
	}
	requests, mode, mergedSHA, err := a.mergeReviewedWithHead(ctx, input)
	if err != nil {
		return MergeResponse{}, err
	}
	// Git and PostgreSQL cannot commit atomically. The watcher retries missing proofs.
	verified := false
	err = a.ObserveGit(ctx)
	if err == nil {
		verified, err = dbgen.New(a.DB).MergeVerifyGitProofCount(ctx, dbgen.MergeVerifyGitProofCountParams{
			Repo:          input.Repo,
			Branch:        input.Target,
			ExpectedCount: int64(len(requests)),
			RequestIds:    requests,
		})
	}
	if err != nil {
		log.Printf("Ожидается сверка Git после слияния: %T", err)
	}
	a.StopBranch(input.Source)
	resp := MergeResponse{Merged: true, Verified: verified, Mode: mode, MergedSHA: mergedSHA}
	if os.Getenv("VRN_GIT_PUSH_ON_MERGE") == "1" {
		if repo, ok := a.Repos[firstNonEmptyTrimmed(input.Repo, a.Project)]; ok {
			remote := configuredIntegrationRemote()
			if pushErr := runBestEffortRemoteGit(ctx, repo.Path, "push", "--", remote, input.Target); pushErr != nil {
				log.Printf("git push %s %s после слияния не выполнен: %v", remote, input.Target, pushErr)
				resp.CleanupWarning = fmt.Sprintf("Не удалось выполнить git push %s %s: %v", remote, input.Target, pushErr)
			}
		}
	}
	if input.CleanupWorktree {
		if repo, ok := a.Repos[a.Project]; ok {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 15*time.Second)
			defer cleanCancel()
			if unlock, lockErr := LockRepoMerge(cleanCtx, repo.Path); lockErr == nil {
				var cleanWarn string
				resp.CleanedWorktree, resp.CleanedBranch, cleanWarn = a.CleanupMergedWorktree(cleanCtx, repo.Path, input.Source, input.Target, pins.ForSource(input.Source, input.SHA, input.SyncHead))
				resp.CleanupWarning = strings.Trim(strings.Join([]string{resp.CleanupWarning, cleanWarn}, "; "), "; ")
				unlock()
			} else {
				warn := "Не удалось получить блокировку репозитория для очистки worktree: " + lockErr.Error()
				resp.CleanupWarning = strings.Trim(strings.Join([]string{resp.CleanupWarning, warn}, "; "), "; ")
			}
		}
	}
	a.TriggerMergePrewarm("merge", "")
	return resp, nil
}

func (a *Service) CleanupMergedWorktree(ctx context.Context, repoPath, sourceBranch, targetBranch string, pin gitcheck.WorktreeEntry) (string, string, string) {
	var queries *dbgen.Queries
	if a != nil && a.DB != nil {
		queries = dbgen.New(a.DB)
	}
	return merge.CleanupMergedWorktree(ctx, queries, repoPath, sourceBranch, targetBranch, pin)
}

func (a *Service) MergeReviewed(ctx context.Context, input MergeRequest) ([]int64, string, error) {
	requests, mode, _, err := a.mergeReviewedWithHead(ctx, input)
	return requests, mode, err
}

func (a *Service) mergeReviewedWithHead(ctx context.Context, input MergeRequest) ([]int64, string, string, error) {
	repo, err := a.ResolveMergeTargetRepo(ctx, input.Repo, input.Target)
	if err != nil {
		return nil, "", "", err
	}
	if !input.Confirm {
		return nil, "", "", problem("Подтвердите слияние в Почте.")
	}
	prep, err := a.PrepareMerge(ctx, input, repo)
	if err != nil {
		return nil, "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	unlock, err := LockRepoMerge(ctx, repo.Path)
	if err != nil {
		return nil, "", "", mapMergeTimeoutErr(ctx, err)
	}
	defer unlock()

	receipt, err := a.applyPendingMerge(ctx, repo, input, prep)
	if err != nil {
		return nil, "", "", err
	}
	mode := firstNonEmptyTrimmed(receipt.Plan.MergeMode, gitcheck.MergeModeFastForward)
	appliedSHA := a.recordReviewedMerge(ctx, repo, receipt.Plan, mode, receipt.primaryTaskID, receipt.requests)
	return receipt.requests, mode, appliedSHA, nil
}

type mergeReceipt struct {
	Plan          gitcheck.Integration
	requests      []int64
	primaryTaskID string
}

// Both mailbox and pair callers hold the repository lock until logging.
// Git refs and local policy can change without advancing the Desk revision.
func (a *Service) applyPendingMerge(ctx context.Context, repo gitcheck.Repository, input MergeRequest, prep preparedMergeWithPins) (mergeReceipt, error) {
	var (
		data  json.RawMessage
		plan  gitcheck.Integration
		suite mergeSuite
		err   error
	)
	if prep.hasFastPathData() {
		currentRev, revErr := dbgen.New(a.DB).GetDeskRev(ctx)
		if revErr != nil {
			return mergeReceipt{}, mapMergeTimeoutErr(ctx, revErr)
		}
		if err := ValidateMergeRevFloor(input.Rev, currentRev); err != nil {
			return mergeReceipt{}, err
		}
		if prep.canFastPathRevalidate(currentRev, input) {
			data = prep.stateData
			plan, suite, err = a.fastPathRevalidatePreparedPlan(ctx, repo, data, input, prep)
			if err != nil {
				return mergeReceipt{}, err
			}
		}
	}
	if data == nil {
		var snap merge.Snapshot
		data, snap, err = a.mergeSnapshot(ctx, input.Rev)
		if err != nil {
			return mergeReceipt{}, mapMergeTimeoutErr(ctx, err)
		}
		plan, suite, err = a.revalidatePreparedPlan(ctx, repo, data, snap, input, prep)
		if err != nil {
			return mergeReceipt{}, err
		}
	}
	if suite.ID == "" {
		if suite, err = IntegrationSuite(ctx, repo, plan, data); err != nil {
			return mergeReceipt{}, err
		}
	}
	plan = applyPrincipalMergeAuthor(ctx, plan)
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
	return mergeReceipt{Plan: plan, requests: requests, primaryTaskID: task}, nil
}

func mapMergeTimeoutErr(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return problem("Проверка заняла слишком много времени. Обновите письмо и сверьте Git.")
	}
	return err
}

func applyReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, suite mergeSuite, prep preparedMergeResult) error {
	if prep.derivedResolved != nil {
		return applyDerivedResolvedMerge(ctx, repo, matched, suite.ID, prep.derivedResolved)
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return repo.ApplyVerified(ctx, matched, suite.ID, prep.verified)
	}
	if err := checkFastForwardMergeMigrations(ctx, repo, matched, suite, prep.ffProof); err != nil {
		return err
	}
	return repo.Integrate(ctx, matched)
}

func (a *Service) PrepareMerge(ctx context.Context, input MergeRequest, repo gitcheck.Repository) (preparedMergeWithPins, error) {
	var empty preparedMergeWithPins
	repo.Branch = firstNonEmptyTrimmed(input.Target, repo.Branch)
	rules, ruleErr := merge.ApprovedDerivedArtifactRules(repo)
	if ruleErr != nil {
		return empty, ruleErr
	}
	derivedRules, derivedErr := reviewpolicy.LoadDerivedMergeRules(ctx, repo, input.TargetHead)
	data, snap, err := a.mergeSnapshot(ctx, input.Rev)
	if err != nil {
		return empty, err
	}
	for _, p := range a.Integrations(ctx, data) {
		if !input.matches(p) {
			continue
		}
		p = applyPrincipalMergeAuthor(ctx, p)
		prep, err := pinMergePlan(snap, input.Rev, p)
		if err != nil {
			return empty, err
		}
		prep.stateData = data
		hasDerivedPolicy := len(derivedRules) > 0 || len(rules) > 0 || derivedErr != nil
		if hasDerivedPolicy && len(p.Conflicts) > 0 && p.SyncHead == "" && p.MergeBlocked == "" &&
			len(p.Warnings) == 1 && len(p.Commits) > 0 && p.Commits[0] == p.SHA {
			if derivedErr != nil {
				return empty, problem(derivedErr.Error())
			}
			if _, ok := merge.MatchDerivedConflictRules(p.Conflicts, derivedRules); ok {
				prep.preparedMergeResult, err = a.prepareDerivedConflictMerge(ctx, repo, p, input, data, derivedRules, rules)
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
		prep.preparedMergeResult, prep.upgradedFFToThreeWay, err = a.prepareCleanDerivedPlan(ctx, repo, p, data, prep.preparedMergeResult, rules)
		return prep, a.attachMergeFailureArtifact(ctx, repo, p, data, err)
	}
	return empty, nil
}

func (a *Service) prepareCleanDerivedPlan(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, data json.RawMessage, prep preparedMergeResult, rules []merge.DerivedArtifactRule) (preparedMergeResult, bool, error) {
	var empty preparedMergeResult
	transform := merge.DerivedTreeTransform(repo, rules, a.Worker.commandTimeout())
	if p.MergeMode == gitcheck.MergeModeThreeWay {
		suite, err := IntegrationSuite(ctx, repo, p, data)
		if err != nil {
			return empty, false, err
		}
		v, err := repo.CheckIntegrationWithTransform(ctx, p, suite.ID, transform, withMergeMigrationGuard(repo, suite.Run(repo)))
		if err != nil {
			return empty, false, mergeProblem(err)
		}
		prep.Suite, prep.verified = suite, v
		return prep, false, nil
	}
	triggered, sourceTree, err := merge.PlanTriggersDerivedRules(ctx, repo, p, rules)
	if err != nil {
		return empty, false, problem(err.Error())
	}
	if triggered && p.SyncHead != "" {
		nextTree, err := merge.MaterializeDerivedArtifacts(ctx, repo, p.TargetHead, sourceTree, rules, a.Worker.commandTimeout())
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
		prep.Suite, prep.ffProof = suite, proof
		return prep, false, nil
	}
	suite, err := IntegrationSuite(ctx, repo, p, data)
	if err != nil {
		return empty, false, err
	}
	v, err := repo.CheckFastForwardWithTransform(ctx, p, suite.ID, transform, withMergeMigrationGuard(repo, suite.Run(repo)))
	if err != nil {
		return empty, false, mergeProblem(err)
	}
	prep.Plan.MergeMode = gitcheck.MergeModeThreeWay
	prep.Suite, prep.verified = suite, v
	return prep, true, nil
}

func (a *Service) prepareDerivedConflictMerge(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, input MergeRequest, data json.RawMessage, derivedRules []schedule.DerivedRule, artifactRules []merge.DerivedArtifactRule) (preparedMergeResult, error) {
	var empty preparedMergeResult
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return empty, problem(err.Error())
	}
	if checkout != input.UpdateCheckout {
		return empty, problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите слияние.")
	}
	resolved := applyPrincipalMergeAuthor(ctx, p)
	resolved.Conflicts, resolved.Warnings = nil, nil
	resolved.MergeMode, resolved.UpdateCheckout, resolved.CanMerge = gitcheck.MergeModeThreeWay, checkout, true
	suite, err := IntegrationSuite(ctx, repo, resolved, data)
	if err != nil {
		return empty, err
	}
	commitSHA, finalTreeOID, err := merge.ResolveDerivedThreeWayConflict(ctx, repo, resolved, derivedRules, artifactRules, a.Worker.commandTimeout())
	if err != nil {
		return empty, problem(err.Error())
	}
	proof, err := withMergeMigrationGuard(repo, suite.Run(repo))(ctx, commitSHA)
	if err != nil {
		return empty, mergeProblem(err)
	}
	if !suite.Confirms(proof, finalTreeOID) {
		return empty, problem("Нет подтверждения обязательных проверок итогового дерева.")
	}
	return preparedMergeResult{
		preparedMerge: preparedMerge{Plan: resolved, Suite: suite, HasPlan: true},
		derivedResolved: &resolvedDerivedMerge{
			repo: repo, source: resolved.Source, targetHead: resolved.TargetHead,
			sha: resolved.SHA, commit: commitSHA, tree: finalTreeOID,
			checks: suite.ID, checkout: resolved.UpdateCheckout,
		},
	}, nil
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
		cmd.Env = merge.ScratchGitEnv("", "", "")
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

func (a *Service) recordReviewedMerge(ctx context.Context, repo gitcheck.Repository, matched gitcheck.Integration, mode, primaryTaskID string, requests []int64) string {
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	mergeKind := "ff"
	if mode == gitcheck.MergeModeThreeWay {
		mergeKind = "three_way"
	}
	sourceSHA := matched.SHA
	if matched.SyncHead != "" {
		sourceSHA = matched.SyncHead
	}
	appliedSHA, headErr := repo.Head(logCtx, repo.Branch)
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
	if logErr := dbgen.New(a.DB).MergeInsertHarnessLog(logCtx, dbgen.MergeInsertHarnessLogParams{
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
	return appliedSHA
}

func (a *Service) recordRevertCommit(ctx context.Context, repo gitcheck.Repository, revertSHA string) {
	if a.DB == nil || revertSHA == "" {
		return
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if logErr := dbgen.New(a.DB).MergeInsertHarnessLog(logCtx, dbgen.MergeInsertHarnessLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: revertSHA,
		SourceSha:  "",
		MergeKind:  "three_way",
	}); logErr != nil {
		log.Printf("Не удалось записать revert в harness_merge_log: %v", logErr)
	}
}

func (a *Service) RevertAutoMerge(ctx context.Context, targetBranch, preMergeSHA, mergedSHA string) (string, error) {
	repo, err := a.ResolveMergeTargetRepo(ctx, a.Project, targetBranch)
	if err != nil {
		return "", problem("Проверьте проект и целевую ветку для отката автослияния.")
	}
	if !isValidHexSHA40(preMergeSHA) || !isValidHexSHA40(mergedSHA) {
		return "", problem("Некорректные SHA коммитов для отката автослияния.")
	}
	unlock, err := LockRepoMerge(ctx, repo.Path)
	if err != nil {
		return "", mapMergeTimeoutErr(ctx, err)
	}
	defer unlock()
	head, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return "", problem("Не удалось прочитать текущую вершину ветки: " + err.Error())
	}
	revertedSHA, err := a.RevertAutoMergeGit(ctx, repo, head, preMergeSHA, mergedSHA)
	if err != nil {
		return "", problem(err.Error())
	}
	if revertedSHA != "" && revertedSHA != preMergeSHA && revertedSHA != head {
		a.recordRevertCommit(ctx, repo, revertedSHA)
	}
	_ = a.ObserveGit(ctx)
	return revertedSHA, nil
}

func applyPrincipalMergeAuthor(ctx context.Context, plan gitcheck.Integration) gitcheck.Integration {
	p := deskkit.PrincipalFromContext(ctx)
	if strings.TrimSpace(plan.AuthorName) == "" {
		if name := strings.TrimSpace(p.GitName); name != "" {
			plan.AuthorName = name
		} else if name := strings.TrimSpace(p.DisplayName); name != "" {
			plan.AuthorName = name
		}
	}
	if strings.TrimSpace(plan.AuthorEmail) == "" {
		if email := strings.TrimSpace(p.GitEmail); email != "" {
			plan.AuthorEmail = email
		}
	}
	return plan
}
