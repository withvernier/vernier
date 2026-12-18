package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// TrackedFile stores the last known SHA-256 fingerprint written by the agent.
type TrackedFile struct {
	RelPath   string    `json:"rel_path"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CoEditConflict describes a file that diverged on disk since the agent's last write.
type CoEditConflict struct {
	Path           string `json:"path"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ActualSHA256   string `json:"actual_sha256,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
}

type coEditSnapshot struct {
	Files             map[string]TrackedFile `json:"files"`
	PreShellConflicts []string               `json:"pre_shell_conflicts,omitempty"`
}

// CoEditTracker persists agent file fingerprints outside the Git working tree
// and detects concurrent manual edits by humans via SHA-256 comparison.
type CoEditTracker struct {
	StateFile string
}

// NewCoEditTracker creates a tracker backed by the specified state file path.
func NewCoEditTracker(stateFile string) *CoEditTracker {
	return &CoEditTracker{StateFile: stateFile}
}

// DefaultCoEditStateFile returns the default out-of-worktree JSON path for co-edit state.
func DefaultCoEditStateFile(workRoot, sessionKey string) (string, error) {
	baseDir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if baseDir != "" {
		baseDir = filepath.Join(baseDir, "vrn-agent", "coedit")
	} else if envDir := strings.TrimSpace(os.Getenv("VRN_AGENT_STATE_DIR")); envDir != "" {
		baseDir = filepath.Join(envDir, "coedit")
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("не удалось определить каталог состояния co-edit: %w", err)
		}
		baseDir = filepath.Join(home, ".local", "state", "vrn-agent", "coedit")
	}

	canonRoot := canonicalWorkRoot(workRoot)
	rootSum := sha256.Sum256([]byte(canonRoot))
	projectHash := hex.EncodeToString(rootSum[:8])

	sessionPart := sanitizeKey(sessionKey)
	if sessionPart == "" {
		sessionPart = "default"
	}
	return filepath.Join(baseDir, projectHash+"-"+sessionPart+".json"), nil
}

// RecordWrites updates SHA-256 fingerprints for files written or deleted by the agent in post_tool.
func (t *CoEditTracker) RecordWrites(workRoot string, paths []string) error {
	if t == nil || strings.TrimSpace(t.StateFile) == "" {
		return errors.New("не задан файл состояния co-edit")
	}
	if len(paths) == 0 {
		return nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return err
	}
	return t.withLock(true, func(snap *coEditSnapshot) (bool, error) {
		if snap.Files == nil {
			snap.Files = make(map[string]TrackedFile)
		}
		changed := pruneRemovedWorktrees(root, snap)
		for _, raw := range paths {
			rel, abs, err := resolveSafeWorkPath(root, raw)
			if err != nil {
				return false, err
			}
			updated, err := updateTrackedFile(snap, rel, abs, true)
			if err != nil {
				return false, err
			}
			changed = changed || updated
		}
		return changed, nil
	})
}

// AcknowledgeReads refreshes SHA-256 fingerprints only for already-tracked files
// after an explicit file read tool succeeds (or deletes entries removed from disk).
func (t *CoEditTracker) AcknowledgeReads(workRoot string, paths []string) error {
	if t == nil || strings.TrimSpace(t.StateFile) == "" || len(paths) == 0 {
		return nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return err
	}
	return t.withLock(false, func(snap *coEditSnapshot) (bool, error) {
		if len(snap.Files) == 0 {
			return false, nil
		}
		changed := pruneRemovedWorktrees(root, snap)
		for _, raw := range paths {
			rel, abs, err := resolveSafeWorkPath(root, raw)
			if err != nil {
				continue
			}
			if _, tracked := snap.Files[rel]; !tracked {
				continue
			}
			updated, err := updateTrackedFile(snap, rel, abs, true)
			if err != nil {
				return false, err
			}
			changed = changed || updated
		}
		return changed, nil
	})
}

// PrepareShellConflicts snapshots currently conflicting tracked files before an allowed
// shell command runs so post-shell sync never swallows prior human edits.
func (t *CoEditTracker) PrepareShellConflicts(workRoot string) error {
	if t == nil || strings.TrimSpace(t.StateFile) == "" {
		return nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return err
	}
	return t.withLock(false, func(snap *coEditSnapshot) (bool, error) {
		var conflicts []string
		for rel, tf := range snap.Files {
			if _, hasConflict, err := checkSingleFile(root, tf); err != nil || hasConflict {
				conflicts = append(conflicts, rel)
			}
		}
		slices.Sort(conflicts)
		if slices.Equal(snap.PreShellConflicts, conflicts) {
			return false, nil
		}
		snap.PreShellConflicts = conflicts
		return true, nil
	})
}

func (t *CoEditTracker) SyncAfterShell(workRoot string, explicitTargets, allowedPaths []string, syncAllowedTracked bool) error {
	if t == nil || strings.TrimSpace(t.StateFile) == "" || (len(explicitTargets) == 0 && !syncAllowedTracked) {
		return nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return err
	}
	return t.withLock(len(explicitTargets) > 0, func(snap *coEditSnapshot) (bool, error) {
		changed := pruneRemovedWorktrees(root, snap)
		pre := make(map[string]bool, len(snap.PreShellConflicts))
		for _, p := range snap.PreShellConflicts {
			pre[p] = true
		}
		if len(snap.PreShellConflicts) > 0 {
			snap.PreShellConflicts = nil
			changed = true
		}
		refresh := collectShellSyncTargets(root, snap.Files, explicitTargets, allowedPaths, syncAllowedTracked, pre)
		if len(refresh) > 0 && snap.Files == nil {
			snap.Files = make(map[string]TrackedFile)
		}
		for rel, abs := range refresh {
			if abs == "" {
				var rErr error
				if rel, abs, rErr = resolveSafeWorkPath(root, rel); rErr != nil {
					continue
				}
			}
			updated, err := updateTrackedFile(snap, rel, abs, false)
			if err != nil {
				return false, err
			}
			changed = changed || updated
		}
		return changed, nil
	})
}

func pruneRemovedWorktrees(root string, snap *coEditSnapshot) bool {
	changed := false
	for existing := range snap.Files {
		if isRemovedWorktreePath(root, existing) {
			delete(snap.Files, existing)
			changed = true
		}
	}
	return changed
}

func updateTrackedFile(snap *coEditSnapshot, rel, abs string, force bool) (bool, error) {
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		_, existed := snap.Files[rel]
		delete(snap.Files, rel)
		return existed, nil
	}
	if err != nil {
		return false, fmt.Errorf("не удалось проверить файл %q: %w", rel, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("путь %q содержит символическую ссылку", rel)
	}
	if info.IsDir() {
		return false, nil
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("путь %q не является обычным файлом", rel)
	}
	sum, size, err := hashFileSHA256(abs)
	if err != nil {
		return false, fmt.Errorf("не удалось вычислить SHA-256 для %q: %w", rel, err)
	}
	if existing, ok := snap.Files[rel]; !force && ok && existing.SHA256 == sum && existing.Size == size {
		return false, nil
	}
	snap.Files[rel] = TrackedFile{RelPath: rel, SHA256: sum, Size: size, UpdatedAt: time.Now().UTC()}
	return true, nil
}

// DetectConflicts compares all tracked files against their current SHA-256 on disk.
func (t *CoEditTracker) DetectConflicts(workRoot string) ([]CoEditConflict, error) {
	if t == nil || strings.TrimSpace(t.StateFile) == "" {
		return nil, nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return nil, err
	}
	var conflicts []CoEditConflict
	err = t.withLock(false, func(snap *coEditSnapshot) (bool, error) {
		keys := make([]string, 0, len(snap.Files))
		for k := range snap.Files {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, rel := range keys {
			c, hasConflict, err := checkSingleFile(root, snap.Files[rel])
			if err != nil {
				return false, err
			}
			if hasConflict {
				conflicts = append(conflicts, c)
			}
		}
		return false, nil
	})
	return conflicts, err
}

// DetectConflictsForPaths checks only the specified target paths that are currently tracked.
func (t *CoEditTracker) DetectConflictsForPaths(workRoot string, paths []string) ([]CoEditConflict, error) {
	if t == nil || strings.TrimSpace(t.StateFile) == "" || len(paths) == 0 {
		return nil, nil
	}
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return nil, err
	}
	var conflicts []CoEditConflict
	err = t.withLock(false, func(snap *coEditSnapshot) (bool, error) {
		seen := make(map[string]bool, len(paths))
		for _, raw := range paths {
			rel, _, err := resolveSafeWorkPath(root, raw)
			if err != nil {
				return false, err
			}
			tf, ok := snap.Files[rel]
			if seen[rel] || !ok {
				continue
			}
			seen[rel] = true
			c, hasConflict, err := checkSingleFile(root, tf)
			if err != nil {
				return false, err
			}
			if hasConflict {
				conflicts = append(conflicts, c)
			}
		}
		slices.SortFunc(conflicts, func(a, b CoEditConflict) int { return strings.Compare(a.Path, b.Path) })
		return false, nil
	})
	return conflicts, err
}

// FormatConflicts builds a concise Russian warning instructing the agent to re-read human-edited files.
func FormatConflicts(conflicts []CoEditConflict) string {
	if len(conflicts) == 0 {
		return ""
	}
	items := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		if c.Deleted {
			items = append(items, fmt.Sprintf("%s (удалён вручную)", c.Path))
		} else {
			items = append(items, fmt.Sprintf("%s (изменён вручную)", c.Path))
		}
	}
	return fmt.Sprintf(
		"Обнаружены ручные правки человека в рабочей копии (co-edit): %s. Перечитайте эти файлы перед следующей записью, чтобы не перезаписать изменения.",
		strings.Join(items, ", "),
	)
}

func isRemovedWorktreePath(root, rel string) bool {
	if !strings.HasPrefix(rel, ".worktrees/") {
		return false
	}
	rest := strings.TrimPrefix(rel, ".worktrees/")
	wtName, _, ok := strings.Cut(rest, "/")
	if !ok || wtName == "" || wtName == "." || wtName == ".." {
		return false
	}
	_, err := os.Stat(filepath.Join(root, ".worktrees", wtName))
	return errors.Is(err, os.ErrNotExist)
}

func checkSingleFile(root string, tf TrackedFile) (CoEditConflict, bool, error) {
	rel, abs, err := resolveSafeWorkPath(root, tf.RelPath)
	if err != nil {
		return CoEditConflict{}, false, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		if isRemovedWorktreePath(root, rel) {
			return CoEditConflict{}, false, nil
		}
		return CoEditConflict{Path: rel, ExpectedSHA256: tf.SHA256, Deleted: true}, true, nil
	}
	if err != nil {
		return CoEditConflict{}, false, fmt.Errorf("не удалось проверить файл %q: %w", rel, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return CoEditConflict{}, false, fmt.Errorf("путь %q содержит символическую ссылку", rel)
	}
	if !info.Mode().IsRegular() {
		return CoEditConflict{Path: rel, ExpectedSHA256: tf.SHA256}, true, nil
	}
	actual, _, err := hashFileSHA256(abs)
	if err != nil {
		return CoEditConflict{}, false, fmt.Errorf("не удалось вычислить SHA-256 для %q: %w", rel, err)
	}
	if actual != tf.SHA256 {
		return CoEditConflict{Path: rel, ExpectedSHA256: tf.SHA256, ActualSHA256: actual}, true, nil
	}
	return CoEditConflict{}, false, nil
}

func (t *CoEditTracker) withLock(createDir bool, fn func(*coEditSnapshot) (bool, error)) error {
	dir := filepath.Dir(t.StateFile)
	if createDir {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("не удалось создать каталог состояния co-edit: %w", err)
		}
	} else {
		if _, err := os.Stat(t.StateFile); errors.Is(err, os.ErrNotExist) {
			var empty coEditSnapshot
			_, err := fn(&empty)
			return err
		}
	}

	lockFile, err := os.OpenFile(t.StateFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("не удалось открыть блокировку co-edit: %w", err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("не удалось захватить блокировку co-edit: %w", err)
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	var snap coEditSnapshot
	data, err := os.ReadFile(t.StateFile)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &snap); err != nil {
			return fmt.Errorf("повреждён файл состояния co-edit: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}

	changed, err := fn(&snap)
	if err != nil || !changed {
		return err
	}
	return writeFileAtomic(t.StateFile, snap)
}

func writeFileAtomic(path string, snap coEditSnapshot) error {
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".coedit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	for _, fn := range []func() error{
		func() error { return tmp.Chmod(0o600) },
		func() error { _, err := tmp.Write(raw); return err },
		tmp.Sync,
	} {
		if err := fn(); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func validateWorkRoot(workRoot string) (string, error) {
	if strings.TrimSpace(workRoot) == "" {
		return "", errors.New("не задан корень рабочей копии")
	}
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("не удалось подтвердить корень рабочей копии %q: %w", workRoot, err)
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("корень рабочей копии %q не является каталогом", workRoot)
	}
	return resolved, nil
}

func canonicalWorkRoot(workRoot string) string {
	if r, err := validateWorkRoot(workRoot); err == nil {
		return r
	}
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return workRoot
	}
	return filepath.Clean(abs)
}

// resolveSafeWorkPath verifies that rawPath stays strictly inside root without symlinks or traversal.
func resolveSafeWorkPath(root, rawPath string) (string, string, error) {
	if strings.TrimSpace(rawPath) == "" || strings.ContainsAny(rawPath, "\x00\r\n\\") {
		return "", "", fmt.Errorf("недопустимый путь %q", rawPath)
	}

	var rel string
	if filepath.IsAbs(rawPath) {
		slashRoot := filepath.ToSlash(root)
		slashRaw := filepath.ToSlash(rawPath)
		var ok bool
		if rel, ok = strings.CutPrefix(slashRaw, slashRoot+"/"); !ok {
			// Also check if the raw absolute path uses a symlinked prefix of root (e.g. /var -> /private/var on macOS).
			if rawAbsRoot, err := filepath.Abs(root); err == nil {
				slashAbsRoot := filepath.ToSlash(rawAbsRoot)
				rel, ok = strings.CutPrefix(slashRaw, slashAbsRoot+"/")
			}
			if !ok {
				// Try resolving parent symlinks only if the prefix itself matches root's un-evaled path.
				if matchedRel, matched := cutSymlinkedRootPrefix(root, rawPath); matched {
					rel, ok = matchedRel, true
				}
			}
			if !ok {
				return "", "", fmt.Errorf("путь %q выходит за пределы рабочей копии", rawPath)
			}
		}
	} else {
		rel = filepath.ToSlash(rawPath)
		rel = strings.TrimPrefix(rel, "./")
	}

	if rel == "" || rel == "." || !fs.ValidPath(rel) {
		return "", "", fmt.Errorf("путь %q выходит за пределы рабочей копии или некорректен", rawPath)
	}

	current := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return "", "", fmt.Errorf("недопустимый сегмент пути %q в %q", part, rawPath)
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", "", fmt.Errorf("недопустимый символ в пути %q", rawPath)
			}
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", fmt.Errorf("не удалось проверить путь %q: %w", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("путь %q содержит символическую ссылку", rel)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", "", fmt.Errorf("часть пути %q не является каталогом", rel)
		}
	}

	return rel, filepath.Join(root, filepath.FromSlash(rel)), nil
}

// cutSymlinkedRootPrefix handles OS-level root aliases (such as /var -> /private/var)
// without following symlinks inside workRoot itself.
func cutSymlinkedRootPrefix(evalRoot, rawAbs string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(rawAbs), "/")
	prefix := ""
	for i := 1; i < len(parts); i++ {
		prefix += "/" + parts[i]
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			continue
		}
		if resolved == evalRoot {
			rest := strings.Join(parts[i+1:], "/")
			if rest != "" {
				return rest, true
			}
			return "", false
		}
	}
	return "", false
}

func hashFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func sanitizeKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	res := b.String()
	if res == "" || len(res) > 48 || res != raw {
		sum := sha256.Sum256([]byte(raw))
		return hex.EncodeToString(sum[:8])
	}
	return res
}
