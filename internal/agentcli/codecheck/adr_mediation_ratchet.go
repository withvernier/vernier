package codecheck

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func loadBaseArchitecture(ctx context.Context, dir, explicitBase string) (*openspec.Architecture, string, string, error) {
	explicitBase = strings.TrimSpace(explicitBase)
	if explicitBase != "" && strings.Trim(explicitBase, "0") == "" && len(explicitBase) >= 40 {
		return nil, "", "", fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", explicitBase)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", "", err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		if explicitBase != "" {
			return nil, "", "", fmt.Errorf("базовое сравнение reflexion недоступно: %w", err)
		}
		return nil, "", "", nil
	}

	ref, baseSHA, err := resolveRatchetBaseRef(ctx, root, explicitBase)
	if err != nil {
		if explicitBase != "" {
			return nil, "", "", fmt.Errorf("базовый коммит %q недоступен: %w", explicitBase, err)
		}
		return nil, "", "", nil
	}
	if baseSHA == "" {
		return nil, "", "", nil
	}

	manifestRel := "openspec/architecture.yaml"
	if relSub, rerr := filepath.Rel(root, absDir); rerr == nil {
		relSub = filepath.ToSlash(relSub)
		if relSub != "." && !strings.HasPrefix(relSub, "..") {
			manifestRel = relSub + "/" + manifestRel
		}
	}

	body, ok := gitShowFile(ctx, root, baseSHA, manifestRel)
	if !ok {
		return nil, ref, baseSHA, nil
	}
	arch, err := openspec.ParseArchitecture(body)
	if err != nil {
		return nil, ref, baseSHA, nil
	}
	return &arch, ref, baseSHA, nil
}

func resolveRatchetBaseRef(ctx context.Context, root, explicitBase string) (string, string, error) {
	if explicitBase != "" {
		sha, err := deskclient.GitResolveCommit(ctx, root, explicitBase)
		if err != nil {
			return "", "", err
		}
		return explicitBase, sha, nil
	}
	headSHA, err := deskclient.GitResolveCommit(ctx, root, "HEAD")
	if err != nil {
		return "", "", err
	}
	for _, candidate := range []string{"main", "master", "origin/main", "origin/master"} {
		if mb, ok := gitMergeBase(ctx, root, "HEAD", candidate); ok && mb != "" {
			if mb != headSHA {
				return candidate, mb, nil
			}
			return "HEAD", headSHA, nil
		}
	}
	return "HEAD", headSHA, nil
}

func gitMergeBase(ctx context.Context, root, a, b string) (string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", "-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "merge-base", a, b)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func gitShowFile(ctx context.Context, root, sha, relPath string) (string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", "-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "show", sha+":"+relPath)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

func checkNewComponentADRRatchetGit(ctx context.Context, dir, baseRef string, catalog openspec.Catalog) (openspec.ADRMediationRatchetReport, error) {
	baseArch, ref, sha, err := loadBaseArchitecture(ctx, dir, baseRef)
	if err != nil {
		return openspec.ADRMediationRatchetReport{}, err
	}
	ratchet := openspec.CheckNewComponentADRRatchet(baseArch, catalog)
	if baseArch != nil {
		ratchet.BaseRef = ref
		ratchet.BaseSHA = sha
	}
	return ratchet, nil
}

func planRowsTouchArchitecture(rows []row) bool {
	for _, r := range rows {
		for _, p := range r.Paths {
			clean := strings.TrimSuffix(filepath.ToSlash(strings.TrimSpace(p)), "/")
			if clean == "openspec/architecture.yaml" || clean == "openspec" {
				return true
			}
		}
	}
	return false
}

func CheckPlanArchitectureRatchet(ctx context.Context, s state, t task, draftDir string, rows []row) error {
	if !planRowsTouchArchitecture(rows) {
		return nil
	}
	dir := strings.TrimSpace(draftDir)
	if dir == "" && t.Repo != "" {
		if repo, ok := s.Repos[t.Repo]; ok && repo.Path != "" {
			if info, err := os.Stat(repo.Path); err == nil && info.IsDir() {
				dir = repo.Path
			}
		}
	}
	if dir == "" {
		return nil
	}
	catalog, err := openspec.Load(dir)
	if err != nil {
		return nil
	}
	ratchet, err := checkNewComponentADRRatchetGit(ctx, dir, "", catalog)
	if err != nil || ratchet.OK {
		return nil
	}
	baseErr := fmt.Errorf("plan preflight (ADR ratchet): новые C4-компоненты в openspec/architecture.yaml без активного ADR: %s", strings.Join(ratchet.NewUnmediatedComponents, ", "))
	if ratchet.Remediation != nil {
		return openspec.WrapRemediation(baseErr, *ratchet.Remediation)
	}
	return baseErr
}
