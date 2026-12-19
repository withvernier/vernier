package agentcli

import (
	"context"
	"errors"
	"os"
	"time"
)

const hookLatencyWarnThresholdMS = 250

type doctorOptions struct {
	Brownfield bool
	Garden     bool
	WorkDir    string
	HomeDir    string
	Executable string
	HookProbe  func(ctx context.Context) error
}

func (c client) doctorCmd(ctx context.Context, args []string) (object, error) {
	f := flags("doctor")
	brownfield := f.Bool("brownfield", false, "")
	garden := f.Bool("garden", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	return c.doctorWithOptions(ctx, doctorOptions{
		Brownfield: *brownfield,
		Garden:     *garden,
	}), nil
}

// doctor performs strictly read-only environment checks without failing early on partial degradation.
func (c client) doctor(ctx context.Context) object {
	return c.doctorWithOptions(ctx, doctorOptions{})
}

func (c client) doctorWithOptions(ctx context.Context, opts doctorOptions) object {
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

	deskCheck, deskOK := c.checkDesk(checkCtx)
	gitCheck, gitOK := checkBinaryVersion(checkCtx, "git", "--version")
	pgCheck, pgOK := checkBinaryVersion(checkCtx, "pg_config", "--version")
	wtCheck, wtOK := checkWorktreesIn(checkCtx, repoRoot)
	specCheck, specOK := checkOpenSpec(repoRoot)
	adrMediationCheck := checkADRMediation(repoRoot)
	hooksCheck, hooksOK := checkHooks(repoRoot)
	codexRulesCheck, codexRulesOK := checkCodexRulesAndSkills(homeDir)
	freshnessCheck, freshnessOK := checkBinaryFreshness(checkCtx, repoRoot, inGit, exePath)
	latencyCheck, latencyOK := checkHookLatency(checkCtx, exePath, opts.HookProbe)
	cliPathCheck := checkCLIInPath()

	overallOK := deskOK && gitOK && pgOK && wtOK && specOK && hooksOK && codexRulesOK && freshnessOK && latencyOK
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
		"cli_path":         cliPathCheck,
	}
	if opts.Garden {
		gardenCheck, gardenOK := checkGarden(repoRoot)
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

func (c client) checkDesk(ctx context.Context) (object, bool) {
	s, err := c.read(ctx)
	if err != nil {
		return object{"ok": false, "error": "vrn-desk недоступен"}, false
	}
	return object{
		"ok":      true,
		"project": s.Project,
		"rev":     s.Data.Rev,
	}, true
}
