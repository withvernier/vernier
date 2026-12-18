package eval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type regressionOverlay struct {
	applied  bool
	expected map[string]string // slash-relative path -> sha256 hex
	removed  map[string]bool   // slash-relative path removed from base
}

type testFileDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func prepareRegressionTests(headWT, baseWT, relPkg, goPkg, testName string) ([]string, string, regressionOverlay, error) {
	headPkgDir := filepath.Join(headWT, filepath.FromSlash(relPkg))
	headFiles, err := collectPackageTestFiles(headWT, headPkgDir)
	if err != nil {
		return nil, "", regressionOverlay{}, err
	}

	paths := make([]string, 0, len(headFiles))
	digests := make([]testFileDigest, 0, len(headFiles))
	for _, rel := range sortedMapKeys(headFiles) {
		sum := sha256.Sum256(headFiles[rel])
		paths = append(paths, rel)
		digests = append(digests, testFileDigest{
			Path:   rel,
			SHA256: fmt.Sprintf("%x", sum),
		})
	}
	testSHA := computeTestFingerprint(goPkg, testName, digests)

	overlay, err := syncTestFilesToBase(baseWT, relPkg, headFiles)
	if err != nil {
		return nil, "", regressionOverlay{}, err
	}
	return paths, testSHA, overlay, nil
}

func collectPackageTestFiles(worktreeRoot, pkgDir string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	info, err := os.Lstat(pkgDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return files, nil
		}
		return nil, fmt.Errorf("eval: inspect package dir: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("eval: package path %q is not a regular directory", pkgDir)
	}

	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, fmt.Errorf("eval: read package dir: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(pkgDir, name)
		if entry.Type()&os.ModeSymlink != 0 {
			if strings.HasSuffix(name, "_test.go") || name == "testdata" {
				return nil, fmt.Errorf("eval: symlink %q is not allowed in regression test files", name)
			}
			continue
		}
		if !entry.IsDir() && strings.HasSuffix(name, "_test.go") {
			data, readErr := os.ReadFile(fullPath)
			if readErr != nil {
				return nil, fmt.Errorf("eval: read test file %q: %w", name, readErr)
			}
			rel, relErr := filepath.Rel(worktreeRoot, fullPath)
			if relErr != nil {
				return nil, relErr
			}
			files[filepath.ToSlash(rel)] = data
		}
	}

	if err := collectTestdataFiles(worktreeRoot, filepath.Join(pkgDir, "testdata"), files); err != nil {
		return nil, err
	}
	return files, nil
}

func collectTestdataFiles(worktreeRoot, testdataDir string, files map[string][]byte) error {
	tdInfo, statErr := os.Lstat(testdataDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("eval: inspect testdata dir: %w", statErr)
	}
	if tdInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("eval: symlink testdata directory is not allowed")
	}
	if !tdInfo.IsDir() {
		return nil
	}
	walkErr := filepath.WalkDir(testdataDir, func(p string, d fs.DirEntry, walkInErr error) error {
		if walkInErr != nil {
			return walkInErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("eval: symlink %q is not allowed inside testdata", p)
		}
		if d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(worktreeRoot, p)
		if relErr != nil {
			return relErr
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if walkErr != nil {
		return fmt.Errorf("eval: collect testdata files: %w", walkErr)
	}
	return nil
}

func syncTestFilesToBase(baseWT, relPkg string, headFiles map[string][]byte) (regressionOverlay, error) {
	overlay := regressionOverlay{
		expected: make(map[string]string),
		removed:  make(map[string]bool),
	}

	basePkgDir := filepath.Join(baseWT, filepath.FromSlash(relPkg))
	baseFiles, err := collectPackageTestFiles(baseWT, basePkgDir)
	if err != nil {
		return regressionOverlay{}, err
	}

	for _, rel := range sortedMapKeys(headFiles) {
		headBytes := headFiles[rel]
		if existing, ok := baseFiles[rel]; ok && bytes.Equal(existing, headBytes) {
			continue
		}
		dst := filepath.Join(baseWT, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return regressionOverlay{}, fmt.Errorf("eval: prepare base overlay dir: %w", err)
		}
		if err := os.WriteFile(dst, headBytes, 0o600); err != nil {
			return regressionOverlay{}, fmt.Errorf("eval: write base overlay file %q: %w", rel, err)
		}
		sum := sha256.Sum256(headBytes)
		overlay.expected[rel] = fmt.Sprintf("%x", sum)
		overlay.applied = true
	}

	for _, rel := range sortedMapKeys(baseFiles) {
		if _, existsInHead := headFiles[rel]; existsInHead {
			continue
		}
		dst := filepath.Join(baseWT, filepath.FromSlash(rel))
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return regressionOverlay{}, fmt.Errorf("eval: remove obsolete base test file %q: %w", rel, err)
		}
		overlay.removed[rel] = true
		overlay.applied = true
	}

	return overlay, nil
}

func computeTestFingerprint(goPkg, testName string, files []testFileDigest) string {
	payload := struct {
		Package string           `json:"package"`
		Test    string           `json:"test"`
		Files   []testFileDigest `json:"files"`
	}{
		Package: goPkg,
		Test:    testName,
		Files:   files,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum)
}

func verifyOverlayReadOnlyInvariant(worktreeDir, expectedTreeSHA string, overlay regressionOverlay) (bool, []string) {
	verifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var dirtyFiles []string
	dirty := false

	statusRaw, statusErr := gitRaw(verifyCtx, worktreeDir, "status", "--porcelain", "--untracked-files=all")
	if statusErr != nil {
		dirty = true
		dirtyFiles = append(dirtyFiles, "git-status-error: "+statusErr.Error())
	} else {
		for _, entry := range parsePorcelainFiles(statusRaw) {
			norm := filepath.ToSlash(entry)
			if _, ok := overlay.expected[norm]; ok || overlay.removed[norm] {
				continue
			}
			dirty = true
			dirtyFiles = append(dirtyFiles, norm)
		}
	}

	for _, rel := range sortedMapKeys(overlay.expected) {
		if !overlayFileMatches(worktreeDir, rel, overlay.expected[rel]) {
			dirty = true
			dirtyFiles = append(dirtyFiles, rel)
		}
	}

	for _, rel := range sortedMapKeys(overlay.removed) {
		if _, err := os.Lstat(filepath.Join(worktreeDir, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
			dirty = true
			dirtyFiles = append(dirtyFiles, rel)
		}
	}

	afterTreeSHA, treeErr := gitOutput(verifyCtx, worktreeDir, "rev-parse", "--verify", "HEAD^{tree}")
	if treeErr != nil {
		dirty = true
		dirtyFiles = append(dirtyFiles, "head-tree-error: "+treeErr.Error())
	} else if afterTreeSHA != expectedTreeSHA {
		dirty = true
		dirtyFiles = append(dirtyFiles, fmt.Sprintf("HEAD^{tree} modified: %s -> %s", expectedTreeSHA, afterTreeSHA))
	}

	if len(dirtyFiles) > 0 {
		slices.Sort(dirtyFiles)
		dirtyFiles = slices.Compact(dirtyFiles)
	}
	return dirty, dirtyFiles
}

func overlayFileMatches(worktreeDir, rel, expectedHash string) bool {
	full := filepath.Join(worktreeDir, filepath.FromSlash(rel))
	info, lstatErr := os.Lstat(full)
	if lstatErr != nil || !info.Mode().IsRegular() {
		return false
	}
	data, readErr := os.ReadFile(full)
	if readErr != nil {
		return false
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum) == expectedHash
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
