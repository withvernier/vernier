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

// PerimeterRule defines a single built-in protected perimeter and review floor rule.
// Patterns use lowercase normalized slash-separated globs shared between riskpath and reviewpolicy.
type PerimeterRule struct {
	Name       string
	Patterns   []string
	HighRisk   bool
	Level      string
	Reason     string
	InBoundary bool
}

var protectedPerimeterRules = []PerimeterRule{
	{
		Name:       "floor:sql-migrations",
		Patterns:   []string{"**/*.sql", "**/migrations/**", "**/migrations.go"},
		HighRisk:   true,
		Level:      "A3",
		Reason:     "Затронуты SQL-схема или миграции БД",
		InBoundary: true,
	},
	{
		Name: "floor:security-hooks",
		Patterns: []string{
			"**/security/**",
			"internal/security/**",
			"internal/hook/**",
			".git/hooks/**",
			"skills/**",
			".agents/**",
			".codex/**",
		},
		HighRisk:   true,
		Level:      "A3",
		Reason:     "Затронуты контур безопасности, хуки или правила агентов",
		InBoundary: true,
	},
	{
		Name:       "floor:gitcheck",
		Patterns:   []string{"internal/gitcheck/**"},
		HighRisk:   true,
		Level:      "A3",
		Reason:     "Затронуты проверки Git-инвариантов",
		InBoundary: true,
	},
	{
		Name:       "floor:architecture",
		Patterns:   []string{"openspec/architecture.yaml"},
		HighRisk:   true,
		Level:      "A3",
		Reason:     "Затронута архитектурная карта C4",
		InBoundary: true,
	},
	{
		Name:       "floor:policy-config",
		Patterns:   []string{".vernier/policy.yaml", "**/.vernier/policy.yaml"},
		HighRisk:   true,
		Level:      "A3",
		Reason:     "Затронута политика риска .vernier/policy.yaml",
		InBoundary: true,
	},
	{
		Name:       "floor:openspec",
		Patterns:   []string{"openspec/**"},
		HighRisk:   false,
		Level:      "A2",
		Reason:     "Затронуты контракты OpenSpec",
		InBoundary: false,
	},
	{
		Name:       "floor:adr",
		Patterns:   []string{"docs/adr/**"},
		HighRisk:   false,
		Level:      "A2",
		Reason:     "Затронуты архитектурные решения ADR",
		InBoundary: true,
	},
}

// ProtectedPerimeterRules returns a defensive copy of the unified built-in perimeter rules.
func ProtectedPerimeterRules() []PerimeterRule {
	out := make([]PerimeterRule, len(protectedPerimeterRules))
	for i, rule := range protectedPerimeterRules {
		rule.Patterns = slices.Clone(rule.Patterns)
		out[i] = rule
	}
	return out
}

func matchPerimeterPattern(pattern, lower string) bool {
	if !strings.Contains(pattern, "*") {
		return lower == pattern
	}
	if strings.HasPrefix(pattern, "**/*") {
		suffix := strings.TrimPrefix(pattern, "**/*")
		return suffix != "" && !strings.Contains(suffix, "*") && strings.HasSuffix(lower, suffix)
	}
	if strings.HasPrefix(pattern, "**/") {
		rest := strings.TrimPrefix(pattern, "**/")
		if strings.HasSuffix(rest, "/**") {
			seg := strings.TrimSuffix(rest, "/**")
			return lower == seg || strings.HasPrefix(lower, seg+"/") || strings.HasSuffix(lower, "/"+seg) || strings.Contains(lower, "/"+seg+"/")
		}
		return lower == rest || strings.HasSuffix(lower, "/"+rest)
	}
	if strings.HasSuffix(pattern, "/**") {
		return hasPathPrefix(lower, strings.TrimSuffix(pattern, "/**"))
	}
	return false
}

// Protected recognizes paths outside the autonomous review perimeter.
func Protected(raw string) bool {
	clean := cleanPath(raw)
	if clean == "" {
		return false
	}
	lower := strings.ToLower(clean)
	for _, rule := range protectedPerimeterRules {
		if !rule.InBoundary {
			continue
		}
		if slices.ContainsFunc(rule.Patterns, func(pat string) bool {
			return matchPerimeterPattern(pat, lower)
		}) {
			return true
		}
	}
	return false
}
