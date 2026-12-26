package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const LiveRunRefPrefix = "refs/vernier/live/"

// LiveCheckpoint captures a worktree tree checkpoint and its diff relative to a parent tree or commit.
type LiveCheckpoint struct {
	Ref           string
	TreeSHA       string
	ParentTreeSHA string
	FileBlobs     map[string]string
	ChangedFiles  []string
}

// LiveRunRef returns the canonical ephemeral Git ref for live checkpoints of runID,
// strictly separate from refs/vernier/runs/<run_id> used for submitted commits.
func LiveRunRef(runID int64) (string, error) {
	if runID <= 0 {
		return "", errors.New("некорректный идентификатор запуска для live-ссылки")
	}
	return fmt.Sprintf("%s%d", LiveRunRefPrefix, runID), nil
}

// ValidateLiveRunRef verifies that ref matches refs/vernier/live/<runID>.
func ValidateLiveRunRef(runID int64, ref string) error {
	want, err := LiveRunRef(runID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(ref) != want {
		return fmt.Errorf("некорректная live-ссылка %q: ожидается %q", ref, want)
	}
	return nil
}

func runTreeGitRaw(ctx context.Context, root string, extraEnv []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fullArgs := append([]string{
		"-C", root,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}, extraEnv...)
	return cmd.Output()
}

func resolveTreeObjectAtRoot(ctx context.Context, root, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("не указан Git-объект дерева")
	}
	if oid, err := runTreeGit(ctx, root, nil, "rev-parse", "--verify", ref+"^{tree}"); err == nil && shaPattern.MatchString(oid) {
		return oid, nil
	}
	return "", errors.New("объект дерева не найден в репозитории")
}

// PinLiveTreeRef pins treeSHA at refs/vernier/live/<runID> in root so Git GC preserves
// checkpoint trees and blobs for active runs.
func PinLiveTreeRef(ctx context.Context, root string, runID int64, treeSHA string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("не указан каталог рабочего дерева")
	}
	ref, err := LiveRunRef(runID)
	if err != nil {
		return "", err
	}
	treeSHA = strings.ToLower(strings.TrimSpace(treeSHA))
	if !shaPattern.MatchString(treeSHA) {
		return "", errors.New("нужен полный tree_sha для закрепления live-ссылки")
	}
	resolved, err := resolveTreeObjectAtRoot(ctx, root, treeSHA)
	if err != nil {
		return "", err
	}
	if _, err := runTreeGit(ctx, root, nil, "update-ref", ref, resolved); err != nil {
		return "", fmt.Errorf("не удалось обновить live-ссылку %s: %w", ref, err)
	}
	return ref, nil
}

// ReadLiveTreeRef returns the pinned tree OID at refs/vernier/live/<runID>, or "" if absent.
func ReadLiveTreeRef(ctx context.Context, root string, runID int64) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("не указан каталог рабочего дерева")
	}
	ref, err := LiveRunRef(runID)
	if err != nil {
		return "", err
	}
	oid, err := runTreeGit(ctx, root, nil, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", nil
	}
	if !shaPattern.MatchString(oid) {
		return "", errors.New("некорректный OID live-ссылки")
	}
	return oid, nil
}

// DeleteLiveTreeRef removes refs/vernier/live/<runID> if present for run GC.
func DeleteLiveTreeRef(ctx context.Context, root string, runID int64) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return errors.New("не указан каталог рабочего дерева")
	}
	ref, err := LiveRunRef(runID)
	if err != nil {
		return err
	}
	cur, err := ReadLiveTreeRef(ctx, root, runID)
	if err != nil {
		return err
	}
	if cur == "" {
		return nil
	}
	if _, err := runTreeGit(ctx, root, nil, "update-ref", "-d", ref); err != nil {
		return fmt.Errorf("не удалось удалить live-ссылку %s: %w", ref, err)
	}
	return nil
}

// DiffTreeFileBlobs computes repository-relative changed paths and their target blob OIDs
// between two commit or tree objects in root. Equal resolved trees return an empty map.
func DiffTreeFileBlobs(ctx context.Context, root, baseObj, headObj string) (map[string]string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("не указан каталог рабочего дерева")
	}
	baseTree, err := resolveTreeObjectAtRoot(ctx, root, baseObj)
	if err != nil {
		return nil, errors.New("базовый объект не найден в репозитории")
	}
	headTree, err := resolveTreeObjectAtRoot(ctx, root, headObj)
	if err != nil {
		return nil, errors.New("целевой объект дерева не найден в репозитории")
	}
	if baseTree == headTree {
		return map[string]string{}, nil
	}
	raw, err := runTreeGitRaw(ctx, root, nil,
		"diff", "--raw", "--no-abbrev", "--full-index", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		baseTree, headTree, "--",
	)
	if err != nil {
		return nil, errors.New("не удалось вычислить tree..tree дифф в Git")
	}
	return parseRawDiffFileBlobs(raw)
}

// InspectWorktreeCheckpoint computes WorktreeTreeSHA and the diff against baseObj without
// updating refs/vernier/live/<runID> or modifying .git/index.
func InspectWorktreeCheckpoint(ctx context.Context, root string, runID int64, baseObj string) (LiveCheckpoint, error) {
	ref, err := LiveRunRef(runID)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	treeSHA, err := WorktreeTreeSHA(ctx, root)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	cp := LiveCheckpoint{
		Ref:          ref,
		TreeSHA:      treeSHA,
		FileBlobs:    map[string]string{},
		ChangedFiles: []string{},
	}
	baseObj = strings.TrimSpace(baseObj)
	if baseObj == "" {
		return cp, nil
	}
	parentTree, err := resolveTreeObjectAtRoot(ctx, root, baseObj)
	if err != nil {
		return LiveCheckpoint{}, fmt.Errorf("не удалось разрешить базовое дерево чекпоинта: %w", err)
	}
	cp.ParentTreeSHA = parentTree
	blobs, err := DiffTreeFileBlobs(ctx, root, parentTree, treeSHA)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	cp.FileBlobs = blobs
	if len(blobs) > 0 {
		changed := make([]string, 0, len(blobs))
		for p := range blobs {
			changed = append(changed, p)
		}
		slices.Sort(changed)
		cp.ChangedFiles = changed
	}
	return cp, nil
}

// CaptureWorktreeCheckpoint computes WorktreeTreeSHA, diffs against baseObj, and pins
// refs/vernier/live/<runID> to the new tree object.
func CaptureWorktreeCheckpoint(ctx context.Context, root string, runID int64, baseObj string) (LiveCheckpoint, error) {
	cp, err := InspectWorktreeCheckpoint(ctx, root, runID, baseObj)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	if _, err := PinLiveTreeRef(ctx, root, runID, cp.TreeSHA); err != nil {
		return LiveCheckpoint{}, err
	}
	return cp, nil
}
