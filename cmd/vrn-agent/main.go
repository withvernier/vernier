package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"vernier/internal/agentcli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		if code, stderr, ok := agentcli.IsHookExit(err); ok {
			if stderr != "" {
				fmt.Fprintln(os.Stderr, stderr)
			}
			os.Exit(code)
		}
		fmt.Fprintln(os.Stderr, "vrn-agent:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return runWithProgram(ctx, os.Args[0], args, in, out)
}

func runWithProgram(ctx context.Context, prog string, args []string, in io.Reader, out io.Writer) error {
	return agentcli.RunAgent(ctx, prog, args, in, out)
}
