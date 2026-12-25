package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

var pairSnapshotSHARegex = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// CheckPairCheckout verifies the pinned base, allowed paths and test integrity.
// The caller holds the run lock and validates authorization before calling it.
func CheckPairCheckout(ctx context.Context, repo gitcheck.Repository, root, branch, base, requested, part string, allowed []string) (string, gitcheck.TestWeakeningReport, error) {
	var empty gitcheck.TestWeakeningReport
	head, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return "", empty, err
	}
	sha := strings.TrimSpace(requested)
	if sha == "" {
		sha = head
	} else if sha != head {
		return "", empty, fmt.Errorf("Указанный SHA не совпадает с HEAD рабочего дерева")
	}
	if !repo.Contains(ctx, base, sha) {
		return "", empty, fmt.Errorf("HEAD не содержит исходный коммит pair-запуска")
	}
	if err := repo.CheckDiff(ctx, base, sha, allowed); err != nil {
		return "", empty, fmt.Errorf("%s: %w", part, err)
	}
	report, err := repo.CheckTestWeakening(ctx, base, sha)
	if err != nil {
		return "", empty, fmt.Errorf("Проверка ослабления тестов не выполнена: %w", err)
	}
	return sha, report, nil
}

type PairStartInput struct {
	Project, Repo, Title          string
	Paths                         []string
	Holder, Root, Branch, BaseSHA string
	Mode                          WorkspaceMode
}

type PreparedPairStart struct {
	RepoKey, Title                string
	Paths                         []string
	Holder, Root, Branch, BaseSHA string
	Mode                          WorkspaceMode
	SessionMode                   string
	InitialTreeSHA                string
}

// PreparePairStart validates all inputs before the caller acquires database locks.
func PreparePairStart(ctx context.Context, in PairStartInput, activeBranch string, resolve func(string, string) (gitcheck.Repository, bool), checkSecrets func(context.Context, ...string) error, parseHolder func(string, bool) (string, error)) (PreparedPairStart, error) {
	var out PreparedPairStart
	if in.Project == "" {
		return out, deskkit.Problem("Режим pair доступен только для подключённого рабочего проекта")
	}
	mode, err := ParsePairStartMode(in.Mode)
	if err != nil {
		return out, err
	}
	out.Mode = mode
	out.SessionMode = SessionModeForWorkspaceMode(mode)
	out.RepoKey = strings.TrimSpace(in.Repo)
	if out.RepoKey == "" {
		out.RepoKey = in.Project
	}
	if out.RepoKey != in.Project {
		return out, deskkit.Problem("Репозиторий не совпадает с подключённым рабочим проектом")
	}
	repo, ok := resolve(out.RepoKey, activeBranch)
	if !ok {
		return out, deskkit.Problem("Репозиторий не подключен")
	}
	out.Title = strings.TrimSpace(in.Title)
	if out.Title == "" || len([]rune(out.Title)) > 160 {
		return out, deskkit.Problem("Укажите название задачи до 160 символов")
	}
	if err := checkSecrets(ctx, out.Title); err != nil {
		return out, err
	}
	if len(in.Paths) == 0 {
		return out, deskkit.Problem("Укажите хотя бы один разрешённый путь (paths)")
	}
	paths, err := gitcheck.NormalizeScope(in.Paths)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	rawHolder := strings.TrimSpace(in.Holder)
	if rawHolder == "" {
		rawHolder = "operator"
	}
	out.Holder, err = parseHolder(rawHolder, false)
	if err != nil {
		return out, err
	}
	out.Root, out.Branch = strings.TrimSpace(in.Root), strings.TrimSpace(in.Branch)
	sha, err := repo.WorktreeHead(ctx, out.Root, out.Branch)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	if base := strings.TrimSpace(in.BaseSHA); base != "" && base != sha {
		return out, deskkit.Problem("base_sha не совпадает с HEAD рабочего дерева")
	}
	out.Paths, err = pairScope(out.Root, paths)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	out.BaseSHA = sha
	if strings.TrimSpace(repo.Path) != "" {
		treeSHA, err := repo.CommitTreeSHA(ctx, sha)
		if err != nil {
			return out, deskkit.Problem(err.Error())
		}
		out.InitialTreeSHA = treeSHA
	}
	return out, nil
}

// pairScope resolves validated operands in the verified checkout. Missing paths
// stay exact unless the operator explicitly requested a future directory.
func pairScope(root string, paths []string) ([]string, error) {
	tree, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть рабочее дерево pair: %w", err)
	}
	defer tree.Close()
	for i, name := range paths {
		if strings.HasSuffix(name, "/") {
			continue
		}
		info, err := tree.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("не удалось проверить путь pair %q: %w", name, err)
		}
		if info.IsDir() {
			paths[i] += "/"
		}
	}
	// Apply the same symlink, nested repository and file checks as check-write.
	if err := gitcheck.CheckWritePaths(root, paths, paths); err != nil {
		return nil, err
	}
	return gitcheck.NormalizeScope(paths)
}

// SnapshotBackend isolates two-tier VCS snapshot operations (standard Git by default,
// enabling a future opt-in jj adapter without coupling the core).
type SnapshotBackend interface {
	HashFileBlob(ctx context.Context, root, relPath string) (string, error)
	CaptureTreeCheckpoint(ctx context.Context, repo gitcheck.Repository, root, baseSHA string, runID int64) (treeSHA string, fileBlobs map[string]string, liveRef string, err error)
	TreeDiffPatch(ctx context.Context, repo gitcheck.Repository, fromTreeSHA, toTreeSHA string) (gitcheck.DiffPatch, error)
	GarbageCollectLiveRef(ctx context.Context, root string, runID int64) error
}

// GitSnapshotBackend implements SnapshotBackend using standard Git without mutating .git/index.
type GitSnapshotBackend struct{}

func runPairSnapshotGit(ctx context.Context, root string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	full := append([]string{
		"-C", root,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(runCtx, "git", full...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// HashFileBlob computes and writes a single file's content-addressed blob OID in O(1) time
// without touching .git/index or walking the worktree. Deleted files return NullBlobOID.
func (GitSnapshotBackend) HashFileBlob(ctx context.Context, root, relPath string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", deskkit.Problem("Не указан рабочий каталог для blob-снимка")
	}
	norm, err := normalizeSingleRelFile(relPath)
	if err != nil {
		return "", err
	}
	tree, err := os.OpenRoot(root)
	if err != nil {
		return "", fmt.Errorf("не удалось открыть рабочее дерево для blob-снимка: %w", err)
	}
	defer tree.Close()
	info, err := tree.Lstat(norm)
	if errors.Is(err, os.ErrNotExist) {
		return NullBlobOID, nil
	}
	if err != nil {
		return "", fmt.Errorf("не удалось проверить файл %q: %w", norm, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		return "", deskkit.Problem(fmt.Sprintf("Путь %q не является обычным файлом для blob-снимка", norm))
	}
	absPath := filepath.Join(root, filepath.FromSlash(norm))
	oid, err := runPairSnapshotGit(ctx, root, "hash-object", "-w", "--", absPath)
	if err != nil || !pairSnapshotSHARegex.MatchString(oid) {
		return "", errors.New("не удалось вычислить content-addressed blob OID через git hash-object")
	}
	return oid, nil
}

// CaptureTreeCheckpoint captures WorktreeTreeSHA, pins it to refs/vernier/live/<run_id>,
// and computes file_blobs relative to baseSHA via DiffFileBlobs.
func (GitSnapshotBackend) CaptureTreeCheckpoint(ctx context.Context, repo gitcheck.Repository, root, baseSHA string, runID int64) (string, map[string]string, string, error) {
	if runID <= 0 {
		return "", nil, "", deskkit.Problem("Для чекпоинта требуется положительный run_id")
	}
	liveRef := LiveSnapshotRef(runID)
	treeSHA, err := gitcheck.WorktreeTreeSHA(ctx, root)
	if err != nil {
		return "", nil, "", err
	}
	if _, err := runPairSnapshotGit(ctx, root, "update-ref", "--no-deref", liveRef, treeSHA); err != nil {
		return "", nil, "", fmt.Errorf("не удалось закрепить ссылку %s: %w", liveRef, err)
	}
	blobs := map[string]string{}
	if strings.TrimSpace(repo.Path) != "" && pairSnapshotSHARegex.MatchString(strings.TrimSpace(baseSHA)) {
		got, err := repo.DiffFileBlobs(ctx, baseSHA, treeSHA)
		if err != nil {
			return "", nil, "", err
		}
		if got != nil {
			blobs = got
		}
	}
	return treeSHA, blobs, liveRef, nil
}

// TreeDiffPatch renders an incremental tree..tree diff patch between two tree checkpoints.
func (GitSnapshotBackend) TreeDiffPatch(ctx context.Context, repo gitcheck.Repository, fromTreeSHA, toTreeSHA string) (gitcheck.DiffPatch, error) {
	return repo.DiffPatch(ctx, fromTreeSHA, toTreeSHA, 0, 0)
}

// GarbageCollectLiveRef deterministically deletes refs/vernier/live/<run_id>.
func (GitSnapshotBackend) GarbageCollectLiveRef(ctx context.Context, root string, runID int64) error {
	liveRef := LiveSnapshotRef(runID)
	if liveRef == "" || strings.TrimSpace(root) == "" {
		return nil
	}
	if _, err := runPairSnapshotGit(ctx, root, "rev-parse", "--verify", "--quiet", liveRef); err != nil {
		return nil
	}
	if _, err := runPairSnapshotGit(ctx, root, "update-ref", "-d", liveRef); err != nil {
		return fmt.Errorf("не удалось удалить эфемерную ссылку %s: %w", liveRef, err)
	}
	return nil
}

func normalizeSingleRelFile(relPath string) (string, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || strings.HasSuffix(trimmed, "/") {
		return "", deskkit.Problem("Укажите относительный путь к файлу для blob-снимка")
	}
	norm, err := gitcheck.NormalizeScope([]string{trimmed})
	if err != nil || len(norm) != 1 || strings.HasSuffix(norm[0], "/") {
		return "", deskkit.Problem(fmt.Sprintf("Некорректный относительный путь файла %q", relPath))
	}
	return norm[0], nil
}

// FormatDynamicTailFact renders a compact single-line fact for dynamic_tail (rank 5, INV-002)
// so prompt prefix caches (StablePrefixSHA) remain invariant across live checkpoints.
func FormatDynamicTailFact(snap LiveTreeSnapshot) string {
	paths := make([]string, 0, len(snap.FileBlobs))
	for p := range snap.FileBlobs {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	filesLabel := "(none)"
	if len(paths) > 0 {
		filesLabel = strings.Join(paths, ", ")
	}
	return fmt.Sprintf("live_checkpoint seq=%d trigger=%s origin=%s actor=%s tree=%s files=[%s]",
		snap.Seq, snap.TriggerKind, snap.OriginKind, snap.ActorKind, shortPairSHA(snap.TreeSHA), filesLabel)
}

func isValidSnapshotTrigger(trigger SnapshotTriggerKind) bool {
	switch trigger {
	case SnapshotTriggerTestRun,
		SnapshotTriggerEvalCheck,
		SnapshotTriggerHoldEnter,
		SnapshotTriggerHoldRelease,
		SnapshotTriggerOperatorRequest,
		SnapshotTriggerPreSubmit,
		SnapshotTriggerModeEscalate:
		return true
	default:
		return false
	}
}

func cloneLiveTreeSnapshot(in LiveTreeSnapshot) LiveTreeSnapshot {
	out := in
	out.FileBlobs = make(map[string]string, len(in.FileBlobs))
	maps.Copy(out.FileBlobs, in.FileBlobs)
	return out
}

func auditPairText(ctx context.Context, label string, values ...string) error {
	for _, val := range values {
		if strings.TrimSpace(val) == "" {
			continue
		}
		rep, err := security.AuditText(ctx, label, val)
		if err != nil {
			return err
		}
		if len(rep.Findings) > 0 {
			return deskkit.Problem(fmt.Sprintf("Текст не прошёл проверку безопасности (%s): %s", label, rep.Findings[0].RuleID))
		}
	}
	return nil
}
