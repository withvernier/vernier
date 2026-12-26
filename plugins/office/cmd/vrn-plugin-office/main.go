package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vernier/pkg/pluginapi"
	"vernier/plugins/office"
)

func main() {
	showManifest := flag.Bool("manifest", false, "write plugin manifest JSON to stdout and exit")
	flag.Parse()

	srv, err := office.NewServer(office.NewExtractor())
	if err != nil {
		fmt.Fprintf(os.Stderr, "vrn-plugin-office: init server: %v\n", err)
		os.Exit(1)
	}
	if *showManifest {
		if err := srv.WriteManifestJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "vrn-plugin-office: write manifest: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := pluginapi.ServeStdio(ctx, srv); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "vrn-plugin-office: serve stdio: %v\n", err)
		os.Exit(1)
	}
}
