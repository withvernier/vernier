//go:build !windows

package runtimeconfig

import (
	"os"
	"syscall"
)

func privateOwner(dir, file os.FileInfo) bool {
	d, ok := dir.Sys().(*syscall.Stat_t)
	f, valid := file.Sys().(*syscall.Stat_t)
	return ok && valid && int(d.Uid) == os.Geteuid() && int(f.Uid) == os.Geteuid() &&
		f.Nlink == 1 && dir.Mode().Perm()&0022 == 0 && file.Mode().Perm() == 0600
}
