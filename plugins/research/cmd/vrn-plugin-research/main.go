package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vernier/pkg/pluginapi"
	"vernier/plugins/research"
)

func main() {
	showManifest := flag.Bool("manifest", false, "print Manifest v1 JSON and exit")
	flag.Parse()

	srv, err := research.NewPluginServer()
	if err != nil {
		fmt.Fprintf(os.Stderr, "vrn-plugin-research: init server: %v\n", err)
		os.Exit(1)
	}

	if *showManifest {
		if err := srv.WriteManifestJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "vrn-plugin-research: write manifest: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := pluginapi.ServeStdio(ctx, srv); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "vrn-plugin-research: serve stdio: %v\n", err)
		os.Exit(1)
	}
}
