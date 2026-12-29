package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	traceImportPluginID        = "vernier.trace-import"
	traceImportPluginCap       = pluginapi.Capability("trace.import")
	traceImportPluginRPCMethod = "trace/import"
	traceImportMaxFrameBytes   = 16 << 20
)

type traceImportPluginRequest struct {
	Checkout string            `json:"checkout"`
	Home     string            `json:"home"`
	Source   string            `json:"source"`
	Env      map[string]string `json:"env,omitempty"`
}

type traceImportPluginResponse struct {
	Sources []traceImportSourceBatch `json:"sources,omitempty"`
}

func collectTraceImportViaPlugin(ctx context.Context, checkout, home, source string) ([]traceImportSourceBatch, error) {
	binPath, expectedSHA, err := resolveTraceImportPluginBinary()
	if err != nil {
		return nil, err
	}
	scratchDir, err := os.MkdirTemp("", "vrn-trace-import-*")
	if err != nil {
		return nil, errors.New("Could not prepare scratch directory for trace-import plugin.")
	}
	defer func() { _ = os.RemoveAll(scratchDir) }()

	proc, err := plugins.SpawnProcess(ctx, plugins.SpawnConfig{
		PluginID:       traceImportPluginID,
		BinaryPath:     binPath,
		ScratchDir:     scratchDir,
		ExpectedSHA256: expectedSHA,
	})
	if err != nil {
		return nil, fmt.Errorf("Could not start trace-import plugin: %w", err)
	}
	rpcClient := plugins.NewProcessClient(proc, plugins.ClientOptions{ //nolint:contextcheck // plugins.NewProcessClient takes no context
		MaxFrameBytes: traceImportMaxFrameBytes,
	})
	defer func() { _ = rpcClient.Close() }()

	if _, err := rpcClient.Initialize(ctx, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        traceImportPluginID,
	}); err != nil {
		return nil, fmt.Errorf("Could not initialize trace-import plugin: %w", err)
	}

	var resp traceImportPluginResponse
	req := traceImportPluginRequest{
		Checkout: checkout,
		Home:     home,
		Source:   source,
		Env:      collectTraceImportEnv(),
	}
	if err := rpcClient.Call(ctx, traceImportPluginRPCMethod, req, &resp); err != nil {
		return nil, errors.New("Trace import plugin failed to collect local traces.")
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = rpcClient.Shutdown(shutdownCtx)
	return resp.Sources, nil
}

func resolveTraceImportPluginBinary() (string, string, error) {
	discovered, err := plugins.Discover(pluginDiscoverOptsFn())
	if err != nil {
		return "", "", fmt.Errorf("Could not discover trace-import plugin: %w", err)
	}
	for _, d := range discovered {
		if !d.Executable || d.BinaryPath == "" {
			continue
		}
		if d.ID == traceImportPluginID || (d.Manifest != nil && slices.Contains(d.Manifest.Capabilities, traceImportPluginCap)) {
			return d.BinaryPath, d.DeclaredSHA256, nil
		}
	}
	return "", "", errors.New("Trace import plugin (vrn-plugin-trace-import) is not installed. Run 'make build-plugins' or install vernier.trace-import.")
}

func collectTraceImportEnv() map[string]string {
	keys := []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "APPDATA", "XDG_DATA_HOME", "XDG_CONFIG_HOME"}
	env := make(map[string]string, len(keys))
	for _, key := range keys {
		if path := os.Getenv(key); filepath.IsAbs(path) {
			env[key] = path
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}
