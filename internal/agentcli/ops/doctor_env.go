package ops

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/openspec"
)

func CheckCLIInPath() object {
	p, err := exec.LookPath("vrn")
	if err != nil {
		return object{
			"ok":     false,
			"status": "not_in_path",
			"hint":   "бинарник vrn не найден в PATH; выполните vrn setup --install-bin и добавьте ~/.local/bin в PATH",
		}
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return object{
		"ok":     true,
		"status": "ok",
		"path":   p,
	}
}

func CheckBinaryVersion(ctx context.Context, name string, args ...string) (object, bool) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return object{"ok": false, "error": name + " не найден"}, false
	}
	return object{"ok": true, "version": strings.TrimSpace(string(out))}, true
}

func checkWorktreesIn(ctx context.Context, dir string) (object, bool) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "worktree", "list", "--porcelain", "-z")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return object{"ok": false, "error": "не удалось получить список worktree"}, false
	}
	var branches []string
	count := 0
	for record := range strings.SplitSeq(string(out), "\x00\x00") {
		if strings.TrimSpace(record) == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if !strings.HasPrefix(fields[0], "worktree ") {
			continue
		}
		count++
		for _, f := range fields[1:] {
			if b, ok := strings.CutPrefix(f, "branch refs/heads/"); ok {
				branches = append(branches, b)
			}
		}
	}
	return object{"ok": count > 0, "count": count, "branches": branches}, count > 0
}

func checkOpenSpec(dir string) (object, bool) {
	catalog, err := openspec.Load(dir)
	return checkOpenSpecCatalog(catalog, err)
}

func checkOpenSpecCatalog(catalog openspec.Catalog, err error) (object, bool) {
	if err != nil {
		return object{"ok": false, "error": err.Error()}, false
	}
	return object{
		"ok":         true,
		"specs":      len(catalog.Specs),
		"adrs":       len(catalog.ADRs),
		"components": len(catalog.Architecture.Components),
	}, true
}

func CheckADRMediation(dir string) object {
	catalog, err := openspec.Load(dir)
	return checkADRMediationCatalog(dir, catalog, err)
}

func checkADRMediationCatalog(dir string, catalog openspec.Catalog, err error) object {
	if err != nil {
		return object{
			"ok":      false,
			"status":  "unavailable",
			"warning": true,
			"error":   err.Error(),
		}
	}
	report := openspec.AuditADRMediation(dir, catalog, catalog.Changes)
	status := "ok"
	if !report.OK {
		status = "warning"
	}
	res := object{
		"ok":                       report.OK,
		"status":                   status,
		"warning":                  !report.OK,
		"summary":                  report.Summary,
		"components_total":         report.ComponentsTotal,
		"components_governed":      report.ComponentsGoverned,
		"components_proposed_only": report.ComponentsProposedOnly,
		"components_unmediated":    report.ComponentsUnmediated,
		"pairs_total":              report.PairsTotal,
		"pairs_governed":           report.PairsGoverned,
		"pairs_proposed_only":      report.PairsProposedOnly,
		"pairs_unmediated":         report.PairsUnmediated,
		"specs_total":              report.SpecsTotal,
		"specs_governed":           report.SpecsGoverned,
		"specs_proposed_only":      report.SpecsProposedOnly,
		"specs_unmediated":         report.SpecsUnmediated,
		"changes_unmediated":       report.ChangesUnmediated,
	}
	if len(report.Findings) > 0 {
		res["findings"] = report.Findings
	}
	if !report.OK {
		res["hint"] = "Add or update active ADRs in docs/adr/ covering unmediated C4 components, specs, and pairs, then run `vrn agent spec validate`."
	}
	return res
}

func CheckHookLatency(ctx context.Context, exePath string, probeFn func(ctx context.Context) error) (object, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	cmdLabel := "vrn-agent -h"
	start := time.Now()
	var err error
	if probeFn != nil {
		err = probeFn(probeCtx)
	} else {
		err = defaultHookProbe(probeCtx, exePath)
	}
	latencyMS := time.Since(start).Milliseconds()

	if err != nil {
		return object{
			"ok":           false,
			"latency_ms":   latencyMS,
			"threshold_ms": HookLatencyWarnThresholdMS,
			"warning":      true,
			"status":       "error",
			"command":      cmdLabel,
			"error":        err.Error(),
		}, false
	}

	warning := latencyMS > HookLatencyWarnThresholdMS
	status := "ok"
	if warning {
		status = "slow"
	}
	return object{
		"ok":           true,
		"latency_ms":   latencyMS,
		"threshold_ms": HookLatencyWarnThresholdMS,
		"warning":      warning,
		"status":       status,
		"command":      cmdLabel,
	}, true
}

func defaultHookProbe(ctx context.Context, exePath string) error {
	if strings.TrimSpace(exePath) == "" {
		return errors.New("не найден исполняемый файл vrn-agent")
	}
	args := []string{"-h"}
	if isTestBinary(exePath) {
		args = []string{"-test.list", "^$"}
	}
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	_, err := cmd.Output()
	return err
}

func isTestBinary(exePath string) bool {
	if flag.Lookup("test.v") == nil {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	return filepath.Clean(self) == filepath.Clean(exePath)
}
