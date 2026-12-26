package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

var errPluginDeskOffline = errors.New("vrn-desk is offline")

func init() {
	if !slices.Contains(publicRootCommands, "plugin") {
		publicRootCommands = append(publicRootCommands, "plugin")
	}
}

type PluginCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *PluginCmd) Run(env *ctxRunEnv) error { return runPluginCommandEnv(env, c.Args) }

func isPluginOfflineCommand(args []string) bool {
	return len(args) == 0 || agentcli.WantsHelp(args) || slices.Contains([]string{"install", "remove", "doctor", "init", "help"}, strings.ToLower(strings.TrimSpace(args[0])))
}

type pluginConfigField struct {
	Key      string `json:"key,omitempty"`
	Name     string `json:"name,omitempty"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
	Default  any    `json:"default,omitempty"`
}

func (f pluginConfigField) effectiveKey() string {
	return cmp.Or(strings.TrimSpace(f.Key), strings.TrimSpace(f.Name))
}
func (f pluginConfigField) isSecret() bool {
	return f.Secret || strings.EqualFold(strings.TrimSpace(f.Type), "secret")
}

type pluginConfigSchema struct {
	Fields []pluginConfigField `json:"fields,omitempty"`
}

type pluginSecretStatus struct {
	Configured bool   `json:"configured"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

type pluginInfo struct {
	ID           string                        `json:"id"`
	DisplayName  string                        `json:"display_name,omitempty"`
	Version      string                        `json:"version,omitempty"`
	Origin       string                        `json:"origin,omitempty"`
	State        string                        `json:"state,omitempty"`
	Enabled      bool                          `json:"enabled"`
	Capabilities []string                      `json:"capabilities,omitempty"`
	Permissions  *pluginapi.Permissions        `json:"permissions,omitempty"`
	SandboxMode  string                        `json:"sandbox_mode,omitempty"`
	LatencyMS    *int64                        `json:"latency_ms,omitempty"`
	Error        string                        `json:"error,omitempty"`
	ConfigSchema pluginConfigSchema            `json:"config_schema,omitempty"`
	Config       map[string]any                `json:"config,omitempty"`
	Secrets      map[string]pluginSecretStatus `json:"secrets,omitempty"`
	Manifest     *pluginapi.Manifest           `json:"manifest,omitempty"`
}

type pluginHealthTestResult struct {
	OK        bool   `json:"ok"`
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail,omitempty"`
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string     { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error { *s = append(*s, v); return nil }

func runPluginCommandEnv(env *ctxRunEnv, args []string) error {
	if len(args) == 0 || agentcli.WantsHelp(args) || strings.EqualFold(strings.TrimSpace(args[0]), "help") {
		_, err := fmt.Fprintln(env.out, "Usage: vrn plugin <list|status|inspect|enable|disable|trust|test|config|secret|install|remove|doctor|init> [flags]")
		return err
	}
	sub, tail := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	handlers := map[string]func(*ctxRunEnv, []string) error{
		"list": runPluginList, "status": runPluginStatus, "inspect": runPluginInspect,
		"enable":  func(e *ctxRunEnv, a []string) error { return runPluginAction(e, "enable", a) },
		"disable": func(e *ctxRunEnv, a []string) error { return runPluginAction(e, "disable", a) },
		"trust":   func(e *ctxRunEnv, a []string) error { return runPluginAction(e, "trust", a) },
		"test":    runPluginTest, "config": runPluginConfig, "secret": runPluginSecret,
		"install": runPluginInstall, "remove": runPluginRemove, "doctor": runPluginDoctor, "init": runPluginInit,
	}
	if fn, ok := handlers[sub]; ok {
		return fn(env, tail)
	}
	return fmt.Errorf("unknown subcommand vrn plugin %q", sub)
}

func runPluginList(env *ctxRunEnv, args []string) error {
	fs := newDiscardFlagSet("plugin list")
	showAll, asJSON := fs.Bool("all", false, ""), fs.Bool("json", false, "")
	pos, err := parsePluginFlags(fs, args, map[string]bool{"all": true, "json": true})
	if err != nil || len(pos) > 0 {
		return errors.New("usage: vrn plugin list [--all] [--json]")
	}
	raw, err := callDeskOperatorPlugin(env, http.MethodGet, "/api/plugins", nil, 15*time.Second)
	if err != nil {
		if !env.target.Remote && (errors.Is(err, deskclient.ErrNoLiveDesk) || errors.Is(err, errPluginDeskOffline)) {
			items, discErr := discoverLocalPluginInfos(*showAll)
			if discErr != nil {
				return discErr
			}
			if *asJSON {
				return writeMarshaledJSON(env.out, map[string]any{"plugins": items, "offline": true})
			}
			return writePluginTable(env.out, items)
		}
		return err
	}
	items, err := decodePluginList(raw)
	if err != nil {
		return err
	}
	if !*showAll {
		items = slices.DeleteFunc(items, func(it pluginInfo) bool { return it.Origin == string(plugins.OriginRepoDeclared) })
	}
	if *asJSON {
		return writeMarshaledJSON(env.out, map[string]any{"plugins": items})
	}
	return writePluginTable(env.out, items)
}

func runPluginStatus(env *ctxRunEnv, args []string) error {
	asJSON, pos, err := parseJSONPos("plugin status", args, 0, 1, "usage: vrn plugin status [<id>] [--json]")
	if err != nil {
		return err
	}
	reqPath := "/api/plugins"
	if len(pos) == 1 {
		reqPath += "/" + url.PathEscape(strings.TrimSpace(pos[0]))
	}
	raw, err := callDeskOperatorPlugin(env, http.MethodGet, reqPath, nil, 15*time.Second)
	if err != nil || asJSON {
		return cmp.Or(err, writePrettyJSON(env.out, raw))
	}
	if len(pos) == 0 {
		items, err := decodePluginList(raw)
		return cmp.Or(err, writePluginTable(env.out, items))
	}
	info, err := decodePluginInfo(raw)
	return cmp.Or(err, writePluginStatusSummary(env.out, sanitizePluginInfo(info)))
}

func runPluginInspect(env *ctxRunEnv, args []string) error {
	asJSON, pos, err := parseJSONPos("plugin inspect", args, 1, 1, "usage: vrn plugin inspect <id> [--json]")
	if err != nil {
		return err
	}
	info, err := fetchPluginInfo(env, strings.TrimSpace(pos[0]))
	if err != nil {
		return err
	}
	safe := sanitizePluginInfo(info)
	if asJSON {
		return writeMarshaledJSON(env.out, safe)
	}
	return writePluginInspectSummary(env.out, safe)
}

func runPluginAction(env *ctxRunEnv, action string, args []string) error {
	asJSON, pos, err := parseJSONPos("plugin "+action, args, 1, 1, fmt.Sprintf("usage: vrn plugin %s <id> [--json]", action))
	if err != nil {
		return err
	}
	id := strings.TrimSpace(pos[0])
	raw, err := callDeskOperatorPlugin(env, http.MethodPost, "/api/plugins/"+url.PathEscape(id)+"/"+action, nil, 15*time.Second)
	if err != nil || asJSON {
		return cmp.Or(err, writePrettyJSON(env.out, raw))
	}
	if info, err := decodePluginInfo(raw); err == nil && info.ID != "" {
		_, err = fmt.Fprintf(env.out, "plugin %s: %s (state=%s)\n", info.ID, action, cmp.Or(strings.TrimSpace(info.State), "-"))
		return err
	}
	_, err = fmt.Fprintf(env.out, "plugin %s: %s\n", id, action)
	return err
}

func runPluginTest(env *ctxRunEnv, args []string) error {
	fs := newDiscardFlagSet("plugin test")
	timeout, asJSON := fs.Duration("timeout", 10*time.Second, ""), fs.Bool("json", false, "")
	pos, err := parsePluginFlags(fs, args, map[string]bool{"json": true})
	if err != nil || len(pos) != 1 || *timeout <= 0 {
		return errors.New("usage: vrn plugin test <id> [--timeout 10s] [--json]")
	}
	id := strings.TrimSpace(pos[0])
	raw, err := callDeskOperatorPlugin(env, http.MethodPost, "/api/plugins/"+url.PathEscape(id)+"/test", nil, *timeout)
	if err != nil {
		return err
	}
	var res pluginHealthTestResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("decode test result: %w", err)
	}
	status := cmp.Or(strings.TrimSpace(res.Status), map[bool]string{true: "ok", false: "error"}[res.OK])
	if *asJSON {
		_ = writePrettyJSON(env.out, raw)
	} else {
		detail := ""
		if d := strings.TrimSpace(res.Detail); d != "" {
			detail = " - " + d
		}
		_, _ = fmt.Fprintf(env.out, "%s: %s (%dms)%s\n", id, status, res.LatencyMS, detail)
	}
	if !res.OK {
		return fmt.Errorf("plugin %q health test failed (%s)", id, status)
	}
	return nil
}

func runPluginConfig(env *ctxRunEnv, args []string) error {
	fs := newDiscardFlagSet("plugin config")
	var sets, unsets stringSliceFlag
	fs.Var(&sets, "set", "")
	fs.Var(&unsets, "unset", "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parsePluginFlags(fs, args, map[string]bool{"json": true})
	if err != nil || len(pos) != 1 {
		return errors.New("usage: vrn plugin config <id> [--set k=v ...] [--unset k ...] [--json]")
	}
	id := strings.TrimSpace(pos[0])
	info, err := fetchPluginInfo(env, id)
	if err != nil {
		return err
	}
	if len(sets) == 0 && len(unsets) == 0 {
		safe := sanitizePluginInfo(info)
		if *asJSON {
			return writeMarshaledJSON(env.out, map[string]any{"id": id, "config": safe.Config})
		}
		return writePluginConfigLines(env.out, safe.Config)
	}
	patch, err := buildPluginConfigPatch(id, info, sets, unsets)
	if err != nil {
		return err
	}
	raw, err := callDeskOperatorPlugin(env, http.MethodPatch, "/api/plugins/"+url.PathEscape(id)+"/config", patch, 15*time.Second)
	if err != nil {
		return err
	}
	if updated, err := decodePluginInfo(raw); err == nil {
		safe := sanitizePluginInfo(updated)
		if *asJSON {
			return writeMarshaledJSON(env.out, safe)
		}
		return writePluginConfigLines(env.out, safe.Config)
	}
	return writePrettyJSON(env.out, raw)
}

func buildPluginConfigPatch(id string, info pluginInfo, sets, unsets []string) (map[string]any, error) {
	secretKeys, fieldTypes := collectPluginSchemaMeta(info)
	patch := make(map[string]any, len(sets)+len(unsets))
	for _, entry := range sets {
		k, v, ok := strings.Cut(entry, "=")
		if k = strings.TrimSpace(k); !ok || k == "" {
			return nil, fmt.Errorf("invalid --set %q (expected key=value)", entry)
		}
		if secretKeys[k] {
			return nil, fmt.Errorf("field %q is a secret; use 'vrn plugin secret %s set %s'", k, id, k)
		}
		val, err := coerceConfigValue(v, fieldTypes[k])
		if err != nil {
			return nil, fmt.Errorf("invalid value for %q: %w", k, err)
		}
		patch[k] = val
	}
	for _, rawKey := range unsets {
		k := strings.TrimSpace(rawKey)
		if k == "" {
			return nil, errors.New("--unset requires a non-empty key")
		}
		if secretKeys[k] {
			return nil, fmt.Errorf("field %q is a secret; use 'vrn plugin secret %s delete %s'", k, id, k)
		}
		patch[k] = nil
	}
	return patch, nil
}

func runPluginSecret(env *ctxRunEnv, args []string) error {
	if len(args) < 2 || agentcli.WantsHelp(args) {
		return errors.New("usage: vrn plugin secret <id> <set <key> [--stdin] | delete <key> | list> [--json]")
	}
	id, action, tail := strings.TrimSpace(args[0]), strings.ToLower(strings.TrimSpace(args[1])), args[2:]
	switch action {
	case "set":
		return runPluginSecretSet(env, id, tail)
	case "delete":
		asJSON, pos, err := parseJSONPos("plugin secret delete", tail, 1, 1, "usage: vrn plugin secret <id> delete <key> [--json]")
		if err != nil {
			return err
		}
		key := strings.TrimSpace(pos[0])
		raw, err := callDeskOperatorPlugin(env, http.MethodDelete, "/api/plugins/"+url.PathEscape(id)+"/secrets/"+url.PathEscape(key), nil, 15*time.Second)
		if err != nil {
			return err
		}
		if asJSON {
			if len(bytes.TrimSpace(raw)) == 0 {
				return writeMarshaledJSON(env.out, map[string]any{"id": id, "key": key, "deleted": true})
			}
			return writePrettyJSON(env.out, raw)
		}
		_, err = fmt.Fprintf(env.out, "secret %s/%s deleted\n", id, key)
		return err
	case "list":
		asJSON, _, err := parseJSONPos("plugin secret list", tail, 0, 0, "usage: vrn plugin secret <id> list [--json]")
		if err != nil {
			return err
		}
		info, err := fetchPluginInfo(env, id)
		if err != nil {
			return err
		}
		statuses := collectSecretStatuses(info)
		if asJSON {
			return writeMarshaledJSON(env.out, map[string]any{"id": id, "secrets": statuses})
		}
		return writePluginSecretsSummary(env.out, statuses)
	}
	return fmt.Errorf("unknown secret action %q (available: set, delete, list)", action)
}

func runPluginSecretSet(env *ctxRunEnv, id string, args []string) error {
	fs := newDiscardFlagSet("plugin secret set")
	fromStdin, asJSON := fs.Bool("stdin", false, ""), fs.Bool("json", false, "")
	pos, err := parsePluginFlags(fs, args, map[string]bool{"stdin": true, "json": true})
	if err != nil || len(pos) > 1 {
		return errors.New("refusing secret value passed via CLI flags or arguments (shell history / ps leak risk); use --stdin or interactive prompt")
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return errors.New("usage: vrn plugin secret <id> set <key> [--stdin] [--json]")
	}
	key := strings.TrimSpace(pos[0])
	if env.in == nil {
		return errors.New("stdin reader is unavailable")
	}
	var rawVal string
	if *fromStdin {
		b, err := io.ReadAll(io.LimitReader(env.in, (64<<10)+1))
		if err != nil || len(b) > 64<<10 {
			return cmp.Or(err, errors.New("secret value exceeds 64 KiB limit"))
		}
		rawVal = string(b)
	} else {
		if env.errOut != nil {
			_, _ = fmt.Fprintf(env.errOut, "Enter secret for %s/%s: ", id, key)
		}
		line, err := bufio.NewReader(io.LimitReader(env.in, 64<<10)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		rawVal = line
	}
	val := strings.TrimRight(rawVal, "\r\n")
	if val == "" {
		return errors.New("secret value must not be empty")
	}
	raw, err := callDeskOperatorPlugin(env, http.MethodPut, "/api/plugins/"+url.PathEscape(id)+"/secrets/"+url.PathEscape(key), map[string]string{"value": val}, 15*time.Second)
	if err != nil || *asJSON {
		return cmp.Or(err, writePrettyJSON(env.out, raw))
	}
	_, err = fmt.Fprintf(env.out, "secret %s/%s configured\n", id, key)
	return err
}

func fetchPluginInfo(env *ctxRunEnv, id string) (pluginInfo, error) {
	raw, err := callDeskOperatorPlugin(env, http.MethodGet, "/api/plugins/"+url.PathEscape(id), nil, 15*time.Second)
	if err != nil {
		return pluginInfo{}, err
	}
	return decodePluginInfo(raw)
}

func callDeskOperatorPlugin(env *ctxRunEnv, method, reqPath string, payload any, timeout time.Duration) ([]byte, error) {
	ctx := cmp.Or(env.ctx, context.Background())
	var reqBody []byte
	if payload != nil {
		var err error
		if reqBody, err = json.Marshal(payload); err != nil {
			return nil, err
		}
	}
	if env.target.Remote {
		c, err := env.deskClient("operator")
		if err != nil {
			return nil, err
		}
		c.HTTP.Timeout = timeout
		defer c.HTTP.CloseIdleConnections()
		res, err := c.DoDesk(ctx, method, reqPath, reqBody, "")
		if err != nil {
			return nil, fmt.Errorf("request %s %s%s: %w", method, c.EffectiveBaseURL(), reqPath, deskclient.UnwrapProjectIsolationError(err))
		}
		return readPluginHTTPResponse(res)
	}
	if env.targetErr != nil && !env.portExplicit {
		return nil, env.targetErr
	}
	origin := deskclient.LocalBaseURL(env.port)
	tr, err := deskclient.BuildHTTPTransport(env.target.CACert)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: timeout, Transport: tr}
	tokens := loadOperatorTokenCandidates(env.port, probeDataDirFromContext(ctx))
	for _, cand := range []string{env.rawToken, env.target.Token, os.Getenv("VRN_OPERATOR_TOKEN")} {
		if tok := strings.TrimSpace(cand); tok != "" && !slices.Contains(tokens, tok) {
			tokens = append([]string{tok}, tokens...)
		}
	}
	if len(tokens) == 0 {
		return nil, errors.New("operator token for vrn-desk not found (run 'vrn desk start')")
	}
	var lastErr error
	for _, tok := range tokens {
		req, err := http.NewRequestWithContext(ctx, method, origin+reqPath, bytes.NewReader(reqBody))
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer "+tok)
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %s: %v", errPluginDeskOffline, method, origin+reqPath, err)
		}
		body, respErr := readPluginHTTPResponse(res)
		if respErr == nil || (res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden) {
			return body, respErr
		}
		lastErr = respErr
	}
	return nil, lastErr
}

func readPluginHTTPResponse(res *http.Response) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	_ = res.Body.Close()
	if err != nil || res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated || res.StatusCode == http.StatusNoContent {
		return body, err
	}
	return nil, fmt.Errorf("vrn-desk returned HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
}

func coerceConfigValue(raw, fieldType string) (any, error) {
	switch fieldType {
	case "bool", "boolean":
		return strconv.ParseBool(strings.TrimSpace(raw))
	case "int", "integer":
		return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	case "float":
		return strconv.ParseFloat(strings.TrimSpace(raw), 64)
	case "string_list", "array<string>":
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "[") {
			var arr []string
			return arr, json.Unmarshal([]byte(t), &arr)
		}
		if t == "" {
			return []string{}, nil
		}
		parts := strings.Split(t, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts, nil
	}
	return raw, nil
}

func writePluginTable(out io.Writer, items []pluginInfo) error {
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tVERSION\tORIGIN\tSTATE\tCAPABILITIES\tLATENCY")
	for _, it := range items {
		lat := "-"
		if it.LatencyMS != nil {
			lat = fmt.Sprintf("%dms", *it.LatencyMS)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cmp.Or(it.ID, "-"), cmp.Or(it.Version, "-"), cmp.Or(it.Origin, "-"), cmp.Or(it.State, "-"), joinOrDash(it.Capabilities), lat)
	}
	return tw.Flush()
}

func writePluginStatusSummary(out io.Writer, info pluginInfo) error {
	lat := "-"
	if info.LatencyMS != nil {
		lat = fmt.Sprintf("%dms", *info.LatencyMS)
	}
	_, err := fmt.Fprintf(out, "ID: %s\nVersion: %s\nOrigin: %s\nState: %s\nEnabled: %t\nSandbox: %s\nLatency: %s\n",
		cmp.Or(info.ID, "-"), cmp.Or(info.Version, "-"), cmp.Or(info.Origin, "-"), cmp.Or(info.State, "-"), info.Enabled, cmp.Or(info.SandboxMode, "-"), lat)
	if err == nil && strings.TrimSpace(info.Error) != "" {
		_, err = fmt.Fprintf(out, "Error: %s\n", strings.TrimSpace(info.Error))
	}
	return err
}

func writePluginInspectSummary(out io.Writer, info pluginInfo) error {
	if err := writePluginStatusSummary(out, info); err != nil {
		return err
	}
	if len(info.Capabilities) > 0 {
		fmt.Fprintf(out, "Capabilities: %s\n", strings.Join(info.Capabilities, ", "))
	}
	perms := info.Permissions
	if perms == nil && info.Manifest != nil {
		perms = &info.Manifest.Permissions
	}
	if perms != nil {
		fmt.Fprintf(out, "Permissions:\n  network: %s\n  file_access: %s\n  secrets: %s\n", joinOrDash(perms.Network), joinOrDash(perms.FileAccess), joinOrDash(perms.Secrets))
	}
	if len(info.ConfigSchema.Fields) > 0 {
		fmt.Fprintln(out, "Config Schema:")
		for _, f := range info.ConfigSchema.Fields {
			fmt.Fprintf(out, "  - %s (%s, required=%t, secret=%t)\n", f.effectiveKey(), cmp.Or(f.Type, "-"), f.Required, f.isSecret())
		}
	}
	fmt.Fprintln(out, "Config:")
	_ = writePluginConfigLines(out, info.Config)
	fmt.Fprintln(out, "Secrets:")
	return writePluginSecretsSummary(out, info.Secrets)
}

func writePluginConfigLines(out io.Writer, cfg map[string]any) error {
	if len(cfg) == 0 {
		_, err := fmt.Fprintln(out, "  (none)")
		return err
	}
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		fmt.Fprintf(out, "  %s = %v\n", k, cfg[k])
	}
	return nil
}

func writePluginSecretsSummary(out io.Writer, secrets map[string]pluginSecretStatus) error {
	if len(secrets) == 0 {
		_, err := fmt.Fprintln(out, "  (none)")
		return err
	}
	for _, k := range slices.Sorted(maps.Keys(secrets)) {
		st := secrets[k]
		state := map[bool]string{true: "configured", false: "not configured"}[st.Configured]
		if st.UpdatedAt != "" {
			state += " (updated " + st.UpdatedAt + ")"
		}
		fmt.Fprintf(out, "  %s: %s\n", k, state)
	}
	return nil
}
