package pluginapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// ManifestVersionV1 is the supported Manifest schema version.
	ManifestVersionV1 = 1
	// MaxConfigSchemaFields caps the number of fields allowed in config_schema.
	MaxConfigSchemaFields = 128
	// FileAccessReadOnlyRef grants access only to host-staged read-only FileRef paths.
	FileAccessReadOnlyRef = "read_only_ref"
)

// ConfigFieldType identifies a strictly-typed plugin configuration field.
type ConfigFieldType string

const (
	FieldTypeString     ConfigFieldType = "string"
	FieldTypeInt        ConfigFieldType = "int"
	FieldTypeFloat      ConfigFieldType = "float"
	FieldTypeBool       ConfigFieldType = "bool"
	FieldTypeStringList ConfigFieldType = "string_list"
	FieldTypeDuration   ConfigFieldType = "duration"
	FieldTypeURL        ConfigFieldType = "url"
)

var (
	pluginIDRe    = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)
	semverLikeRe  = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	configFieldRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// Manifest declares a plugin's identity, capabilities, permissions, and strict config_schema (Manifest v1).
type Manifest struct {
	ManifestVersion int          `json:"manifest_version"`
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Version         string       `json:"version"`
	Description     string       `json:"description,omitempty"`
	Capabilities    []Capability `json:"capabilities"`
	Permissions     Permissions  `json:"permissions,omitempty"`
	ConfigSchema    ConfigSchema `json:"config_schema,omitempty"`
	MinProtocol     int          `json:"min_protocol,omitempty"`
	MaxProtocol     int          `json:"max_protocol,omitempty"`
}

// Permissions declares least-privilege host permissions requested by a plugin.
type Permissions struct {
	Network    []string `json:"network,omitempty"`
	FileAccess []string `json:"file_access,omitempty"`
	Secrets    []string `json:"secrets,omitempty"`
}

// ConfigSchema declares the strict, closed-world configuration contract for a plugin.
type ConfigSchema struct {
	Fields []ConfigField `json:"fields,omitempty"`
}

// ConfigField defines one typed setting in ConfigSchema.
type ConfigField struct {
	Name        string          `json:"name"`
	Type        ConfigFieldType `json:"type"`
	Description string          `json:"description,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Secret      bool            `json:"secret,omitempty"`
	Default     any             `json:"default,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	Pattern     string          `json:"pattern,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	MinLength   *int            `json:"min_length,omitempty"`
	MaxLength   *int            `json:"max_length,omitempty"`
}

// ParseManifest strictly decodes and validates a Manifest v1 JSON payload.
// Unknown JSON fields and trailing data are rejected.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := decodeStrictJSON(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// SecretKeys returns the sorted list of field names marked Secret in ConfigSchema.
func (m Manifest) SecretKeys() []string {
	var keys []string
	for _, f := range m.ConfigSchema.Fields {
		if f.Secret {
			keys = append(keys, f.Name)
		}
	}
	slices.Sort(keys)
	return keys
}

// Validate checks all Manifest v1 invariants, permissions, capabilities, and config_schema.
func (m Manifest) Validate() error {
	if m.ManifestVersion != ManifestVersionV1 {
		return fmt.Errorf("%w: manifest_version must be %d", ErrInvalidManifest, ManifestVersionV1)
	}
	if !pluginIDRe.MatchString(m.ID) || strings.Contains(m.ID, "..") {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, m.ID)
	}
	name := strings.TrimSpace(m.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 || strings.ContainsAny(name, "\r\n\x00") {
		return fmt.Errorf("%w: invalid plugin name", ErrInvalidManifest)
	}
	if !semverLikeRe.MatchString(m.Version) {
		return fmt.Errorf("%w: version %q must be semver (e.g. 1.0.0)", ErrInvalidManifest, m.Version)
	}
	if m.MinProtocol < 0 || m.MaxProtocol < 0 || (m.MinProtocol > 0 && m.MaxProtocol > 0 && m.MinProtocol > m.MaxProtocol) {
		return fmt.Errorf("%w: invalid protocol range [%d..%d]", ErrInvalidManifest, m.MinProtocol, m.MaxProtocol)
	}
	if err := validateCapabilities(m.Capabilities); err != nil {
		return err
	}
	if err := m.ConfigSchema.Validate(); err != nil {
		return err
	}
	return validatePermissions(m.Permissions, m.ConfigSchema)
}

func validateCapabilities(caps []Capability) error {
	if len(caps) == 0 {
		return fmt.Errorf("%w: at least one capability is required", ErrInvalidManifest)
	}
	seen := make(map[Capability]struct{}, len(caps))
	for _, c := range caps {
		if err := ValidateCapability(c); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
		}
		if _, dup := seen[c]; dup {
			return fmt.Errorf("%w: duplicate capability %q", ErrInvalidManifest, c)
		}
		seen[c] = struct{}{}
	}
	return nil
}

func validatePermissions(perms Permissions, schema ConfigSchema) error {
	seenNet := make(map[string]struct{}, len(perms.Network))
	for _, raw := range perms.Network {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" || strings.ContainsAny(h, "/*?#@ \t\r\n\x00\\") || strings.Contains(h, "://") {
			return fmt.Errorf("%w: invalid network host permission %q", ErrInvalidManifest, raw)
		}
		if strings.Contains(h, ":") {
			if host, _, err := net.SplitHostPort(h); err != nil || host == "" {
				return fmt.Errorf("%w: invalid network host:port %q", ErrInvalidManifest, raw)
			}
		}
		if _, dup := seenNet[h]; dup {
			return fmt.Errorf("%w: duplicate network host %q", ErrInvalidManifest, h)
		}
		seenNet[h] = struct{}{}
	}
	seenFA := make(map[string]struct{}, len(perms.FileAccess))
	for _, mode := range perms.FileAccess {
		if mode != FileAccessReadOnlyRef {
			return fmt.Errorf("%w: unsupported file_access permission %q", ErrInvalidManifest, mode)
		}
		if _, dup := seenFA[mode]; dup {
			return fmt.Errorf("%w: duplicate file_access permission %q", ErrInvalidManifest, mode)
		}
		seenFA[mode] = struct{}{}
	}
	secretFields := make(map[string]bool, len(schema.Fields))
	for _, f := range schema.Fields {
		if f.Secret {
			secretFields[f.Name] = true
		}
	}
	seenSec := make(map[string]struct{}, len(perms.Secrets))
	for _, name := range perms.Secrets {
		if !secretFields[name] {
			return fmt.Errorf("%w: permission secret %q is not declared as secret in config_schema", ErrInvalidManifest, name)
		}
		if _, dup := seenSec[name]; dup {
			return fmt.Errorf("%w: duplicate permission secret %q", ErrInvalidManifest, name)
		}
		seenSec[name] = struct{}{}
	}
	return nil
}

// Validate checks that ConfigSchema itself is well-formed and internally consistent.
func (s ConfigSchema) Validate() error {
	if len(s.Fields) > MaxConfigSchemaFields {
		return fmt.Errorf("%w: too many fields (%d > %d)", ErrInvalidConfigSchema, len(s.Fields), MaxConfigSchemaFields)
	}
	seen := make(map[string]struct{}, len(s.Fields))
	for _, f := range s.Fields {
		if !configFieldRe.MatchString(f.Name) {
			return fmt.Errorf("%w: invalid field name %q", ErrInvalidConfigSchema, f.Name)
		}
		if _, dup := seen[f.Name]; dup {
			return fmt.Errorf("%w: duplicate field %q", ErrInvalidConfigSchema, f.Name)
		}
		seen[f.Name] = struct{}{}
		if err := validateConfigFieldSchema(f); err != nil {
			return err
		}
	}
	return nil
}

func validateConfigFieldSchema(f ConfigField) error {
	if !isKnownFieldType(f.Type) {
		return fmt.Errorf("%w: field %q has unknown type %q", ErrInvalidConfigSchema, f.Name, f.Type)
	}
	if f.Secret && (f.Type != FieldTypeString || f.Default != nil) {
		return fmt.Errorf("%w: secret field %q must be type string with no default", ErrInvalidConfigSchema, f.Name)
	}
	if err := validateFieldConstraints(f); err != nil {
		return err
	}
	if f.Default != nil {
		if err := validateFieldValue(f, f.Default); err != nil {
			return fmt.Errorf("%w: invalid default for %q: %w", ErrInvalidConfigSchema, f.Name, err)
		}
	}
	return nil
}

func validateFieldConstraints(f ConfigField) error {
	stringLike := f.Type == FieldTypeString || f.Type == FieldTypeStringList
	numeric := f.Type == FieldTypeInt || f.Type == FieldTypeFloat
	if len(f.Enum) > 0 {
		if !stringLike {
			return fmt.Errorf("%w: enum requires string or string_list for %q", ErrInvalidConfigSchema, f.Name)
		}
		seen := make(map[string]struct{}, len(f.Enum))
		for _, v := range f.Enum {
			if _, dup := seen[v]; v == "" || dup {
				return fmt.Errorf("%w: invalid or duplicate enum entry %q in %q", ErrInvalidConfigSchema, v, f.Name)
			}
			seen[v] = struct{}{}
		}
	}
	if f.Pattern != "" {
		if !stringLike {
			return fmt.Errorf("%w: pattern requires string or string_list for %q", ErrInvalidConfigSchema, f.Name)
		}
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return fmt.Errorf("%w: invalid pattern for %q: %w", ErrInvalidConfigSchema, f.Name, err)
		}
	}
	if f.Min != nil || f.Max != nil {
		if !numeric || (f.Min != nil && !isFinite(*f.Min)) || (f.Max != nil && !isFinite(*f.Max)) || (f.Min != nil && f.Max != nil && *f.Min > *f.Max) {
			return fmt.Errorf("%w: invalid min/max bounds for %q", ErrInvalidConfigSchema, f.Name)
		}
	}
	if f.MinLength != nil || f.MaxLength != nil {
		if !stringLike || (f.MinLength != nil && *f.MinLength < 0) || (f.MaxLength != nil && *f.MaxLength < 0) || (f.MinLength != nil && f.MaxLength != nil && *f.MinLength > *f.MaxLength) {
			return fmt.Errorf("%w: invalid min_length/max_length bounds for %q", ErrInvalidConfigSchema, f.Name)
		}
	}
	return nil
}

// ValidateConfig strictly validates cfg and secrets against the closed ConfigSchema.
// Unknown keys are rejected, secret fields must arrive exclusively via secrets,
// and non-secret fields must arrive exclusively via cfg.
func (s ConfigSchema) ValidateConfig(cfg map[string]any, secrets map[string]string) error {
	if err := s.Validate(); err != nil {
		return err
	}
	fields := make(map[string]ConfigField, len(s.Fields))
	for _, f := range s.Fields {
		fields[f.Name] = f
	}
	for k := range cfg {
		f, ok := fields[k]
		if !ok {
			return fmt.Errorf("%w: unknown config key %q", ErrInvalidConfig, k)
		}
		if f.Secret {
			return fmt.Errorf("%w: secret field %q must be passed in secrets, not plaintext config", ErrInvalidConfig, k)
		}
	}
	for k := range secrets {
		f, ok := fields[k]
		if !ok {
			return fmt.Errorf("%w: unknown secret key %q", ErrInvalidConfig, k)
		}
		if !f.Secret {
			return fmt.Errorf("%w: non-secret field %q must be passed in config, not secrets", ErrInvalidConfig, k)
		}
	}
	for _, f := range s.Fields {
		if err := validateSchemaEntry(f, cfg, secrets); err != nil {
			return err
		}
	}
	return nil
}

func validateSchemaEntry(f ConfigField, cfg map[string]any, secrets map[string]string) error {
	if f.Secret {
		val := secrets[f.Name]
		if val == "" {
			if f.Required {
				return fmt.Errorf("%w: missing required secret %q", ErrInvalidConfig, f.Name)
			}
			return nil
		}
		if err := validateStringValue(f, val); err != nil {
			return fmt.Errorf("%w: secret %q: %w", ErrInvalidConfig, f.Name, err)
		}
		return nil
	}
	val, present := cfg[f.Name]
	if !present || val == nil {
		if f.Required && f.Default == nil {
			return fmt.Errorf("%w: missing required config field %q", ErrInvalidConfig, f.Name)
		}
		return nil
	}
	if err := validateFieldValue(f, val); err != nil {
		return fmt.Errorf("%w: field %q: %w", ErrInvalidConfig, f.Name, err)
	}
	return nil
}

// ApplyDefaults returns a shallow copy of cfg populated with non-secret schema defaults.
func (s ConfigSchema) ApplyDefaults(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg)+len(s.Fields))
	for k, v := range cfg {
		out[k] = v
	}
	for _, f := range s.Fields {
		if f.Secret || f.Default == nil {
			continue
		}
		if v, ok := out[f.Name]; !ok || v == nil {
			out[f.Name] = f.Default
		}
	}
	return out
}

func isKnownFieldType(t ConfigFieldType) bool {
	switch t {
	case FieldTypeString, FieldTypeInt, FieldTypeFloat, FieldTypeBool, FieldTypeStringList, FieldTypeDuration, FieldTypeURL:
		return true
	default:
		return false
	}
}

func validateFieldValue(f ConfigField, val any) error {
	switch f.Type {
	case FieldTypeString:
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("expected string, got %T", val)
		}
		return validateStringValue(f, s)
	case FieldTypeInt:
		n, ok := asFloat64(val)
		if !ok || math.Trunc(n) != n {
			return fmt.Errorf("expected integer, got %T", val)
		}
		return validateNumericRange(f, n)
	case FieldTypeFloat:
		n, ok := asFloat64(val)
		if !ok {
			return fmt.Errorf("expected number, got %T", val)
		}
		return validateNumericRange(f, n)
	case FieldTypeBool:
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("expected bool, got %T", val)
		}
		return nil
	case FieldTypeStringList:
		return validateStringListValue(f, val)
	case FieldTypeDuration:
		return validateDurationValue(val)
	case FieldTypeURL:
		return validateURLValue(val)
	default:
		return fmt.Errorf("unknown field type %q", f.Type)
	}
}

func validateStringValue(f ConfigField, s string) error {
	n := utf8.RuneCountInString(s)
	if (f.MinLength != nil && n < *f.MinLength) || (f.MaxLength != nil && n > *f.MaxLength) {
		return fmt.Errorf("string length %d out of bounds", n)
	}
	return validateStringItem(f, s, nil)
}

func validateStringListValue(f ConfigField, val any) error {
	items, ok := asStringSlice(val)
	if !ok {
		return fmt.Errorf("expected string_list, got %T", val)
	}
	if (f.MinLength != nil && len(items) < *f.MinLength) || (f.MaxLength != nil && len(items) > *f.MaxLength) {
		return fmt.Errorf("list length %d out of bounds", len(items))
	}
	var re *regexp.Regexp
	if f.Pattern != "" {
		var err error
		if re, err = regexp.Compile(f.Pattern); err != nil {
			return err
		}
	}
	for i, item := range items {
		if err := validateStringItem(f, item, re); err != nil {
			return fmt.Errorf("item[%d]: %w", i, err)
		}
	}
	return nil
}

func validateStringItem(f ConfigField, s string, precompiled *regexp.Regexp) error {
	if strings.ContainsRune(s, '\x00') {
		return fmt.Errorf("string must not contain NUL byte")
	}
	if len(f.Enum) > 0 && !slices.Contains(f.Enum, s) {
		return fmt.Errorf("value %q is not in allowed enum", s)
	}
	if f.Pattern != "" {
		re := precompiled
		if re == nil {
			var err error
			if re, err = regexp.Compile(f.Pattern); err != nil {
				return err
			}
		}
		if !re.MatchString(s) {
			return fmt.Errorf("value does not match pattern %q", f.Pattern)
		}
	}
	return nil
}

func validateDurationValue(val any) error {
	s, ok := val.(string)
	if !ok {
		return fmt.Errorf("expected duration string, got %T", val)
	}
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d < 0 {
		return fmt.Errorf("invalid or negative duration %q", s)
	}
	return nil
}

func validateURLValue(val any) error {
	s, ok := val.(string)
	if !ok {
		return fmt.Errorf("expected url string, got %T", val)
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00 ") {
		return fmt.Errorf("invalid url")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("url must use http/https with valid host and no embedded credentials")
	}
	return nil
}

func validateNumericRange(f ConfigField, n float64) error {
	if (f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max) {
		return fmt.Errorf("value %v out of bounds", n)
	}
	return nil
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func asFloat64(val any) (float64, bool) {
	switch v := val.(type) {
	case float64:
		return v, isFinite(v)
	case float32:
		return float64(v), isFinite(float64(v))
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case int32:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil && isFinite(f)
	default:
		return 0, false
	}
}

func asStringSlice(val any) ([]string, bool) {
	switch v := val.(type) {
	case []string:
		return v, true
	case []any:
		out := make([]string, len(v))
		for i, elem := range v {
			s, ok := elem.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}
