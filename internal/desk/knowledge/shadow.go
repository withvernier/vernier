package knowledge

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const (
	shadowKnowledgeMaxFiles     = 4096
	shadowKnowledgeMaxFileBytes = 4 << 20
	shadowKnowledgeMaxBytes     = 16 << 20
	shadowKnowledgeMaxWalkDepth = 32
	shadowKnowledgeUpdatedSHA   = "shadow"
)

var (
	shadowKnowledgeDocRoots       = []string{"openspec/architecture.yaml", "openspec/specs", "docs/adr"}
	shadowKnowledgeChecklistRoots = []string{"openspec/changes"}
	errShadowKnowledgeLimit       = errors.New("превышен допустимый размер или количество локальных файлов OpenSpec")
)

type shadowFileStamp struct {
	path    string
	size    int64
	modNano int64
}

// loadShadowKnowledgeDocuments reads local OpenSpec and ADR documents from repoPath
// when the target Git commit does not contain committed OpenSpec files.
func loadShadowKnowledgeDocuments(repoPath string) (map[string]string, map[string]gitcheck.FileCommitInfo, error) {
	return loadShadowDocuments(repoPath, shadowKnowledgeDocRoots, openspec.IsDocument)
}

// loadShadowChecklistDocuments reads local active change checklists from repoPath
// in shadow mode while enforcing the same root confinement and size limits.
func loadShadowChecklistDocuments(repoPath string) (map[string]string, error) {
	docs, _, err := loadShadowDocuments(repoPath, shadowKnowledgeChecklistRoots, isActiveChecklistDocument)
	return docs, err
}

// shadowKnowledgeFingerprint hashes paths, sizes, and modification times of local
// shadow OpenSpec documents to invalidate the knowledge cache on file edits.
func shadowKnowledgeFingerprint(repoPath string) string {
	if repoPath == "" {
		return ""
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return ""
	}
	defer root.Close()

	var stamps []shadowFileStamp
	addStamp := func(rel string, info fs.FileInfo) error {
		if len(stamps) >= shadowKnowledgeMaxFiles*2 {
			return errShadowKnowledgeLimit
		}
		stamps = append(stamps, shadowFileStamp{
			path:    rel,
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
		})
		return nil
	}
	_ = shadowWalkRoots(root, shadowKnowledgeDocRoots, openspec.IsDocument, addStamp)
	_ = shadowWalkRoots(root, shadowKnowledgeChecklistRoots, isActiveChecklistDocument, addStamp)
	if len(stamps) == 0 {
		return ""
	}
	slices.SortFunc(stamps, func(a, b shadowFileStamp) int {
		return cmp.Compare(a.path, b.path)
	})
	h := sha256.New()
	for _, s := range stamps {
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\n", s.path, s.size, s.modNano)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func loadShadowDocuments(repoPath string, roots []string, include func(string) bool) (map[string]string, map[string]gitcheck.FileCommitInfo, error) {
	if repoPath == "" {
		return nil, nil, nil
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return nil, nil, nil
	}
	defer root.Close()

	docs := make(map[string]string)
	meta := make(map[string]gitcheck.FileCommitInfo)
	totalBytes := 0
	err = shadowWalkRoots(root, roots, include, func(rel string, info fs.FileInfo) error {
		if len(docs) >= shadowKnowledgeMaxFiles {
			return errShadowKnowledgeLimit
		}
		body, fi, rerr := shadowReadRegularFile(root, rel, info, shadowKnowledgeMaxBytes-totalBytes)
		if rerr != nil {
			return rerr
		}
		totalBytes += len(body)
		docs[rel] = body
		meta[rel] = gitcheck.FileCommitInfo{
			ShortSHA:  shadowKnowledgeUpdatedSHA,
			UpdatedAt: fi.ModTime().UTC().Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return docs, meta, nil
}

func shadowWalkRoots(root *os.Root, roots []string, include func(string) bool, visit func(string, fs.FileInfo) error) error {
	for _, target := range roots {
		info, ok := shadowLstatPath(root, target)
		if !ok {
			continue
		}
		if info.IsDir() {
			if err := shadowWalkDir(root, target, info, 0, include, visit); err != nil {
				return err
			}
			continue
		}
		if info.Mode().IsRegular() && include(target) {
			if err := visit(target, info); err != nil {
				return err
			}
		}
	}
	return nil
}

// shadowLstatPath verifies every segment of rel via Lstat so symlinks are never followed.
func shadowLstatPath(root *os.Root, rel string) (fs.FileInfo, bool) {
	if root == nil || rel == "" || !fs.ValidPath(rel) {
		return nil, false
	}
	parts := strings.Split(rel, "/")
	var info fs.FileInfo
	var err error
	prefix := ""
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return nil, false
		}
		if prefix == "" {
			prefix = part
		} else {
			prefix += "/" + part
		}
		info, err = root.Lstat(prefix)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, false
		}
	}
	return info, info != nil
}

func shadowWalkDir(root *os.Root, dir string, dirInfo fs.FileInfo, depth int, include func(string) bool, visit func(string, fs.FileInfo) error) error {
	if depth > shadowKnowledgeMaxWalkDepth {
		return nil
	}
	f, err := root.Open(dir)
	if err != nil {
		return nil
	}
	fi, err := f.Stat()
	if err != nil || !fi.IsDir() || !os.SameFile(dirInfo, fi) {
		_ = f.Close()
		return nil
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return cmp.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		child := dir + "/" + name
		info, lerr := root.Lstat(child)
		if lerr != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if err := shadowWalkDir(root, child, info, depth+1, include, visit); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() || !include(child) {
			continue
		}
		if err := visit(child, info); err != nil {
			return err
		}
	}
	return nil
}

func shadowReadRegularFile(root *os.Root, rel string, lstatInfo fs.FileInfo, remainingBytes int) (string, fs.FileInfo, error) {
	limit := min(shadowKnowledgeMaxFileBytes, remainingBytes)
	if limit < 0 || lstatInfo.Size() < 0 || lstatInfo.Size() > int64(limit) {
		return "", nil, errShadowKnowledgeLimit
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lstatInfo, fi) {
		return "", nil, errors.New("недопустимый тип локального файла OpenSpec")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > limit {
		return "", nil, errShadowKnowledgeLimit
	}
	return string(data), fi, nil
}
