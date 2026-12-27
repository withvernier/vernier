package desk

import (
	"context"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/processenv"
	"vernier/internal/runtimeconfig"
)

// knownDeskExtraEnvKeys lists legitimate CLI/hook VRN_* environment variables
// outside runtimeconfig and processenv so env audit avoids false positives.
var knownDeskExtraEnvKeys = []string{
	"VRN_ALLOW_DIRECT_MAIN",
	"VRN_CONFIG_DIR",
	"VRN_DESK_STARTUP_DIR",
	"VRN_HOOK_UNBOUND_MAIN",
	"VRN_MERGE_CHECKS",
	"VRN_PROFILE",
	"VRN_REPO",
	"VRN_RUNTIME_PORTS_DIR",
	"VRN_SKIP_SKILL_DRIFT_HINT",
}

// EffectiveConfigResponse exposes the process's validated runtime configuration
// with all secrets masked, per-key provenance, compat warnings, and env audit (ADR-0065).
type EffectiveConfigResponse struct {
	Config     runtimeconfig.Config          `json:"config"`
	ConfigPath string                        `json:"config_path,omitempty"`
	Project    string                        `json:"project,omitempty"`
	LoadedAt   time.Time                     `json:"loaded_at"`
	Provenance []runtimeconfig.Provenance    `json:"provenance"`
	Warnings   []runtimeconfig.CompatWarning `json:"warnings,omitempty"`
	EnvAudit   runtimeconfig.EnvAuditReport  `json:"env_audit"`
}

func registerConfigAPI(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID: "get-effective-config",
		Method:      http.MethodGet,
		Path:        "/api/config/effective",
		Summary:     "Read effective process configuration with provenance and redacted secrets",
	}, func(_ context.Context, _ *struct{}) (*struct{ Body EffectiveConfigResponse }, error) {
		resp, err := buildEffectiveConfigResponse(a, os.Environ())
		if err != nil {
			return nil, huma.Error500InternalServerError(runtimeconfig.SanitizeDSN(err.Error()))
		}
		return &struct{ Body EffectiveConfigResponse }{Body: resp}, nil
	})
}

func buildEffectiveConfigResponse(a *App, environ []string) (EffectiveConfigResponse, error) {
	snap, err := resolveEffectiveConfigSnapshot(a)
	if err != nil {
		return EffectiveConfigResponse{}, err
	}
	view := snap.EffectiveView()
	audit := runtimeconfig.AuditEnvironment(environ, runtimeconfig.AuditOptions{
		KnownIPC:     processenv.AllIPCKeys(),
		ExtraAllowed: knownDeskExtraEnvKeys,
	})
	return EffectiveConfigResponse{
		Config:     view.Config,
		ConfigPath: view.ConfigPath,
		Project:    view.Project,
		LoadedAt:   view.LoadedAt,
		Provenance: slices.Clone(view.Provenance),
		Warnings:   slices.Clone(view.Warnings),
		EnvAudit:   audit,
	}, nil
}

func resolveEffectiveConfigSnapshot(a *App) (*runtimeconfig.ConfigSnapshot, error) {
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap, nil
	}
	project := ""
	if a != nil {
		project = a.project
	}
	return runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		Project: project,
	})
}
