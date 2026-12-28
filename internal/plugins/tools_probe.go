package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"vernier/pkg/pluginapi"
)

const defaultToolSchemaProbeTimeout = 15 * time.Second

// ErrToolSchemaProbeSkippedConfig indicates required plugin config/secrets are not yet set,
// so tools/list cannot be probed until the operator finishes configuring the plugin.
var ErrToolSchemaProbeSkippedConfig = errors.New("plugins: tool schema probe skipped until required config/secrets are set")

// ProbeToolSchemaSHA256 launches a sandboxed oneshot plugin worker pinned to expectedBinarySHA256,
// initializes it with current config and AEAD secrets, invokes tools/list, and returns
// CanonicalToolSpecsSHA256 so operator trust can pin the runtime tool catalog fail-closed.
func (r *Registry) ProbeToolSchemaSHA256(ctx context.Context, id, expectedBinarySHA256 string) (string, error) {
	id = strings.TrimSpace(id)
	expectedBinarySHA256 = strings.ToLower(strings.TrimSpace(expectedBinarySHA256))

	r.mu.Lock()
	entry, err := r.entryLocked(id)
	var disc DiscoveredPlugin
	var cfgCopy map[string]any
	var secretsPlain map[string]string
	switch {
	case err != nil:
	case !entry.discovered.Executable || strings.TrimSpace(entry.discovered.BinaryPath) == "":
		err = fmt.Errorf("%w: %s", ErrPluginNotExecutable, id)
	case entry.discovered.Manifest == nil || !slices.Contains(entry.discovered.Manifest.Capabilities, pluginapi.CapabilityToolsProvide):
		err = fmt.Errorf("%w: %s (%s)", ErrCapabilityUnavailable, id, pluginapi.CapabilityToolsProvide)
	default:
		disc = entry.discovered
		cfgCopy = maps.Clone(entry.config)
		secretsPlain, err = r.openSecretsLocked(r.opts.ProjectID, entry)
	}
	r.mu.Unlock()
	if err != nil {
		return "", err
	}
	defer clear(secretsPlain)

	if disc.Manifest != nil {
		cfgCopy = disc.Manifest.ConfigSchema.ApplyDefaults(cfgCopy)
		if valErr := disc.Manifest.ConfigSchema.ValidateConfig(cfgCopy, secretsPlain); valErr != nil {
			return "", fmt.Errorf("%w: %v", ErrToolSchemaProbeSkippedConfig, valErr)
		}
	}

	if err := os.MkdirAll(r.opts.ScratchRoot, 0o700); err != nil {
		return "", fmt.Errorf("plugins probe: mkdir scratch root: %w", err)
	}
	workerScratch, err := os.MkdirTemp(r.opts.ScratchRoot, "tools-probe-*")
	if err != nil {
		return "", fmt.Errorf("plugins probe: mkdir worker scratch: %w", err)
	}

	timeout := cmp.Or(r.opts.RequestTimeout, defaultToolSchemaProbeTimeout)
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var args []string
	if r.opts.ExtraArgsForPlugin != nil {
		args = r.opts.ExtraArgsForPlugin(disc)
	}
	proc, err := SpawnProcess(probeCtx, SpawnConfig{
		PluginID:         id,
		BinaryPath:       disc.BinaryPath,
		Args:             args,
		ScratchDir:       workerScratch,
		ExpectedSHA256:   expectedBinarySHA256,
		RequirePin:       true,
		Sandbox:          r.buildSandboxSpecWithConfig(disc, workerScratch, cfgCopy),
		RequireOSSandbox: r.opts.RequireOSSandbox,
		Secrets:          secretsPlain,
		ShutdownGrace:    r.opts.ShutdownGrace,
	})
	if err != nil {
		_ = os.RemoveAll(workerScratch)
		return "", err
	}

	client := NewProcessClient(proc)
	worker := &managedWorker{proc: proc, client: client, scratchDir: workerScratch}
	defer func() {
		_ = worker.shutdown(context.Background(), r.opts.ShutdownGrace)
	}()

	if _, err := client.Initialize(probeCtx, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        id,
		Config:          cfgCopy,
		TempDir:         workerScratch,
		HostInfo:        r.opts.HostInfo,
	}); err != nil {
		return "", fmt.Errorf("plugins probe initialize %s: %w", id, err)
	}

	var res pluginapi.ToolsListResult
	if err := client.Call(probeCtx, pluginapi.MethodToolsList, nil, &res); err != nil {
		return "", fmt.Errorf("plugins probe tools/list %s: %w", id, err)
	}
	schemaSHA, err := pluginapi.CanonicalToolSpecsSHA256(res.Tools)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidToolOutput, err)
	}
	return schemaSHA, nil
}
