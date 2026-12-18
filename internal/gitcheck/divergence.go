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
	"strconv"
	"strings"
	"time"
)

const (
	// DivergenceSynced means target head is an ancestor of the working branch (fast-forward is possible).
	DivergenceSynced = "synced"
	// DivergenceNonFastForward means target moved ahead without confirmed content conflicts.
	DivergenceNonFastForward = "non_fast_forward"
	// DivergenceConflict means read-only merge-tree confirmed content or tree conflicts.
	DivergenceConflict = "conflict"
	// DivergenceUnverified means Git history or branches could not be verified.
	DivergenceUnverified = "unverified"
)

// Divergence describes a strictly read-only comparison between the target branch head
// and a local working branch head.
type Divergence struct {
	Target    string   `json:"target"`
	TargetSHA string   `json:"target_sha,omitempty"`
	Branch    string   `json:"branch"`
	BranchSHA string   `json:"branch_sha,omitempty"`
	MergeBase string   `json:"merge_base,omitempty"`
	Behind    int      `json:"behind"`
	Ahead     int      `json:"ahead"`
	Status    string   `json:"status"`
	Diverged  bool     `json:"diverged"`
	Conflicts []string `json:"conflicts,omitempty"`
	Reason    string   `json:"reason,omitempty"`
}

// CheckDivergence compares a resolved target head against a working branch head without
// modifying Git refs, index, working tree, or permanent repository objects.
// If targetSHA is empty, r.Branch is resolved. If branchSHA is empty, branch is resolved.
func (r Repository) CheckDivergence(ctx context.Context, targetSHA, branch, branchSHA string) Divergence {
	res := Divergence{
		Target: r.Branch,
		Branch: branch,
		Status: DivergenceUnverified,
	}
	if r.Path == "" || r.Branch == "" {
		res.Reason = "не задан репозиторий или целевая ветка"
		return res
	}
	if branch == "" {
		res.Reason = "не задана рабочая ветка"
		return res
	}

	if targetSHA == "" {
		h, err := r.branchHead(ctx, r.Branch)
		if err != nil {
			res.Reason = (gitOperationError{"локальная целевая ветка недоступна", err}).Error()
			return res
		}
		targetSHA = h
	} else if err := r.CheckCommit(ctx, targetSHA); err != nil {
		res.Reason = (gitOperationError{"не удалось подтвердить коммит целевой ветки", err}).Error()
		return res
	}
	res.TargetSHA = targetSHA

	if branchSHA == "" {
		h, err := r.branchHead(ctx, branch)
		if err != nil {
			res.Reason = (gitOperationError{fmt.Sprintf("локальная рабочая ветка %q недоступна", branch), err}).Error()
			return res
		}
		branchSHA = h
	} else if err := r.CheckCommit(ctx, branchSHA); err != nil {
		res.Reason = (gitOperationError{fmt.Sprintf("не удалось подтвердить коммит рабочей ветки %q", branch), err}).Error()
		return res
	}
	res.BranchSHA = branchSHA

	shallow, err := r.git(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		res.Reason = (gitOperationError{"не удалось проверить полноту истории Git", err}).Error()
		return res
	}
	if shallow != "false" {
		res.Reason = "неполная история локального репозитория: расхождение веток не проверено"
		return res
	}

	behind, ahead, err := r.behindAhead(ctx, targetSHA, branchSHA)
	if err != nil {
		res.Reason = (gitOperationError{"не удалось сравнить историю целевой и рабочей веток", err}).Error()
		return res
	}
	res.Behind, res.Ahead = behind, ahead

	ancestor, err := r.isAncestor(ctx, targetSHA, branchSHA)
	if err != nil {
		res.Reason = (gitOperationError{"не удалось проверить общую историю веток", err}).Error()
		return res
	}
	if ancestor {
		res.Status = DivergenceSynced
		res.Diverged = false
		res.MergeBase = targetSHA
		res.Behind = 0
		return res
	}

	base, err := r.mergeBase(ctx, targetSHA, branchSHA)
	if err != nil {
		if errors.Is(err, errNoMergeBase) {
			res.Reason = "у целевой и рабочей веток нет общего предка"
			return res
		}
		res.Reason = (gitOperationError{"не удалось определить общий предок веток", err}).Error()
		return res
	}
	res.MergeBase = base

	status, conflicts, err := r.mergeTreeReadOnly(ctx, targetSHA, branchSHA)
	if err != nil {
		res.Reason = (gitOperationError{"не удалось выполнить read-only проверку слияния веток", err}).Error()
		return res
	}
	res.Status = status
	res.Diverged = status == DivergenceNonFastForward || status == DivergenceConflict
	res.Conflicts = conflicts
	return res
}

var errNoMergeBase = errors.New("no merge base")

func (r Repository) branchHead(ctx context.Context, branch string) (string, error) {
	if err := r.validateLocalBranch(ctx, branch); err != nil {
		return "", err
	}
	return r.Head(ctx, branch)
}

func (r Repository) behindAhead(ctx context.Context, targetSHA, branchSHA string) (int, int, error) {
	out, err := r.git(ctx, "rev-list", "--left-right", "--count", targetSHA+"..."+branchSHA)
	if err != nil {
		return 0, 0, err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0, errors.New("unexpected rev-list count output")
	}
	behind, err1 := strconv.Atoi(fields[0])
	ahead, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || behind < 0 || ahead < 0 {
		return 0, 0, errors.New("invalid rev-list count")
	}
	return behind, ahead, nil
}

func (r Repository) isAncestor(ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
	_, err := r.git(ctx, "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func (r Repository) mergeBase(ctx context.Context, targetSHA, branchSHA string) (string, error) {
	mb, err := r.git(ctx, "merge-base", targetSHA, branchSHA)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errNoMergeBase
		}
		return "", err
	}
	if !shaPattern.MatchString(mb) {
		return "", errors.New("invalid merge-base sha")
	}
	return mb, nil
}

// mergeTreeReadOnly runs git merge-tree --write-tree against a disposable temporary
// GIT_OBJECT_DIRECTORY backed by the real object store via alternates, ensuring
// zero mutations to repository objects, refs, index, or working tree.
func (r Repository) mergeTreeReadOnly(ctx context.Context, targetSHA, branchSHA string) (string, []string, error) {
	objDir, err := r.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil || objDir == "" || strings.ContainsAny(objDir, "\r\n") {
		return "", nil, gitOperationError{"не удалось определить каталог объектов Git", err}
	}

	tmpObjDir, err := os.MkdirTemp("", "ctx-gitcheck-objects-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmpObjDir)

	infoDir := filepath.Join(tmpObjDir, "info")
	if err := os.Mkdir(infoDir, 0700); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(infoDir, "alternates"), []byte(objDir+"\n"), 0600); err != nil {
		return "", nil, err
	}

	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	// Disable any local executable merge drivers or content filters.
	keys, err := r.git(ctx, "config", "--name-only", "--null", "--list")
	if err != nil {
		return "", nil, gitOperationError{"не удалось прочитать конфигурацию Git", err}
	}
	for key := range strings.SplitSeq(keys, "\x00") {
		if isExecutableGitConfig(key) {
			args = append(args, "-c", key+"=")
		}
	}
	args = append(args, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", targetSHA, branchSHA)

	runCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := r.gitCommand(runCtx, args...)
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_OBJECT_DIRECTORY="+tmpObjDir,
	)

	out, err := gitCommandOutput(runCtx, cmd)
	if err == nil {
		treeOID, _, ok := bytes.Cut(out, []byte{0})
		if !ok || !shaPattern.MatchString(string(treeOID)) {
			return "", nil, errors.New("unexpected merge-tree output")
		}
		return DivergenceNonFastForward, nil, nil
	}

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return "", nil, err
	}

	parts := bytes.Split(out, []byte{0})
	if len(parts) == 0 || !shaPattern.MatchString(string(parts[0])) {
		return "", nil, errors.New("unexpected merge-tree conflict output")
	}

	seen := map[string]bool{}
	var conflicts []string
	for _, raw := range parts[1:] {
		if len(raw) == 0 {
			continue
		}
		path := string(raw)
		if !seen[path] {
			seen[path] = true
			conflicts = append(conflicts, path)
		}
	}
	slices.Sort(conflicts)
	return DivergenceConflict, conflicts, nil
}

func isExecutableGitConfig(key string) bool {
	if strings.HasPrefix(key, "merge.") && strings.HasSuffix(key, ".driver") {
		return true
	}
	if strings.HasPrefix(key, "filter.") &&
		(strings.HasSuffix(key, ".clean") || strings.HasSuffix(key, ".smudge") || strings.HasSuffix(key, ".process")) {
		return true
	}
	return false
}
