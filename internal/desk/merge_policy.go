package desk

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"vernier/internal/gitcheck"
)

var localProjectKey = regexp.MustCompile("^local-[0-9a-f]{64}$")

type mergeCheck struct {
	Command        string `json:"command"`
	AcceptVerified bool   `json:"accept_verified_scenarios"`
}

// DerivedArtifactRule declares an operator-owned build step materialized at L4
// whenever merged changes intersect Triggers. Only files inside Outputs may change.
type DerivedArtifactRule struct {
	Triggers []string `json:"triggers"`
	Outputs  []string `json:"outputs"`
	Command  string   `json:"command"`
}

type mergePolicy struct {
	Checks           map[string]mergeCheck
	DerivedArtifacts []DerivedArtifactRule
}

type mergeCheckMatch uint8

const (
	mergeCheckMissing mergeCheckMatch = iota
	mergeCheckExact
	mergeCheckVerified
)

func matchMergeCheck(checks map[string]mergeCheck, scenario string) mergeCheckMatch {
	if _, ok := checks[scenario]; ok && scenario != "*" {
		return mergeCheckExact
	}
	if checks["*"].AcceptVerified {
		return mergeCheckVerified
	}
	return mergeCheckMissing
}

func approvedMergeChecks(repo gitcheck.Repository) (map[string]mergeCheck, error) {
	policy, err := loadMergePolicy(repo)
	if err != nil {
		return nil, err
	}
	return policy.Checks, nil
}

func approvedDerivedArtifactRules(repo gitcheck.Repository) ([]DerivedArtifactRule, error) {
	policy, err := loadMergePolicy(repo)
	if err != nil {
		return nil, err
	}
	return policy.DerivedArtifacts, nil
}

func loadMergePolicy(repo gitcheck.Repository) (mergePolicy, error) {
	raw, explicit := os.LookupEnv("VRN_MERGE_CHECKS")
	if !explicit {
		data, err := readProjectChecks(repo)
		if err != nil || data == nil {
			return mergePolicy{}, err
		}
		raw = string(data)
	}
	var entries map[string]json.RawMessage
	invalid := problem("Проверьте настройку VRN_MERGE_CHECKS или локальный файл проверок проекта.")
	if json.Unmarshal([]byte(raw), &entries) != nil || len(entries) == 0 {
		return mergePolicy{}, invalid
	}
	checks := make(map[string]mergeCheck, len(entries))
	var derived []DerivedArtifactRule
	for name, value := range entries {
		trimmed := bytes.TrimSpace(value)
		if name == "derived_artifacts" {
			rules, err := parseDerivedArtifactRules(trimmed)
			if err != nil {
				return mergePolicy{}, invalid
			}
			derived = rules
			continue
		}
		var check mergeCheck
		if name == "*" && len(trimmed) > 0 && trimmed[0] == '{' {
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.DisallowUnknownFields()
			if dec.Decode(&check) != nil || dec.Decode(&struct{}{}) != io.EOF {
				return mergePolicy{}, invalid
			}
		} else if json.Unmarshal(trimmed, &check.Command) != nil {
			return mergePolicy{}, invalid
		}
		check.Command = strings.TrimSpace(check.Command)
		if strings.TrimSpace(name) == "" || check.Command == "" || strings.IndexByte(check.Command, 0) >= 0 {
			return mergePolicy{}, invalid
		}
		checks[name] = check
	}
	if len(checks) == 0 && len(derived) == 0 {
		return mergePolicy{}, invalid
	}
	return mergePolicy{Checks: checks, DerivedArtifacts: derived}, nil
}

func parseDerivedArtifactRules(raw []byte) ([]DerivedArtifactRule, error) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, problem("invalid derived_artifacts")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var rules []DerivedArtifactRule
	if err := dec.Decode(&rules); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, problem("trailing data in derived_artifacts")
	}
	out := make([]DerivedArtifactRule, 0, len(rules))
	for _, rule := range rules {
		rule.Command = strings.TrimSpace(rule.Command)
		if rule.Command == "" || strings.IndexByte(rule.Command, 0) >= 0 {
			return nil, problem("invalid derived_artifacts command")
		}
		if len(rule.Triggers) == 0 || len(rule.Outputs) == 0 {
			return nil, problem("derived_artifacts triggers and outputs must be non-empty")
		}
		triggers, err := gitcheck.NormalizeScope(rule.Triggers)
		if err != nil || len(triggers) == 0 {
			return nil, problem("invalid derived_artifacts triggers")
		}
		outputs, err := gitcheck.NormalizeScope(rule.Outputs)
		if err != nil || len(outputs) == 0 {
			return nil, problem("invalid derived_artifacts outputs")
		}
		out = append(out, DerivedArtifactRule{
			Triggers: triggers,
			Outputs:  outputs,
			Command:  rule.Command,
		})
	}
	return out, nil
}

// Commands are operator-owned. Never follow links or read a policy from the checkout.
func readProjectChecks(repo gitcheck.Repository) ([]byte, error) {
	if !localProjectKey.MatchString(repo.Key) {
		return nil, nil
	}
	invalid := problem("Проверьте владельца, расположение и права локального файла проверок проекта.")
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, invalid
	}
	dir := home
	for _, part := range []string{".vernier", "merge-checks"} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil || !info.IsDir() || !ownedCheckPath(info) || info.Mode().Perm()&0022 != 0 {
			return nil, invalid
		}
	}
	path := filepath.Join(dir, repo.Key+".json")
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !before.Mode().IsRegular() || !ownedCheckPath(before) || before.Mode().Perm()&0077 != 0 {
		return nil, invalid
	}
	root, err := filepath.EvalSymlinks(repo.Path)
	if err != nil {
		return nil, invalid
	}
	full, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, invalid
	}
	if rel, err := filepath.Rel(root, full); err != nil || filepath.IsLocal(rel) {
		return nil, invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !ownedCheckPath(info) || info.Mode().Perm()&0077 != 0 {
		return nil, invalid
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}

func ownedCheckPath(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}
