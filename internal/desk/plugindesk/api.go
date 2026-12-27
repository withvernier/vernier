package plugindesk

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
	"vernier/internal/runtimeconfig"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	// StateFilename is the 0600 ciphertext-only plugin state persistence file under Desk authRoot.
	StateFilename             = "plugins-state.json"
	maxPluginSecretBytes      = 16 << 10
	maxPluginRequestBodyBytes = 64 << 10
	pluginHealthTestTimeout   = 15 * time.Second
)

type (
	// RuntimeOptions configures a per-App plugindesk Runtime without global *App registries.
	RuntimeOptions struct {
		AuthRoot, RepoRoot, ProjectID, OperatorToken, MasterKey string
		IsRemote                                                bool
		PluginsConfig                                           *runtimeconfig.Plugins
		TelegramActions                                         TelegramDeskActions
		GitHubSink                                              GitHubSignalSink
		ConfluenceSink                                          ConfluenceSignalSink
		Discover                                                *plugins.DiscoverOptions
		Registry                                                *plugins.Registry
		SecretBox                                               *plugins.SecretBox
	}
	PluginConfigField struct {
		Key string `json:"key"`
		pluginapi.ConfigField
	}
	PluginSecretStatus struct {
		Configured bool   `json:"configured"`
		UpdatedAt  string `json:"updated_at,omitempty"`
	}
	PluginInfo struct {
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
			Fields []PluginConfigField `json:"fields"`
		} `json:"config_schema"`
		Config  map[string]any                `json:"config"`
		Secrets map[string]PluginSecretStatus `json:"secrets"`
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
	// Runtime owns per-project plugin registry state, AEAD secret persistence, and TelegramBridge lifecycle.
	Runtime struct {
		mu                           sync.Mutex
		reg                          *plugins.Registry
		discovered                   map[string]plugins.DiscoveredPlugin
		state                        map[string]*persistedPluginState
		secretBox                    *plugins.SecretBox
		statePath, scratchRoot       string
		projectID                    string
		hasCustomReg, closed         bool
		tgMu                         sync.Mutex
		tgActions                    TelegramDeskActions
		tgClientFactory              TelegramClientFactory
		tgBridge                     *TelegramBridge
		tgCleanup                    func(context.Context) error
		tgPollInterval, tgMaxBackoff time.Duration
		toolsBridge                  *plugins.ToolsBridge
		gh                           githubRuntimeState
		cf                           confluenceRuntimeState
	}
)

var (
	pluginOriginAPI = map[plugins.Origin]string{plugins.OriginBundled: "official", plugins.OriginUser: "local", plugins.OriginCustom: "custom", plugins.OriginRepoDeclared: "repo_declared"}
	pluginStateAPI  = map[plugins.PluginState]string{plugins.PluginStatePendingApproval: "pending_operator_approval", plugins.PluginStateDisabled: "disabled", plugins.PluginStatePausedDrift: "paused_drift", plugins.PluginStateDegradedOpen: "degraded"}
)

// OpenRuntime initializes a per-project Runtime, loads persisted ciphertext-only state,
// and auto-starts TelegramBridge when vrn-plugin-telegram is enabled and configured.
func OpenRuntime(opts RuntimeOptions) (*Runtime, error) {
	discoverOpts, projID := buildDiscoverOptions(opts), cmp.Or(strings.TrimSpace(opts.ProjectID), "local")
	pinsPath, scratchRoot, statePath := strings.TrimSpace(effectivePluginsConfig(opts).PinsFile), "", ""
	if root := strings.TrimSpace(opts.AuthRoot); root != "" {
		clean := filepath.Clean(root)
		scratchRoot, statePath, pinsPath = filepath.Join(clean, "plugins-scratch"), filepath.Join(clean, StateFilename), cmp.Or(pinsPath, filepath.Join(clean, "plugin-pins.json"))
	} else if home, _ := os.UserHomeDir(); pinsPath == "" && strings.TrimSpace(home) != "" {
		pinsPath = filepath.Join(home, ".vernier", "plugin-pins.json")
	}
	reg, secretBox, hasCustom := opts.Registry, opts.SecretBox, opts.Registry != nil
	if !hasCustom {
		var err error
		if secretBox == nil {
			secretBox, err = resolveSecretBox(opts)
		}
		var pinStore *plugins.PinStore
		if err == nil && pinsPath != "" {
			pinStore = plugins.NewPinStore(filepath.Clean(pinsPath))
		}
		if err == nil {
			reg, err = plugins.NewRegistry(plugins.RegistryOptions{Discover: discoverOpts, PinStore: pinStore, SecretBox: secretBox, ScratchRoot: scratchRoot, ProjectID: projID})
		}
		if err != nil {
			return nil, err
		}
	}
	rt := &Runtime{reg: reg, discovered: discoverPluginMap(discoverOpts), state: map[string]*persistedPluginState{}, secretBox: secretBox, statePath: statePath, scratchRoot: scratchRoot, projectID: projID, hasCustomReg: hasCustom, tgActions: opts.TelegramActions, gh: githubRuntimeState{sink: opts.GitHubSink}, cf: confluenceRuntimeState{sink: opts.ConfluenceSink}}
	if !hasCustom {
		loadPersistedState(rt)
	}
	rt.reconcileTelegramBridge()
	rt.reconcileGitHubBridge()
	rt.reconcileConfluenceBridge()
	return rt, nil
}
func (rt *Runtime) Registry() *plugins.Registry {
	if rt == nil {
		return nil
	}
	return rt.reg
}
func (rt *Runtime) SetTelegramActions(actions TelegramDeskActions) {
	if rt != nil {
		rt.mu.Lock()
		rt.tgActions = actions
		rt.mu.Unlock()
		rt.reconcileTelegramBridge()
	}
}
func (rt *Runtime) Close(ctx context.Context) error {
	if rt == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	rt.mu.Lock()
	rt.closed = true
	custom, reg := rt.hasCustomReg, rt.reg
	rt.mu.Unlock()
	err := cmp.Or(rt.stopTelegramBridge(ctx), rt.stopGitHubBridge(ctx), rt.stopConfluenceBridge(ctx))
	if !custom && reg != nil {
		err = cmp.Or(err, reg.Shutdown(ctx))
	}
	return err
}
func (rt *Runtime) MountMux(mux *http.ServeMux) {
	MountMux(mux, func() (*Runtime, error) {
		return rt, map[bool]error{true: errors.New("plugindesk: runtime is nil")}[rt == nil]
	})
}

// MountMux mounts all 9 operator-only /api/plugins/* routes on mux using a lazy runtime resolver.
func MountMux(mux *http.ServeMux, resolve func() (*Runtime, error)) {
	mux.HandleFunc("GET /api/plugins", func(w http.ResponseWriter, r *http.Request) {
		rt, err := resolve()
		if err != nil {
			writePluginErr(w, r, err)
			return
		}
		list := rt.reg.List()
		items := make([]PluginInfo, 0, len(list))
		for _, st := range list {
			items = append(items, rt.buildInfo(st))
		}
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"plugins": items})
	})
	mount := func(pat string, fn func(*Runtime, plugins.PluginStatus, http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pat, func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimSpace(r.PathValue("id"))
			if !isSafePluginSegment(id) {
				deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор плагина.")
				return
			}
			rt, err := resolve()
			if err != nil {
				writePluginErr(w, r, err)
				return
			}
			if st, found := rt.reg.Get(id); found {
				fn(rt, st, w, r)
			} else {
				deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Плагин не найден.")
			}
		})
	}
	mount("GET /api/plugins/{id}", func(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, _ *http.Request) {
		deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(st))
	})
	for pat, fn := range map[string]func(*Runtime, plugins.PluginStatus, http.ResponseWriter, *http.Request){
		"POST /api/plugins/{id}/enable": handleToggle, "POST /api/plugins/{id}/disable": handleToggle,
		"POST /api/plugins/{id}/trust": handleTrust, "POST /api/plugins/{id}/test": handleTest,
		"PATCH /api/plugins/{id}/config": handleConfigPatch, "PUT /api/plugins/{id}/secrets/{key}": handleSecret,
		"DELETE /api/plugins/{id}/secrets/{key}": handleSecret,
	} {
		mount(pat, fn)
	}
	mountToolsRoutes(mux, resolve)
}
func buildDiscoverOptions(opts RuntimeOptions) plugins.DiscoverOptions {
	if opts.Discover != nil {
		return *opts.Discover
	}
	cfg := effectivePluginsConfig(opts)
	out := plugins.DiscoverOptions{PluginsDir: strings.TrimSpace(cfg.Dir), RepoRoot: strings.TrimSpace(opts.RepoRoot)}
	if dir := strings.TrimSpace(cfg.CustomDir); dir != "" {
		if runtimeconfig.BoolValue(cfg.AllowCustom, !opts.IsRemote) {
			out.CustomDir = dir
		}
	}
	return out
}
func resolveSecretBox(opts RuntimeOptions) (*plugins.SecretBox, error) {
	if raw := cmp.Or(strings.TrimSpace(opts.MasterKey), strings.TrimSpace(os.Getenv("VRN_MASTER_KEY"))); raw != "" {
		c, err := security.ParseSecretCipherFromEnv(raw)
		if err != nil {
			return nil, err
		}
		return plugins.NewSecretBox(c)
	}
	if opts.IsRemote {
		return nil, nil
	}
	var key [security.SecretKeySize]byte
	if opts.OperatorToken != "" {
		key = sha256.Sum256([]byte("vernier:local-plugin-secrets:v1:" + opts.OperatorToken))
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
func loadPersistedState(rt *Runtime) {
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
func (rt *Runtime) mutateState(id string, fn func(*persistedPluginState)) {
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
func (rt *Runtime) writeUpdatedInfo(w http.ResponseWriter, id string, reconcile bool) {
	if reconcile {
		rt.reconcileTelegramIfMatch(id)
	}
	updated, _ := rt.reg.Get(id)
	deskkit.WriteJSON(w, http.StatusOK, rt.buildInfo(updated))
}
func handleToggle(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	enable := strings.HasSuffix(r.URL.Path, "/enable")
	err := map[bool]func(string) error{true: rt.reg.Enable, false: rt.reg.Disable}[enable](st.ID)
	if err != nil {
		writePluginErr(w, r, err)
		return
	}
	rt.mutateState(st.ID, func(s *persistedPluginState) { s.Enabled = enable })
	rt.writeUpdatedInfo(w, st.ID, true)
}
func handleTrust(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	var req struct {
		BinarySHA256     string `json:"binary_sha256,omitempty"`
		ToolSchemaSHA256 string `json:"tool_schema_sha256,omitempty"`
	}
	if !st.Executable || decodePluginJSON(r.Body, &req, true, true) != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный запрос доверия или неисполняемый плагин.")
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
	rt.writeUpdatedInfo(w, st.ID, false)
}
func handleTest(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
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
func handleConfigPatch(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	var rawMap map[string]any
	if decodePluginJSON(r.Body, &rawMap, false, false) != nil || rawMap == nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос конфигурации плагина.")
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
				deskkit.WriteSecurityError(w, r, http.StatusBadRequest, fmt.Sprintf("field %q is a secret; use PUT /api/plugins/%s/secrets/%s", k, st.ID, k))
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
	rt.writeUpdatedInfo(w, st.ID, true)
}
func handleSecret(rt *Runtime, st plugins.PluginStatus, w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if !isSafePluginSegment(key) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректное имя ключа секрета.")
		return
	}
	if r.Method == http.MethodDelete {
		if err := rt.reg.DeleteSecret(rt.projectID, st.ID, key); err != nil {
			writePluginErr(w, r, err)
			return
		}
		rt.mutateState(st.ID, func(s *persistedPluginState) { delete(s.Secrets, key) })
		rt.reconcileTelegramIfMatch(st.ID)
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "configured": false})
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if decodePluginJSON(r.Body, &req, false, true) != nil || req.Value == "" || len(req.Value) > maxPluginSecretBytes {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Требуется непустое значение секрета размером не более 16 КиБ.")
		return
	}
	rt.mu.Lock()
	manifest := rt.discovered[st.ID].Manifest
	rt.mu.Unlock()
	if manifest != nil && !slices.Contains(manifest.SecretKeys(), key) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, fmt.Sprintf("ключ %q не объявлен как секрет в manifest плагина", key))
		return
	}
	if err := rt.reg.SetSecret(rt.projectID, st.ID, key, req.Value); err != nil {
		writePluginErr(w, r, err)
		return
	}
	now := time.Now().UTC()
	if rt.secretBox != nil {
		if sealed, err := rt.secretBox.SealSecret(rt.projectID, st.ID, key, req.Value); err == nil {
			rt.mutateState(st.ID, func(s *persistedPluginState) {
				if s.Secrets == nil {
					s.Secrets = map[string]persistedPluginSecret{}
				}
				s.Secrets[key] = persistedPluginSecret{KeyID: sealed.KeyID, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext, UpdatedAt: now}
			})
		}
	}
	rt.reconcileTelegramIfMatch(st.ID)
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "configured": true, "updated_at": now.Format(time.RFC3339)})
}
func (rt *Runtime) reconcileTelegramIfMatch(id string) {
	if id == DefaultTelegramPluginID {
		rt.reconcileTelegramBridge()
	}
	rt.reconcileGitHubIfMatch(id)
	rt.reconcileConfluenceIfMatch(id)
}
func (rt *Runtime) buildInfo(st plugins.PluginStatus) PluginInfo {
	rt.mu.Lock()
	manifest, rawCfg := rt.discovered[st.ID].Manifest, map[string]any(nil)
	if cur := rt.state[st.ID]; cur != nil {
		rawCfg = cur.Config
	}
	cfgCopy := filterNonSecretConfig(rawCfg, manifest)
	rt.mu.Unlock()
	caps, secrets, fields := make([]string, 0, len(st.Capabilities)), map[string]PluginSecretStatus{}, []PluginConfigField{}
	for _, c := range st.Capabilities {
		caps = append(caps, string(c))
	}
	if list, err := rt.reg.ListSecretStatus(st.ID); err == nil {
		for _, s := range list {
			sec := PluginSecretStatus{Configured: s.Configured}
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
	info := PluginInfo{ID: st.ID, DisplayName: cmp.Or(strings.TrimSpace(st.Name), st.ID), Version: cmp.Or(strings.TrimSpace(st.Version), "0.0.0"), Origin: cmp.Or(pluginOriginAPI[st.Origin], "custom"), State: state, Enabled: st.Enabled, Capabilities: caps, SandboxMode: string(st.SandboxMode), Config: cfgCopy, Secrets: secrets}
	if manifest != nil {
		info.DisplayName, info.Description = cmp.Or(strings.TrimSpace(manifest.Name), info.DisplayName), strings.TrimSpace(manifest.Description)
		perms := manifest.Permissions
		info.Permissions = &perms
		for _, f := range manifest.ConfigSchema.Fields {
			f.Enum = slices.Clone(f.Enum)
			if f.Secret {
				f.Type, f.Default = "secret", nil
			}
			fields = append(fields, PluginConfigField{Key: f.Name, ConfigField: f})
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
	out, secretKeys := map[string]any{}, []string(nil)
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
		return map[bool]error{true: nil, false: err}[errors.Is(err, io.EOF) && optional]
	}
	return map[bool]error{true: nil, false: errors.New("trailing JSON data")}[dec.Decode(&extra) == io.EOF]
}
func writePluginErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, plugins.ErrPluginNotFound):
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Плагин не найден.")
	case errors.Is(err, plugins.ErrPluginDrifted), errors.Is(err, plugins.ErrPinMismatch), errors.Is(err, plugins.ErrSchemaDrift):
		deskkit.WriteSecurityError(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, plugins.ErrUntrustedPlugin), errors.Is(err, plugins.ErrPluginNotExecutable), errors.Is(err, plugins.ErrUnsafeBinary),
		errors.Is(err, pluginapi.ErrInvalidConfig), errors.Is(err, pluginapi.ErrInvalidConfigSchema):
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
	case errors.Is(err, plugins.ErrSecretBoxUnavailable), errors.Is(err, security.ErrMissingMasterKey), errors.Is(err, security.ErrInvalidSecretKey):
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Хранилище секретов плагинов недоступно: проверьте VRN_MASTER_KEY.")
	default:
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
	}
}
