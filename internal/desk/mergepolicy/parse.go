// Package mergepolicy parses project merge checks and derived artifact rules.
package mergepolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"vernier/internal/gitcheck"
)

type Check struct {
	Command        string   `json:"command" yaml:"command"`
	AcceptVerified bool     `json:"accept_verified_scenarios" yaml:"accept_verified_scenarios,omitempty"`
	Paths          []string `json:"paths,omitempty" yaml:"paths,omitempty"`
	Holdout        bool     `json:"holdout,omitempty" yaml:"holdout,omitempty"`
	Canary         bool     `json:"canary,omitempty" yaml:"canary,omitempty"`
	ProtectedPaths []string `json:"protected_paths,omitempty" yaml:"protected_paths,omitempty"`
}

// MatchesPaths reports whether the check applies to changedFiles.
// Holdout and canary checks always apply regardless of Paths.
// Rules without Paths always apply; empty or unknown changedFiles fail closed.
func (c Check) MatchesPaths(changedFiles []string) bool {
	if c.Holdout || c.Canary || len(c.Paths) == 0 {
		return true
	}
	files := normalizeChangedFiles(changedFiles)
	if len(files) == 0 {
		return true
	}
	return MatchAnyPath(c.Paths, files)
}

// DerivedArtifactRule declares an operator-owned build step run at L4
// whenever merged changes intersect Triggers. Only files inside Outputs may change.
type DerivedArtifactRule struct {
	VerifyOnly VerifyOnly `json:"verify_only,omitempty"`
	TimeoutSec Seconds    `json:"timeout_sec,omitempty"`
	Triggers   []string   `json:"triggers"`
	Outputs    []string   `json:"outputs"`
	Command    string     `json:"command"`
}

// VerifyOnly rejects explicit null instead of silently enabling materialization.
type VerifyOnly bool

func (v *VerifyOnly) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true", "false":
		*v = string(raw) == "true"
		return nil
	default:
		return errInvalid
	}
}

// Seconds distinguishes an omitted timeout from an invalid explicit zero.
type Seconds int

func (s *Seconds) UnmarshalJSON(raw []byte) error {
	var v int
	if json.Unmarshal(raw, &v) != nil || v < 1 || v > 3600 {
		return errInvalid
	}
	*s = Seconds(v)
	return nil
}

func (s Seconds) Duration() time.Duration { return time.Duration(s) * time.Second }

type Policy struct {
	ChecksTimeout    Seconds
	Checks           map[string]Check
	DerivedArtifacts []DerivedArtifactRule
}

var errInvalid = errors.New("invalid merge policy")

// Parse validates a complete policy and normalizes its commands and paths.
func Parse(raw []byte) (Policy, error) {
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return Policy{}, errInvalid
	}
	policy := Policy{Checks: make(map[string]Check, len(entries))}
	for name, value := range entries {
		if name == "$limits" && value[0] == '{' {
			var limits struct {
				Checks Seconds `json:"checks_sec"`
			}
			if decodeStrict(value, &limits) != nil || limits.Checks == 0 {
				return Policy{}, errInvalid
			}
			policy.ChecksTimeout = limits.Checks
			continue
		}
		if name == "derived_artifacts" {
			rules, err := parseDerivedArtifactRules(value)
			if err != nil {
				return Policy{}, err
			}
			policy.DerivedArtifacts = rules
			continue
		}
		check, err := parseCheck(name, value)
		if err != nil {
			return Policy{}, err
		}
		policy.Checks[name] = check
	}
	if len(policy.Checks) == 0 && len(policy.DerivedArtifacts) == 0 {
		return Policy{}, errInvalid
	}
	return policy, nil
}

func parseCheck(name string, value json.RawMessage) (Check, error) {
	if strings.TrimSpace(name) == "" || len(value) == 0 {
		return Check{}, errInvalid
	}
	var check Check
	if value[0] == '{' {
		var err error
		check, err = parseObjectCheck(name, value)
		if err != nil {
			return Check{}, err
		}
	} else if json.Unmarshal(value, &check.Command) != nil {
		return Check{}, errInvalid
	}
	check.Command = strings.TrimSpace(check.Command)
	if !validCommand(check.Command) {
		return Check{}, errInvalid
	}
	return check, nil
}

func parseObjectCheck(name string, value json.RawMessage) (Check, error) {
	var check Check
	var rawPaths, rawProtected json.RawMessage
	if name == "*" {
		var raw struct {
			Command        string          `json:"command"`
			AcceptVerified bool            `json:"accept_verified_scenarios"`
			Paths          json.RawMessage `json:"paths"`
			Holdout        bool            `json:"holdout"`
			Canary         bool            `json:"canary"`
			ProtectedPaths json.RawMessage `json:"protected_paths"`
		}
		if decodeStrict(value, &raw) != nil {
			return Check{}, errInvalid
		}
		check.Command = raw.Command
		check.AcceptVerified = raw.AcceptVerified
		check.Holdout = raw.Holdout
		check.Canary = raw.Canary
		rawPaths = raw.Paths
		rawProtected = raw.ProtectedPaths
	} else {
		var raw struct {
			Command        string          `json:"command"`
			Paths          json.RawMessage `json:"paths"`
			Holdout        bool            `json:"holdout"`
			Canary         bool            `json:"canary"`
			ProtectedPaths json.RawMessage `json:"protected_paths"`
		}
		if decodeStrict(value, &raw) != nil {
			return Check{}, errInvalid
		}
		if len(raw.Paths) == 0 && !raw.Holdout && !raw.Canary && len(raw.ProtectedPaths) == 0 {
			return Check{}, errInvalid
		}
		check.Command = raw.Command
		check.Holdout = raw.Holdout
		check.Canary = raw.Canary
		rawPaths = raw.Paths
		rawProtected = raw.ProtectedPaths
	}
	if len(rawPaths) > 0 {
		paths, err := parseCheckPaths(rawPaths)
		if err != nil {
			return Check{}, err
		}
		check.Paths = paths
	}
	if len(rawProtected) > 0 {
		protected, err := parseCheckPaths(rawProtected)
		if err != nil {
			return Check{}, err
		}
		check.ProtectedPaths = protected
	}
	return check, nil
}

func parseCheckPaths(raw json.RawMessage) ([]string, error) {
	var patterns []string
	if decodeStrict(raw, &patterns) != nil || patterns == nil {
		return nil, fmt.Errorf("%w: paths must be a non-empty array of patterns", errInvalid)
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("%w: paths must not be empty", errInvalid)
	}
	return NormalizePathPatterns(patterns)
}

// NormalizePathPatterns validates, cleans, deduplicates and sorts path patterns
// used by paths-scoped merge checks.
func NormalizePathPatterns(patterns []string) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(patterns))
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		norm, err := normalizePathPattern(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	slices.Sort(out)
	return out, nil
}

func normalizePathPattern(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty path pattern", errInvalid)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: invalid control character in path pattern", errInvalid)
		}
	}
	p := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: absolute path pattern is not allowed", errInvalid)
	}
	isDir := strings.HasSuffix(p, "/")
	body := strings.TrimSuffix(p, "/")
	for seg := range strings.SplitSeq(body, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: path traversal is not allowed", errInvalid)
		}
	}
	cleaned := path.Clean(body)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: invalid path pattern", errInvalid)
	}
	for seg := range strings.SplitSeq(cleaned, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return "", fmt.Errorf("%w: malformed glob pattern", errInvalid)
		}
	}
	if isDir {
		return cleaned + "/", nil
	}
	return cleaned, nil
}

func normalizeChangedFile(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	p := strings.ReplaceAll(trimmed, "\\", "/")
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return p
}

func normalizeChangedFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if norm := normalizeChangedFile(f); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

// MatchAnyPath reports whether at least one file matches at least one pattern.
func MatchAnyPath(patterns, files []string) bool {
	if len(patterns) == 0 || len(files) == 0 {
		return false
	}
	normPatterns := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		norm, err := normalizePathPattern(raw)
		if err != nil {
			continue
		}
		normPatterns = append(normPatterns, norm)
	}
	if len(normPatterns) == 0 {
		return false
	}
	for _, rawFile := range files {
		file := normalizeChangedFile(rawFile)
		if file == "" {
			continue
		}
		for _, pat := range normPatterns {
			if matchNormalizedPattern(pat, file) {
				return true
			}
		}
	}
	return false
}

func normalizePlanPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	p := strings.ReplaceAll(trimmed, "\\", "/")
	isDir := strings.HasSuffix(p, "/")
	p = path.Clean(strings.TrimSuffix(p, "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return "", false
	}
	if isDir {
		return p + "/", true
	}
	return p, false
}

func foldProtectedPath(p string) string {
	return norm.NFC.String(cases.Fold().String(p))
}

// MatchProtectedPath reports whether a changed file or plan scope path overlaps a protected
// holdout/canary pattern using gitcheck-consistent Unicode NFC and case-folding semantics.
// Non-glob patterns match both exact files and directory prefixes with or without trailing '/'.
func MatchProtectedPath(pattern, target string) bool {
	normPat, err := normalizePathPattern(pattern)
	if err != nil {
		return false
	}
	normTarget, targetIsDir := normalizePlanPath(target)
	if normTarget == "" {
		return false
	}
	foldedPat := foldProtectedPath(normPat)
	foldedTarget := foldProtectedPath(strings.TrimSuffix(normTarget, "/"))
	patHasGlob := strings.ContainsAny(foldedPat, "*?[")
	patTrim := strings.TrimSuffix(foldedPat, "/")
	if !patHasGlob {
		if foldedTarget == patTrim || strings.HasPrefix(foldedTarget, patTrim+"/") {
			return true
		}
		return targetIsDir && strings.HasPrefix(patTrim, foldedTarget+"/")
	}
	if matchNormalizedPattern(foldedPat, foldedTarget) {
		return true
	}
	return targetIsDir && matchGlobUnderDir(foldedPat, foldedTarget)
}

func matchGlobUnderDir(foldedPat, foldedDir string) bool {
	patIsDir := strings.HasSuffix(foldedPat, "/")
	patTrim := strings.TrimSuffix(foldedPat, "/")
	patSegs := strings.Split(patTrim, "/")
	dirSegs := strings.Split(foldedDir, "/")
	for k := 1; k <= len(patSegs); k++ {
		if !matchGlobSegments(patSegs[:k], dirSegs) {
			continue
		}
		if k < len(patSegs) || patIsDir || patSegs[k-1] == "**" {
			return true
		}
	}
	return false
}

// MatchPath reports whether a single changed file matches a single pattern.
func MatchPath(pattern, file string) bool {
	normPat, err := normalizePathPattern(pattern)
	if err != nil {
		return false
	}
	normFile := normalizeChangedFile(file)
	if normFile == "" {
		return false
	}
	return matchNormalizedPattern(normPat, normFile)
}

func matchNormalizedPattern(pattern, file string) bool {
	hasGlob := strings.ContainsAny(pattern, "*?[")
	if strings.HasSuffix(pattern, "/") {
		if !hasGlob {
			prefix := strings.TrimSuffix(pattern, "/")
			return file == prefix || strings.HasPrefix(file, prefix+"/")
		}
		pattern += "**"
	}
	if !hasGlob {
		return file == pattern
	}
	return matchGlobSegments(strings.Split(pattern, "/"), strings.Split(file, "/"))
}

func matchGlobSegments(patSegs, fileSegs []string) bool {
	n := len(fileSegs)
	prev := make([]bool, n+1)
	curr := make([]bool, n+1)
	prev[0] = true
	for _, seg := range patSegs {
		clear(curr)
		if seg == "**" {
			curr[0] = prev[0]
			for j := 1; j <= n; j++ {
				curr[j] = prev[j] || curr[j-1]
			}
		} else {
			for j := 1; j <= n; j++ {
				if !prev[j-1] {
					continue
				}
				if ok, err := path.Match(seg, fileSegs[j-1]); err == nil && ok {
					curr[j] = true
				}
			}
		}
		prev, curr = curr, prev
	}
	return prev[n]
}

func parseDerivedArtifactRules(raw json.RawMessage) ([]DerivedArtifactRule, error) {
	var rules []DerivedArtifactRule
	if decodeStrict(raw, &rules) != nil || rules == nil {
		return nil, errInvalid
	}
	for i := range rules {
		rule := &rules[i]
		rule.Command = strings.TrimSpace(rule.Command)
		if !validCommand(rule.Command) {
			return nil, errInvalid
		}
		var err error
		rule.Triggers, err = gitcheck.NormalizeScope(rule.Triggers)
		if err != nil || len(rule.Triggers) == 0 {
			return nil, errInvalid
		}
		rule.Outputs, err = gitcheck.NormalizeScope(rule.Outputs)
		if err != nil || len(rule.Outputs) == 0 {
			return nil, errInvalid
		}
	}
	return rules, nil
}

func validCommand(command string) bool {
	return command != "" && strings.IndexByte(command, 0) < 0
}

// The outer Unmarshal already guarantees exactly one JSON value per entry.
func decodeStrict(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}
