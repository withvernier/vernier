package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	maxPluginBinaryBytes   = 256 << 20
	maxPluginManifestBytes = 1 << 20
)

var (
	pluginDiscoverOptsFn    = defaultPluginDiscoverOptions
	pluginInstallHTTPClient = &http.Client{Timeout: 2 * time.Minute}
)

type pluginInstallResult struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	PluginDir  string `json:"plugin_dir"`
	BinaryPath string `json:"binary_path"`
	SHA256     string `json:"sha256"`
	Enabled    bool   `json:"enabled"`
}

type pluginDoctorEntry struct {
	ID         string   `json:"id"`
	Origin     string   `json:"origin,omitempty"`
	BinaryPath string   `json:"binary_path,omitempty"`
	OK         bool     `json:"ok"`
	Pinned     bool     `json:"pinned"`
	Errors     []string `json:"errors,omitempty"`
}

type pluginDoctorReport struct {
	OK      bool                `json:"ok"`
	Plugins []pluginDoctorEntry `json:"plugins"`
}

func defaultPluginDiscoverOptions() plugins.DiscoverOptions {
	userDir, _ := defaultUserPluginsDir()
	cfg := resolveCLIRuntimeConfig(nil)
	return plugins.DiscoverOptions{PluginsDir: cfg.PluginsDir, CustomDir: cfg.PluginsCustomDir, UserDir: userDir}
}

func defaultUserPluginsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("cannot resolve user home directory for ~/.vernier/plugins")
	}
	return filepath.Join(home, ".vernier", "plugins"), nil
}

func discoverLocalPluginInfos(showAll bool) ([]pluginInfo, error) {
	discovered, err := plugins.Discover(pluginDiscoverOptsFn())
	if err != nil {
		return nil, err
	}
	var out []pluginInfo
	for _, d := range discovered {
		if !showAll && d.Origin == plugins.OriginRepoDeclared {
			continue
		}
		var caps []string
		if d.Manifest != nil {
			for _, c := range d.Manifest.Capabilities {
				caps = append(caps, string(c))
			}
		}
		out = append(out, pluginInfo{ID: d.ID, Version: d.Version, Origin: string(d.Origin), State: "offline", Capabilities: caps, Manifest: d.Manifest})
	}
	return out, nil
}

func runPluginInstall(env *ctxRunEnv, args []string) error {
	var cli struct {
		SHA256 string   `name:"sha256"`
		ID     string   `name:"id"`
		Force  bool     `name:"force"`
		JSON   bool     `name:"json"`
		Pos    []string `arg:"" optional:""`
	}
	err := parsePluginKong("plugin install", &cli, args, map[string]bool{"force": true, "json": true})
	if err != nil || len(cli.Pos) != 1 {
		return errors.New("usage: vrn plugin install <path|https-url> --sha256 <hex> [--id <id>] [--force] [--json]")
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(cli.SHA256))
	if !isValidHexSHA256(expectedSHA) {
		return errors.New("--sha256 is required and must be a 64-character hex SHA-256 digest")
	}
	source, requestedID := strings.TrimSpace(cli.Pos[0]), strings.TrimSpace(cli.ID)
	isURL, err := validatePluginInstallSource(source)
	if err != nil || (requestedID != "" && !isSafePluginID(requestedID)) {
		return cmp.Or(err, fmt.Errorf("invalid plugin --id %q", requestedID))
	}
	res, err := installPluginFromSource(env.ctx, source, isURL, expectedSHA, requestedID, cli.Force)
	if err != nil {
		return err
	}
	if cli.JSON {
		return writeMarshaledJSON(env.out, res)
	}
	_, err = fmt.Fprintf(env.out, "Installed plugin %s v%s into %s (disabled by default; run 'vrn plugin enable %s' to enable)\n", res.ID, res.Version, res.PluginDir, res.ID)
	return err
}

func validatePluginInstallSource(source string) (bool, error) {
	if strings.Contains(source, "://") {
		u, err := url.Parse(source)
		if err != nil || strings.TrimSpace(u.Hostname()) == "" {
			return false, fmt.Errorf("invalid plugin URL %q", source)
		}
		if strings.EqualFold(u.Scheme, "http") {
			return false, errors.New("plain http:// URLs are rejected; use https:// or a local file path")
		}
		if !strings.EqualFold(u.Scheme, "https") {
			return false, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
		}
		return true, nil
	}
	if fi, err := os.Stat(source); err != nil || !fi.Mode().IsRegular() {
		return false, fmt.Errorf("source %q is not a readable regular file", source)
	}
	return false, nil
}

func installPluginFromSource(ctx context.Context, source string, isURL bool, expectedSHA, requestedID string, force bool) (pluginInstallResult, error) {
	ctx = cmp.Or(ctx, context.Background())
	userDir, err := defaultUserPluginsDir()
	if err != nil || os.MkdirAll(userDir, 0o700) != nil {
		return pluginInstallResult{}, cmp.Or(err, errors.New("cannot create ~/.vernier/plugins"))
	}
	stagingDir, err := os.MkdirTemp(userDir, ".install-*")
	if err != nil {
		return pluginInstallResult{}, err
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()
	_ = os.Chmod(stagingDir, 0o700)

	tmpBin := filepath.Join(stagingDir, "plugin.bin")
	if err := fetchPluginBinary(ctx, source, isURL, tmpBin); err != nil {
		return pluginInstallResult{}, err
	}
	gotSHA, err := plugins.ComputeFileSHA256(tmpBin)
	if err != nil {
		return pluginInstallResult{}, err
	}
	if subtle.ConstantTimeCompare([]byte(gotSHA), []byte(expectedSHA)) != 1 {
		return pluginInstallResult{}, fmt.Errorf("sha256 mismatch: got %s, expected %s", gotSHA, expectedSHA)
	}
	if err := os.Chmod(tmpBin, 0o755); err != nil {
		return pluginInstallResult{}, err
	}
	manifest, err := probePluginManifest(ctx, tmpBin, filepath.Join(stagingDir, "scratch"), requestedID)
	if err != nil {
		return pluginInstallResult{}, err
	}
	if (requestedID != "" && requestedID != manifest.ID) || !isSafePluginID(manifest.ID) {
		return pluginInstallResult{}, fmt.Errorf("plugin id mismatch or unsafe id %q", manifest.ID)
	}
	destDir, finalBin, err := commitStagedPlugin(stagingDir, tmpBin, userDir, manifest, force)
	if err != nil {
		return pluginInstallResult{}, err
	}
	store := plugins.NewPinStore(filepath.Join(userDir, "pins.json"))
	pins, err := store.LoadPins()
	permDigest, permErr := plugins.ComputePermissionsDigest(manifest.Permissions)
	if err := cmp.Or(err, permErr); err != nil {
		return pluginInstallResult{}, err
	}
	pins[manifest.ID] = plugins.TrustPin{PluginID: manifest.ID, Version: manifest.Version, BinarySHA256: expectedSHA, PermissionsDigest: permDigest}
	if err := store.SavePins(pins); err != nil {
		return pluginInstallResult{}, err
	}
	return pluginInstallResult{ID: manifest.ID, Version: manifest.Version, PluginDir: destDir, BinaryPath: finalBin, SHA256: expectedSHA}, nil
}

func fetchPluginBinary(ctx context.Context, source string, isURL bool, dstPath string) error {
	var src io.ReadCloser
	if isURL {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return err
		}
		res, err := pluginInstallHTTPClient.Do(req)
		if err != nil || res.StatusCode != http.StatusOK {
			if res != nil {
				_ = res.Body.Close()
				return fmt.Errorf("download plugin failed: HTTP %d", res.StatusCode)
			}
			return fmt.Errorf("download plugin: %w", err)
		}
		src = res.Body
	} else {
		f, err := os.Open(source)
		if err != nil {
			return err
		}
		src = f
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(dst, io.LimitReader(src, maxPluginBinaryBytes+1))
	if err := cmp.Or(copyErr, dst.Close()); err != nil {
		return err
	}
	if n > maxPluginBinaryBytes {
		return fmt.Errorf("plugin binary exceeds %d byte limit", maxPluginBinaryBytes)
	}
	return nil
}

func probePluginManifest(ctx context.Context, binPath, scratchDir, pluginID string) (pluginapi.Manifest, error) {
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return pluginapi.Manifest{}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binPath, "--manifest")
	cmd.Dir, cmd.Env = scratchDir, plugins.BuildPluginEnv(scratchDir, pluginID, false)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limitedBuffer{buf: &stdout, max: maxPluginManifestBytes + 1}, &limitedBuffer{buf: &stderr, max: 8 << 10}
	if err := cmd.Run(); err != nil {
		return pluginapi.Manifest{}, fmt.Errorf("plugin --manifest failed: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() > maxPluginManifestBytes {
		return pluginapi.Manifest{}, errors.New("plugin --manifest output exceeds 1 MiB limit")
	}
	return pluginapi.ParseManifest(stdout.Bytes())
}

func commitStagedPlugin(stagingDir, tmpBin, userDir string, manifest pluginapi.Manifest, force bool) (string, string, error) {
	pkgDir, binName := filepath.Join(stagingDir, "pkg"), "vrn-plugin-"+manifest.ID
	stagedBin := filepath.Join(pkgDir, binName)
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err := cmp.Or(err, os.Mkdir(pkgDir, 0o700), os.Rename(tmpBin, stagedBin), os.Chmod(stagedBin, 0o755),
		os.WriteFile(filepath.Join(pkgDir, "manifest.json"), append(manifestRaw, '\n'), 0o600)); err != nil {
		return "", "", err
	}
	destDir := filepath.Join(userDir, manifest.ID)
	if _, statErr := os.Lstat(destDir); statErr == nil {
		if !force {
			return "", "", fmt.Errorf("plugin %q is already installed (use --force to overwrite)", manifest.ID)
		}
		backupDir := filepath.Join(stagingDir, "backup")
		if err := os.Rename(destDir, backupDir); err != nil {
			return "", "", err
		}
		if err := os.Rename(pkgDir, destDir); err != nil {
			_ = os.Rename(backupDir, destDir)
			return "", "", err
		}
	} else if err := os.Rename(pkgDir, destDir); err != nil {
		return "", "", err
	}
	return destDir, filepath.Join(destDir, binName), nil
}

func runPluginRemove(env *ctxRunEnv, args []string) error {
	asJSON, pos, err := parseJSONPos("plugin remove", args, 1, 1, "usage: vrn plugin remove <id> [--json]")
	if err != nil {
		return err
	}
	id := strings.TrimSpace(pos[0])
	if !isSafePluginID(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	userDir, err := defaultUserPluginsDir()
	if err != nil {
		return err
	}
	targetDir := filepath.Join(userDir, id)
	_, dirErr := os.Lstat(targetDir)
	dirExists := dirErr == nil
	opts := pluginDiscoverOptsFn()
	opts.DisableUserDir, opts.UserDir, opts.CustomDir = true, "", ""
	bundled, _ := plugins.Discover(opts)
	if !dirExists && slices.ContainsFunc(bundled, func(d plugins.DiscoveredPlugin) bool { return d.ID == id && d.Origin == plugins.OriginBundled }) {
		return fmt.Errorf("cannot remove bundled official plugin %q; use 'vrn plugin disable %s' instead", id, id)
	}
	store := plugins.NewPinStore(filepath.Join(userDir, "pins.json"))
	pins, err := store.LoadPins()
	if err != nil {
		return err
	}
	_, hasPin := pins[id]
	if !dirExists && !hasPin {
		return fmt.Errorf("plugin %q is not installed", id)
	}
	if dirExists {
		if err := os.RemoveAll(targetDir); err != nil {
			return err
		}
	}
	if hasPin {
		delete(pins, id)
		if err := store.SavePins(pins); err != nil {
			return err
		}
	}
	if asJSON {
		return writeMarshaledJSON(env.out, map[string]any{"id": id, "removed": true})
	}
	_, err = fmt.Fprintf(env.out, "Removed plugin %s\n", id)
	return err
}

func runPluginDoctor(env *ctxRunEnv, args []string) error {
	asJSON, _, err := parseJSONPos("plugin doctor", args, 0, 0, "usage: vrn plugin doctor [--json]")
	if err != nil {
		return err
	}
	report, err := evaluatePluginDoctor()
	if err != nil {
		return err
	}
	if asJSON {
		_ = writeMarshaledJSON(env.out, report)
	} else if len(report.Plugins) == 0 {
		fmt.Fprintln(env.out, "No plugins discovered or pinned.")
	} else {
		for _, p := range report.Plugins {
			fmt.Fprintf(env.out, "%s\t%s\torigin=%s\tpinned=%t\n", map[bool]string{true: "OK", false: "FAIL"}[p.OK], p.ID, cmp.Or(p.Origin, "-"), p.Pinned)
			for _, msg := range p.Errors {
				fmt.Fprintf(env.out, "  - %s\n", msg)
			}
		}
	}
	if !report.OK {
		return errors.New("plugin doctor checks failed")
	}
	return nil
}

func evaluatePluginDoctor() (pluginDoctorReport, error) {
	userDir, err := defaultUserPluginsDir()
	if err != nil {
		return pluginDoctorReport{}, err
	}
	pins, err := plugins.NewPinStore(filepath.Join(userDir, "pins.json")).LoadPins()
	if err != nil {
		return pluginDoctorReport{}, err
	}
	opts := pluginDiscoverOptsFn()
	byID := map[string]plugins.DiscoveredPlugin{}
	if discovered, err := plugins.Discover(opts); err == nil {
		for _, d := range discovered {
			if d.Origin != plugins.OriginRepoDeclared {
				byID[d.ID] = d
			}
		}
	}
	if entries, err := os.ReadDir(opts.UserDir); err == nil {
		for _, e := range entries {
			if name := e.Name(); !strings.HasPrefix(name, ".") && e.IsDir() && byID[name].ID == "" {
				subDir := filepath.Join(opts.UserDir, name)
				byID[name] = plugins.DiscoveredPlugin{ID: name, Origin: plugins.OriginUser, PluginDir: subDir, ManifestPath: filepath.Join(subDir, "manifest.json"), BinaryPath: filepath.Join(subDir, "vrn-plugin-"+name)}
			}
		}
	}
	idSet := map[string]bool{}
	for id := range byID {
		idSet[id] = true
	}
	for id := range pins {
		idSet[id] = true
	}
	ids := slices.Sorted(maps.Keys(idSet))
	report := pluginDoctorReport{OK: true, Plugins: make([]pluginDoctorEntry, 0, len(ids))}
	for _, id := range ids {
		d, found := byID[id]
		pin, hasPin := pins[id]
		entry := checkOnePluginDoctor(id, d, found, pin, hasPin)
		report.OK = report.OK && entry.OK
		report.Plugins = append(report.Plugins, entry)
	}
	return report, nil
}

func checkOnePluginDoctor(id string, d plugins.DiscoveredPlugin, found bool, pin plugins.TrustPin, hasPin bool) pluginDoctorEntry {
	entry := pluginDoctorEntry{ID: id, Origin: string(d.Origin), BinaryPath: d.BinaryPath, Pinned: hasPin}
	if !found {
		entry.Errors = append(entry.Errors, "pinned plugin binary not found")
		return entry
	}
	if d.PluginDir != "" {
		if fi, err := os.Lstat(d.PluginDir); err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o002 != 0 {
			entry.Errors = append(entry.Errors, "insecure or missing plugin directory permissions")
		}
	}
	if fi, err := os.Lstat(d.BinaryPath); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o002 != 0 || fi.Mode().Perm()&0o111 == 0 {
		entry.Errors = append(entry.Errors, "binary missing, symlink, world-writable, or not executable")
	}
	if raw, err := os.ReadFile(d.ManifestPath); err != nil {
		entry.Errors = append(entry.Errors, "read manifest: "+err.Error())
	} else if m, err := pluginapi.ParseManifest(raw); err != nil {
		entry.Errors = append(entry.Errors, "invalid manifest: "+err.Error())
	} else if m.ManifestVersion != pluginapi.ManifestVersionV1 || m.MinProtocol > pluginapi.ProtocolVersion || (m.MaxProtocol > 0 && m.MaxProtocol < pluginapi.ProtocolVersion) {
		entry.Errors = append(entry.Errors, "incompatible manifest ABI")
	}
	if hasPin {
		if err := plugins.VerifyPinnedBinary(d.BinaryPath, pin.BinarySHA256); err != nil {
			entry.Errors = append(entry.Errors, "pin verification failed: "+err.Error())
		}
	} else if d.Origin == plugins.OriginUser || d.Origin == plugins.OriginCustom {
		entry.Errors = append(entry.Errors, "missing trust pin in pins.json")
	}
	entry.OK = len(entry.Errors) == 0
	return entry
}

func newDiscardFlagSet(name string) *deskclient.FlagSet { return deskclient.Flags(name) }

func parsePluginKong(name string, target any, args []string, boolFlags map[string]bool) error {
	parser, err := kong.New(target, kong.Name(name), kong.Writers(io.Discard, io.Discard), kong.NoDefaultHelp(), kong.WithHyphenPrefixedParameters(true), kong.Exit(func(int) {}))
	if err != nil {
		return err
	}
	norm, err := normalizePluginKongArgs(args, boolFlags)
	if err != nil {
		return err
	}
	_, err = parser.Parse(norm)
	return err
}

func normalizePluginKongArgs(args []string, boolFlags map[string]bool) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if a := args[i]; a == "--" {
			return append(out, args[i:]...), nil
		} else if strings.HasPrefix(a, "-") && a != "-" && !strings.HasPrefix(a, "---") {
			norm := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
			name, _, hasEq := strings.Cut(norm, "=")
			out = append(out, "--"+norm)
			if !hasEq && !boolFlags[name] {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag needs an argument: --%s", name)
				}
				i++
				out = append(out, args[i])
			}
		} else {
			out = append(out, a)
		}
	}
	return out, nil
}

func parseJSONPos(name string, args []string, minPos, maxPos int, usage string) (bool, []string, error) {
	var cli struct {
		JSON bool     `name:"json"`
		Pos  []string `arg:"" optional:""`
	}
	if err := parsePluginKong(name, &cli, args, map[string]bool{"json": true}); err != nil || len(cli.Pos) < minPos || len(cli.Pos) > maxPos {
		return false, nil, errors.New(usage)
	}
	return cli.JSON, cli.Pos, nil
}

func parsePluginFlags(fs *deskclient.FlagSet, args []string, _ map[string]bool) ([]string, error) {
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return fs.Args(), nil
}

func decodePluginList(raw []byte) ([]pluginInfo, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []pluginInfo
		return list, json.Unmarshal(trimmed, &list)
	}
	var env struct{ Plugins []pluginInfo }
	return env.Plugins, json.Unmarshal(trimmed, &env)
}

func decodePluginInfo(raw []byte) (pluginInfo, error) {
	var wrap struct{ Plugin *pluginInfo }
	if err := json.Unmarshal(raw, &wrap); err == nil && wrap.Plugin != nil && wrap.Plugin.ID != "" {
		return *wrap.Plugin, nil
	}
	var info pluginInfo
	return info, json.Unmarshal(raw, &info)
}

func collectPluginSchemaMeta(info pluginInfo) (map[string]bool, map[string]string) {
	secrets, types := map[string]bool{}, map[string]string{}
	for _, f := range info.ConfigSchema.Fields {
		if k := f.effectiveKey(); k != "" {
			types[k] = strings.ToLower(strings.TrimSpace(f.Type))
			if f.isSecret() {
				secrets[k] = true
			}
		}
	}
	if info.Permissions != nil {
		for _, k := range info.Permissions.Secrets {
			secrets[k] = true
		}
	}
	if info.Manifest != nil {
		for _, k := range append(info.Manifest.SecretKeys(), info.Manifest.Permissions.Secrets...) {
			secrets[k] = true
		}
	}
	return secrets, types
}

func sanitizePluginInfo(info pluginInfo) pluginInfo {
	secretKeys, _ := collectPluginSchemaMeta(info)
	for k := range secretKeys {
		delete(info.Config, k)
	}
	info.Secrets = collectSecretStatuses(info)
	return info
}

func collectSecretStatuses(info pluginInfo) map[string]pluginSecretStatus {
	secretKeys, _ := collectPluginSchemaMeta(info)
	out := make(map[string]pluginSecretStatus, len(info.Secrets)+len(secretKeys))
	for k := range secretKeys {
		out[k] = pluginSecretStatus{}
	}
	maps.Copy(out, info.Secrets)
	return out
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if rem := l.max - l.buf.Len(); rem > 0 {
		l.buf.Write(p[:min(len(p), rem)])
	}
	return len(p), nil
}

func writeMarshaledJSON(out io.Writer, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = out.Write(append(raw, '\n'))
	return err
}

func isValidHexSHA256(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}
func isSafePluginID(id string) bool {
	return id != "" && !strings.ContainsAny(id, "/\\\r\n\x00") && !strings.Contains(id, "..")
}
func joinOrDash(items []string) string {
	if len(items) == 0 {
		return "-"
	}
	return strings.Join(items, ", ")
}
