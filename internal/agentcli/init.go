package agentcli

import (
	"context"
	"errors"
	"flag"
	"os"
	"strings"

	"vernier/internal/agentcli/ops"
)

type InitOptions = ops.InitOptions

func RunInit(ctx context.Context, startDir string, opts InitOptions) (object, error) {
	return ops.RunInit(ctx, startDir, opts)
}

func ResolveProjectPort(repoDir string, explicitPort int, portFlagSet bool) int {
	return ops.ResolveProjectPort(repoDir, explicitPort, portFlagSet)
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
	return ops.RunSetup(home, *dryRun, *force, *installBin, *showDiff)
}

func (c client) doctorCmd(ctx context.Context, args []string) (object, error) {
	f := flags("doctor")
	brownfield := f.Bool("brownfield", false, "")
	garden := f.Bool("garden", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	return ops.Doctor(ctx, c.checkDesk, ops.DoctorOptions{
		Brownfield: *brownfield,
		Garden:     *garden,
	}), nil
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

func initCmd(ctx context.Context, args []string) (object, error) {
	f := flags("init")
	dryRun := f.Bool("dry-run", false, "")
	localOnly := f.Bool("local-only", false, "")
	gitHooks := f.Bool("git-hooks", false, "")
	shadow := f.Bool("shadow", false, "")
	port := f.Int("port", 0, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	portSet := false
	f.Visit(func(fl *flag.Flag) {
		if fl.Name == "port" {
			portSet = true
		}
	})
	return RunInit(ctx, ".", InitOptions{
		DryRun:    *dryRun,
		LocalOnly: *localOnly,
		GitHooks:  *gitHooks,
		Shadow:    *shadow,
		Port:      *port,
		PortSet:   portSet,
	})
}

func runInit(ctx context.Context, startDir string, dryRun, localOnly, gitHooks bool) (object, error) {
	return RunInit(ctx, startDir, InitOptions{
		DryRun:    dryRun,
		LocalOnly: localOnly,
		GitHooks:  gitHooks,
	})
}
