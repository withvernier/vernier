// Command vrn-plugin-hindsight runs the official Vernier out-of-process Hindsight
// memory index plugin over NDJSON JSON-RPC 2.0 on stdin/stdout.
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
	hindsight "vernier/plugins/hindsight"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vrn-plugin-hindsight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showManifest := fs.Bool("manifest", false, "print Manifest v1 JSON and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var fdSecrets map[string]string
	if !*showManifest {
		var err error
		fdSecrets, err = hindsight.ReadSecretsFD3()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "vrn-plugin-hindsight: %v\n", err)
			return 1
		}
	}

	plugin, err := hindsight.NewPlugin(fdSecrets)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "vrn-plugin-hindsight: %v\n", err)
		return 1
	}
	if *showManifest {
		if err := plugin.Server().WriteManifestJSON(stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "vrn-plugin-hindsight: %v\n", err)
			return 1
		}
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := pluginapi.ServeStdio(ctx, plugin.Server()); err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintf(stderr, "vrn-plugin-hindsight: %v\n", err)
		return 1
	}
	return 0
}
