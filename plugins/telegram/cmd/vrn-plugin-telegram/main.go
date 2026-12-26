// Command vrn-plugin-telegram runs the official Vernier out-of-process Telegram
// plugin over NDJSON JSON-RPC 2.0 on stdin/stdout.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"vernier/pkg/pluginapi"
	telegram "vernier/plugins/telegram"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vrn-plugin-telegram", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showManifest := fs.Bool("manifest", false, "print Manifest v1 JSON and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var fdSecrets map[string]string
	if !*showManifest {
		var err error
		fdSecrets, err = telegram.ReadSecretsFD3()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "vrn-plugin-telegram: %v\n", err)
			return 1
		}
	}

	srv, err := telegram.NewPluginServer(fdSecrets)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "vrn-plugin-telegram: %v\n", err)
		return 1
	}
	if *showManifest {
		if err := srv.WriteManifestJSON(stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "vrn-plugin-telegram: %v\n", err)
			return 1
		}
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := pluginapi.ServeStdio(ctx, srv); err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintf(stderr, "vrn-plugin-telegram: %v\n", err)
		return 1
	}
	return 0
}
