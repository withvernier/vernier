package eval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gofrs/flock"
)

func (p *slotPool) maybePruneStaleRepoSlotDirs(slotsRoot, currentRepoSlotDir string) {
	maybeGCWebModulesCache(slotsRoot, time.Now())
	if _, loaded := p.prunedSlotRoots.LoadOrStore(slotsRoot, struct{}{}); loaded {
		return
	}
	_ = p.pruneStaleRepoSlotDirs(slotsRoot, currentRepoSlotDir)
}

func (p *slotPool) isRepoDirInUse(repoSlotDir string) bool {
	if p == nil {
		return false
	}
	cleanRepo := filepath.Clean(repoSlotDir)
	p.mu.Lock()
	defer p.mu.Unlock()
	for slotDir := range p.inUse {
		if filepath.Clean(filepath.Dir(slotDir)) == cleanRepo {
			return true
		}
	}
	return false
}

// pruneStaleRepoSlotDirs removes repo directories under slotsRoot whose
// slot alternates point exclusively to non-existent repositories and whose
// slot lock files are not held by any process.
func (p *slotPool) pruneStaleRepoSlotDirs(slotsRoot, skipRepoSlotDir string) int {
	if err := verifyNotSymlinkIfExists(slotsRoot, true); err != nil {
		return 0
	}
	entries, err := os.ReadDir(slotsRoot)
	if err != nil {
		return 0
	}

	skipClean := ""
	if strings.TrimSpace(skipRepoSlotDir) != "" {
		skipClean = filepath.Clean(skipRepoSlotDir)
	}

	pruned := 0
	for _, entry := range entries {
		if entry.Name() == webModulesCacheDirName {
			continue
		}
		repoSlotDir := filepath.Join(slotsRoot, entry.Name())
		if skipClean != "" && filepath.Clean(repoSlotDir) == skipClean {
			continue
		}
		if p.pruneSingleRepoSlotDir(repoSlotDir) {
			pruned++
		}
	}
	return pruned
}

func (p *slotPool) pruneSingleRepoSlotDir(repoSlotDir string) bool {
	info, err := os.Lstat(repoSlotDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if p.isRepoDirInUse(repoSlotDir) {
		return false
	}
	if !isRepoSlotDirStale(repoSlotDir) {
		return false
	}

	locks, ok := lockRepoSlotFiles(repoSlotDir)
	if !ok {
		return false
	}
	defer unlockFlocks(locks)

	// Re-verify after acquiring all locks to close any race window.
	if p.isRepoDirInUse(repoSlotDir) || !isRepoSlotDirStale(repoSlotDir) {
		return false
	}
	return os.RemoveAll(repoSlotDir) == nil
}

// isRepoSlotDirStale reports true iff repoSlotDir contains at least one slot-*
// directory with a readable alternates file, no symlink violations, and every
// referenced alternate objects directory does not exist (os.ErrNotExist).
func isRepoSlotDirStale(repoSlotDir string) bool {
	entries, err := os.ReadDir(repoSlotDir)
	if err != nil {
		return false
	}

	checkedAny := false
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "slot-") || strings.HasSuffix(name, ".lock") {
			continue
		}
		slotDir := filepath.Join(repoSlotDir, name)
		info, lstatErr := os.Lstat(slotDir)
		if lstatErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if !info.IsDir() {
			continue
		}
		if err := verifySlotTreeNoSymlinks(slotDir); err != nil {
			return false
		}

		altPath := filepath.Join(slotDir, ".git", "objects", "info", "alternates")
		found, stale := inspectAlternatesFile(altPath)
		if !found {
			continue
		}
		if !stale {
			return false
		}
		checkedAny = true
	}
	return checkedAny
}

// inspectAlternatesFile reads an alternates file and reports:
//   - found: at least one non-empty, non-comment alternate path was present
//   - stale: every such alternate path is absent (os.ErrNotExist)
func inspectAlternatesFile(altPath string) (found bool, stale bool) {
	raw, err := os.ReadFile(altPath)
	if err != nil {
		return false, false
	}

	for _, line := range strings.Split(string(raw), "\n") {
		altDir := strings.TrimSpace(line)
		if altDir == "" || strings.HasPrefix(altDir, "#") {
			continue
		}
		found = true
		_, statErr := os.Stat(altDir)
		if !errors.Is(statErr, os.ErrNotExist) {
			return true, false
		}
	}
	return found, found
}

func lockRepoSlotFiles(repoSlotDir string) ([]*flock.Flock, bool) {
	entries, err := os.ReadDir(repoSlotDir)
	if err != nil {
		return nil, false
	}

	var locks []*flock.Flock
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "slot-") || !strings.HasSuffix(name, ".lock") {
			continue
		}
		lockPath := filepath.Join(repoSlotDir, name)
		fl, busy, lockErr := tryLockSlotForPrune(lockPath)
		if lockErr != nil || busy {
			unlockFlocks(locks)
			return nil, false
		}
		if fl != nil {
			locks = append(locks, fl)
		}
	}
	return locks, true
}

func tryLockSlotForPrune(lockPath string) (*flock.Flock, bool, error) {
	if err := verifyNotSymlinkIfExists(lockPath, false); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, false, fmt.Errorf("%w: %s", errSlotSymlink, lockPath)
		}
		return nil, false, err
	}
	info, statErr := f.Stat()
	_ = f.Close()
	if statErr != nil || !info.Mode().IsRegular() {
		if statErr != nil {
			return nil, false, statErr
		}
		return nil, false, fmt.Errorf("eval: slot lock %q is not a regular file", lockPath)
	}

	fl := flock.New(lockPath)
	locked, flockErr := fl.TryLock()
	if flockErr != nil {
		return nil, false, flockErr
	}
	if !locked {
		return nil, true, nil
	}
	return fl, false, nil
}

func unlockFlocks(locks []*flock.Flock) {
	for _, fl := range locks {
		if fl != nil {
			_ = fl.Unlock()
		}
	}
}
