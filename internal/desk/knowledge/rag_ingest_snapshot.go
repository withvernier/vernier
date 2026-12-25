package knowledge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"vernier/internal/rag"
)

func normalizeRAGUploads(files []ragUploadFile) error {
	if len(files) > ragIngestMaxFiles {
		return ragIngestError{http.StatusRequestEntityTooLarge, "Folder exceeds the file count limit."}
	}
	seen := make(map[string]bool, len(files))
	for i := range files {
		file := &files[i]
		if file.Path != "" {
			if file.RelativePath != "" && file.RelativePath != file.Path {
				return ragIngestError{http.StatusBadRequest, "Uploaded path fields disagree."}
			}
			file.RelativePath = file.Path
		}
		name := file.RelativePath
		if _, err := filepath.Localize(name); err != nil || name == "." || len(name) > 1024 ||
			strings.ContainsAny(name, "\\:") || strings.ContainsFunc(name, unicode.IsControl) {
			return ragIngestError{http.StatusBadRequest, "Invalid relative_path in uploaded folder."}
		}
		for _, part := range strings.Split(name, "/") {
			if strings.TrimRight(part, " .") != part {
				return ragIngestError{http.StatusBadRequest, "Invalid relative_path in uploaded folder."}
			}
		}
		if seen[name] || file.ContentBase64 == nil {
			return ragIngestError{http.StatusBadRequest, "Provide unique relative paths and content_base64 for all files."}
		}
		if len(*file.ContentBase64) > base64.StdEncoding.EncodedLen(ragIngestMaxFile) {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Uploaded file exceeds the byte limit."}
		}
		seen[name] = true
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return ragIngestError{http.StatusBadRequest, "Uploaded paths collide."}
			}
		}
	}
	return nil
}

func writeRAGUploads(ctx context.Context, stage string, files []ragUploadFile) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	total := 0
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := base64.StdEncoding.Strict().DecodeString(*file.ContentBase64)
		if err != nil {
			return ragIngestError{http.StatusBadRequest, "Invalid content_base64 in uploaded folder."}
		}
		total += len(data)
		if len(data) > ragIngestMaxFile || total > ragIngestMaxTotal {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Uploaded folder exceeds the byte limit."}
		}
		if err := writeRAGSnapshotFile(root, filepath.FromSlash(file.RelativePath), data); err != nil {
			if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
				return ragIngestError{http.StatusBadRequest, "Uploaded paths collide or are invalid."}
			}
			return err
		}
	}
	return nil
}

func writeRAGSnapshotFile(root *os.Root, name string, data []byte) error {
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func copyRAGFolder(ctx context.Context, source, stage string) error {
	scan, err := rag.ScanDir(ctx, source, rag.ScanOptions{MaxFileSize: rag.DefaultMaxFileSize})
	if err != nil {
		return err
	}
	if len(scan.Files) > ragIngestMaxFiles || scan.SkippedTooLarge != 0 {
		return ragIngestError{http.StatusRequestEntityTooLarge, "Local folder exceeds the file count or size limit."}
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	total := 0
	for _, file := range scan.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := rag.ReadFileSafe(source, file.RelPath, rag.DefaultMaxFileSize)
		if err != nil {
			return err
		}
		total += len(data)
		if total > ragIngestMaxTotal {
			return ragIngestError{http.StatusRequestEntityTooLarge, "Local folder exceeds the byte limit."}
		}
		if err := writeRAGSnapshotFile(root, filepath.FromSlash(file.RelPath), data); err != nil {
			return err
		}
	}
	return nil
}

func publishRAGSnapshot(cache, dest string, seed bool, populate func(string) error, register func() error) error {
	if err := os.Mkdir(cache, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if info, err := os.Lstat(cache); err != nil || !info.IsDir() {
		return fmt.Errorf("invalid RAG cache directory: %s", cache)
	}
	info, err := os.Lstat(dest)
	exists := err == nil
	if exists && !info.IsDir() || !exists && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("invalid RAG cache source: %s", dest)
	}
	tmp, err := os.MkdirTemp(cache, ".ingest-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	next, previous := filepath.Join(tmp, "next"), filepath.Join(tmp, "previous")
	if err := os.Mkdir(next, 0700); err != nil {
		return err
	}
	if seed && exists {
		if err := copyRAGDocsCache(dest, next); err != nil {
			return err
		}
	}
	if err := populate(next); err != nil {
		return err
	}
	if exists {
		if err := os.Rename(dest, previous); err != nil {
			return err
		}
	}
	restore := func(cause error) error {
		if !exists {
			return cause
		}
		if err := os.Rename(previous, dest); err != nil {
			cleanup = false
			return errors.Join(cause, err)
		}
		return cause
	}
	if err := os.Rename(next, dest); err != nil {
		return restore(err)
	}
	if err := register(); err != nil {
		if moveErr := os.Rename(dest, next); moveErr != nil {
			cleanup = false
			return errors.Join(err, moveErr)
		}
		return restore(err)
	}
	return nil
}

func copyRAGDocsCache(source, stage string) error {
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != ragDocsManifest && filepath.Ext(name) != ".md" {
			continue
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("invalid documentation cache file: %s", name)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}
