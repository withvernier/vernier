package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

// LiveSnapshotRefPrefix is the dedicated ephemeral ref namespace for Level-2 sub-commit checkpoints.
// It is strictly separated from refs/vernier/runs/<run_id>.
const LiveSnapshotRefPrefix = "refs/vernier/live/"

var (
	// ErrSnapshotInvalidRunID indicates a non-positive run identifier for a live snapshot ref.
	ErrSnapshotInvalidRunID = errors.New("некорректный идентификатор запуска для live-снимка")
	// ErrSnapshotInvalidPath indicates a path outside the worktree, a .git path, or a non-regular file.
	ErrSnapshotInvalidPath = errors.New("недопустимый путь файла для снимка")
	// ErrSnapshotSymlink indicates that the target path or one of its ancestors is a symbolic link.
	ErrSnapshotSymlink = errors.New("символические ссылки запрещены для blob-снимка")
)

// LiveCheckpoint describes one Level-2 worktree checkpoint pinned to refs/vernier/live/<run_id>.
type LiveCheckpoint struct {
	RunID         int64             `json:"run_id"`
	Ref           string            `json:"ref"`
	RefOID        string            `json:"ref_oid"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	ParentTreeSHA string            `json:"parent_tree_sha,omitempty"`
	TreeSHA       string            `json:"tree_sha"`
	FileBlobs     map[string]string `json:"file_blobs"`
}

// SnapshotBackend isolates two-tier sub-commit snapshot operations (Level 1 O(1) blob hash,
// Level 2 tree checkpoint + ref GC, and tree..tree diff) behind a narrow VCS-agnostic contract
// so an optional jj backend can be plugged in later without adding external dependencies to core.
type SnapshotBackend interface {
	// HashFileBlob computes and stores the content-addressed blob OID for one regular file at
	// relPath inside the worktree root in O(1) without scanning the tree or mutating .git/index.
	HashFileBlob(ctx context.Context, root, relPath string) (string, error)

	// CaptureLiveCheckpoint computes the worktree tree_sha, pins it to refs/vernier/live/<run_id>,
	// and collects file_blobs relative to HEAD (or the full tree on an unborn branch).
	CaptureLiveCheckpoint(ctx context.Context, root string, runID int64) (LiveCheckpoint, error)

	// DiffTrees computes a bounded unified diff between two tree or commit snapshots in repoRoot.
	DiffTrees(ctx context.Context, repoRoot, baseTree, headTree string, maxTotalBytes, maxFileBytes int) (DiffPatch, error)

	// DiffTreeFileBlobs returns the changed repository-relative paths mapped to their full blob OIDs
	// between baseTree and headTree in repoRoot.
	DiffTreeFileBlobs(ctx context.Context, repoRoot, baseTree, headTree string) (map[string]string, error)

	// CleanupLiveSnapshotRef deterministically removes refs/vernier/live/<run_id> in repoRoot
	// without touching refs/vernier/runs/<run_id> or any other refs. It is idempotent.
	CleanupLiveSnapshotRef(ctx context.Context, repoRoot string, runID int64) error
}

// GitSnapshotBackend is the default SnapshotBackend implementation backed by standard Git.
type GitSnapshotBackend struct{}

// DefaultSnapshotBackend is the shared zero-config Git implementation of SnapshotBackend.
var DefaultSnapshotBackend SnapshotBackend = GitSnapshotBackend{}

// NewGitSnapshotBackend returns a standard Git SnapshotBackend.
func NewGitSnapshotBackend() GitSnapshotBackend {
	return GitSnapshotBackend{}
}

// LiveSnapshotRef returns the canonical ephemeral ref name refs/vernier/live/<run_id>.
func LiveSnapshotRef(runID int64) (string, error) {
	if runID <= 0 {
		return "", ErrSnapshotInvalidRunID
	}
	return LiveSnapshotRefPrefix + strconv.FormatInt(runID, 10), nil
}

// HashFileBlob computes and writes a Git blob object for a single regular file inside root
// in O(1) via git hash-object -w --stdin without traversing the tree or mutating .git/index.
// It rejects worktree escapes, .git paths, nested repositories, symlinks, and non-regular files.
func (GitSnapshotBackend) HashFileBlob(ctx context.Context, root, relPath string) (string, error) {
	top, err := resolveWorktreeTop(ctx, root)
	if err != nil {
		return "", err
	}
	f, err := openWorktreeRegularFile(top, relPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	oid, err := runTreeGitWithInput(ctx, top, nil, f, "hash-object", "-w", "--stdin", "--path="+relPath)
	if err != nil || !shaPattern.MatchString(oid) {
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("не удалось вычислить blob OID файла в Git")
	}
	return oid, nil
}

// CaptureLiveCheckpoint snapshots the working tree at root via WorktreeTreeSHA, pins a checkpoint
// chain commit at refs/vernier/live/<run_id> (leaving .git/index untouched and strictly isolated
// from refs/vernier/runs/<run_id>), and returns the tree SHA, parent tree SHA, and file_blobs map.
func (GitSnapshotBackend) CaptureLiveCheckpoint(ctx context.Context, root string, runID int64) (LiveCheckpoint, error) {
	ref, err := LiveSnapshotRef(runID)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	top, err := resolveWorktreeTop(ctx, root)
	if err != nil {
		return LiveCheckpoint{}, err
	}

	treeSHA, err := WorktreeTreeSHA(ctx, top)
	if err != nil {
		return LiveCheckpoint{}, err
	}

	baseSHA, baseTreeSHA := resolveWorktreeHead(ctx, top)
	refOID, parentTreeSHA, err := pinLiveSnapshotRef(ctx, top, ref, treeSHA, baseSHA)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	if parentTreeSHA == "" {
		parentTreeSHA = baseTreeSHA
	}

	fileBlobs, err := collectCheckpointFileBlobs(ctx, top, baseTreeSHA, treeSHA)
	if err != nil {
		return LiveCheckpoint{}, err
	}
	return LiveCheckpoint{
		RunID:         runID,
		Ref:           ref,
		RefOID:        refOID,
		BaseSHA:       baseSHA,
		ParentTreeSHA: parentTreeSHA,
		TreeSHA:       treeSHA,
		FileBlobs:     fileBlobs,
	}, nil
}

// DiffTrees returns a bounded unified diff between two tree or commit objects in repoRoot.
// Works on main checkouts, linked worktrees, and bare repositories.
func (GitSnapshotBackend) DiffTrees(ctx context.Context, repoRoot, baseTree, headTree string, maxTotalBytes, maxFileBytes int) (DiffPatch, error) {
	dir, err := resolveGitRepoDir(ctx, repoRoot)
	if err != nil {
		return DiffPatch{}, err
	}
	return Repository{Path: dir}.DiffPatch(ctx, baseTree, headTree, maxTotalBytes, maxFileBytes)
}

// DiffTreeFileBlobs returns the changed repository-relative paths mapped to their full blob OIDs
// between baseTree and headTree in repoRoot. Works on normal, worktree, and bare repositories.
func (GitSnapshotBackend) DiffTreeFileBlobs(ctx context.Context, repoRoot, baseTree, headTree string) (map[string]string, error) {
	dir, err := resolveGitRepoDir(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	return Repository{Path: dir}.DiffFileBlobs(ctx, baseTree, headTree)
}

// CleanupLiveSnapshotRef deterministically deletes refs/vernier/live/<run_id> in repoRoot.
// It is idempotent when the ref is absent and never modifies refs/vernier/runs/<run_id> or other refs.
func (GitSnapshotBackend) CleanupLiveSnapshotRef(ctx context.Context, repoRoot string, runID int64) error {
	ref, err := LiveSnapshotRef(runID)
	if err != nil {
		return err
	}
	dir, err := resolveGitRepoDir(ctx, repoRoot)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(ref, LiveSnapshotRefPrefix) {
		return ErrSnapshotInvalidRunID
	}
	if _, err := runTreeGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", ref); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if _, err := runTreeGit(ctx, dir, nil, "update-ref", "-d", ref); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("не удалось удалить live-ссылку %s: %w", ref, err)
	}
	return nil
}

// ResolveLiveSnapshotTree returns the pinned tree_sha for refs/vernier/live/<run_id> in repoRoot.
func (GitSnapshotBackend) ResolveLiveSnapshotTree(ctx context.Context, repoRoot string, runID int64) (string, error) {
	ref, err := LiveSnapshotRef(runID)
	if err != nil {
		return "", err
	}
	dir, err := resolveGitRepoDir(ctx, repoRoot)
	if err != nil {
		return "", err
	}
	treeSHA, err := runTreeGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", ref+"^{tree}")
	if err != nil || !shaPattern.MatchString(treeSHA) {
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("live-ссылка %s не найдена в репозитории", ref)
	}
	return treeSHA, nil
}

// PruneLiveSnapshotRefs removes all refs/vernier/live/<id> refs in repoRoot whose run ID
// is not present in activeRunIDs, returning the sorted list of removed run IDs.
// It never touches refs/vernier/runs/* or any other ref namespace.
func (b GitSnapshotBackend) PruneLiveSnapshotRefs(ctx context.Context, repoRoot string, activeRunIDs map[int64]bool) ([]int64, error) {
	dir, err := resolveGitRepoDir(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	out, err := runTreeGit(ctx, dir, nil, "for-each-ref", "--format=%(refname)", LiveSnapshotRefPrefix)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("не удалось прочитать список live-ссылок Git")
	}
	if out == "" {
		return []int64{}, nil
	}
	var removed []int64
	for line := range strings.SplitSeq(out, "\n") {
		ref := strings.TrimSpace(line)
		suffix, ok := strings.CutPrefix(ref, LiveSnapshotRefPrefix)
		if !ok || suffix == "" || strings.Contains(suffix, "/") {
			continue
		}
		runID, parseErr := strconv.ParseInt(suffix, 10, 64)
		if parseErr != nil || runID <= 0 {
			continue
		}
		if activeRunIDs[runID] {
			continue
		}
		if err := b.CleanupLiveSnapshotRef(ctx, dir, runID); err != nil {
			return removed, err
		}
		removed = append(removed, runID)
	}
	slices.Sort(removed)
	return removed, nil
}

func resolveWorktreeTop(ctx context.Context, root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("не указан каталог рабочего дерева")
	}
	top, err := runTreeGit(ctx, root, nil, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("рабочий каталог не является Git-репозиторием")
	}
	return filepath.Clean(top), nil
}

func resolveGitRepoDir(ctx context.Context, repoRoot string) (string, error) {
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		return "", errors.New("не указан каталог репозитория")
	}
	gitDir, err := runTreeGit(ctx, repoRoot, nil, "rev-parse", "--git-dir")
	if err != nil || gitDir == "" {
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("каталог не является Git-репозиторием")
	}
	return filepath.Clean(repoRoot), nil
}

func openWorktreeRegularFile(top, relPath string) (*os.File, error) {
	if !validPath(relPath) {
		return nil, fmt.Errorf("%w: %q", ErrSnapshotInvalidPath, relPath)
	}
	rootFS, err := os.OpenRoot(top)
	if err != nil {
		return nil, errors.New("не удалось открыть корень рабочего дерева")
	}
	defer rootFS.Close()

	parts := strings.Split(relPath, "/")
	for i := range len(parts) - 1 {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := rootFS.Lstat(prefix)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("файл не найден в рабочем дереве: %w", os.ErrNotExist)
			}
			return nil, errors.New("не удалось проверить путь в рабочем дереве")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", ErrSnapshotSymlink, prefix)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: %s", ErrSnapshotInvalidPath, prefix)
		}
		if hasNestedGit(rootFS, prefix) {
			return nil, fmt.Errorf("%w: вложенный .git в %s", ErrSnapshotInvalidPath, prefix)
		}
	}

	info, err := rootFS.Lstat(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("файл не найден в рабочем дереве: %w", os.ErrNotExist)
		}
		return nil, errors.New("не удалось проверить файл в рабочем дереве")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSnapshotSymlink, relPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s не является обычным файлом", ErrSnapshotInvalidPath, relPath)
	}

	f, err := rootFS.OpenFile(relPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: %s", ErrSnapshotSymlink, relPath)
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("файл не найден в рабочем дереве: %w", os.ErrNotExist)
		}
		return nil, errors.New("не удалось открыть файл в рабочем дереве")
	}
	fInfo, err := f.Stat()
	if err != nil || !fInfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s не является обычным файлом", ErrSnapshotInvalidPath, relPath)
	}
	return f, nil
}

func resolveWorktreeHead(ctx context.Context, top string) (baseSHA, baseTreeSHA string) {
	head, err := runTreeGit(ctx, top, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil || !shaPattern.MatchString(head) {
		return "", ""
	}
	tree, err := runTreeGit(ctx, top, nil, "rev-parse", "--verify", "--quiet", head+"^{tree}")
	if err != nil || !shaPattern.MatchString(tree) {
		return head, ""
	}
	return head, tree
}

func pinLiveSnapshotRef(ctx context.Context, top, ref, treeSHA, baseSHA string) (refOID, parentTreeSHA string, err error) {
	if prevTree, prevErr := runTreeGit(ctx, top, nil, "rev-parse", "--verify", "--quiet", ref+"^{tree}"); prevErr == nil && shaPattern.MatchString(prevTree) {
		parentTreeSHA = prevTree
	}
	prevCommit := ""
	if oid, prevErr := runTreeGit(ctx, top, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); prevErr == nil && shaPattern.MatchString(oid) {
		prevCommit = oid
	}
	if prevCommit != "" && parentTreeSHA == treeSHA {
		return prevCommit, parentTreeSHA, nil
	}

	commitArgs := []string{"commit-tree", treeSHA}
	switch {
	case prevCommit != "":
		commitArgs = append(commitArgs, "-p", prevCommit)
	case baseSHA != "":
		commitArgs = append(commitArgs, "-p", baseSHA)
	}
	commitArgs = append(commitArgs, "-m", "vernier live checkpoint")

	commitEnv := []string{
		"GIT_AUTHOR_NAME=Vernier Snapshot",
		"GIT_AUTHOR_EMAIL=snapshot@vernier.invalid",
		"GIT_AUTHOR_DATE=1970-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Vernier Snapshot",
		"GIT_COMMITTER_EMAIL=snapshot@vernier.invalid",
		"GIT_COMMITTER_DATE=1970-01-01T00:00:00Z",
	}
	commitOID, err := runTreeGit(ctx, top, commitEnv, commitArgs...)
	if err != nil || !shaPattern.MatchString(commitOID) {
		if err != nil && ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", errors.New("не удалось создать объект чекпоинта в Git")
	}
	if _, err := runTreeGit(ctx, top, nil, "update-ref", ref, commitOID); err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fmt.Errorf("не удалось закрепить ссылку %s: %w", ref, err)
	}
	return commitOID, parentTreeSHA, nil
}

func collectCheckpointFileBlobs(ctx context.Context, top, baseTreeSHA, treeSHA string) (map[string]string, error) {
	repo := Repository{Path: top}
	if baseTreeSHA != "" {
		return repo.DiffFileBlobs(ctx, baseTreeSHA, treeSHA)
	}
	return listTreeFileBlobs(ctx, repo, treeSHA)
}

func listTreeFileBlobs(ctx context.Context, repo Repository, treeSHA string) (map[string]string, error) {
	raw, err := repo.gitRaw(ctx, "ls-tree", "-rz", "--full-tree", treeSHA)
	if err != nil {
		return nil, errors.New("не удалось прочитать список blob OID дерева в Git")
	}
	blobs := map[string]string{}
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || fields[1] != "blob" || !shaPattern.MatchString(fields[2]) || name == "" || !utf8.ValidString(name) {
			continue
		}
		blobs[name] = fields[2]
	}
	return blobs, nil
}
