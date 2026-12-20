package gitcmd

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unicode"
)

// ValidPath validates a repository-relative path against traversal, control characters, and .git segments.
func ValidPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:*?[]{}") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimSpace(part) == "" || IsGitEntry(part) {
			return false
		}
		for _, r := range part {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return false
			}
		}
	}
	return true
}

// IsGitEntry reports whether a directory entry name refers to a .git metadata entry.
func IsGitEntry(name string) bool {
	return strings.EqualFold(strings.TrimRight(name, " ."), ".git")
}

// HasNestedGit checks whether dir inside rootFS contains a nested .git entry.
func HasNestedGit(rootFS *os.Root, dir string) bool {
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
		if IsGitEntry(name) {
			return true
		}
	}
	return false
}
