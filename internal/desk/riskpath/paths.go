// Package riskpath classifies repository paths for review policies.
package riskpath

import (
	"path"
	"slices"
	"strings"
)

// Normalize returns sorted, distinct repository paths without case folding.
func Normalize(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		p = strings.ReplaceAll(p, "\\", "/")
		p = path.Clean(p)
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimPrefix(p, "/")
		if p == "" || p == "." {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func hasPathPrefix(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// LowRisk identifies documentation, test and change paths before policy thresholds.
func LowRisk(p string) bool {
	lower := strings.ToLower(p)
	if hasPathPrefix(lower, "docs") || strings.HasSuffix(lower, ".md") {
		return true
	}
	if strings.HasSuffix(lower, "_test.go") || hasPathPrefix(lower, "web/test") {
		return true
	}
	if hasPathPrefix(lower, "openspec/changes") {
		return true
	}
	return false
}

var (
	protectedDirPfx     = []string{"internal/hook/", "internal/security/", "skills/", "docs/adr/", ".agents/", ".codex/", ".git/hooks/"}
	protectedExactPaths = []string{"openspec/architecture.yaml"}
)

// Protected recognizes paths outside the autonomous review perimeter.
func Protected(raw string) bool {
	if raw = strings.TrimSpace(raw); raw == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(path.Clean(strings.ReplaceAll(raw, "\\", "/")), "./"), "/"))
	return slices.Contains(protectedExactPaths, lower) || slices.ContainsFunc(protectedDirPfx, func(pfx string) bool {
		return lower == strings.TrimSuffix(pfx, "/") || strings.HasPrefix(lower, pfx)
	})
}
