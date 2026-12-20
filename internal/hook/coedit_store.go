package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/google/renameio/v2"
)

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

	fl := flock.New(t.StateFile+".lock", flock.SetPermissions(0o600))
	if err := fl.Lock(); err != nil {
		return fmt.Errorf("не удалось захватить блокировку co-edit: %w", err)
	}
	defer func() { _ = fl.Unlock() }()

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
	return renameio.WriteFile(path, append(raw, '\n'), 0o600)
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
