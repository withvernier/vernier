package deskcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/plugins"
	"vernier/internal/runtimeconfig"
)

const (
	maxPluginArgsBytes     = 1 << 20  // 1 MiB
	maxPluginResponseBytes = 64 << 20 // 64 MiB
)

// PluginDiscoverOptionsFunc resolves local discovery options for `vrn agent plugin list` fallback.
var PluginDiscoverOptionsFunc = defaultPluginDiscoverOptions

// PluginCallOptions configures `vrn agent plugin call`.
type PluginCallOptions struct {
	PluginID       string
	ToolName       string
	Args           string
	ArgsFile       string
	ApprovalDigest string
}

// PluginSourcesOptions configures `vrn agent plugin sources`.
type PluginSourcesOptions struct {
	PluginID string
	Prefix   string
	Cursor   string
	Limit    int
}

// PluginFetchOptions configures `vrn agent plugin fetch`.
type PluginFetchOptions struct {
	PluginID string
	URI      string
	MaxBytes int64
}

type pluginHTTPError struct {
	status int
	method string
	path   string
	reason string
}

func (e pluginHTTPError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("%s %s: HTTP %d (%s)", e.method, e.path, e.status, e.reason)
	}
	return fmt.Sprintf("%s %s: HTTP %d", e.method, e.path, e.status)
}

func defaultPluginDiscoverOptions() plugins.DiscoverOptions {
	opts := plugins.DiscoverOptions{}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{}); err == nil {
		opts.PluginsDir = strings.TrimSpace(snap.Config.Plugins.Dir)
		if customDir := strings.TrimSpace(snap.Config.Plugins.CustomDir); customDir != "" && runtimeconfig.BoolValue(snap.Config.Plugins.AllowCustom, true) {
			opts.CustomDir = customDir
		}
	}
	if wd, err := os.Getwd(); err == nil {
		opts.RepoRoot = wd
	}
	return opts
}

func validatePluginID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\?#% \t\r\n\x00") {
		return "", fmt.Errorf("некорректный идентификатор плагина %q", raw)
	}
	return id, nil
}

// RunPluginList lists agent-visible plugins via GET /api/agent/plugins with a
// sanitized local read-only discovery fallback when running locally without that endpoint.
func RunPluginList(c deskclient.Client, ctx context.Context, showAll bool) (object, error) {
	raw, err := doPluginBridgeRaw(ctx, c, http.MethodGet, "/api/agent/plugins", nil)
	if err == nil {
		return decodePluginListPayload(raw)
	}
	if shouldFallbackPluginDiscovery(c, err) {
		return discoverAgentPluginList(showAll)
	}
	return nil, err
}

func shouldFallbackPluginDiscovery(c deskclient.Client, err error) bool {
	if c.IsRemote() || errors.Is(err, deskclient.ErrUnauthorized) {
		return false
	}
	var httpErr pluginHTTPError
	if errors.As(err, &httpErr) && httpErr.status == http.StatusNotFound {
		return true
	}
	return errors.Is(err, deskclient.ErrNoLiveDesk) || deskclient.IsConnectionRefused(err)
}

func decodePluginListPayload(raw []byte) (object, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return object{"plugins": []any{}}, nil
	}
	if trimmed[0] == '[' {
		var list []any
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, errors.New("не удалось прочитать ответ Vernier")
		}
		return object{"plugins": list}, nil
	}
	var out object
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

func discoverAgentPluginList(showAll bool) (object, error) {
	opts := PluginDiscoverOptionsFunc()
	if !showAll {
		opts.RepoRoot = ""
	}
	discovered, err := plugins.Discover(opts)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(discovered))
	for _, d := range discovered {
		if !showAll && d.Origin == plugins.OriginRepoDeclared {
			continue
		}
		item := object{
			"id":         d.ID,
			"origin":     string(d.Origin),
			"executable": d.Executable,
		}
		if d.Version != "" {
			item["version"] = d.Version
		}
		if d.Manifest != nil {
			if name := strings.TrimSpace(d.Manifest.Name); name != "" {
				item["display_name"] = name
			}
			caps := make([]string, 0, len(d.Manifest.Capabilities))
			for _, capName := range d.Manifest.Capabilities {
				caps = append(caps, string(capName))
			}
			item["capabilities"] = caps
		}
		items = append(items, item)
	}
	return object{
		"plugins": items,
		"source":  "local_discovery",
	}, nil
}

// RunPluginTools calls GET /api/agent/plugins/{id}/tools.
func RunPluginTools(c deskclient.Client, ctx context.Context, pluginID string) (object, error) {
	id, err := validatePluginID(pluginID)
	if err != nil {
		return nil, err
	}
	reqPath := "/api/agent/plugins/" + url.PathEscape(id) + "/tools"
	return doPluginBridgeObject(ctx, c, http.MethodGet, reqPath, nil)
}

// RunPluginCall calls POST /api/agent/plugins/{id}/tools/call.
func RunPluginCall(c deskclient.Client, ctx context.Context, opts PluginCallOptions, in io.Reader) (object, error) {
	id, err := validatePluginID(opts.PluginID)
	if err != nil {
		return nil, err
	}
	toolName := strings.TrimSpace(opts.ToolName)
	if toolName == "" {
		return nil, errors.New("использование: vrn agent plugin call <PLUGIN_ID> <TOOL_NAME> [-args JSON | -args-file PATH] [-approval-digest SHA256]")
	}
	argsMap, err := parsePluginCallArgs(opts.Args, opts.ArgsFile, in)
	if err != nil {
		return nil, err
	}
	body := object{"name": toolName}
	if argsMap != nil {
		body["arguments"] = argsMap
	}
	if digest := strings.TrimSpace(opts.ApprovalDigest); digest != "" {
		body["bound_approval_digest"] = digest
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	reqPath := "/api/agent/plugins/" + url.PathEscape(id) + "/tools/call"
	return doPluginBridgeObject(ctx, c, http.MethodPost, reqPath, payload)
}

func parsePluginCallArgs(rawArgs, argsFile string, in io.Reader) (map[string]any, error) {
	hasRaw := strings.TrimSpace(rawArgs) != ""
	hasFile := strings.TrimSpace(argsFile) != ""
	if hasRaw && hasFile {
		return nil, errors.New("укажите только один источник аргументов: -args или -args-file")
	}
	if !hasRaw && !hasFile {
		return nil, nil
	}
	var data []byte
	var err error
	if hasFile {
		data, err = readBoundedFile(strings.TrimSpace(argsFile), maxPluginArgsBytes)
	} else if strings.TrimSpace(rawArgs) == "-" {
		if in == nil {
			return nil, errors.New("пустой stdin для -args -")
		}
		data, err = readBoundedReader(in, maxPluginArgsBytes)
	} else {
		data = []byte(rawArgs)
		if len(data) > maxPluginArgsBytes {
			err = fmt.Errorf("аргументы превышают лимит %d байт", maxPluginArgsBytes)
		}
	}
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("аргументы инструмента должны быть JSON-объектом")
	}
	if trimmed[0] != '{' {
		return nil, errors.New("аргументы инструмента должны быть JSON-объектом")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("некорректный JSON аргументов инструмента: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("некорректный JSON аргументов инструмента: лишние данные после объекта")
	}
	return parsed, nil
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("чтение файла аргументов %q: %w", path, err)
	}
	defer f.Close()
	return readBoundedReader(f, limit)
}

func readBoundedReader(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("аргументы превышают лимит %d байт", limit)
	}
	return data, nil
}

// RunPluginSources calls GET /api/agent/plugins/{id}/sources.
func RunPluginSources(c deskclient.Client, ctx context.Context, opts PluginSourcesOptions) (object, error) {
	id, err := validatePluginID(opts.PluginID)
	if err != nil {
		return nil, err
	}
	if opts.Limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	q := url.Values{}
	if p := strings.TrimSpace(opts.Prefix); p != "" {
		q.Set("prefix", p)
	}
	if cur := strings.TrimSpace(opts.Cursor); cur != "" {
		q.Set("cursor", cur)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	reqPath := "/api/agent/plugins/" + url.PathEscape(id) + "/sources"
	if enc := q.Encode(); enc != "" {
		reqPath += "?" + enc
	}
	return doPluginBridgeObject(ctx, c, http.MethodGet, reqPath, nil)
}

// RunPluginFetch calls POST /api/agent/plugins/{id}/sources/fetch.
func RunPluginFetch(c deskclient.Client, ctx context.Context, opts PluginFetchOptions) (object, error) {
	id, err := validatePluginID(opts.PluginID)
	if err != nil {
		return nil, err
	}
	uri := strings.TrimSpace(opts.URI)
	if uri == "" {
		return nil, errors.New("использование: vrn agent plugin fetch <PLUGIN_ID> <URI> [-max-bytes N]")
	}
	if opts.MaxBytes < 0 {
		return nil, errors.New("значение -max-bytes должно быть >= 0")
	}
	body := object{"uri": uri}
	if opts.MaxBytes > 0 {
		body["max_bytes"] = opts.MaxBytes
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	reqPath := "/api/agent/plugins/" + url.PathEscape(id) + "/sources/fetch"
	return doPluginBridgeObject(ctx, c, http.MethodPost, reqPath, payload)
}

func doPluginBridgeObject(ctx context.Context, c deskclient.Client, method, reqPath string, payload []byte) (object, error) {
	raw, err := doPluginBridgeRaw(ctx, c, method, reqPath, payload)
	if err != nil {
		return nil, err
	}
	var out object
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

func doPluginBridgeRaw(ctx context.Context, c deskclient.Client, method, reqPath string, payload []byte) ([]byte, error) {
	res, err := c.DoDesk(ctx, method, reqPath, payload, "")
	if err != nil {
		return nil, deskclient.UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	reason, authErr := deskclient.InspectAuthStatus(res, method, reqPath, c.IsRemote())
	if authErr != nil {
		return nil, authErr
	}
	if res.StatusCode != http.StatusOK {
		if reason == "" && res.StatusCode != http.StatusForbidden {
			reason = deskclient.RefusalReason(res)
		}
		return nil, pluginHTTPError{
			status: res.StatusCode,
			method: method,
			path:   reqPath,
			reason: reason,
		}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxPluginResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", deskclient.ErrTemporary, err)
	}
	if len(raw) > maxPluginResponseBytes {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return raw, nil
}
