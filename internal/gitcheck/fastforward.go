package gitcheck

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// CheckTarget checks whether the local target can be moved without touching a checkout.
func (r Repository) CheckTarget(ctx context.Context) error {
	if _, err := r.directTip(ctx, r.Branch); err != nil {
		return err
	}
	return r.checkWorktrees(ctx)
}

func (r Repository) checkWorktrees(ctx context.Context) error {
	listing, err := r.git(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasPrefix(listing, "worktree ") {
		return gitOperationError{"не удалось проверить рабочие деревья Git", err}
	}
	for field := range strings.SplitSeq(listing, "\x00") {
		if field == "branch refs/heads/"+r.Branch {
			return fmt.Errorf("ветка %s открыта в рабочем дереве. Переключите его на другую ветку", r.Branch)
		}
	}
	return nil
}

func (r Repository) directTip(ctx context.Context, branch string) (string, error) {
	if err := r.validateLocalBranch(ctx, branch); err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	line, err := r.git(ctx, "for-each-ref", "--count=1", "--format=%(refname)%00%(objecttype)%00%(objectname)%00%(symref)", ref)
	if err != nil {
		return "", gitOperationError{fmt.Sprintf("не удалось прочитать ссылку ветки %q", branch), err}
	}
	fields := strings.Split(line, "\x00")
	if len(fields) != 4 || fields[0] != ref || fields[1] != "commit" || !shaPattern.MatchString(fields[2]) || fields[3] != "" {
		return "", fmt.Errorf("ветка %s должна указывать прямо на локальный коммит", branch)
	}
	return fields[2], nil
}

func (r Repository) checkTips(ctx context.Context, plan Integration) error {
	for branch, want := range map[string]string{r.Branch: plan.TargetHead, plan.Source: plan.sourceTip()} {
		head, err := r.directTip(ctx, branch)
		if err != nil {
			return err
		}
		if head != want {
			return fmt.Errorf("ветка %s изменилась. Обновите письмо", branch)
		}
	}
	if plan.SyncHead != "" && !r.sameReviewedTree(ctx, plan.SHA, plan.TargetHead, plan.SyncHead) {
		return errors.New("синхронизация не совпадает с принятой версией")
	}
	if plan.UpdateCheckout {
		active, err := r.CheckoutTarget(ctx)
		if err != nil {
			return err
		}
		if !active {
			return errors.New("рабочая копия изменилась. Обновите письмо")
		}
		return nil
	}
	return r.checkWorktrees(ctx)
}

// MergeLockPath resolves the shared lock file path `<git-common-dir>/ctx-merge.lock`
// used to serialize local fast-forward merges across all worktrees of the repository.
func (r Repository) MergeLockPath(ctx context.Context) (string, error) {
	commonDir, err := r.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || commonDir == "" {
		return "", gitOperationError{"не удалось определить общий каталог Git для блокировки слияния", err}
	}
	if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
		commonDir = resolved
	}
	return filepath.Join(commonDir, "ctx-merge.lock"), nil
}

func (r Repository) acquireMergeLock(ctx context.Context) (func(), error) {
	lockPath, err := r.MergeLockPath(ctx)
	if err != nil {
		return nil, err
	}
	const pollInterval = 20 * time.Millisecond
	fl := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := fl.TryLockContext(ctx, pollInterval)
	if err != nil {
		_ = fl.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ожидание блокировки слияния прервано: %w", ctx.Err())
		}
		return nil, fmt.Errorf("не удалось захватить блокировку слияния: %w", err)
	}
	if !locked {
		_ = fl.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("таймаут ожидания блокировки слияния: %w", ctx.Err())
		}
		return nil, errors.New("не удалось захватить блокировку слияния")
	}
	return func() {
		_ = fl.Unlock()
	}, nil
}

// FastForward moves only the target ref of a freshly reviewed integration plan.
func (r Repository) FastForward(ctx context.Context, plan Integration) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if plan.UpdateCheckout || plan.SyncHead != "" || r.Key == "" || r.Key == "demo" || r.Path == "" || plan.Repo != r.Key || plan.Target != r.Branch || plan.Source == r.Branch {
		return errors.New("проект или ветки не совпадают с письмом слияния")
	}
	if len(plan.Warnings) != 0 || plan.MergeBlocked != "" || len(plan.Commits) == 0 || plan.SHA == plan.TargetHead {
		return errors.New("нет проверенной цепочки коммитов для слияния")
	}
	unlock, err := r.acquireMergeLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.checkTips(ctx, plan); err != nil {
		return err
	}
	if shallow, err := r.git(ctx, "rev-parse", "--is-shallow-repository"); err != nil || shallow != "false" {
		return gitOperationError{"не удалось проверить полную историю локальной ветки", err}
	}
	contains, err := r.isCommitAncestor(ctx, plan.TargetHead, plan.SHA)
	if err != nil {
		return gitOperationError{"не удалось сравнить историю веток перед слиянием", err}
	}
	if !contains {
		return errors.New("история веток разошлась. Слияние fast-forward невозможно")
	}
	incoming, err := r.git(ctx, "rev-list", "--topo-order", "--max-count=4097", plan.SHA, "^"+plan.TargetHead, "--")
	if err != nil {
		return gitOperationError{"не удалось получить список входящих коммитов", err}
	}
	if len(plan.Commits) > 4096 || !slices.Equal(strings.Fields(incoming), plan.Commits) {
		return errors.New("список входящих коммитов не совпадает с письмом")
	}
	return r.updateTarget(ctx, plan)
}

func (r Repository) updateTarget(ctx context.Context, plan Integration) error {
	return r.updateTargetTo(ctx, plan, plan.SHA, "CTX: fast-forward "+plan.Source)
}

func (r Repository) updateTargetTo(ctx context.Context, plan Integration, newHead, reflogMsg string) (result error) {
	if plan.UpdateCheckout {
		return r.updateCheckout(ctx, plan, newHead)
	}
	// Keep local reference-transaction hooks enabled for the write.
	cmd := r.gitCommand(ctx, "update-ref", "--stdin", "--no-deref", "-m", reflogMsg)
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
	_, err = fmt.Fprintf(in, "start\nverify refs/heads/%s %s\nupdate refs/heads/%s %s %s\nprepare\n",
		plan.Source, plan.sourceTip(), plan.Target, newHead, plan.TargetHead)
	if err != nil || !reply.Scan() || reply.Text() != "start: ok" || !reply.Scan() || reply.Text() != "prepare: ok" {
		return failed
	}
	// Both refs are locked. Check for symbolic refs and new checkouts before committing.
	if err := r.checkTips(ctx, plan); err != nil {
		fmt.Fprintln(in, "abort")
		return err
	}
	_, err = fmt.Fprintln(in, "commit")
	if err != nil || !reply.Scan() || reply.Text() != "commit: ok" {
		return unconfirmed
	}
	return nil
}
