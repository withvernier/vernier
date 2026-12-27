package agentcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/i18n"
)

var taskKey = deskclient.TaskKey

// TaskKeyRegexp returns a compiled regexp matching task keys for prefix (defaulting to VRN).
func TaskKeyRegexp(prefix string) *regexp.Regexp {
	return deskclient.TaskKeyForPrefix(prefix)
}

// ValidTaskKey reports whether key matches the configured task prefix (defaulting empty prefix to VRN).
func ValidTaskKey(key, prefix string) bool {
	return deskclient.ValidTaskKey(key, prefix)
}

func localizedKongHelp(loc i18n.Locale) kong.HelpPrinter {
	return func(options kong.HelpOptions, ctx *kong.Context) error {
		var buf bytes.Buffer
		origOut := ctx.Stdout
		ctx.Stdout = &buf
		err := kong.DefaultHelpPrinter(options, ctx)
		ctx.Stdout = origOut
		if err != nil {
			return err
		}
		text := buf.String()
		if label := i18n.T(loc, "cli.usage.label"); label != "" && label != "Usage" && strings.HasPrefix(text, "Usage:") {
			text = label + ":" + strings.TrimPrefix(text, "Usage:")
		}
		_, err = io.WriteString(origOut, text)
		return err
	}
}

// RunAgent executes strictly the unprivileged `vrn agent` / `vrn-agent` command tree.
func RunAgent(ctx context.Context, prog string, args []string, in io.Reader, out io.Writer) error {
	return runWithProgram(ctx, prog, args, in, out)
}

// IsHookExit reports whether err carries a structured hook exit code and stderr payload.
func IsHookExit(err error) (code int, stderr string, ok bool) {
	var exitErr *hookExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code, exitErr.Stderr, true
	}
	return 0, "", false
}

func runWithProgram(ctx context.Context, prog string, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 && args[0] == "agent" {
		args = args[1:]
	} else if filepath.Base(prog) == "vrn" && len(args) > 0 && args[0] != "-h" && args[0] != "--help" {
		return errors.New(usage)
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	loc := ResolveCLILocale(ExtractLeadingLangFlag(args))
	if cmd, rest, pretty := splitCommandFlagsAndArgs(args); cmd != "" {
		if operatorOnlyCommands[cmd] {
			return errors.New(i18n.T(loc, "cli.error.operator_only", "cmd", cmd))
		}
		if _, isPassthrough := passthroughCommandHelp[cmd]; isPassthrough && wantsHelp(rest) {
			return printPassthroughHelpLocalized(out, cmd, loc)
		}
		if cmd == "search" && contextpack.IsVikingSearchArgs(rest) {
			res, err := contextpack.VikingResourceCommand(ctx, rest)
			rc := &cliContext{out: out, pretty: pretty}
			return rc.writeJSON(res, err)
		}
	}

	cliName := "vrn agent"
	if filepath.Base(prog) == "vrn-agent" {
		cliName = "vrn-agent"
	}
	var cli CLI
	exited := false
	exitCode := 0
	parser, err := kong.New(
		&cli,
		kong.Name(cliName),
		kong.Description(i18n.T(loc, "cli.agent.description")),
		kong.Writers(out, io.Discard),
		kong.WithHyphenPrefixedParameters(true),
		kong.Help(localizedKongHelp(loc)),
		kong.Exit(func(code int) {
			exited = true
			exitCode = code
		}),
	)
	if err != nil {
		return err
	}

	norm := normalizeLegacyFlags(args)
	kctx, err := parser.Parse(norm)
	if exited {
		if exitCode == 0 {
			return nil
		}
		return errors.New(usage)
	}
	if err != nil {
		if cmd := firstCommandToken(args); cmd != "" {
			if _, ok := deskclient.SubcommandUsage[cmd]; ok {
				return subcommandUsageErrorLocalized(loc, cmd, err.Error())
			}
			if suggestion := SuggestCommand(cmd, publicAgentCommands); suggestion != "" {
				return fmt.Errorf("%w; %s", err, i18n.T(loc, "cli.error.did_you_mean", "suggestion", suggestion))
			}
		}
		return err
	}
	if isKongFlagExplicit(kctx, "lang") {
		loc = ResolveCLILocale(cli.Lang)
	}
	if cli.Port < 1 || cli.Port > 65535 {
		return errors.New(usage)
	}

	c := local(cli.Port)
	defer c.http.CloseIdleConnections()

	rc := &cliContext{
		ctx:    ctx,
		in:     in,
		out:    out,
		pretty: cli.Pretty,
		client: c,
	}
	return relocalizeUsageErrorLabel(kctx.Run(rc, rc.deskCtx()), loc)
}
