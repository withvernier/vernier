package agentcli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	codexRulesBeginMarker = "# BEGIN vrn-agent managed rules"
	codexRulesEndMarker   = "# END vrn-agent managed rules"
	setupManifestRelPath  = ".vernier/setup-state.json"
	setupManifestVersion  = 1
)

type setupTarget struct {
	Env      string
	Kind     string
	RelPath  string
	FullPath string
	Content  []byte
	IsRules  bool
}

type setupFileReport struct {
	Env            string `json:"env"`
	Kind           string `json:"kind"`
	Path           string `json:"path"`
	Status         string `json:"status"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ActualSHA256   string `json:"actual_sha256,omitempty"`
	LocalConflict  bool   `json:"local_conflict,omitempty"`
	Diff           string `json:"diff,omitempty"`
	Hint           string `json:"hint,omitempty"`
}

type setupStateManifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

func setupCmd(args []string) (object, error) {
	f := flags("setup")
	dryRun := f.Bool("dry-run", false, "")
	force := f.Bool("force", false, "")
	installBin := f.Bool("install-bin", false, "")
	showDiff := f.Bool("diff", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, errors.New("не удалось определить домашний каталог пользователя")
	}
	return runSetup(home, *dryRun, *force, *installBin, *showDiff)
}

func runSetup(home string, dryRun, force, installBin, showDiff bool) (object, error) {
	absHome, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(absHome); err == nil {
		absHome = resolved
	}

	targets, err := loadSetupTargets(absHome)
	if err != nil {
		return nil, err
	}
	return runSetupWithTargets(absHome, targets, dryRun, force, installBin, showDiff)
}

func runSetupWithTargets(absHome string, targets []setupTarget, dryRun, force, installBin, showDiff bool) (object, error) {
	manifestPath, err := ensureSafePath(absHome, setupManifestRelPath)
	if err != nil {
		return nil, err
	}
	prevManifest, err := loadSetupManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	nextManifest := make(map[string]string, len(targets))
	activeRel := make(map[string]bool, len(targets))

	reports := make([]setupFileReport, 0, len(targets))
	driftedCount := 0
	upgradedCount := 0

	for _, t := range targets {
		activeRel[t.RelPath] = true
		lastSHA := prevManifest[t.RelPath]
		rep, recordedSHA, err := applySetupTarget(t, lastSHA, dryRun, force, showDiff)
		if err != nil {
			return nil, err
		}
		if recordedSHA != "" {
			nextManifest[t.RelPath] = recordedSHA
		}
		switch rep.Status {
		case "drifted":
			driftedCount++
		case "upgraded":
			upgradedCount++
		}
		reports = append(reports, rep)
	}

	// Prune stale managed references/*.md paths recorded in previous manifest.
	staleRels := make([]string, 0)
	for rel := range prevManifest {
		if !activeRel[rel] && isManagedReferenceRelPath(rel) {
			staleRels = append(staleRels, rel)
		}
	}
	slices.Sort(staleRels)
	for _, rel := range staleRels {
		rep, keepSHA, err := pruneStaleReference(absHome, rel, prevManifest[rel], dryRun, force)
		if err != nil {
			return nil, err
		}
		if keepSHA != "" {
			nextManifest[rel] = keepSHA
		}
		if rep != nil {
			if rep.Status == "drifted" {
				driftedCount++
			}
			reports = append(reports, *rep)
		}
	}

	if !dryRun {
		if err := saveSetupManifest(manifestPath, nextManifest); err != nil {
			return nil, err
		}
	}

	res := object{
		"ok":           driftedCount == 0,
		"home":         absHome,
		"dry_run":      dryRun,
		"force":        force,
		"diff":         showDiff,
		"manifest":     manifestPath,
		"environments": []string{"agy", "codex"},
		"drifted":      driftedCount,
		"upgraded":     upgradedCount,
		"files":        reports,
	}
	if installBin {
		binReports, err := installBinaries(absHome, dryRun)
		if err != nil {
			return nil, err
		}
		res["install_bin"] = true
		res["binaries"] = binReports
	}
	return res, nil
}

func installBinaries(absHome string, dryRun bool) ([]object, error) {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return nil, errors.New("не удалось определить путь текущего бинарника для --install-bin")
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	binDir := filepath.Join(absHome, ".local", "bin")
	if !dryRun {
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return nil, err
		}
	}

	type binLink struct {
		name   string
		target string
	}
	links := []binLink{
		{name: "vrn", target: exePath},
	}
	siblingDesk := filepath.Join(filepath.Dir(exePath), "vrn-desk")
	if st, err := os.Stat(siblingDesk); err == nil && !st.IsDir() {
		links = append(links, binLink{name: "vrn-desk", target: siblingDesk})
	}

	out := make([]object, 0, len(links))
	for _, l := range links {
		linkPath := filepath.Join(binDir, l.name)
		status := "installed"
		if cur, err := os.Readlink(linkPath); err == nil && cur == l.target {
			status = "up_to_date"
		} else if !dryRun {
			_ = os.Remove(linkPath)
			if err := os.Symlink(l.target, linkPath); err != nil {
				return nil, fmt.Errorf("не удалось создать симлинк %s -> %s: %w", linkPath, l.target, err)
			}
		}
		out = append(out, object{
			"name":   l.name,
			"path":   linkPath,
			"target": l.target,
			"status": status,
		})
	}
	return out, nil
}
