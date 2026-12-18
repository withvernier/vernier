package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"vernier/internal/agentcli"
)

func init() {
	if !slices.Contains(publicRootCommands, "journal") {
		publicRootCommands = append(publicRootCommands, "journal")
	}
}

type JournalCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *JournalCmd) Run(env *ctxRunEnv) error {
	return runJournalCommand(env.ctx, env.port, c.Args, env.out)
}

func runJournalCommand(ctx context.Context, port int, args []string, out io.Writer) error {
	if len(args) == 0 || agentcli.WantsHelp(args) {
		_, err := fmt.Fprintln(out, `Использование:
  vrn journal export [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-kind KIND] [-pinned] [-q QUERY] [-limit N] [-format md|json] [-out PATH]

Операторский экспорт Дневника Координатора в Markdown или JSON.`)
		return err
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "export":
		return agentcli.RunOperatorJournalExport(ctx, port, args[1:], out)
	default:
		return errors.New("неизвестная подкоманда vrn journal (доступна: export)")
	}
}
