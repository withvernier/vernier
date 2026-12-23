package langast

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type parsedRepoFile struct {
	rel     string
	src     []byte
	outline FileOutline
	idents  map[string]struct{}
}

// Coverage accounts for indexing independently of the size of the rendered response.
type Coverage struct {
	State             string         `json:"state,omitempty"`
	Reasons           []string       `json:"reasons,omitempty"`
	PartialParses     int            `json:"partial_parses"`
	IndexedFiles      int            `json:"indexed_files"`
	SkippedFiles      map[string]int `json:"skipped_files"`
	ExcludedGenerated int            `json:"excluded_generated"`
	ExcludedDirs      int            `json:"excluded_dirs"`
	WalkIncomplete    bool           `json:"walk_incomplete"`
	WalkErrors        int            `json:"walk_errors"`
	OutputTruncated   bool           `json:"output_truncated"`
}

// A confirmed hit survives gaps elsewhere. Rendering limits do not affect observation.
func (c *Coverage) classify(found bool) {
	if c.WalkErrors > 0 {
		c.Reasons = append(c.Reasons, "walk_error")
	}
	if c.PartialParses > 0 && c.SkippedFiles["parse_error"] == 0 {
		c.Reasons = append(c.Reasons, "parse_error")
	}
	for reason, count := range c.SkippedFiles {
		if count > 0 && reason != "tests" {
			c.Reasons = append(c.Reasons, reason)
		}
	}
	switch {
	case found:
		c.State = "observed"
	case len(c.Reasons) > 0 || c.IndexedFiles == 0 && c.ExcludedGenerated > 0:
		c.State = "unknown"
	default:
		c.State = "not_observed"
	}
	if c.ExcludedGenerated > 0 {
		c.Reasons = append(c.Reasons, "excluded_generated")
	}
	slices.Sort(c.Reasons)
}

const maxSourceBytes = 2 * 1024 * 1024

func scanRepoFiles(absRoot, subDir string, includeTests bool, maxFiles int) ([]parsedRepoFile, Coverage, error) {
	var start string
	if scoped := filepath.FromSlash(strings.TrimSpace(subDir)); filepath.IsAbs(scoped) {
		start = filepath.Clean(scoped)
	} else {
		start = filepath.Join(absRoot, scoped)
	}
	if _, err := os.Lstat(start); err != nil {
		return nil, Coverage{}, err
	}
	coverage := Coverage{SkippedFiles: make(map[string]int)}
	var files []parsedRepoFile
	err := filepath.WalkDir(start, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			coverage.WalkIncomplete = true
			coverage.WalkErrors++
			return nil
		}
		rel, err := filepath.Rel(absRoot, full)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if rel != "." && isInventoryExcludedDir(rel) {
				coverage.ExcludedDirs++
				return filepath.SkipDir
			}
			return nil
		}
		if parent := path.Dir(rel); parent != "." && isInventoryExcludedDir(parent) {
			coverage.ExcludedDirs++
			return nil
		}
		if isTSDeclaration(rel) || (IsSourcePath(rel) && isGeneratedPath(rel)) {
			coverage.ExcludedGenerated++
			return nil
		}
		if !IsSourcePath(rel) {
			return nil
		}
		if !includeTests && IsTestPath(rel) {
			coverage.SkippedFiles["tests"]++
			return nil
		}
		if maxFiles > 0 && len(files) >= maxFiles {
			coverage.WalkIncomplete = true
			coverage.Reasons = append(coverage.Reasons, "scan_limit_reached")
			return filepath.SkipAll
		}
		file, skip := indexRepoFile(full, rel, entry)
		switch skip {
		case "generated":
			coverage.ExcludedGenerated++
		case "":
			files = append(files, file)
			if file.outline.parseIncomplete {
				coverage.PartialParses++
			}
		default:
			coverage.SkippedFiles[skip]++
		}
		return nil
	})
	slices.SortFunc(files, func(a, b parsedRepoFile) int { return strings.Compare(a.rel, b.rel) })
	coverage.IndexedFiles = len(files)
	return files, coverage, err
}

func indexRepoFile(full, rel string, entry fs.DirEntry) (parsedRepoFile, string) {
	if !entry.Type().IsRegular() {
		return parsedRepoFile{}, "non_regular"
	}
	info, err := entry.Info()
	if err != nil {
		return parsedRepoFile{}, "read_error"
	}
	if info.Size() > maxSourceBytes {
		return parsedRepoFile{}, "too_large"
	}
	src, err := os.ReadFile(full)
	if err != nil {
		return parsedRepoFile{}, "read_error"
	}
	if len(src) > maxSourceBytes {
		return parsedRepoFile{}, "too_large"
	}
	if hasGeneratedHeader(src) {
		return parsedRepoFile{}, "generated"
	}
	outline, err := OutlineFile(rel, src)
	if err != nil {
		return parsedRepoFile{}, "parse_error"
	}
	file := parsedRepoFile{rel: rel, src: src, outline: outline, idents: make(map[string]struct{})}
	tokens, _ := scanIdentifiersCached(outline.Language, src)
	for _, tok := range tokens {
		file.idents[tok.name] = struct{}{}
	}
	return file, ""
}

func isInventoryExcludedDir(rel string) bool {
	for dir := range strings.SplitSeq(rel, "/") {
		if dir == ".." || (dir == ".vitepress" && (rel == "docs-site/.vitepress" || strings.HasPrefix(rel, "docs-site/.vitepress/"))) {
			continue
		}
		if IsExcludedDir(dir) || strings.HasPrefix(dir, ".") || dir == "cache" && strings.HasPrefix(rel, "docs-site/.vitepress/") {
			return true
		}
	}
	return false
}

func isTSDeclaration(rel string) bool {
	return hasAnySuffix(strings.ToLower(rel), ".d.ts", ".d.mts", ".d.cts")
}

// IsGeneratedPath reports whether rel matches a known generated-code path or filename suffix.
func IsGeneratedPath(rel string) bool {
	return isGeneratedPath(rel)
}

func isGeneratedPath(rel string) bool {
	return strings.HasPrefix(rel, "web/src/api/generated/") || strings.HasPrefix(rel, "internal/desk/dbgen/") ||
		strings.HasPrefix(rel, "docs-site/content/") ||
		hasAnySuffix(strings.ToLower(rel), ".gen.go", "_generated.go", ".pb.go", ".gen.ts", ".generated.ts", ".generated.tsx", ".min.js")
}

// HasGeneratedHeader reports whether the leading comments of src contain a generated-file marker.
func HasGeneratedHeader(src []byte) bool {
	return hasGeneratedHeader(src)
}

func hasGeneratedHeader(src []byte) bool {
	src = bytes.TrimPrefix(src, []byte("\uFEFF"))
	for {
		src = bytes.TrimLeft(src, " \t\r\n\f\v")
		var comment []byte
		switch {
		case bytes.HasPrefix(src, []byte("//")), bytes.HasPrefix(src, []byte("#")):
			comment, src, _ = bytes.Cut(src, []byte("\n"))
		case bytes.HasPrefix(src, []byte("/*")):
			comment, src, _ = bytes.Cut(src[2:], []byte("*/"))
		default:
			return false
		}
		text := strings.ToLower(string(comment))
		if strings.Contains(text, "@generated") ||
			strings.Contains(text, "do not edit") && strings.Contains(text, "generated") {
			return true
		}
	}
}
