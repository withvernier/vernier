package runtimeconfig

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// SourceKind classifies the origin layer of a configuration value.
type SourceKind string

const (
	SourceDefault SourceKind = "default"
	SourceFile    SourceKind = "runtime.yaml"
	SourceProject SourceKind = "projects"
	SourceEnv     SourceKind = "env"
	SourceFlag    SourceKind = "flag"

	RedactedPlaceholder = "[REDACTED]"
)

// Provenance tracks where an effective configuration key came from.
type Provenance struct {
	Key         string     `json:"key"`
	Kind        SourceKind `json:"kind"`
	Source      string     `json:"source"`
	EnvVar      string     `json:"env_var,omitempty"`
	Deprecated  bool       `json:"deprecated,omitempty"`
	Replacement string     `json:"replacement,omitempty"`
	Secret      bool       `json:"secret,omitempty"`
}

// FlagOverride represents an explicitly passed CLI flag value for a canonical config key.
type FlagOverride struct {
	Flag  string
	Value any
}

// LoadOptions configures how LoadSnapshot resolves and merges configuration layers.
type LoadOptions struct {
	ConfigPath    string
	Project       string
	ContainerMode *bool
	Flags         map[string]FlagOverride
	LookupEnv     func(string) (string, bool)
}

// ConfigSnapshot is an immutable, validated point-in-time configuration view with provenance.
type ConfigSnapshot struct {
	Config     Config                `json:"config"`
	ConfigPath string                `json:"config_path,omitempty"`
	Project    string                `json:"project,omitempty"`
	LoadedAt   time.Time             `json:"loaded_at"`
	Provenance map[string]Provenance `json:"provenance"`
	Warnings   []CompatWarning       `json:"warnings,omitempty"`
}

// EffectiveView is a diagnostic representation of ConfigSnapshot with all secrets masked.
type EffectiveView struct {
	Config     Config          `json:"config"`
	ConfigPath string          `json:"config_path,omitempty"`
	Project    string          `json:"project,omitempty"`
	LoadedAt   time.Time       `json:"loaded_at"`
	Provenance []Provenance    `json:"provenance"`
	Warnings   []CompatWarning `json:"warnings,omitempty"`
}

var currentSnapshot atomic.Pointer[ConfigSnapshot]

// CurrentSnapshot returns the cached process-wide ConfigSnapshot, or nil if none was cached yet.
func CurrentSnapshot() *ConfigSnapshot {
	return currentSnapshot.Load()
}

// SetCurrentSnapshot stores s as the process-wide cached ConfigSnapshot.
func SetCurrentSnapshot(s *ConfigSnapshot) {
	currentSnapshot.Store(s)
}

// ResetCurrentSnapshot clears the cached process-wide ConfigSnapshot.
func ResetCurrentSnapshot() {
	currentSnapshot.Store(nil)
}

// LoadAndCache loads a ConfigSnapshot with opts and atomically caches it as CurrentSnapshot.
func LoadAndCache(opts LoadOptions) (*ConfigSnapshot, error) {
	snap, err := LoadSnapshot(opts)
	if err != nil {
		return nil, err
	}
	SetCurrentSnapshot(snap)
	return snap, nil
}

// LoadSnapshot resolves defaults < runtime.yaml < projects.<id> < compat env < CLI flags,
// validates all sections fail-fast, and returns an immutable ConfigSnapshot with provenance.
func LoadSnapshot(opts LoadOptions) (*ConfigSnapshot, error) {
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	containerMode := isContainerModeWithLookup(opts.ContainerMode, lookup)
	path, explicit, err := resolveConfigPathWithOptions(opts.ConfigPath, containerMode, lookup)
	if err != nil {
		return nil, err
	}
	var data []byte
	if path != "" {
		if containerMode {
			data, err = readContainerConfig(path, explicit)
		} else {
			data, err = readPrivate(path, explicit)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	cfg, prov, warnings, err := parseWithOptions(data, opts.Project, lookup, opts.Flags)
	if err != nil {
		if path != "" && explicit {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if path != "" && len(data) > 0 && !strings.HasPrefix(err.Error(), "VRN_") && !strings.HasPrefix(err.Error(), "DATABASE_URL") {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return nil, err
	}
	return &ConfigSnapshot{
		Config:     cfg,
		ConfigPath: path,
		Project:    opts.Project,
		LoadedAt:   time.Now().UTC(),
		Provenance: prov,
		Warnings:   warnings,
	}, nil
}

// ProvenanceFor returns the provenance entry for canonicalKey, falling back to default metadata.
func (s *ConfigSnapshot) ProvenanceFor(canonicalKey string) Provenance {
	if s != nil {
		if p, ok := s.Provenance[canonicalKey]; ok {
			return p
		}
	}
	return Provenance{
		Key:    canonicalKey,
		Kind:   SourceDefault,
		Source: string(SourceDefault),
		Secret: IsSecretKey(canonicalKey),
	}
}

// EffectiveView returns a diagnostic snapshot with all secrets masked and provenance sorted by key.
func (s *ConfigSnapshot) EffectiveView() EffectiveView {
	if s == nil {
		return EffectiveView{}
	}
	entries := make([]Provenance, 0, len(s.Provenance))
	for _, p := range s.Provenance {
		entries = append(entries, p)
	}
	slices.SortFunc(entries, func(a, b Provenance) int {
		return strings.Compare(a.Key, b.Key)
	})
	return EffectiveView{
		Config:     s.Config.Redacted(),
		ConfigPath: s.ConfigPath,
		Project:    s.Project,
		LoadedAt:   s.LoadedAt,
		Provenance: entries,
		Warnings:   slices.Clone(s.Warnings),
	}
}

// Redacted returns a copy of Config with all secret fields masked for diagnostic output.
func (c Config) Redacted() Config {
	out := c
	if strings.TrimSpace(out.Database.URL) != "" {
		out.Database.URL = SanitizeDSN(out.Database.URL)
	}
	if strings.TrimSpace(out.RAG.EmbedAPIKey) != "" {
		out.RAG.EmbedAPIKey = RedactedPlaceholder
	}
	if strings.TrimSpace(out.RAG.RerankAPIKey) != "" {
		out.RAG.RerankAPIKey = RedactedPlaceholder
	}
	return out
}

var kvPasswordPattern = regexp.MustCompile(`(?i)\b(password|passfile|sslpassword)\s*=\s*('[^']*'|\S+)`)

// SanitizeDSN masks embedded passwords in PostgreSQL URI or key=value DSN strings.
func SanitizeDSN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if u, err := url.Parse(trimmed); err == nil {
			if u.User != nil {
				if _, hasPass := u.User.Password(); hasPass {
					u.User = url.UserPassword(u.User.Username(), "***")
				}
			}
			q := u.Query()
			changed := false
			for k := range q {
				switch strings.ToLower(k) {
				case "password", "passfile", "sslpassword":
					q.Set(k, "***")
					changed = true
				}
			}
			if changed {
				u.RawQuery = q.Encode()
			}
			return strings.ReplaceAll(u.String(), "%2A%2A%2A", "***")
		}
	}
	return kvPasswordPattern.ReplaceAllString(trimmed, "$1=***")
}

func defaultProvenance() map[string]Provenance {
	keys := []string{
		"backup.interval",
		"backup.keep",
		"backup.timeout",
		"startup.migration_idle_timeout",
		"integrations.jira_timeout",
		"integrations.jira_retry_budget",
		"integrations.git_remote_timeout",
		"integrations.pr_timeout",
		"integrations.llama_startup_timeout",
		"integrations.embed_timeout",
		"integrations.embed_http_timeout",
		"integrations.pdf_timeout",
		"integrations.max_file_bytes",
		"integrations.tree_max_bytes",
		"integrations.tree_max_files",
		"database.mode",
		"rag.vector_backend",
		"logging.level",
		"logging.format",
	}
	prov := make(map[string]Provenance, len(keys))
	for _, k := range keys {
		prov[k] = Provenance{
			Key:    k,
			Kind:   SourceDefault,
			Source: string(SourceDefault),
			Secret: IsSecretKey(k),
		}
	}
	return prov
}

func applyFlagOverrides(c *Config, prov map[string]Provenance, flags map[string]FlagOverride) error {
	if len(flags) == 0 {
		return nil
	}
	keys := make([]string, 0, len(flags))
	for k := range flags {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		ov := flags[key]
		if err := setConfigField(c, key, ov.Value); err != nil {
			flagName := ov.Flag
			if flagName == "" {
				flagName = key
			}
			return fmt.Errorf("flag %s: %w", flagName, err)
		}
		sourceLabel := "flag:" + ov.Flag
		if ov.Flag == "" {
			sourceLabel = "flag:" + key
		}
		c.Sources[key] = sourceLabel
		if prov != nil {
			prov[key] = Provenance{
				Key:    key,
				Kind:   SourceFlag,
				Source: sourceLabel,
				Secret: IsSecretKey(key),
			}
		}
	}
	syncSharedFields(c, prov)
	return nil
}
