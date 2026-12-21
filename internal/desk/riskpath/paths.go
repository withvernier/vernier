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

func cleanPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "." {
		return ""
	}
	return p
}

func hasPathPrefix(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

var (
	lowRiskTestSuffixes = []string{
		"_test.go",
		".test.ts", ".test.tsx", ".test.js", ".test.jsx",
		".spec.ts", ".spec.tsx", ".spec.js", ".spec.jsx",
		"_test.py", "_test.rs", "_spec.rb",
	}
	lowRiskCaseSensitiveTestSuffixes = []string{
		"Test.java", "Tests.java", "Test.kt", "Tests.swift",
	}
	lowRiskTestDirs = []string{"test", "tests", "__tests__"}
)

func isTestPath(clean, lower string) bool {
	if hasPathPrefix(lower, "src/test") || hasPathPrefix(lower, "web/test") {
		return true
	}
	segs := strings.Split(lower, "/")
	for _, seg := range segs[:len(segs)-1] {
		if slices.Contains(lowRiskTestDirs, seg) {
			return true
		}
	}
	if slices.Contains(lowRiskTestDirs, lower) {
		return true
	}
	base := path.Base(clean)
	baseLower := strings.ToLower(base)
	for _, sfx := range lowRiskTestSuffixes {
		if strings.HasSuffix(baseLower, sfx) && len(baseLower) > len(sfx) {
			return true
		}
	}
	for _, sfx := range lowRiskCaseSensitiveTestSuffixes {
		if strings.HasSuffix(base, sfx) && len(base) > len(sfx) {
			return true
		}
	}
	return strings.HasPrefix(baseLower, "test_") && strings.HasSuffix(baseLower, ".py") && len(baseLower) > len("test_.py")
}

// LowRisk identifies documentation, test and change paths before policy thresholds.
// Protected perimeter paths never qualify as low risk.
func LowRisk(p string) bool {
	clean := cleanPath(p)
	if clean == "" || Protected(clean) {
		return false
	}
	lower := strings.ToLower(clean)
	if hasPathPrefix(lower, "docs") || strings.HasSuffix(lower, ".md") {
		return true
	}
	if isTestPath(clean, lower) {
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
	clean := cleanPath(raw)
	if clean == "" {
		return false
	}
	lower := strings.ToLower(clean)
	return slices.Contains(protectedExactPaths, lower) || slices.ContainsFunc(protectedDirPfx, func(pfx string) bool {
		return lower == strings.TrimSuffix(pfx, "/") || strings.HasPrefix(lower, pfx)
	})
}
