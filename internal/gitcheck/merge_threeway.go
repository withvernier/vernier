package gitcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Integrate rechecks both branch tips under the shared lock. Only an explicit
// checkout plan may update files and the index in the project root.
func (r Repository) Integrate(ctx context.Context, plan Integration) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := r.validateIntegrationPlan(plan); err != nil {
		return err
	}
	unlock, err := r.acquireMergeLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.verifyLockedPlan(ctx, plan); err != nil {
		return err
	}
	if r.Contains(ctx, plan.TargetHead, plan.sourceTip()) {
		return r.updateTargetTo(ctx, plan, plan.sourceTip(), "CTX: fast-forward "+plan.Source)
	}
	if plan.MergeMode != MergeModeThreeWay {
		return errors.New("история веток разошлась. Слияние fast-forward невозможно")
	}
	return r.applyThreeWayMerge(ctx, plan)
}

// MergeThreeWay performs a contactless 3-way merge of a reviewed diverged plan
// under `<git-common-dir>/ctx-merge.lock`.
func (r Repository) MergeThreeWay(ctx context.Context, plan Integration) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := r.validateIntegrationPlan(plan); err != nil {
		return err
	}
	if plan.SyncHead != "" || plan.UpdateCheckout || (plan.MergeMode != "" && plan.MergeMode != MergeModeThreeWay) {
		return errors.New("план не предназначен для 3-way слияния")
	}
	unlock, err := r.acquireMergeLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.verifyLockedPlan(ctx, plan); err != nil {
		return err
	}
	if r.Contains(ctx, plan.TargetHead, plan.SHA) {
		return errors.New("целевая ветка не разошлась; используйте fast-forward")
	}
	return r.applyThreeWayMerge(ctx, plan)
}

func (r Repository) validateIntegrationPlan(plan Integration) error {
	if r.Key == "" || r.Key == "demo" || r.Path == "" || plan.Repo != r.Key || plan.Target != r.Branch || plan.Source == r.Branch {
		return errors.New("проект или ветки не совпадают с письмом слияния")
	}
	if len(plan.Warnings) != 0 || plan.MergeBlocked != "" || len(plan.Conflicts) != 0 || len(plan.Commits) == 0 || plan.Commits[0] != plan.SHA || plan.SHA == plan.TargetHead {
		return errors.New("нет проверенной цепочки коммитов для слияния")
	}
	return nil
}

func (r Repository) verifyLockedPlan(ctx context.Context, plan Integration) error {
	if err := r.checkTips(ctx, plan); err != nil {
		return err
	}
	if shallow, err := r.git(ctx, "rev-parse", "--is-shallow-repository"); err != nil || shallow != "false" {
		return errors.New("не удалось проверить полную историю локальной ветки")
	}
	incoming, err := r.git(ctx, "rev-list", "--topo-order", "--max-count=4097", plan.SHA, "^"+plan.TargetHead, "--")
	if err != nil || len(plan.Commits) > 4096 || !slices.Equal(strings.Fields(incoming), plan.Commits) {
		return errors.New("список входящих коммитов не совпадает с письмом")
	}
	return nil
}

func (r Repository) applyThreeWayMerge(ctx context.Context, plan Integration) error {
	if _, err := r.mergeBase(ctx, plan.TargetHead, plan.SHA); err != nil {
		return errors.New("у целевой и исходной веток нет общего предка для 3-way слияния")
	}
	treeOID, err := r.writeMergeTree(ctx, plan.TargetHead, plan.SHA)
	if err != nil {
		return err
	}
	mergeSHA, err := r.createMergeCommit(ctx, treeOID, plan)
	if err != nil {
		return err
	}
	return r.updateTargetTo(ctx, plan, mergeSHA, "CTX: 3-way merge "+plan.Source)
}

func (r Repository) writeMergeTree(ctx context.Context, targetSHA, sourceSHA string) (string, error) {
	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	// Disable any local executable merge drivers or content filters.
	if keys, err := r.git(ctx, "config", "--name-only", "--null", "--list"); err == nil {
		for key := range strings.SplitSeq(keys, "\x00") {
			if isExecutableGitConfig(key) {
				args = append(args, "-c", key+"=")
			}
		}
	}
	args = append(args, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", targetSHA, sourceSHA)

	cmd := r.gitCommand(ctx, args...)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errors.New("обнаружен конфликт при 3-way слиянии; выполните vrn-agent merge-sync")
		}
		return "", errors.New("не удалось вычислить дерево 3-way слияния")
	}
	treeOID, _, ok := bytes.Cut(out, []byte{0})
	if !ok || !shaPattern.MatchString(string(treeOID)) {
		return "", errors.New("Git вернул некорректный идентификатор дерева слияния")
	}
	return string(treeOID), nil
}

func (r Repository) createMergeCommit(ctx context.Context, treeOID string, plan Integration) (string, error) {
	authorName := strings.TrimSpace(os.Getenv("GIT_AUTHOR_NAME"))
	if authorName == "" {
		authorName = "Vernier Desk"
	}
	authorEmail := strings.TrimSpace(os.Getenv("GIT_AUTHOR_EMAIL"))
	if authorEmail == "" {
		authorEmail = "vrn-desk@local"
	}
	message := fmt.Sprintf("merge %s into %s", plan.Source, plan.Target)
	cmd := r.gitCommand(ctx,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
		"-c", "user.name="+authorName,
		"-c", "user.email="+authorEmail,
		"commit-tree", treeOID,
		"-p", plan.TargetHead,
		"-p", plan.SHA,
		"-m", message,
	)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("не удалось создать merge-коммит")
	}
	mergeSHA := strings.TrimSpace(string(out))
	if !shaPattern.MatchString(mergeSHA) {
		return "", errors.New("Git вернул некорректный SHA merge-коммита")
	}
	return mergeSHA, nil
}

// TreeTransform optionally transforms a clean 3-way merge treeOID into a new
// verified treeOID (e.g. after materializing derived artifacts) without mutating
// the target worktree or HEAD.
type TreeTransform func(ctx context.Context, targetHead, sourceSHA, mergeTreeOID string) (string, error)

// CheckIntegrationWithTransform computes a contactless 3-way merge tree, optionally
// transforms it via transform, builds a two-parent merge commit over the resulting
// treeOID, and evaluates run on that exact commit before issuing VerifiedIntegration.
func (r Repository) CheckIntegrationWithTransform(
	ctx context.Context,
	p Integration,
	checks string,
	transform TreeTransform,
	run IntegrationCheck,
) (VerifiedIntegration, error) {
	var zero VerifiedIntegration
	if err := r.validateIntegrationPlan(p); err != nil {
		return zero, err
	}
	if p.MergeMode != MergeModeThreeWay || p.SyncHead != "" || !p.CanMerge || strings.TrimSpace(checks) == "" || run == nil {
		return zero, errors.New("нет согласованной проверки трёхстороннего слияния")
	}
	if err := r.verifyLockedPlan(ctx, p); err != nil {
		return zero, err
	}
	base, err := r.mergeBase(ctx, p.TargetHead, p.SHA)
	if err != nil || base == p.TargetHead || base == p.SHA {
		return zero, errors.New("ожидались две разошедшиеся ветки")
	}
	tree, err := r.writeMergeTree(ctx, p.TargetHead, p.SHA)
	if err != nil {
		return zero, err
	}
	if transform != nil {
		nextTree, err := transform(ctx, p.TargetHead, p.SHA, tree)
		if err != nil {
			return zero, err
		}
		nextTree = strings.TrimSpace(nextTree)
		if nextTree != tree {
			if err := r.VerifyTreeOID(ctx, nextTree); err != nil {
				return zero, err
			}
			tree = nextTree
		}
	}
	commit, err := r.createMergeCommit(ctx, tree, p)
	if err != nil {
		return zero, err
	}
	proof, err := run(ctx, commit)
	if err != nil {
		return zero, err
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	if !proof.Passed || proof.Tree != tree || proof.Checks != checks {
		return zero, errors.New("нет подтверждения обязательных проверок итогового дерева")
	}
	return VerifiedIntegration{
		repo:       r,
		source:     p.Source,
		targetHead: p.TargetHead,
		sha:        p.SHA,
		checkout:   p.UpdateCheckout,
		commit:     commit,
		tree:       tree,
		checks:     checks,
	}, nil
}

// VerifyTreeOID confirms that treeOID is a valid full Git tree object in this repository.
func (r Repository) VerifyTreeOID(ctx context.Context, treeOID string) error {
	if !shaPattern.MatchString(treeOID) {
		return errors.New("некорректный идентификатор дерева Git")
	}
	got, err := r.git(ctx, "rev-parse", "--verify", treeOID+"^{tree}")
	if err != nil || got != treeOID {
		return errors.New("итоговое дерево Git недоступно в репозитории")
	}
	return nil
}

// CommonDir resolves the absolute Git common directory for this repository.
func (r Repository) CommonDir(ctx context.Context) (string, error) {
	common, err := r.git(ctx, "rev-parse", "--git-common-dir")
	if err != nil || common == "" {
		return "", errors.New("не удалось определить общий каталог Git")
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(r.Path, common)
	}
	return filepath.Clean(common), nil
}

// TreeDiffPaths returns sorted repository-relative paths changed between two tree-ishes
// (such as a commit SHA and a contactless merge tree OID).
func (r Repository) TreeDiffPaths(ctx context.Context, fromTreeish, toTreeish string) ([]string, error) {
	if !shaPattern.MatchString(fromTreeish) || !shaPattern.MatchString(toTreeish) {
		return nil, errors.New("некорректные идентификаторы деревьев для сравнения")
	}
	cmd := r.gitCommand(ctx,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"diff-tree", "-r", "--no-renames", "--name-only", "-z",
		"--no-ext-diff", "--no-textconv", "--ignore-submodules=none",
		fromTreeish, toTreeish, "--",
	)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	out, err := gitCommandOutput(ctx, cmd)
	if err != nil {
		return nil, errors.New("не удалось получить список изменённых файлов между деревьями")
	}
	var paths []string
	for part := range bytes.SplitSeq(out, []byte{0}) {
		if len(part) == 0 {
			continue
		}
		paths = append(paths, string(part))
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// PublishVerifiedTree writes only the verified changedPaths from workDir onto baseTreeOID
// using an isolated temporary index file, and verifies the resulting treeOID matches expectedTreeOID.
// Neither the target working tree, real index, nor HEAD is touched.
func (r Repository) PublishVerifiedTree(ctx context.Context, baseTreeOID, expectedTreeOID, workDir string, changedPaths []string) error {
	if !shaPattern.MatchString(baseTreeOID) || !shaPattern.MatchString(expectedTreeOID) {
		return errors.New("некорректный идентификатор дерева для публикации")
	}
	if !filepath.IsAbs(workDir) {
		return errors.New("рабочий каталог материализации должен быть абсолютным")
	}
	if len(changedPaths) == 0 {
		if baseTreeOID != expectedTreeOID {
			return errors.New("несоответствие дерева при пустом списке изменений")
		}
		return nil
	}
	commonDir, err := r.CommonDir(ctx)
	if err != nil {
		return err
	}
	idxDir, err := os.MkdirTemp("", "vrn-publish-idx-*")
	if err != nil {
		return errors.New("не удалось создать временный индекс Git")
	}
	defer os.RemoveAll(idxDir)
	if err := os.Chmod(idxDir, 0700); err != nil {
		return errors.New("не удалось ограничить права временного индекса Git")
	}
	indexFile := filepath.Join(idxDir, "index")

	baseArgs := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
	if keys, cfgErr := r.git(ctx, "config", "--name-only", "--null", "--list"); cfgErr == nil {
		for key := range strings.SplitSeq(keys, "\x00") {
			if isExecutableGitConfig(key) {
				baseArgs = append(baseArgs, "-c", key+"=")
			}
		}
	}
	runGit := func(stdin []byte, args ...string) (string, error) {
		full := append(slices.Clone(baseArgs), args...)
		cmd := exec.CommandContext(ctx, "git", full...)
		cmd.Dir = workDir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			"LC_ALL=C",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_ALLOW_PROTOCOL=",
			"GIT_NO_LAZY_FETCH=1",
			"GIT_NO_REPLACE_OBJECTS=1",
			"GIT_OPTIONAL_LOCKS=0",
			"GIT_DIR=" + commonDir,
			"GIT_WORK_TREE=" + workDir,
			"GIT_INDEX_FILE=" + indexFile,
		}
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		out, err := gitCommandOutput(ctx, cmd)
		return strings.TrimSpace(string(out)), err
	}

	if _, err := runGit(nil, "read-tree", baseTreeOID); err != nil {
		return errors.New("не удалось загрузить базовое дерево во временный индекс")
	}
	var payload bytes.Buffer
	for _, p := range changedPaths {
		payload.WriteString(p)
		payload.WriteByte(0)
	}
	if _, err := runGit(payload.Bytes(), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
		return errors.New("не удалось обновить временный индекс проверенными файлами")
	}
	actualTreeOID, err := runGit(nil, "write-tree")
	if err != nil || actualTreeOID != expectedTreeOID {
		return errors.New("итоговое дерево публикации не совпало с проверенным treeOID")
	}
	return nil
}
