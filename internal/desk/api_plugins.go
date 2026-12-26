package desk

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	maxPluginSecretBytes      = 16 << 10
	maxPluginRequestBodyBytes = 64 << 10
	pluginHealthTestTimeout   = 15 * time.Second
	pluginsStateFilename      = "plugins-state.json"
)

type (
	pluginAPIConfigField struct {
		Key string `json:"key"`
		pluginapi.ConfigField
	}
	pluginAPISecretStatus struct {
		Configured bool   `json:"configured"`
		UpdatedAt  string `json:"updated_at,omitempty"`
	}
	pluginAPIInfo struct {
		ID           string                 `json:"id"`
		DisplayName  string                 `json:"display_name"`
		Description  string                 `json:"description"`
		Version      string                 `json:"version"`
		Origin       string                 `json:"origin"`
		State        string                 `json:"state"`
		Enabled      bool                   `json:"enabled"`
		Capabilities []string               `json:"capabilities"`
		Permissions  *pluginapi.Permissions `json:"permissions,omitempty"`
		SandboxMode  string                 `json:"sandbox_mode,omitempty"`
		LatencyMS    *int64                 `json:"latency_ms,omitempty"`
		LastUsedAt   string                 `json:"last_used_at,omitempty"`
		Error        string                 `json:"error,omitempty"`
		ConfigSchema struct {
			Fields []pluginAPIConfigField `json:"fields"`
		} `json:"config_schema"`
		Config  map[string]any                   `json:"config"`
		Secrets map[string]pluginAPISecretStatus `json:"secrets"`
	}
	persistedPluginSecret struct {
		KeyID      string    `json:"key_id"`
		Nonce      []byte    `json:"nonce"`
		Ciphertext []byte    `json:"ciphertext"`
		UpdatedAt  time.Time `json:"updated_at"`
	}
	persistedPluginState struct {
		Enabled bool                             `json:"enabled,omitempty"`
		Config  map[string]any                   `json:"config,omitempty"`
		Secrets map[string]persistedPluginSecret `json:"secrets,omitempty"`
	}
	pluginAppRuntime struct {
		mu           sync.Mutex
		reg          *plugins.Registry
		discovered   map[string]plugins.DiscoveredPlugin
		state        map[string]*persistedPluginState
		secretBox    *plugins.SecretBox
		statePath    string
		projectID    string
		hasCustomReg bool
	}
)

var (
	pluginsRuntimeMu sync.Mutex
	pluginsRuntimes  = map[*App]*pluginAppRuntime{}
	pluginOriginAPI  = map[plugins.Origin]string{plugins.OriginBundled: "official", plugins.OriginUser: "local", plugins.OriginCustom: "custom", plugins.OriginRepoDeclared: "repo_declared"}
	pluginStateAPI   = map[plugins.PluginState]string{plugins.PluginStatePendingApproval: "pending_operator_approval", plugins.PluginStateDisabled: "disabled", plugins.PluginStatePausedDrift: "paused_drift", plugins.PluginStateDegradedOpen: "degraded"}
)

// SetTestPluginsRegistry binds a preconfigured plugins.Registry to a for tests or App wiring.
func SetTestPluginsRegistry(a *App, reg *plugins.Registry) {
	if a == nil {
		return
	}
	pluginsRuntimeMu.Lock()
	prev := pluginsRuntimes[a]
	if reg == nil {
		delete(pluginsRuntimes, a)
	} else {
		pluginsRuntimes[a] = &pluginAppRuntime{
			reg: reg, discovered: discoverPluginMap(buildPluginDiscoverOptions(a)), state: map[string]*persistedPluginState{},
			projectID: cmp.Or(strings.TrimSpace(projectIDForIdentity(a)), "local"), hasCustomReg: true,
		}
	}
	pluginsRuntimeMu.Unlock()
	if prev != nil && !prev.hasCustomReg && prev.reg != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = prev.reg.Shutdown(ctx)
		cancel()
	}
}

// ResetPluginsRegistry detaches any cached plugins.Registry for a and shuts down owned runtimes.
func ResetPluginsRegistry(a *App) { SetTestPluginsRegistry(a, nil) }

func registerPluginsMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/plugins", func(w http.ResponseWriter, r *http.Request) {
		if rt, ok := requirePluginRuntime(a, w, r); ok {
			list := rt.reg.List()
			items := make([]pluginAPIInfo, 0, len(list))
			for _, st := range list {
				items = append(items, rt.buildInfo(st))
			}
			deskkit.WriteJSON(w, http.StatusOK, map[string]any{"plugins": items})
		}
	})
	mount := func(pat string, fn func(*pluginAppRuntime, plugins.PluginStatus, http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pat, func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimSpace(r.PathValue("id"))
			if !isSafePluginSegment(id) {
				writeSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор плагина.")
				return
			}
			if rt, ok := requirePluginRuntime(a, w, r); ok {
				if st, found := rt.reg.Get(id); found {
					fn(rt, st, w, r)
				} else {
					writeSecurityError(w, r, http.StatusNotFound, "Плагин не найден.")
				}
			}
		})
	}
	mount("GET /api/plugins/{id}", func(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, _ *http.Request) {
		deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(st))
	})
	mount("POST /api/plugins/{id}/enable", handlePluginsToggle)
	mount("POST /api/plugins/{id}/disable", handlePluginsToggle)
	mount("POST /api/plugins/{id}/trust", handlePluginsTrust)
	mount("POST /api/plugins/{id}/test", handlePluginsTest)
	mount("PATCH /api/plugins/{id}/config", handlePluginsConfigPatch)
	mount("PUT /api/plugins/{id}/secrets/{key}", handlePluginsSecret)
	mount("DELETE /api/plugins/{id}/secrets/{key}", handlePluginsSecret)
}

func requirePluginRuntime(a *App, w http.ResponseWriter, r *http.Request) (*pluginAppRuntime, bool) {
	pluginsRuntimeMu.Lock()
	defer pluginsRuntimeMu.Unlock()
	if rt, ok := pluginsRuntimes[a]; ok {
		return rt, true
	}
	rt, err := initPluginAppRuntime(a)
	if err != nil {
		writePluginErr(w, r, err)
		return nil, false
	}
	pluginsRuntimes[a] = rt
	return rt, true
}

func initPluginAppRuntime(a *App) (*pluginAppRuntime, error) {
	opts := buildPluginDiscoverOptions(a)
	secretBox, err := resolvePluginSecretBox(a)
	if err != nil {
		return nil, err
	}
	root, pinsPath, scratchRoot, statePath := "", strings.TrimSpace(os.Getenv("VRN_PLUGIN_PINS_FILE")), "", ""
	if a != nil && strings.TrimSpace(a.authRoot) != "" {
		root = filepath.Clean(strings.TrimSpace(a.authRoot))
		scratchRoot, statePath, pinsPath = filepath.Join(root, "plugins-scratch"), filepath.Join(root, pluginsStateFilename), cmp.Or(pinsPath, filepath.Join(root, "plugin-pins.json"))
	} else if home, _ := os.UserHomeDir(); pinsPath == "" && strings.TrimSpace(home) != "" {
		pinsPath = filepath.Join(home, ".vernier", "plugin-pins.json")
	}
	var pinStore *plugins.PinStore
	if pinsPath != "" {
		pinStore = plugins.NewPinStore(filepath.Clean(pinsPath))
	}
	projID := cmp.Or(strings.TrimSpace(projectIDForIdentity(a)), "local")
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{Discover: opts, PinStore: pinStore, SecretBox: secretBox, ScratchRoot: scratchRoot, ProjectID: projID})
	if err != nil {
		return nil, err
	}
	rt := &pluginAppRuntime{reg: reg, discovered: discoverPluginMap(opts), state: map[string]*persistedPluginState{}, secretBox: secretBox, statePath: statePath, projectID: projID}
	loadPersistedPluginState(rt)
	return rt, nil
}

func buildPluginDiscoverOptions(a *App) plugins.DiscoverOptions {
	opts := plugins.DiscoverOptions{PluginsDir: strings.TrimSpace(os.Getenv("VRN_PLUGINS_DIR"))}
	if dir := strings.TrimSpace(os.Getenv("VRN_PLUGINS_CUSTOM_DIR")); dir != "" {
		allow := strings.ToLower(strings.TrimSpace(os.Getenv("VRN_PLUGINS_ALLOW_CUSTOM")))
		if !slices.Contains([]string{"0", "false", "no", "off"}, allow) && (a == nil || !credentials(a).IsRemote() || slices.Contains([]string{"1", "true", "yes", "on"}, allow)) {
			opts.CustomDir = dir
		}
	}
	if a != nil {
		if repo, ok := branchesFor(a).PrimaryRepo(); ok && strings.TrimSpace(repo.Path) != "" {
			opts.RepoRoot = strings.TrimSpace(repo.Path)
		} else if repo, ok := a.repos[a.project]; ok {
			opts.RepoRoot = strings.TrimSpace(repo.Path)
		}
	}
	return opts
}

func resolvePluginSecretBox(a *App) (*plugins.SecretBox, error) {
	if raw := strings.TrimSpace(os.Getenv("VRN_MASTER_KEY")); raw != "" {
		c, err := security.ParseSecretCipherFromEnv(raw)
		if err != nil {
			return nil, err
		}
		return plugins.NewSecretBox(c)
	}
	if a != nil && credentials(a).IsRemote() {
		return nil, nil
	}
	var key [security.SecretKeySize]byte
	if a != nil {
		key = sha256.Sum256([]byte("vernier:local-plugin-secrets:v1:" + credentials(a).OperatorToken()))
	} else {
		_, _ = io.ReadFull(rand.Reader, key[:])
	}
	c, err := security.NewSecretCipher(security.SecretKey{ID: "local", Key: key[:]})
	if err != nil {
		return nil, err
	}
	return plugins.NewSecretBox(c)
}

func discoverPluginMap(opts plugins.DiscoverOptions) map[string]plugins.DiscoveredPlugin {
	out := map[string]plugins.DiscoveredPlugin{}
	items, _ := plugins.Discover(opts)
	for _, it := range items {
		if prev, ok := out[it.ID]; !ok || !prev.Executable || it.Executable {
			out[it.ID] = it
		}
	}
	return out
}

func loadPersistedPluginState(rt *pluginAppRuntime) {
	data, err := os.ReadFile(rt.statePath)
	var file struct {
		Version int                              `json:"version"`
		Plugins map[string]*persistedPluginState `json:"plugins"`
	}
	if rt.statePath == "" || err != nil || json.Unmarshal(data, &file) != nil || (file.Version != 0 && file.Version != 1) {
		return
	}
	for id, st := range file.Plugins {
		if _, ok := rt.reg.Get(id); st == nil || !ok {
			continue
		}
		entry := &persistedPluginState{Secrets: map[string]persistedPluginSecret{}}
		for key, sec := range st.Secrets {
			if rt.secretBox == nil {
				break
			}
			if plain, sErr := rt.secretBox.OpenSecret(rt.projectID, id, key, security.EncryptedSecret{KeyID: sec.KeyID, Nonce: sec.Nonce, Ciphertext: sec.Ciphertext}); sErr == nil && rt.reg.SetSecret(rt.projectID, id, key, plain) == nil {
				entry.Secrets[key] = sec
			}
		}
		if safeCfg := filterNonSecretConfig(st.Config, rt.discovered[id].Manifest); len(safeCfg) > 0 && rt.reg.UpdateConfig(id, safeCfg) == nil {
			entry.Config = safeCfg
		}
		if st.Enabled {
			entry.Enabled = true
			_ = rt.reg.Enable(id)
		}
		rt.state[id] = entry
	}
}

func (rt *pluginAppRuntime) mutateState(id string, fn func(*persistedPluginState)) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.state[id] == nil {
		rt.state[id] = &persistedPluginState{}
	}
	fn(rt.state[id])
	if rt.statePath == "" {
		return
	}
	pluginsMap := make(map[string]*persistedPluginState, len(rt.state))
	for pid, st := range rt.state {
		pluginsMap[pid] = &persistedPluginState{Enabled: st.Enabled, Config: filterNonSecretConfig(st.Config, rt.discovered[pid].Manifest), Secrets: maps.Clone(st.Secrets)}
	}
	raw, err := json.MarshalIndent(map[string]any{"version": 1, "plugins": pluginsMap}, "", "  ")
	if err != nil || os.MkdirAll(filepath.Dir(rt.statePath), 0o700) != nil {
		return
	}
	if tmp, err := os.CreateTemp(filepath.Dir(rt.statePath), ".plugins-state-*.tmp"); err == nil {
		tmpPath := tmp.Name()
		_, wErr := tmp.Write(append(raw, '\n'))
		if cmp.Or(tmp.Chmod(0o600), wErr, tmp.Sync(), tmp.Close(), os.Rename(tmpPath, rt.statePath)) != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}
}

func handlePluginsToggle(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	enable := strings.HasSuffix(r.URL.Path, "/enable")
	err := rt.reg.Disable(st.ID)
	if enable {
		err = rt.reg.Enable(st.ID)
	}
	if err != nil {
		writePluginErr(w, r, err)
		return
	}
	rt.mutateState(st.ID, func(s *persistedPluginState) { s.Enabled = enable })
	updated, _ := rt.reg.Get(st.ID)
	deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(updated))
}

func handlePluginsTrust(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	var req struct {
		BinarySHA256     string `json:"binary_sha256,omitempty"`
		ToolSchemaSHA256 string `json:"tool_schema_sha256,omitempty"`
	}
	if !st.Executable || decodePluginJSON(r.Body, &req, true, true) != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный запрос доверия или неисполняемый плагин.")
		return
	}
	rt.mu.Lock()
	disc := rt.discovered[st.ID]
	rt.mu.Unlock()
	binSHA, schemaSHA, permsDigest, err := strings.ToLower(strings.TrimSpace(req.BinarySHA256)), strings.ToLower(strings.TrimSpace(req.ToolSchemaSHA256)), "", error(nil)
	if binSHA == "" {
		if disc.BinaryPath == "" {
			err = fmt.Errorf("%w: binary path unavailable for %s", plugins.ErrPluginNotExecutable, st.ID)
		} else {
			binSHA, err = plugins.ComputeFileSHA256(disc.BinaryPath)
		}
	}
	if err == nil && disc.Manifest != nil {
		if schemaSHA == "" {
			schemaSHA, _ = plugins.ComputeToolSchemaSHA256(*disc.Manifest)
		}
		permsDigest, _ = plugins.ComputePermissionsDigest(disc.Manifest.Permissions)
	}
	if err == nil {
		err = rt.reg.Trust(st.ID, plugins.TrustPin{PluginID: st.ID, Version: st.Version, BinarySHA256: binSHA, ToolSchemaSHA256: schemaSHA, PermissionsDigest: permsDigest})
	}
	if err != nil {
		writePluginErr(w, r, err)
		return
	}
	updated, _ := rt.reg.Get(st.ID)
	deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(updated))
}

func handlePluginsTest(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), pluginHealthTestTimeout)
	defer cancel()
	start := time.Now()
	res, testErr := rt.reg.TestHealth(ctx, st.ID)
	latency := time.Since(start).Milliseconds()
	if testErr != nil {
		detail, _ := plugins.SanitizeEgressText(testErr.Error())
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "status": "error", "latency_ms": latency, "detail": detail})
		return
	}
	status := cmp.Or(strings.TrimSpace(res.Status), pluginapi.HealthStatusOK)
	detail, _ := plugins.SanitizeEgressText(strings.TrimSpace(res.Message))
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"ok": status == pluginapi.HealthStatusOK, "status": status, "latency_ms": latency, "detail": detail})
}

func handlePluginsConfigPatch(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	var rawMap map[string]any
	if decodePluginJSON(r.Body, &rawMap, false, false) != nil || rawMap == nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос конфигурации плагина.")
		return
	}
	rt.mu.Lock()
	manifest, merged := rt.discovered[st.ID].Manifest, map[string]any{}
	if cur := rt.state[st.ID]; cur != nil && len(cur.Config) > 0 {
		merged = maps.Clone(cur.Config)
	}
	rt.mu.Unlock()
	patch := rawMap
	if inner, ok := rawMap["config"].(map[string]any); len(rawMap) == 1 && ok && (manifest == nil || !slices.ContainsFunc(manifest.ConfigSchema.Fields, func(f pluginapi.ConfigField) bool { return f.Name == "config" })) {
		patch = inner
	}
	if manifest != nil {
		for _, k := range manifest.SecretKeys() {
			if _, present := patch[k]; present {
				writeSecurityError(w, r, http.StatusBadRequest, fmt.Sprintf("field %q is a secret; use PUT /api/plugins/%s/secrets/%s", k, st.ID, k))
				return
			}
		}
	}
	for k, v := range patch {
		if v == nil {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	if err := rt.reg.UpdateConfig(st.ID, merged); err != nil {
		writePluginErr(w, r, err)
		return
	}
	rt.mutateState(st.ID, func(s *persistedPluginState) { s.Config = filterNonSecretConfig(merged, manifest) })
	updated, _ := rt.reg.Get(st.ID)
	deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(updated))
}

func handlePluginsSecret(rt *pluginAppRuntime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if !isSafePluginSegment(key) {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректное имя ключа секрета.")
		return
	}
	if r.Method == http.MethodDelete {
		if err := rt.reg.DeleteSecret(rt.projectID, st.ID, key); err != nil {
			writePluginErr(w, r, err)
			return
		}
		rt.mutateState(st.ID, func(s *persistedPluginState) { delete(s.Secrets, key) })
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "configured": false})
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if decodePluginJSON(r.Body, &req, false, true) != nil || req.Value == "" || len(req.Value) > maxPluginSecretBytes {
		writeSecurityError(w, r, http.StatusBadRequest, "Требуется непустое значение секрета размером не более 16 КиБ.")
		return
	}
	rt.mu.Lock()
	manifest := rt.discovered[st.ID].Manifest
	rt.mu.Unlock()
	if manifest != nil && !slices.Contains(manifest.SecretKeys(), key) {
		writeSecurityError(w, r, http.StatusBadRequest, fmt.Sprintf("ключ %q не объявлен как секрет в manifest плагина", key))
		return
	}
	if err := rt.reg.SetSecret(rt.projectID, st.ID, key, req.Value); err != nil {
		writePluginErr(w, r, err)
		return
	}
	now := time.Now().UTC()
	if rt.statePath != "" && rt.secretBox != nil {
		if sealed, err := rt.secretBox.SealSecret(rt.projectID, st.ID, key, req.Value); err == nil {
			rt.mutateState(st.ID, func(s *persistedPluginState) {
				if s.Secrets == nil {
					s.Secrets = map[string]persistedPluginSecret{}
				}
				s.Secrets[key] = persistedPluginSecret{KeyID: sealed.KeyID, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext, UpdatedAt: now}
			})
		}
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "configured": true, "updated_at": now.Format(time.RFC3339)})
}

func (rt *pluginAppRuntime) buildInfo(st plugins.PluginStatus) pluginAPIInfo {
	rt.mu.Lock()
	manifest := rt.discovered[st.ID].Manifest
	var rawCfg map[string]any
	if cur := rt.state[st.ID]; cur != nil {
		rawCfg = cur.Config
	}
	cfgCopy := filterNonSecretConfig(rawCfg, manifest)
	rt.mu.Unlock()
	caps, secrets, fields := make([]string, 0, len(st.Capabilities)), map[string]pluginAPISecretStatus{}, []pluginAPIConfigField{}
	for _, c := range st.Capabilities {
		caps = append(caps, string(c))
	}
	if list, err := rt.reg.ListSecretStatus(st.ID); err == nil {
		for _, s := range list {
			sec := pluginAPISecretStatus{Configured: s.Configured}
			if s.UpdatedAt != nil {
				sec.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
			}
			secrets[s.Key] = sec
		}
	}
	state := cmp.Or(pluginStateAPI[st.State], map[bool]string{true: "idle", false: "disabled"}[st.Enabled || st.State == plugins.PluginStateReady])
	if st.State == plugins.PluginStateReady && st.LastUsedAt != nil && st.LastError == "" {
		state = "running"
	}
	info := pluginAPIInfo{
		ID: st.ID, DisplayName: cmp.Or(strings.TrimSpace(st.Name), st.ID), Version: cmp.Or(strings.TrimSpace(st.Version), "0.0.0"),
		Origin: cmp.Or(pluginOriginAPI[st.Origin], "custom"), State: state, Enabled: st.Enabled, Capabilities: caps,
		SandboxMode: string(st.SandboxMode), Config: cfgCopy, Secrets: secrets,
	}
	if manifest != nil {
		info.DisplayName, info.Description = cmp.Or(strings.TrimSpace(manifest.Name), info.DisplayName), strings.TrimSpace(manifest.Description)
		perms := manifest.Permissions
		info.Permissions = &perms
		for _, f := range manifest.ConfigSchema.Fields {
			f.Enum = slices.Clone(f.Enum)
			if f.Secret {
				f.Type, f.Default = "secret", nil
			}
			fields = append(fields, pluginAPIConfigField{Key: f.Name, ConfigField: f})
		}
	}
	info.ConfigSchema.Fields = fields
	if st.LastUsedAt != nil || st.LatencyMS > 0 {
		lat := st.LatencyMS
		info.LatencyMS = &lat
		if st.LastUsedAt != nil {
			info.LastUsedAt = st.LastUsedAt.UTC().Format(time.RFC3339)
		}
	}
	if errTxt := strings.TrimSpace(st.LastError); errTxt != "" {
		info.Error, _ = plugins.SanitizeEgressText(errTxt)
	}
	return info
}

func filterNonSecretConfig(cfg map[string]any, m *pluginapi.Manifest) map[string]any {
	out := map[string]any{}
	var secretKeys []string
	if m != nil {
		secretKeys = m.SecretKeys()
	}
	for k, v := range cfg {
		if !slices.Contains(secretKeys, k) {
			out[k] = v
		}
	}
	return out
}

func isSafePluginSegment(s string) bool {
	return s != "" && len(s) <= 128 && !strings.Contains(s, "..") && !strings.ContainsAny(s, "/\\ \t\r\n\x00")
}

func decodePluginJSON(body io.Reader, dst any, optional, disallowUnknown bool) error {
	if body == nil {
		return map[bool]error{true: nil, false: errors.New("empty body")}[optional]
	}
	dec := json.NewDecoder(io.LimitReader(body, maxPluginRequestBodyBytes))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	var extra any
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) && optional {
			return nil
		}
		return err
	}
	if dec.Decode(&extra) != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func writePluginErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, plugins.ErrPluginNotFound):
		writeSecurityError(w, r, http.StatusNotFound, "Плагин не найден.")
	case errors.Is(err, plugins.ErrPluginDrifted), errors.Is(err, plugins.ErrPinMismatch), errors.Is(err, plugins.ErrSchemaDrift):
		writeSecurityError(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, plugins.ErrUntrustedPlugin), errors.Is(err, plugins.ErrPluginNotExecutable), errors.Is(err, plugins.ErrUnsafeBinary),
		errors.Is(err, pluginapi.ErrInvalidConfig), errors.Is(err, pluginapi.ErrInvalidConfigSchema):
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
	case errors.Is(err, plugins.ErrSecretBoxUnavailable), errors.Is(err, security.ErrMissingMasterKey), errors.Is(err, security.ErrInvalidSecretKey):
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище секретов плагинов недоступно: проверьте VRN_MASTER_KEY.")
	default:
		writeSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
	}
}
