package ops

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"vernier/internal/processenv"
	"vernier/internal/runtimeconfig"
)

// knownDoctorVRNEnvKeys lists legitimate CLI/hook VRN_* environment variables
// outside runtimeconfig and processenv so doctor env audit avoids false positives.
var knownDoctorVRNEnvKeys = []string{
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

// CheckConfigEnv validates runtime.yaml/env configuration and audits process
// environment variables for unknown or deprecated VRN_* keys (ADR-0065).
func CheckConfigEnv(configPath string, environ []string) (object, bool) {
	if environ == nil {
		environ = os.Environ()
	}
	audit := runtimeconfig.AuditEnvironment(environ, runtimeconfig.AuditOptions{
		KnownIPC:     processenv.AllIPCKeys(),
		ExtraAllowed: knownDoctorVRNEnvKeys,
	})
	lookup := lookupEnvFromSlice(environ)
	snap, loadErr := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		ConfigPath: strings.TrimSpace(configPath),
		LookupEnv:  lookup,
	})

	warnings := make([]string, 0, len(audit.Unknown)+len(audit.Deprecated))
	for _, name := range audit.Unknown {
		warnings = append(warnings, fmt.Sprintf("неизвестная переменная окружения %s (проверьте опечатку или удалите)", name))
	}
	for _, w := range audit.Deprecated {
		warnings = append(warnings, w.Message)
	}

	res := object{
		"ok":               loadErr == nil,
		"config_valid":     loadErr == nil,
		"unknown_count":    len(audit.Unknown),
		"deprecated_count": len(audit.Deprecated),
	}
	if len(audit.Unknown) > 0 {
		res["unknown_env"] = slices.Clone(audit.Unknown)
	}
	if len(audit.Deprecated) > 0 {
		res["deprecated_env"] = slices.Clone(audit.Deprecated)
	}
	if len(warnings) > 0 {
		res["warnings"] = warnings
	}
	if snap != nil {
		if snap.ConfigPath != "" {
			res["config_path"] = snap.ConfigPath
		}
		res["provenance_count"] = len(snap.Provenance)
	} else if strings.TrimSpace(configPath) != "" {
		res["config_path"] = strings.TrimSpace(configPath)
	}

	if loadErr != nil {
		res["status"] = "error"
		res["warning"] = false
		res["error"] = runtimeconfig.SanitizeDSN(loadErr.Error())
		res["hint"] = "проверьте runtime.yaml и переменные окружения командой `vrn config validate`"
		return res, false
	}

	if len(audit.Unknown) > 0 || len(audit.Deprecated) > 0 {
		res["status"] = "warning"
		res["warning"] = true
		res["hint"] = "замените устаревшие переменные VRN_* на канонические и удалите неизвестные; проверьте через `vrn config validate --strict`"
		return res, true
	}

	res["status"] = "ok"
	res["warning"] = false
	return res, true
}

func lookupEnvFromSlice(environ []string) func(string) (string, bool) {
	m := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			m[k] = v
		}
	}
	return func(key string) (string, bool) {
		v, ok := m[key]
		return v, ok
	}
}
