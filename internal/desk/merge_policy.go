package desk

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

var localProjectKey = regexp.MustCompile("^local-[0-9a-f]{64}$")

type DerivedArtifactRule = mergepolicy.DerivedArtifactRule

type mergeCheckMatch uint8

const (
	mergeCheckMissing mergeCheckMatch = iota
	mergeCheckExact
	mergeCheckVerified
)

func matchMergeCheck(checks map[string]mergepolicy.Check, scenario string) mergeCheckMatch {
	if _, ok := checks[scenario]; ok && scenario != "*" {
		return mergeCheckExact
	}
	if checks["*"].AcceptVerified {
		return mergeCheckVerified
	}
	return mergeCheckMissing
}

func approvedMergeChecks(repo gitcheck.Repository) (map[string]mergepolicy.Check, error) {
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

func loadMergePolicy(repo gitcheck.Repository) (mergepolicy.Policy, error) {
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
		return mergepolicy.Policy{}, problem("Проверьте настройку VRN_MERGE_CHECKS или локальный файл проверок проекта.")
	}
	return policy, nil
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
