package deskcmd

import (
	"context"
	"errors"
	"flag"
	"os"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
)

func SetupCmd(args []string) (object, error) {
	f := deskclient.Flags("setup")
	dryRun := f.Bool("dry-run", false, "")
	force := f.Bool("force", false, "")
	installBin := f.Bool("install-bin", false, "")
	showDiff := f.Bool("diff", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, errors.New("не удалось определить домашний каталог пользователя")
	}
	return ops.RunSetup(home, *dryRun, *force, *installBin, *showDiff)
}

func RunDoctor(ctx context.Context, c deskclient.Client, opts ops.DoctorOptions) object {
	checkDesk := func(ctx context.Context) (object, bool) {
		s, err := c.ReadSummary(ctx)
		if err != nil {
			return object{"ok": false, "error": "vrn-desk недоступен"}, false
		}
		return object{
			"ok":      true,
			"project": s.Project,
			"rev":     s.Data.Rev,
		}, true
	}
	return ops.Doctor(ctx, checkDesk, opts)
}

func DoctorCmd(ctx context.Context, c deskclient.Client, args []string) (object, error) {
	f := deskclient.Flags("doctor")
	brownfield := f.Bool("brownfield", false, "")
	garden := f.Bool("garden", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	return RunDoctor(ctx, c, ops.DoctorOptions{
		Brownfield: *brownfield,
		Garden:     *garden,
	}), nil
}

func InitCmd(ctx context.Context, args []string) (object, error) {
	f := deskclient.Flags("init")
	dryRun := f.Bool("dry-run", false, "")
	localOnly := f.Bool("local-only", false, "")
	gitHooks := f.Bool("git-hooks", false, "")
	shadow := f.Bool("shadow", false, "")
	port := f.Int("port", 0, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	portSet := false
	f.Visit(func(fl *flag.Flag) {
		if fl.Name == "port" {
			portSet = true
		}
	})
	return ops.RunInit(ctx, ".", ops.InitOptions{
		DryRun:    *dryRun,
		LocalOnly: *localOnly,
		GitHooks:  *gitHooks,
		Shadow:    *shadow,
		Port:      *port,
		PortSet:   portSet,
	})
}
