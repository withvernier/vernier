package plugindesk

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func handleTrust(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	var req struct {
		BinarySHA256       string `json:"binary_sha256,omitempty"`
		ConfigSchemaSHA256 string `json:"config_schema_sha256,omitempty"`
		ToolSchemaSHA256   string `json:"tool_schema_sha256,omitempty"`
	}
	if !st.Executable || decodePluginJSON(r.Body, &req, true, true) != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный запрос доверия или неисполняемый плагин.")
		return
	}
	rt.mu.Lock()
	disc := rt.discovered[st.ID]
	rt.mu.Unlock()

	binSHA := strings.ToLower(strings.TrimSpace(req.BinarySHA256))
	configSHA := strings.ToLower(strings.TrimSpace(req.ConfigSchemaSHA256))
	explicitToolSHA := strings.ToLower(strings.TrimSpace(req.ToolSchemaSHA256))
	toolSHA := explicitToolSHA
	if toolSHA == "" {
		toolSHA = strings.ToLower(strings.TrimSpace(st.ToolSchemaSHA256))
	}
	permsDigest := ""
	var err error
	if binSHA == "" {
		if disc.BinaryPath == "" {
			err = fmt.Errorf("%w: binary path unavailable for %s", plugins.ErrPluginNotExecutable, st.ID)
		} else {
			binSHA, err = plugins.ComputeFileSHA256(disc.BinaryPath)
		}
	}
	if err == nil && disc.Manifest != nil {
		if configSHA == "" {
			configSHA, err = plugins.ComputeConfigSchemaSHA256(*disc.Manifest)
		}
		if err == nil {
			permsDigest, err = plugins.ComputePermissionsDigest(disc.Manifest.Permissions)
		}
		if err == nil && explicitToolSHA == "" && slices.Contains(disc.Manifest.Capabilities, pluginapi.CapabilityToolsProvide) {
			var probedSHA string
			probedSHA, err = rt.reg.ProbeToolSchemaSHA256(r.Context(), st.ID, binSHA)
			if errors.Is(err, plugins.ErrToolSchemaProbeSkippedConfig) {
				err = nil
			} else if err == nil {
				toolSHA = probedSHA
			}
		}
	}
	if err == nil {
		err = rt.reg.Trust(st.ID, plugins.TrustPin{
			PluginID:           st.ID,
			Version:            st.Version,
			BinarySHA256:       binSHA,
			ConfigSchemaSHA256: configSHA,
			ToolSchemaSHA256:   toolSHA,
			PermissionsDigest:  permsDigest,
		})
	}
	if err != nil {
		writePluginErr(w, r, err)
		return
	}
	rt.writeUpdatedInfo(w, st.ID, false)
}
