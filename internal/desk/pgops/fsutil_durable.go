package pgops

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

const darwinFFullFsync = 51 // F_FULLFSYNC on macOS/darwin (<sys/fcntl.h>)

// syncFileDurableHook can be swapped in unit tests to observe durable sync calls.
var syncFileDurableHook = defaultSyncFileDurable

// WriteFileDurable atomically writes data to path with crash-safe durability:
// CreateTemp -> Chmod -> Write -> F_FULLFSYNC (darwin) / Sync -> Close -> Rename -> fsync(parentDir).
func WriteFileDurable(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := syncFileDurableHook(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	if err := SyncDirDurable(dir); err != nil {
		return err
	}
	return nil
}

func defaultSyncFileDurable(f *os.File) error {
	if runtime.GOOS == "darwin" {
		_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), darwinFFullFsync, 0)
		if errno == 0 {
			return nil
		}
		if !errors.Is(errno, syscall.ENOTSUP) && !errors.Is(errno, syscall.EINVAL) && !errors.Is(errno, syscall.ENOTTY) {
			return errno
		}
	}
	return f.Sync()
}

func SyncDirDurable(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := syncFileDurableHook(d)
	closeErr := d.Close()
	if syncErr != nil {
		if errors.Is(syncErr, syscall.EINVAL) || errors.Is(syncErr, syscall.ENOTSUP) || errors.Is(syncErr, syscall.EBADF) {
			return closeErr
		}
		return syncErr
	}
	return closeErr
}

// SyncFileDurable flushes an existing file using the same policy as WriteFileDurable.
func SyncFileDurable(f *os.File) error { return syncFileDurableHook(f) }
