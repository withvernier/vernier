package codecheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// NoOpenSpecReason is the machine-readable skip reason when a repository has no openspec/ directory.
const NoOpenSpecReason = "no_openspec"

// HasOpenSpecDir safely checks whether dir contains a real openspec/ directory
// without following symlinks or escaping dir.
// It returns (false, nil) only when openspec does not exist in dir.
// If dir cannot be opened or openspec is a symlink or non-directory, it returns an error (fail-closed).
func HasOpenSpecDir(dir string) (bool, error) {
	target := strings.TrimSpace(dir)
	if target == "" {
		target = "."
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return false, err
	}
	defer root.Close()

	info, err := root.Lstat("openspec")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("openspec: символическая ссылка не допускается")
	}
	if !info.IsDir() {
		return false, fmt.Errorf("openspec: ожидается каталог")
	}
	return true, nil
}

func skipArchCheckIfNoOpenSpec(dir, mode string) (object, bool, error) {
	present, err := HasOpenSpecDir(dir)
	if err != nil {
		payload, wrapped := specValidateFail("", "ok", err)
		return payload, false, wrapped
	}
	if present {
		return nil, false, nil
	}
	out := object{
		"ok":      true,
		"skipped": true,
		"status":  "skipped",
		"reason":  NoOpenSpecReason,
	}
	if mode != "" {
		out["mode"] = mode
	}
	return out, true, nil
}
