package deskkit

import (
	"os"
	"syscall"
)

// OwnedCheckPath requires the current user to own the directory or single-link file.
func OwnedCheckPath(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}
