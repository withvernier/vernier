// Package traceimport implements the out-of-process vrn-plugin-trace-import
// plugin over pkg/pluginapi JSON-RPC 2.0 stdio (ADR-0064).
package traceimport

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"vernier/pkg/pluginapi"
	"vernier/plugins/trace-import/internal/coordinator"
)

//go:embed manifest.json
var manifestJSON []byte

const (
	// CapabilityTraceImport is the capability declared in manifest.json.
	CapabilityTraceImport pluginapi.Capability = "trace.import"
	// MethodTraceImport collects scrubbed local agent traces for one verified checkout.
	MethodTraceImport = "trace/import"

	maxTraceImportFrameBytes = 16 << 20
)

var traceImportDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ImportParams is the JSON-RPC request payload for trace/import.
type ImportParams struct {
	Checkout string            `json:"checkout"`
	Home     string            `json:"home"`
	Source   string            `json:"source"`
	Env      map[string]string `json:"env,omitempty"`
}

// ImportedEpisode is one canonical scrubbed episode returned to the CLI.
type ImportedEpisode struct {
	Source        string          `json:"source"`
	ObservedAt    time.Time       `json:"observed_at"`
	SessionIDHash string          `json:"session_id_hash,omitempty"`
	Trace         json.RawMessage `json:"trace"`
}

// SourceBatchResult holds deterministic episodes and redacted skip counts for one adapter.
type SourceBatchResult struct {
	Source   string            `json:"source"`
	Episodes []ImportedEpisode `json:"episodes,omitempty"`
	Skipped  map[string]int    `json:"skipped,omitempty"`
}

// ImportResult is the JSON-RPC response payload for trace/import.
type ImportResult struct {
	Sources []SourceBatchResult `json:"sources,omitempty"`
}

type traceImportAdapter struct {
	name string
	root func(home string, env map[string]string) string
	read func(context.Context, traceImportScope, string) (traceJSONLBatch, error)
}

var traceImportAdapters = []traceImportAdapter{
	{"codex", func(home string, env map[string]string) string {
		return resolveEnvRoot(env, "CODEX_HOME", filepath.Join(home, ".codex"))
	}, importCodexTraceSessions},
	{"agy", func(home string, _ map[string]string) string {
		return filepath.Join(home, ".gemini", "antigravity-cli")
	}, importAgyTraceSessions},
	{"claude", func(home string, env map[string]string) string {
		return filepath.Join(resolveEnvRoot(env, "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")), "projects")
	}, importClaudeTraceSessions},
	{"cursor", cursorTraceRoot, importCursorTraceSessions},
	{"opencode", func(home string, env map[string]string) string {
		return filepath.Join(resolveEnvRoot(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share")), "opencode")
	}, importOpenCodeTraceSessions},
}

func resolveEnvRoot(env map[string]string, key, fallback string) string {
	if path := env[key]; filepath.IsAbs(path) {
		return path
	}
	return fallback
}

func cursorTraceRoot(home string, env map[string]string) string {
	var config string
	switch runtime.GOOS {
	case "darwin":
		config = filepath.Join(home, "Library", "Application Support")
	case "windows":
		config = resolveEnvRoot(env, "APPDATA", filepath.Join(home, "AppData", "Roaming"))
	default:
		config = resolveEnvRoot(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	}
	return filepath.Join(config, "Cursor", "User")
}

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(manifestJSON)
}

// NewServer constructs a pluginapi.Server wired with manifest.json and trace/import.
func NewServer(opts ...pluginapi.ServerOptions) (*pluginapi.Server, error) {
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	var srvOpts pluginapi.ServerOptions
	if len(opts) > 0 {
		srvOpts = opts[0]
	}
	if srvOpts.MaxFrameBytes <= 0 {
		srvOpts.MaxFrameBytes = maxTraceImportFrameBytes
	}
	if srvOpts.OnHealth == nil {
		srvOpts.OnHealth = func(_ context.Context) (pluginapi.HealthResult, error) {
			return pluginapi.HealthResult{
				Status:  pluginapi.HealthStatusOK,
				Details: map[string]any{"sources": []string{"codex", "agy", "claude", "cursor", "opencode"}},
			}, nil
		}
	}
	srv, err := pluginapi.NewServer(manifest, srvOpts)
	if err != nil {
		return nil, err
	}
	if err := srv.Handle(MethodTraceImport, handleTraceImport); err != nil {
		return nil, err
	}
	return srv, nil
}

// Collect runs the requested local trace adapters for a verified Git checkout.
func Collect(ctx context.Context, params ImportParams) (ImportResult, error) {
	if !isSupportedTraceSource(params.Source) {
		return ImportResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "unsupported trace source")
	}
	if !filepath.IsAbs(params.Home) {
		return ImportResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "home directory must be absolute")
	}
	scope, err := newTraceImportScope(ctx, params.Checkout)
	if err != nil {
		return ImportResult{}, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, string(traceImportCheckoutUnverified))
	}

	var result ImportResult
	for _, adapter := range traceImportAdapters {
		if ctx.Err() != nil {
			break
		}
		if params.Source != "auto" && adapter.name != params.Source {
			continue
		}
		batch, err := adapter.read(ctx, scope, adapter.root(params.Home, params.Env))
		if err != nil {
			batch.add(traceJSONLEpisode{}, err)
		}
		slices.SortStableFunc(batch.Episodes, func(a, b traceJSONLEpisode) int {
			return strings.Compare(a.SessionDigest, b.SessionDigest)
		})
		srcRes := SourceBatchResult{Source: adapter.name}
		for _, candidate := range batch.Episodes {
			if ep, ok := sanitizeEpisode(adapter.name, candidate); ok {
				srcRes.Episodes = append(srcRes.Episodes, ep)
			} else {
				batch.add(traceJSONLEpisode{}, traceImportPayloadUnavailable)
			}
		}
		if len(batch.Skipped) > 0 {
			srcRes.Skipped = make(map[string]int, len(batch.Skipped))
			for reason, count := range batch.Skipped {
				srcRes.Skipped[string(reason)] = count
			}
		}
		result.Sources = append(result.Sources, srcRes)
	}
	return result, nil
}

func handleTraceImport(ctx context.Context, raw json.RawMessage) (any, error) {
	var params ImportParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid trace/import params: %v", err))
	}
	return Collect(ctx, params)
}

func isSupportedTraceSource(source string) bool {
	switch source {
	case "codex", "agy", "claude", "cursor", "opencode", "auto":
		return true
	default:
		return false
	}
}

func sanitizeEpisode(source string, candidate traceJSONLEpisode) (ImportedEpisode, bool) {
	when := candidate.ObservedAt.UTC()
	if when.IsZero() || when.Year() < 1 || when.Year() > 9999 ||
		(candidate.SessionDigest != "" && !traceImportDigest.MatchString(candidate.SessionDigest)) {
		return ImportedEpisode{}, false
	}
	raw, err := candidate.Trace.MarshalCompactJSON()
	if err != nil {
		return ImportedEpisode{}, false
	}
	if trace, err := coordinator.ValidateImportedEpisodeJSON(raw); err != nil || trace.TotalSteps == 0 {
		return ImportedEpisode{}, false
	}
	return ImportedEpisode{
		Source:        source,
		ObservedAt:    when,
		SessionIDHash: candidate.SessionDigest,
		Trace:         raw,
	}, true
}
