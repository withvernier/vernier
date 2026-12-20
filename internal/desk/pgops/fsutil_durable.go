package pgops

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/google/renameio/v2"
)

// syncFileDurableHook can be swapped in unit tests to observe durable sync calls.
var syncFileDurableHook = defaultSyncFileDurable

// WriteFileDurable atomically writes data to path with crash-safe durability:
// temp file in parent dir -> Sync (F_FULLFSYNC on darwin) -> Close -> Rename -> Sync(parentDir).
func WriteFileDurable(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	t, err := renameio.NewPendingFile(path, renameio.WithTempDir(dir), renameio.WithStaticPermissions(perm))
	if err != nil {
		return err
	}
	defer func() { _ = t.Cleanup() }()

	if _, err := t.Write(data); err != nil {
		return err
	}
	if err := syncFileDurableHook(t.File); err != nil {
		return err
	}
	if err := t.CloseAtomicallyReplace(); err != nil {
		return err
	}
	return SyncDirDurable(dir)
}

func defaultSyncFileDurable(f *os.File) error {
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
