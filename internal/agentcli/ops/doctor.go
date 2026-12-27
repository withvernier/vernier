package ops

import (
	"context"
	"os"
	"time"
)

const HookLatencyWarnThresholdMS = 250

type DoctorOptions struct {
	Brownfield bool
	Garden     bool
	WorkDir    string
	HomeDir    string
	Executable string
	HookProbe  func(ctx context.Context) error
	Environ    []string
	ConfigPath string
}

func Doctor(ctx context.Context, checkDesk func(context.Context) (object, bool), opts DoctorOptions) object {
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	workDir := opts.WorkDir
	if workDir == "" {
		workDir = "."
	}
	repoRoot, inGit, err := resolveRepoRoot(checkCtx, workDir)
	if err != nil {
		repoRoot = workDir
	}

	homeDir := opts.HomeDir
	if homeDir == "" {
		if h, herr := os.UserHomeDir(); herr == nil {
			homeDir = h
		}
	}

	exePath := opts.Executable
	if exePath == "" {
		if ep, eerr := os.Executable(); eerr == nil {
			exePath = ep
		}
	}

	deskCheck, deskOK := checkDesk(checkCtx)
	gitCheck, gitOK := CheckBinaryVersion(checkCtx, "git", "--version")
	pgCheck, pgOK := CheckBinaryVersion(checkCtx, "pg_config", "--version")
	wtCheck, wtOK := checkWorktreesIn(checkCtx, repoRoot)
	specCheck, specOK := checkOpenSpec(repoRoot)
	adrMediationCheck := CheckADRMediation(repoRoot)
	hooksCheck, hooksOK := CheckHooks(repoRoot)
	codexRulesCheck, codexRulesOK := CheckCodexRulesAndSkills(homeDir)
	freshnessCheck, freshnessOK := CheckBinaryFreshness(checkCtx, repoRoot, inGit, exePath)
	latencyCheck, latencyOK := CheckHookLatency(checkCtx, exePath, opts.HookProbe)
	configCheck, configOK := CheckConfigEnv(opts.ConfigPath, opts.Environ)
	cliPathCheck := CheckCLIInPath()

	overallOK := deskOK && gitOK && pgOK && wtOK && specOK && hooksOK && codexRulesOK && freshnessOK && latencyOK && configOK
	checks := object{
		"desk":             deskCheck,
		"git":              gitCheck,
		"postgres":         pgCheck,
		"worktrees":        wtCheck,
		"openspec":         specCheck,
		"adr_mediation":    adrMediationCheck,
		"hooks":            hooksCheck,
		"codex_rules":      codexRulesCheck,
		"binary_freshness": freshnessCheck,
		"hook_latency":     latencyCheck,
		"config":           configCheck,
		"cli_path":         cliPathCheck,
	}
	if opts.Garden {
		gardenCheck, gardenOK := CheckGarden(repoRoot)
		checks["garden"] = gardenCheck
		overallOK = overallOK && gardenOK
	}

	report := object{
		"ok":     overallOK,
		"checks": checks,
	}
	if opts.Brownfield {
		report["brownfield"] = analyzeBrownfield(checkCtx, repoRoot, inGit)
	}
	return report
}
