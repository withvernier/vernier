package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vernier/pkg/pluginapi"
	secretscan "vernier/plugins/secret-scan"
)

func main() {
	showManifest := flag.Bool("manifest", false, "write plugin manifest JSON to stdout and exit")
	flag.Parse()

	srv, err := secretscan.NewServer(secretscan.NewScanner())
	if err != nil {
		fmt.Fprintf(os.Stderr, "vrn-plugin-secret-scan: init server: %v\n", err)
		os.Exit(1)
	}
	if *showManifest {
		if err := srv.WriteManifestJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "vrn-plugin-secret-scan: write manifest: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := pluginapi.ServeStdio(ctx, srv); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "vrn-plugin-secret-scan: serve stdio: %v\n", err)
		os.Exit(1)
	}
}
