// Package plugins implements the out-of-process Vernier plugin host runtime
// defined by ADR-0064: multi-tier discovery, SHA-256 and tool-schema pinning,
// isolated process supervision, OS sandboxing, AEAD fd:3 secret delivery, and
// bounded NDJSON JSON-RPC 2.0 transport over stdio.
package plugins

import (
	"bytes"
	"cmp"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"vernier/pkg/pluginapi"
)

// Origin identifies the discovery tier where a plugin was found.
type Origin string

const (
	OriginBundled      Origin = "bundled"
	OriginUser         Origin = "user"
	OriginCustom       Origin = "custom"
	OriginRepoDeclared Origin = "repo_declared"

	defaultSystemPluginsDir = "/usr/local/lib/vernier/plugins"
	maxManifestReadBytes    = 1 << 20 // 1 MiB
)

var (
	// ErrInsecurePermissions indicates a plugin directory or binary is world-writable or escapes via symlink.
	ErrInsecurePermissions = errors.New("plugins: insecure permissions or symlink escape")
	// ErrInvalidRepoPlugins indicates a malformed or unknown-field .vernier/plugins.yaml file.
	ErrInvalidRepoPlugins = errors.New("plugins: invalid repo plugins declaration")
)

// DiscoverOptions configures multi-tier plugin discovery paths.
type DiscoverOptions struct {
	PluginsDir       string
	ExecutablePath   string
	SystemDir        string
	UserDir          string
	CustomDir        string
	RepoRoot         string
	DisableSystemDir bool
	DisableUserDir   bool
}

// DiscoveredPlugin describes one plugin candidate located by Discover.
type DiscoveredPlugin struct {
	ID                       string              `json:"id"`
	Version                  string              `json:"version,omitempty"`
	Origin                   Origin              `json:"origin"`
	BinaryPath               string              `json:"binary_path,omitempty"`
	ManifestPath             string              `json:"manifest_path,omitempty"`
	PluginDir                string              `json:"plugin_dir,omitempty"`
	Manifest                 *pluginapi.Manifest `json:"manifest,omitempty"`
	DeclaredSHA256           string              `json:"declared_sha256,omitempty"`
	DeclaredToolSchemaSHA256 string              `json:"declared_tool_schema_sha256,omitempty"`
	BundledVerifiedSHA256    string              `json:"bundled_verified_sha256,omitempty"`
	Executable               bool                `json:"executable"`
}

// RepoPluginsFile is the strict declarative schema for <repo>/.vernier/plugins.yaml.
type RepoPluginsFile struct {
	Version int              `yaml:"version,omitempty"`
	Plugins []RepoPluginSpec `yaml:"plugins"`
}

// RepoPluginSpec declares one plugin requirement in a repository without any executable path.
type RepoPluginSpec struct {
	ID               string         `yaml:"id"`
	Version          string         `yaml:"version,omitempty"`
	SHA256           string         `yaml:"sha256,omitempty"`
	ToolSchemaSHA256 string         `yaml:"tool_schema_sha256,omitempty"`
	Enabled          *bool          `yaml:"enabled,omitempty"`
	Config           map[string]any `yaml:"config,omitempty"`
}

type pluginScanTarget struct {
	origin      Origin
	binaryRoot  string
	manifestDir string
	strictPerms bool
}

// Discover scans bundled, operator user/custom, and strictly declarative repository locations.
func Discover(opts DiscoverOptions) ([]DiscoveredPlugin, error) {
	targets := buildScanTargets(opts)
	seenExec := make(map[string]struct{})
	var results []DiscoveredPlugin

	for _, target := range targets {
		found, err := scanPluginRoot(target)
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			if _, dup := seenExec[item.ID]; dup {
				continue
			}
			seenExec[item.ID] = struct{}{}
			results = append(results, item)
		}
	}

	if strings.TrimSpace(opts.RepoRoot) != "" {
		declared, err := discoverRepoDeclared(opts.RepoRoot)
		if err != nil {
			return nil, err
		}
		results = append(results, declared...)
	}

	slices.SortFunc(results, func(a, b DiscoveredPlugin) int {
		return cmp.Or(
			cmp.Compare(originRank(a.Origin), originRank(b.Origin)),
			cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.BinaryPath, b.BinaryPath),
		)
	})
	return results, nil
}

// ParseRepoPluginsYAML strictly decodes .vernier/plugins.yaml with KnownFields(true).
func ParseRepoPluginsYAML(data []byte) (RepoPluginsFile, error) {
	var parsed RepoPluginsFile
	if len(bytes.TrimSpace(data)) == 0 {
		return parsed, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&parsed); err != nil {
		return RepoPluginsFile{}, fmt.Errorf("%w: %w", ErrInvalidRepoPlugins, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return RepoPluginsFile{}, fmt.Errorf("%w: unexpected trailing YAML document", ErrInvalidRepoPlugins)
	}
	if parsed.Version != 0 && parsed.Version != 1 {
		return RepoPluginsFile{}, fmt.Errorf("%w: unsupported version %d", ErrInvalidRepoPlugins, parsed.Version)
	}
	seen := make(map[string]struct{}, len(parsed.Plugins))
	for _, spec := range parsed.Plugins {
		id := strings.TrimSpace(spec.ID)
		if id == "" || strings.ContainsAny(id, "/\\\r\n\x00") || strings.Contains(id, "..") {
			return RepoPluginsFile{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidRepoPlugins, spec.ID)
		}
		if _, dup := seen[id]; dup {
			return RepoPluginsFile{}, fmt.Errorf("%w: duplicate plugin id %q", ErrInvalidRepoPlugins, id)
		}
		seen[id] = struct{}{}
		if spec.SHA256 != "" && !isValidSHA256Hex(spec.SHA256) {
			return RepoPluginsFile{}, fmt.Errorf("%w: invalid sha256 for %q", ErrInvalidRepoPlugins, id)
		}
		if spec.ToolSchemaSHA256 != "" && !isValidSHA256Hex(spec.ToolSchemaSHA256) {
			return RepoPluginsFile{}, fmt.Errorf("%w: invalid tool_schema_sha256 for %q", ErrInvalidRepoPlugins, id)
		}
	}
	return parsed, nil
}

func buildScanTargets(opts DiscoverOptions) []pluginScanTarget {
	var targets []pluginScanTarget
	add := func(origin Origin, binRoot, manifestRoot string, strict bool) {
		if strings.TrimSpace(binRoot) != "" {
			targets = append(targets, pluginScanTarget{
				origin: origin, binaryRoot: filepath.Clean(binRoot),
				manifestDir: filepath.Clean(manifestRoot), strictPerms: strict,
			})
		}
	}

	add(OriginBundled, opts.PluginsDir, opts.PluginsDir, false)
	exePath := strings.TrimSpace(opts.ExecutablePath)
	if exePath == "" {
		exePath, _ = os.Executable()
	}
	if exePath != "" {
		exeDir := filepath.Dir(filepath.Clean(exePath))
		add(OriginBundled, filepath.Join(exeDir, "..", "Helpers", "plugins"), filepath.Join(exeDir, "..", "Resources", "plugins"), false)
		sibling := filepath.Join(exeDir, "plugins")
		add(OriginBundled, sibling, sibling, false)
	}
	if !opts.DisableSystemDir {
		sysDir := cmp.Or(strings.TrimSpace(opts.SystemDir), defaultSystemPluginsDir)
		add(OriginBundled, sysDir, sysDir, false)
	}
	if !opts.DisableUserDir {
		userDir := strings.TrimSpace(opts.UserDir)
		if userDir == "" {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				userDir = filepath.Join(home, ".vernier", "plugins")
			}
		}
		add(OriginUser, userDir, userDir, true)
	}
	add(OriginCustom, opts.CustomDir, opts.CustomDir, true)
	return targets
}

func scanPluginRoot(target pluginScanTarget) ([]DiscoveredPlugin, error) {
	fi, err := os.Lstat(target.binaryRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat plugin dir %s: %w", target.binaryRoot, err)
	}
	if target.strictPerms {
		if err := validateSafeDir(target.binaryRoot, fi); err != nil {
			return nil, err
		}
	}
	if !fi.IsDir() {
		return nil, nil
	}

	entries, err := os.ReadDir(target.binaryRoot)
	if err != nil {
		return nil, fmt.Errorf("read plugin dir %s: %w", target.binaryRoot, err)
	}
	bundledSums := loadBundledSHA256Sums(target)
	var out []DiscoveredPlugin
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		subDir := filepath.Join(target.binaryRoot, name)
		subInfo, err := os.Lstat(subDir)
		if err != nil {
			return nil, fmt.Errorf("stat plugin subdir %s: %w", subDir, err)
		}
		if subInfo.Mode()&os.ModeSymlink != 0 {
			if target.strictPerms {
				return nil, fmt.Errorf("%w: symlink plugin directory %s", ErrInsecurePermissions, subDir)
			}
			continue
		}
		if !subInfo.IsDir() {
			continue
		}
		if target.strictPerms {
			if err := validateSafeDir(subDir, subInfo); err != nil {
				return nil, err
			}
		}
		if item, ok, err := inspectPluginDir(target, bundledSums, name, subDir); err != nil {
			return nil, err
		} else if ok {
			out = append(out, item)
		}
	}
	return out, nil
}

func inspectPluginDir(target pluginScanTarget, sums bundledSHA256Sums, dirName, subDir string) (DiscoveredPlugin, bool, error) {
	manifestPath, err := locateManifestPath(target, dirName, subDir)
	if err != nil || manifestPath == "" {
		return DiscoveredPlugin{}, false, err
	}
	manifest, err := readAndValidateManifest(manifestPath, target.strictPerms)
	if err != nil {
		return DiscoveredPlugin{}, false, err
	}
	binPath, err := locatePluginBinary(subDir, dirName, manifest.ID, target.strictPerms)
	if err != nil || binPath == "" {
		return DiscoveredPlugin{}, false, err
	}
	mCopy := manifest
	return DiscoveredPlugin{
		ID: manifest.ID, Version: manifest.Version, Origin: target.origin,
		BinaryPath: binPath, ManifestPath: manifestPath, PluginDir: subDir,
		Manifest: &mCopy, BundledVerifiedSHA256: verifyBundledBinarySHA256(target, sums, dirName, binPath),
		Executable: true,
	}, true, nil
}

func locateManifestPath(target pluginScanTarget, dirName, subDir string) (string, error) {
	candidates := []string{filepath.Join(subDir, "manifest.json")}
	if target.manifestDir != "" && target.manifestDir != target.binaryRoot {
		candidates = append([]string{filepath.Join(target.manifestDir, dirName, "manifest.json")}, candidates...)
	}
	for _, cand := range candidates {
		fi, err := os.Lstat(cand)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("stat manifest %s: %w", cand, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if target.strictPerms {
				return "", fmt.Errorf("%w: symlink manifest %s", ErrInsecurePermissions, cand)
			}
			continue
		}
		if fi.Mode().IsRegular() {
			return cand, nil
		}
	}
	return "", nil
}

func readAndValidateManifest(path string, strictPerms bool) (pluginapi.Manifest, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return pluginapi.Manifest{}, fmt.Errorf("stat manifest %s: %w", path, err)
	}
	if strictPerms && fi.Mode().Perm()&0o002 != 0 {
		return pluginapi.Manifest{}, fmt.Errorf("%w: world-writable manifest %s", ErrInsecurePermissions, path)
	}
	data, err := readBoundedFile(path, maxManifestReadBytes)
	if err != nil {
		return pluginapi.Manifest{}, err
	}
	return pluginapi.ParseManifest(data)
}

func locatePluginBinary(subDir, dirName, pluginID string, strictPerms bool) (string, error) {
	for _, name := range []string{"vrn-plugin-" + dirName, "vrn-plugin-" + pluginID, dirName, pluginID} {
		if name == "" || strings.ContainsAny(name, "/\\\x00") {
			continue
		}
		if cand := filepath.Join(subDir, name); true {
			if ok, err := checkBinaryCandidate(cand, subDir, strictPerms); err != nil {
				return "", err
			} else if ok {
				return cand, nil
			}
		}
	}
	entries, err := os.ReadDir(subDir)
	if err != nil {
		return "", fmt.Errorf("read plugin dir %s: %w", subDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "manifest.json" || name == "SHA256SUMS" || strings.HasPrefix(name, ".") {
			continue
		}
		cand := filepath.Join(subDir, name)
		if ok, err := checkBinaryCandidate(cand, subDir, strictPerms); err != nil {
			return "", err
		} else if ok {
			return cand, nil
		}
	}
	return "", nil
}

func checkBinaryCandidate(cand, subDir string, strictPerms bool) (bool, error) {
	fi, err := os.Lstat(cand)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat binary %s: %w", cand, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if strictPerms {
			return false, fmt.Errorf("%w: symlink binary %s", ErrInsecurePermissions, cand)
		}
		return false, nil
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	if strictPerms {
		if fi.Mode().Perm()&0o002 != 0 {
			return false, fmt.Errorf("%w: world-writable binary %s", ErrInsecurePermissions, cand)
		}
		if err := ensureContainedPath(subDir, cand); err != nil {
			return false, err
		}
	}
	return fi.Mode().Perm()&0o111 != 0, nil
}

func discoverRepoDeclared(repoRoot string) ([]DiscoveredPlugin, error) {
	yamlPath := filepath.Join(filepath.Clean(repoRoot), ".vernier", "plugins.yaml")
	fi, err := os.Lstat(yamlPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat repo plugins.yaml: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: .vernier/plugins.yaml must be a regular non-symlink file", ErrInvalidRepoPlugins)
	}
	data, err := readBoundedFile(yamlPath, maxManifestReadBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRepoPlugins, err)
	}
	parsed, err := ParseRepoPluginsYAML(data)
	if err != nil {
		return nil, err
	}
	out := make([]DiscoveredPlugin, 0, len(parsed.Plugins))
	for _, spec := range parsed.Plugins {
		out = append(out, DiscoveredPlugin{
			ID: strings.TrimSpace(spec.ID), Version: strings.TrimSpace(spec.Version),
			Origin: OriginRepoDeclared, BinaryPath: "", ManifestPath: yamlPath,
			DeclaredSHA256:           strings.ToLower(strings.TrimSpace(spec.SHA256)),
			DeclaredToolSchemaSHA256: strings.ToLower(strings.TrimSpace(spec.ToolSchemaSHA256)),
			Executable:               false,
		})
	}
	return out, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d bytes", path, maxBytes)
	}
	return data, nil
}

func validateSafeDir(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() || fi.Mode().Perm()&0o002 != 0 {
		return fmt.Errorf("%w: unsafe directory %s", ErrInsecurePermissions, path)
	}
	return nil
}

func ensureContainedPath(rootDir, targetPath string) error {
	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return fmt.Errorf("%w: resolve root %s", ErrInsecurePermissions, rootDir)
	}
	realTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return fmt.Errorf("%w: resolve target %s", ErrInsecurePermissions, targetPath)
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %s escapes %s", ErrInsecurePermissions, targetPath, rootDir)
	}
	return nil
}

func originRank(o Origin) int {
	switch o {
	case OriginBundled:
		return 0
	case OriginUser:
		return 1
	case OriginCustom:
		return 2
	case OriginRepoDeclared:
		return 3
	default:
		return 4
	}
}

type bundledSHA256Sums struct {
	byPath map[string]string
	byBase map[string]string
}

func loadBundledSHA256Sums(target pluginScanTarget) bundledSHA256Sums {
	if target.origin != OriginBundled {
		return bundledSHA256Sums{}
	}
	dirs := []string{target.manifestDir, target.binaryRoot, filepath.Dir(target.binaryRoot)}
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == "." {
			continue
		}
		dir = filepath.Clean(dir)
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		cand := filepath.Join(dir, "SHA256SUMS")
		fi, err := os.Lstat(cand)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return bundledSHA256Sums{}
		}
		data, err := readBoundedFile(cand, maxManifestReadBytes)
		if err != nil {
			return bundledSHA256Sums{}
		}
		return parseBundledSHA256Sums(data)
	}
	return bundledSHA256Sums{}
}

func parseBundledSHA256Sums(data []byte) bundledSHA256Sums {
	sums := bundledSHA256Sums{byPath: map[string]string{}, byBase: map[string]string{}}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) < 66 || strings.HasPrefix(line, "#") {
			continue
		}
		digest := strings.ToLower(line[:64])
		if !isValidSHA256Hex(digest) || (line[64] != ' ' && line[64] != '\t') {
			continue
		}
		rel := strings.TrimPrefix(strings.TrimSpace(line[64:]), "*")
		rel = filepath.ToSlash(rel)
		for strings.HasPrefix(rel, "./") {
			rel = strings.TrimPrefix(rel, "./")
		}
		if rel == "" {
			continue
		}
		if prev, exists := sums.byPath[rel]; !exists {
			sums.byPath[rel] = digest
		} else if prev != digest {
			sums.byPath[rel] = ""
		}
		base := path.Base(rel)
		if _, exists := sums.byBase[base]; !exists {
			sums.byBase[base] = digest
		} else {
			sums.byBase[base] = ""
		}
	}
	return sums
}

func (s bundledSHA256Sums) lookup(dirName, binBase string) string {
	for _, cand := range []string{
		"Helpers/plugins/" + dirName + "/" + binBase,
		"plugins/" + dirName + "/" + binBase,
		dirName + "/" + binBase,
	} {
		if sum, ok := s.byPath[cand]; ok {
			return sum
		}
	}
	return s.byBase[binBase]
}

func verifyBundledBinarySHA256(target pluginScanTarget, sums bundledSHA256Sums, dirName, binPath string) string {
	if target.origin != OriginBundled || len(sums.byPath) == 0 {
		return ""
	}
	expected := sums.lookup(dirName, filepath.Base(binPath))
	if expected == "" {
		return ""
	}
	actual, err := ComputeFileSHA256(binPath)
	if err != nil || subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return ""
	}
	return actual
}
