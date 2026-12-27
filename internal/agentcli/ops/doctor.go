package ops

import (
	"context"
	"os"
	"sync"
	"time"

	"vernier/internal/openspec"
)

const HookLatencyWarnThresholdMS = 250

const (
	doctorResolveTimeout    = 3 * time.Second
	doctorDeskTimeout       = 5 * time.Second
	doctorBinaryTimeout     = 3 * time.Second
	doctorWorktreesTimeout  = 5 * time.Second
	doctorFreshnessTimeout  = 5 * time.Second
	doctorHookTimeout       = 3 * time.Second
	doctorBrownfieldTimeout = 5 * time.Second
)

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

type doctorResults struct {
	deskCheck, gitCheck, pgCheck, wtCheck          object
	specCheck, adrMediationCheck, hooksCheck       object
	codexRulesCheck, freshnessCheck, latencyCheck  object
	configCheck, cliPathCheck, gardenCheck, bfRep  object
	deskOK, gitOK, pgOK, wtOK, specOK, hooksOK     bool
	codexRulesOK, freshnessOK, latencyOK, configOK bool
	gardenOK                                       bool
}

func withDoctorTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, d)
}

func Doctor(ctx context.Context, checkDesk func(context.Context) (object, bool), opts DoctorOptions) object {
	if ctx == nil {
		ctx = context.Background()
	}
	workDir := opts.WorkDir
	if workDir == "" {
		workDir = "."
	}
	resolveCtx, resolveCancel := withDoctorTimeout(ctx, doctorResolveTimeout)
	repoRoot, inGit, err := resolveRepoRoot(resolveCtx, workDir)
	resolveCancel()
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

	res := runDoctorChecks(ctx, checkDesk, opts, repoRoot, homeDir, exePath, inGit)
	overallOK := res.deskOK && res.gitOK && res.pgOK && res.wtOK && res.specOK &&
		res.hooksOK && res.codexRulesOK && res.freshnessOK && res.latencyOK && res.configOK
	checks := object{
		"desk":             res.deskCheck,
		"git":              res.gitCheck,
		"postgres":         res.pgCheck,
		"worktrees":        res.wtCheck,
		"openspec":         res.specCheck,
		"adr_mediation":    res.adrMediationCheck,
		"hooks":            res.hooksCheck,
		"codex_rules":      res.codexRulesCheck,
		"binary_freshness": res.freshnessCheck,
		"hook_latency":     res.latencyCheck,
		"config":           res.configCheck,
		"cli_path":         res.cliPathCheck,
	}
	if opts.Garden {
		checks["garden"] = res.gardenCheck
		overallOK = overallOK && res.gardenOK
	}

	report := object{"ok": overallOK, "checks": checks}
	if opts.Brownfield {
		report["brownfield"] = res.bfRep
	}
	return report
}

func runDoctorChecks(
	ctx context.Context,
	checkDesk func(context.Context) (object, bool),
	opts DoctorOptions,
	repoRoot, homeDir, exePath string,
	inGit bool,
) doctorResults {
	var res doctorResults
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}

	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorDeskTimeout)
		defer cancel()
		res.deskCheck, res.deskOK = checkDesk(c)
	})
	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorBinaryTimeout)
		defer cancel()
		res.gitCheck, res.gitOK = CheckBinaryVersion(c, "git", "--version")
	})
	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorBinaryTimeout)
		defer cancel()
		res.pgCheck, res.pgOK = CheckBinaryVersion(c, "pg_config", "--version")
	})
	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorWorktreesTimeout)
		defer cancel()
		res.wtCheck, res.wtOK = checkWorktreesIn(c, repoRoot)
	})
	run(func() {
		// Load the OpenSpec catalog once and share across openspec, adr_mediation, and brownfield.
		catalog, loadErr := openspec.Load(repoRoot)
		res.specCheck, res.specOK = checkOpenSpecCatalog(catalog, loadErr)
		res.adrMediationCheck = checkADRMediationCatalog(repoRoot, catalog, loadErr)
		if opts.Brownfield {
			c, cancel := withDoctorTimeout(ctx, doctorBrownfieldTimeout)
			defer cancel()
			res.bfRep = analyzeBrownfieldWithCatalog(c, repoRoot, inGit, catalog, loadErr)
		}
	})
	run(func() {
		res.hooksCheck, res.hooksOK = CheckHooks(repoRoot)
		res.codexRulesCheck, res.codexRulesOK = CheckCodexRulesAndSkills(homeDir)
		res.configCheck, res.configOK = CheckConfigEnv(opts.ConfigPath, opts.Environ)
		res.cliPathCheck = CheckCLIInPath()
	})
	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorFreshnessTimeout)
		defer cancel()
		res.freshnessCheck, res.freshnessOK = CheckBinaryFreshness(c, repoRoot, inGit, exePath)
	})
	run(func() {
		c, cancel := withDoctorTimeout(ctx, doctorHookTimeout)
		defer cancel()
		res.latencyCheck, res.latencyOK = CheckHookLatency(c, exePath, opts.HookProbe)
	})
	if opts.Garden {
		run(func() {
			res.gardenCheck, res.gardenOK = CheckGarden(repoRoot)
		})
	}
	wg.Wait()
	return res
}
