package openspec

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"vernier/internal/langast"
)

const CtxIgnoreFile = ".ctxignore"

type ignoreRule struct {
	pattern  string
	dirOnly  bool
	anchored bool
	hasSlash bool
}

// CtxIgnore matches repository-relative paths against built-in exclusions
// (.git/, vendor/, .worktrees/, node_modules/, build/, target/, .gradle/,
// out/, generated-sources/, .venv/, __pycache__/, dist/, .build/)
// and rules loaded from .ctxignore.
type CtxIgnore struct {
	rules []ignoreRule
}

// LoadCtxIgnore reads .ctxignore from dir if it exists.
// Missing .ctxignore is not an error; default exclusions still apply.
func LoadCtxIgnore(dir string) (*CtxIgnore, error) {
	return LoadCtxIgnoreFS(os.DirFS(dir))
}

// LoadCtxIgnoreFS reads .ctxignore from fsys if it exists.
// Missing .ctxignore is not an error; default exclusions still apply.
func LoadCtxIgnoreFS(fsys fs.FS) (*CtxIgnore, error) {
	if fsys == nil {
		return &CtxIgnore{}, nil
	}
	data, err := fs.ReadFile(fsys, CtxIgnoreFile)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return &CtxIgnore{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseCtxIgnore(string(data)), nil
}

// ParseCtxIgnore parses .ctxignore rules from text.
// Blank lines and lines starting with '#' are ignored.
func ParseCtxIgnore(content string) *CtxIgnore {
	var rules []ignoreRule
	for raw := range strings.SplitSeq(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = filepath.ToSlash(line)
		dirOnly := strings.HasSuffix(line, "/")
		line = strings.TrimSuffix(line, "/")
		anchored := strings.HasPrefix(line, "/")
		line = strings.TrimPrefix(line, "/")
		line = strings.TrimPrefix(line, "./")
		if line == "" {
			continue
		}
		rules = append(rules, ignoreRule{
			pattern:  line,
			dirOnly:  dirOnly,
			anchored: anchored,
			hasSlash: strings.Contains(line, "/"),
		})
	}
	return &CtxIgnore{rules: rules}
}

// Match reports whether relPath (relative to repository root) should be excluded.
func (c *CtxIgnore) Match(relPath string, isDir bool) bool {
	norm := normalizeIgnorePath(relPath)
	if norm == "" || norm == "." {
		return false
	}
	segments := strings.Split(norm, "/")
	for _, seg := range segments {
		if langast.IsExcludedDir(seg) {
			return true
		}
	}
	if c == nil {
		return false
	}
	for _, rule := range c.rules {
		if rule.matches(norm, segments, isDir) {
			return true
		}
	}
	return false
}

func normalizeIgnorePath(p string) string {
	p = filepath.ToSlash(strings.TrimSpace(p))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return path.Clean(p)
}

func (r ignoreRule) matches(rel string, segments []string, isDir bool) bool {
	if r.dirOnly {
		if r.anchored || r.hasSlash {
			if matchGlob(r.pattern, rel) {
				return isDir
			}
			// Match any descendant inside a matched directory prefix.
			for i := 1; i < len(segments); i++ {
				prefix := strings.Join(segments[:i], "/")
				if matchGlob(r.pattern, prefix) {
					return true
				}
			}
			return false
		}
		// Unanchored directory rule (e.g. "gen/"): matches any directory segment or its descendants.
		for i, seg := range segments {
			if matchGlob(r.pattern, seg) {
				if i < len(segments)-1 || isDir {
					return true
				}
			}
		}
		return false
	}

	if r.anchored || r.hasSlash {
		if matchGlob(r.pattern, rel) {
			return true
		}
		// Prefix match for directory patterns written without trailing slash.
		for i := 1; i < len(segments); i++ {
			prefix := strings.Join(segments[:i], "/")
			if matchGlob(r.pattern, prefix) {
				return true
			}
		}
		return false
	}

	// Unanchored pattern without slash (e.g. "*.pb.go" or "generated.go"): match basename or any segment.
	for _, seg := range segments {
		if matchGlob(r.pattern, seg) {
			return true
		}
	}
	return false
}

// matchGlob supports doublestar wildcards, including '**' across path separators.
// A malformed pattern does not match.
func matchGlob(pattern, name string) bool {
	if !doublestar.ValidatePattern(pattern) {
		return false
	}
	ok, err := doublestar.Match(pattern, name)
	return err == nil && ok
}
