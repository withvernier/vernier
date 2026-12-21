package merge

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

var localProjectKey = regexp.MustCompile("^local-[0-9a-f]{64}$")

type DerivedArtifactRule = mergepolicy.DerivedArtifactRule

type CheckMatch uint8

const (
	CheckMissing CheckMatch = iota
	CheckExact
	CheckVerified
)

func IsLocalProject(key string) bool { return localProjectKey.MatchString(key) }

func MatchCheck(checks map[string]mergepolicy.Check, scenario string) CheckMatch {
	if _, ok := checks[scenario]; ok && scenario != "*" {
		return CheckExact
	}
	if checks["*"].AcceptVerified {
		return CheckVerified
	}
	return CheckMissing
}

// PathScopedCheckNames returns sorted names of non-wildcard checks that declare paths filters.
func PathScopedCheckNames(checks map[string]mergepolicy.Check) []string {
	var names []string
	for name, check := range checks {
		if name != "*" && len(check.Paths) > 0 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// HasPathScopedChecks reports whether any candidate check declares a paths filter.
func HasPathScopedChecks(checks map[string]mergepolicy.Check, candidates []string) bool {
	for _, name := range candidates {
		if len(checks[name].Paths) > 0 {
			return true
		}
	}
	return false
}

// FilterChecksByPaths splits candidate checks into checks that must run and
// checks skipped because changedFiles did not match their paths rules.
// Unconditional checks (empty Paths) and unknown/empty changedFiles fail closed and run.
func FilterChecksByPaths(checks map[string]mergepolicy.Check, candidates, changedFiles []string) (selected, skipped []string) {
	sorted := slices.Clone(candidates)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	for _, name := range sorted {
		check, ok := checks[name]
		if !ok {
			continue
		}
		if check.MatchesPaths(changedFiles) {
			selected = append(selected, name)
		} else {
			skipped = append(skipped, name)
		}
	}
	return selected, skipped
}

func ApprovedChecks(repo gitcheck.Repository) (map[string]mergepolicy.Check, error) {
	policy, err := LoadPolicy(repo)
	if err != nil {
		return nil, err
	}
	return policy.Checks, nil
}

func ApprovedDerivedArtifactRules(repo gitcheck.Repository) ([]DerivedArtifactRule, error) {
	policy, err := LoadPolicy(repo)
	if err != nil {
		return nil, err
	}
	return policy.DerivedArtifacts, nil
}

func LoadPolicy(repo gitcheck.Repository) (mergepolicy.Policy, error) {
	raw, explicit := os.LookupEnv("VRN_MERGE_CHECKS")
	if !explicit {
		data, err := readProjectChecks(repo)
		if err != nil || data == nil {
			return mergepolicy.Policy{}, err
		}
		raw = string(data)
	}
	policy, err := mergepolicy.Parse([]byte(raw))
	if err != nil {
		return mergepolicy.Policy{}, deskkit.Problem("Проверьте настройку VRN_MERGE_CHECKS или локальный файл проверок проекта.")
	}
	return policy, nil
}

// Commands are operator-owned. Never follow links or read a policy from the checkout.
func readProjectChecks(repo gitcheck.Repository) ([]byte, error) {
	if !localProjectKey.MatchString(repo.Key) {
		return nil, nil
	}
	invalid := deskkit.Problem("Проверьте владельца, расположение и права локального файла проверок проекта.")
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
		if err != nil || !info.IsDir() || !deskkit.OwnedCheckPath(info) || info.Mode().Perm()&0022 != 0 {
			return nil, invalid
		}
	}
	path := filepath.Join(dir, repo.Key+".json")
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !before.Mode().IsRegular() || !deskkit.OwnedCheckPath(before) || before.Mode().Perm()&0077 != 0 {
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
	if err != nil || !os.SameFile(info, before) || !deskkit.OwnedCheckPath(info) || info.Mode().Perm()&0077 != 0 {
		return nil, invalid
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}
