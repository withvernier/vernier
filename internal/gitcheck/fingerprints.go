package gitcheck

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ScopeFingerprints computes deterministic SHA-256 content digests for regular
// files within the approved scope paths inside root. Symlinks, hard links,
// nested .git repositories, non-regular files, and unreadable entries are
// skipped and reported in warnings without exposing their contents.
func ScopeFingerprints(root string, scope []string) (map[string]string, []string, error) {
	rootInfo, err := os.Lstat(root)
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || err != nil || !rootInfo.IsDir() {
		return nil, nil, errors.New("не удалось подтвердить корень рабочего дерева")
	}
	entries, err := NormalizeScope(scope)
	if err != nil {
		return nil, nil, err
	}
	files := map[string]string{}
	if len(entries) == 0 {
		return files, nil, nil
	}
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, errors.New("не удалось открыть корень рабочего дерева")
	}
	defer rootFS.Close()

	warnSet := map[string]struct{}{}
	warn := func(format string, args ...any) {
		warnSet[fmt.Sprintf(format, args...)] = struct{}{}
	}

	for _, entry := range entries {
		isDir := strings.HasSuffix(entry, "/")
		clean := strings.TrimSuffix(entry, "/")
		parts := strings.Split(clean, "/")
		ancestors := parts
		if !isDir {
			ancestors = parts[:len(parts)-1]
		}
		exists, ok := checkFingerprintAncestors(rootFS, ancestors, entry, warn)
		if !exists || !ok {
			continue
		}
		if isDir {
			walkFingerprintDir(rootFS, clean, files, warn)
			continue
		}
		fingerprintExactFile(rootFS, clean, files, warn)
	}

	var warnings []string
	if len(warnSet) > 0 {
		warnings = make([]string, 0, len(warnSet))
		for msg := range warnSet {
			warnings = append(warnings, msg)
		}
		slices.Sort(warnings)
	}
	return files, warnings, nil
}

// DiffFingerprints returns a sorted list of paths that were added, modified,
// or deleted between prev and curr.
func DiffFingerprints(prev, curr map[string]string) []string {
	var changed []string
	for name, oldDigest := range prev {
		if newDigest, ok := curr[name]; !ok || newDigest != oldDigest {
			changed = append(changed, name)
		}
	}
	for name := range curr {
		if _, ok := prev[name]; !ok {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
	return changed
}

func isGitEntry(name string) bool {
	return strings.EqualFold(strings.TrimRight(name, " ."), ".git")
}

func isIgnoredFingerprintDir(name string) bool {
	switch name {
	case "node_modules", "dist", ".vitepress":
		return true
	default:
		return false
	}
}

func checkFingerprintAncestors(rootFS *os.Root, dirs []string, orig string, warn func(string, ...any)) (exists bool, ok bool) {
	var current string
	for _, part := range dirs {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		info, err := rootFS.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return false, true
		}
		if err != nil {
			warn("не удалось проверить путь %q", orig)
			return false, false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			warn("путь %q содержит символическую ссылку", current)
			return false, false
		}
		if !info.IsDir() {
			warn("часть пути %q не является каталогом", orig)
			return false, false
		}
		if hasNestedGit(rootFS, current) {
			warn("вложенный репозиторий в пути %q пропущен", current)
			return false, false
		}
	}
	return true, true
}

func hasNestedGit(rootFS *os.Root, dir string) bool {
	if _, err := rootFS.Lstat(dir + "/.git"); !errors.Is(err, os.ErrNotExist) {
		return true
	}
	d, err := rootFS.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return false
	}
	for _, name := range names {
		if isGitEntry(name) {
			return true
		}
	}
	return false
}

func fingerprintExactFile(rootFS *os.Root, rel string, files map[string]string, warn func(string, ...any)) {
	if _, done := files[rel]; done {
		return
	}
	info, err := rootFS.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		warn("не удалось проверить файл %q", rel)
		return
	}
	if info.Mode()&os.ModeSymlink != 0 {
		warn("путь %q содержит символическую ссылку", rel)
		return
	}
	if !info.Mode().IsRegular() {
		warn("путь %q не является обычным файлом", rel)
		return
	}
	if !singleHardLink(info) {
		warn("файл %q пропущен из-за жёсткой ссылки", rel)
		return
	}
	digest, err := hashRegularFile(rootFS, rel, info)
	if err != nil {
		warn("не удалось прочитать файл %q", rel)
		return
	}
	files[rel] = digest
}

func walkFingerprintDir(rootFS *os.Root, dir string, files map[string]string, warn func(string, ...any)) {
	linfo, err := rootFS.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		warn("не удалось проверить каталог %q", dir)
		return
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		warn("путь %q содержит символическую ссылку", dir)
		return
	}
	if !linfo.IsDir() {
		warn("часть пути %q не является каталогом", dir)
		return
	}
	d, err := rootFS.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		warn("не удалось открыть каталог %q", dir)
		return
	}
	fi, statErr := d.Stat()
	var entries []os.DirEntry
	if statErr == nil && os.SameFile(linfo, fi) && fi.IsDir() {
		entries, err = d.ReadDir(-1)
	} else {
		err = errors.New("directory changed during walk")
	}
	d.Close()
	if err != nil {
		warn("не удалось прочитать каталог %q", dir)
		return
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, de := range entries {
		if isGitEntry(de.Name()) {
			warn("вложенный репозиторий в пути %q пропущен", dir)
			return
		}
	}
	for _, de := range entries {
		if isIgnoredFingerprintDir(de.Name()) {
			continue
		}
		child := dir + "/" + de.Name()
		if !validPath(child) {
			warn("недопустимый путь %q пропущен", child)
			continue
		}
		info, err := rootFS.Lstat(child)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			warn("не удалось проверить путь %q", child)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			warn("путь %q содержит символическую ссылку", child)
			continue
		}
		if info.IsDir() {
			walkFingerprintDir(rootFS, child, files, warn)
			continue
		}
		if !info.Mode().IsRegular() {
			warn("путь %q не является обычным файлом", child)
			continue
		}
		if !singleHardLink(info) {
			warn("файл %q пропущен из-за жёсткой ссылки", child)
			continue
		}
		if _, done := files[child]; done {
			continue
		}
		digest, err := hashRegularFile(rootFS, child, info)
		if err != nil {
			warn("не удалось прочитать файл %q", child)
			continue
		}
		files[child] = digest
	}
}

func singleHardLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

func hashRegularFile(rootFS *os.Root, rel string, linfo os.FileInfo) (string, error) {
	f, err := rootFS.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(linfo, fi) || !fi.Mode().IsRegular() || !singleHardLink(fi) {
		return "", errors.New("необычный файл")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
