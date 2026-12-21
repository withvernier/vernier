package merge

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
	"vernier/internal/gitcheck/gitcmd"

	"github.com/gofrs/flock"
)

// CheckTarget checks whether the local target can be moved without touching a checkout.
func (r Engine) CheckTarget(ctx context.Context) error {
	if _, err := r.directTip(ctx, r.Branch); err != nil {
		return err
	}
	return r.checkWorktrees(ctx)
}

func (r Engine) checkWorktrees(ctx context.Context) error {
	listing, err := r.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasPrefix(listing, "worktree ") {
		return gitcmd.OpError{Operation: "не удалось проверить рабочие деревья Git", Cause: err}
	}
	for field := range strings.SplitSeq(listing, "\x00") {
		if field == "branch refs/heads/"+r.Branch {
			return fmt.Errorf("ветка %s открыта в рабочем дереве. Переключите его на другую ветку", r.Branch)
		}
	}
	return nil
}

func (r Engine) directTip(ctx context.Context, branch string) (string, error) {
	if err := r.ValidateLocalBranch(ctx, branch); err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	line, err := r.Run(ctx, "for-each-ref", "--count=1", "--format=%(refname)%00%(objecttype)%00%(objectname)%00%(symref)", ref)
	if err != nil {
		return "", gitcmd.OpError{Operation: fmt.Sprintf("не удалось прочитать ссылку ветки %q", branch), Cause: err}
	}
	fields := strings.Split(line, "\x00")
	if len(fields) != 4 || fields[0] != ref || fields[1] != "commit" || !gitcmd.SHAPattern.MatchString(fields[2]) || fields[3] != "" {
		return "", fmt.Errorf("ветка %s должна указывать прямо на локальный коммит", branch)
	}
	return fields[2], nil
}

func (r Engine) checkTips(ctx context.Context, plan Integration) error {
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
func (r Engine) MergeLockPath(ctx context.Context) (string, error) {
	commonDir, err := r.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || commonDir == "" {
		return "", gitcmd.OpError{Operation: "не удалось определить общий каталог Git для блокировки слияния", Cause: err}
	}
	if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
		commonDir = resolved
	}
	return filepath.Join(commonDir, "ctx-merge.lock"), nil
}

func (r Engine) acquireMergeLock(ctx context.Context) (func(), error) {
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
func (r Engine) FastForward(ctx context.Context, plan Integration) error {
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
	if shallow, err := r.Run(ctx, "rev-parse", "--is-shallow-repository"); err != nil || shallow != "false" {
		return gitcmd.OpError{Operation: "не удалось проверить полную историю локальной ветки", Cause: err}
	}
	contains, err := r.IsCommitAncestor(ctx, plan.TargetHead, plan.SHA)
	if err != nil {
		return gitcmd.OpError{Operation: "не удалось сравнить историю веток перед слиянием", Cause: err}
	}
	if !contains {
		return errors.New("история веток разошлась. Слияние fast-forward невозможно")
	}
	incoming, err := r.Run(ctx, "rev-list", "--topo-order", "--max-count=4097", plan.SHA, "^"+plan.TargetHead, "--")
	if err != nil {
		return gitcmd.OpError{Operation: "не удалось получить список входящих коммитов", Cause: err}
	}
	if len(plan.Commits) > 4096 || !slices.Equal(strings.Fields(incoming), plan.Commits) {
		return errors.New("список входящих коммитов не совпадает с письмом")
	}
	return r.updateTarget(ctx, plan)
}

func (r Engine) updateTarget(ctx context.Context, plan Integration) error {
	return r.updateTargetTo(ctx, plan, plan.SHA, "Vernier: fast-forward "+plan.Source)
}

func (r Engine) updateTargetTo(ctx context.Context, plan Integration, newHead, reflogMsg string) (result error) {
	if plan.UpdateCheckout {
		return r.updateCheckout(ctx, plan, newHead)
	}
	// Keep local reference-transaction hooks enabled for the write.
	cmd := r.Command(ctx, "update-ref", "--stdin", "--no-deref", "-m", reflogMsg)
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

// DirectTip resolves a local branch ref directly with ref-format validation.
func (r Engine) DirectTip(ctx context.Context, branch string) (string, error) {
	return r.directTip(ctx, branch)
}

// UpdateTarget advances the target ref to plan.SHA using compare-and-swap update-ref.
func (r Engine) UpdateTarget(ctx context.Context, plan Integration) error {
	return r.updateTarget(ctx, plan)
}
