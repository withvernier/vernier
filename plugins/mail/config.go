package mail

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

const (
	DefaultUserAgent           = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
	DefaultLocale              = "ru-RU"
	DefaultTimezone            = "Russian Standard Time"
	DefaultTimeoutSeconds      = 30
	MinTimeoutSeconds          = 5
	MaxTimeoutSeconds          = 120
	DefaultPollIntervalSeconds = 120
	MinPollIntervalSeconds     = 30
	MaxPollIntervalSeconds     = 3600
	DefaultMaxAttachmentBytes  = 16 << 20 // 16 MiB
	MaxAllowedAttachmentBytes  = 64 << 20 // 64 MiB
	DefaultMaxBodyBytes        = 64 << 10 // 64 KiB
	MaxAllowedBodyBytes        = 256 << 10
	MaxCalendarWindowDays      = 90
	maxSecretsBytes            = 64 << 10
)

// Config holds validated runtime configuration for the OWA mail plugin.
type Config struct {
	BaseURL             *url.URL
	Username            string
	Password            string
	ResolveIP           string
	BypassProxy         bool
	CACertPEM           string
	Locale              string
	Timezone            string
	UserAgent           string
	AllowedFolders      []string
	SourceFolders       []string
	PollEnabled         bool
	PollFolders         []string
	PollSubjectFilter   string
	PollSenderAllowlist []string
	PollInterval        time.Duration
	MaxAttachmentBytes  int64
	MaxBodyBytes        int
	Timeout             time.Duration
	AttachmentExportDir string
	ScratchDir          string

	// AllowInsecureLoopback permits http:// only for loopback hosts in unit tests.
	AllowInsecureLoopback bool
}

// ReadSecretsFD3 reads one-shot JSON secrets from file descriptor 3 when VRN_SECRETS_FD=3.
func ReadSecretsFD3() (map[string]string, error) {
	if strings.TrimSpace(os.Getenv("VRN_SECRETS_FD")) != "3" {
		return nil, nil
	}
	f := os.NewFile(3, "vrn-secrets-fd3")
	if f == nil {
		return nil, errors.New("secrets fd:3 is unavailable")
	}
	defer f.Close()
	return ReadSecretsFromReader(f)
}

// ReadSecretsFromReader parses a bounded JSON map[string]string secrets payload.
func ReadSecretsFromReader(r io.Reader) (map[string]string, error) {
	if r == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxSecretsBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read secrets: %w", err)
	}
	if len(raw) > maxSecretsBytes {
		return nil, errors.New("secrets payload exceeds max size")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode secrets json: %w", err)
	}
	return out, nil
}

// ParseConfig validates plugin config and secrets (password must come strictly from secrets).
func ParseConfig(rawCfg map[string]any, secrets map[string]string) (Config, error) {
	return parseConfigWithOptions(rawCfg, secrets, false)
}

func parseConfigWithOptions(rawCfg map[string]any, secrets map[string]string, allowInsecureLoopback bool) (Config, error) {
	if rawCfg == nil {
		return Config{}, &APIError{Kind: ErrorKindValidation, Message: "конфигурация плагина mail не задана"}
	}
	if rawPwd, ok := rawCfg["password"]; ok && rawPwd != nil {
		if s, ok := rawPwd.(string); !ok || strings.TrimSpace(s) != "" {
			return Config{}, &APIError{Kind: ErrorKindValidation, Message: "password должен передаваться исключительно через канал секретов fd:3"}
		}
	}

	baseURL, err := parseBaseURL(stringField(rawCfg, "base_url"), allowInsecureLoopback)
	if err != nil {
		return Config{}, err
	}
	username := strings.TrimSpace(stringField(rawCfg, "username"))
	if err := validateControlFreeText(username, "username", 256, false); err != nil {
		return Config{}, err
	}
	password := ""
	if secrets != nil {
		password = secrets["password"]
	}
	if strings.TrimSpace(password) == "" {
		return Config{}, &APIError{Kind: ErrorKindAuth, Message: "секрет password не передан через канал секретов fd:3"}
	}
	if !utf8.ValidString(password) || strings.ContainsAny(password, "\x00\r\n") || len(password) > 4096 {
		return Config{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный формат секрета password"}
	}

	resolveIP := strings.TrimSpace(stringField(rawCfg, "resolve_ip"))
	if resolveIP != "" {
		if ip := net.ParseIP(resolveIP); ip == nil {
			return Config{}, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("некорректный IP-адрес resolve_ip: %q", resolveIP)}
		}
	}
	caCertPEM, err := pluginapi.ExtractCACertPEM(rawCfg)
	if err != nil {
		return Config{}, &APIError{Kind: ErrorKindValidation, Message: err.Error()}
	}
	if _, err := pluginapi.ParseCACertPEM(caCertPEM); err != nil {
		return Config{}, &APIError{Kind: ErrorKindValidation, Message: err.Error()}
	}

	bypassProxy := boolField(rawCfg, "bypass_proxy", true)
	locale := strings.TrimSpace(stringField(rawCfg, "locale"))
	if locale == "" {
		locale = DefaultLocale
	}
	if err := validateControlFreeText(locale, "locale", 32, false); err != nil {
		return Config{}, err
	}
	timezone := strings.TrimSpace(stringField(rawCfg, "timezone"))
	if timezone == "" {
		timezone = DefaultTimezone
	}
	if err := validateControlFreeText(timezone, "timezone", 128, false); err != nil {
		return Config{}, err
	}
	userAgent := strings.TrimSpace(stringField(rawCfg, "user_agent"))
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	if err := validateControlFreeText(userAgent, "user_agent", 512, false); err != nil {
		return Config{}, err
	}

	timeoutSec, err := intField(rawCfg, "timeout_seconds", DefaultTimeoutSeconds, MinTimeoutSeconds, MaxTimeoutSeconds)
	if err != nil {
		return Config{}, err
	}
	maxAttBytes, err := int64Field(rawCfg, "max_attachment_bytes", DefaultMaxAttachmentBytes, 1024, MaxAllowedAttachmentBytes)
	if err != nil {
		return Config{}, err
	}
	maxBodyBytes, err := intField(rawCfg, "max_body_bytes", DefaultMaxBodyBytes, 1024, MaxAllowedBodyBytes)
	if err != nil {
		return Config{}, err
	}
	exportDir, err := parseExportDir(stringField(rawCfg, "attachment_export_dir"))
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		BaseURL:               baseURL,
		Username:              username,
		Password:              password,
		ResolveIP:             resolveIP,
		BypassProxy:           bypassProxy,
		CACertPEM:             caCertPEM,
		Locale:                locale,
		Timezone:              timezone,
		UserAgent:             userAgent,
		MaxAttachmentBytes:    maxAttBytes,
		MaxBodyBytes:          maxBodyBytes,
		Timeout:               time.Duration(timeoutSec) * time.Second,
		AttachmentExportDir:   exportDir,
		AllowInsecureLoopback: allowInsecureLoopback,
	}
	if err := parseFolderAndPollConfig(rawCfg, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseFolderAndPollConfig(rawCfg map[string]any, cfg *Config) error {
	pollIntervalSec, err := intField(rawCfg, "poll_interval_seconds", DefaultPollIntervalSeconds, MinPollIntervalSeconds, MaxPollIntervalSeconds)
	if err != nil {
		return err
	}
	allowedFolders, err := stringListField(rawCfg, "allowed_folders", 128)
	if err != nil {
		return err
	}
	sourceFolders, err := stringListField(rawCfg, "source_folders", 128)
	if err != nil {
		return err
	}
	pollFolders, err := stringListField(rawCfg, "poll_folders", 128)
	if err != nil {
		return err
	}
	pollSenders, err := stringListField(rawCfg, "poll_sender_allowlist", 256)
	if err != nil {
		return err
	}
	pollSubject := strings.TrimSpace(stringField(rawCfg, "poll_subject_filter"))
	if err := validateControlFreeText(pollSubject, "poll_subject_filter", 256, true); err != nil {
		return err
	}
	cfg.AllowedFolders = allowedFolders
	cfg.SourceFolders = sourceFolders
	cfg.PollEnabled = boolField(rawCfg, "poll_enabled", false)
	cfg.PollFolders = pollFolders
	cfg.PollSubjectFilter = pollSubject
	cfg.PollSenderAllowlist = pollSenders
	cfg.PollInterval = time.Duration(pollIntervalSec) * time.Second
	return nil
}

// FolderAllowed reports whether name is permitted by AllowedFolders (empty list allows all).
func (c Config) FolderAllowed(name string) bool {
	if len(c.AllowedFolders) == 0 {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return false
	}
	for _, allowed := range c.AllowedFolders {
		if strings.ToLower(strings.TrimSpace(allowed)) == target {
			return true
		}
	}
	return false
}

func parseBaseURL(raw string, allowInsecureLoopback bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "обязательное поле base_url не задано"}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "некорректный base_url"}
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "base_url не должен содержать учётные данные, query или fragment"}
	}
	if strings.ContainsAny(u.Host, "* \t\r\n") {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "base_url содержит недопустимые символы в имени хоста"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" {
		if !(allowInsecureLoopback && scheme == "http" && isLoopbackHost(u.Hostname())) {
			return nil, &APIError{Kind: ErrorKindValidation, Message: "base_url должен использовать схему https://"}
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseExportDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if err := validateControlFreeText(trimmed, "attachment_export_dir", 512, false); err != nil {
		return "", err
	}
	for _, seg := range strings.Split(strings.ReplaceAll(trimmed, "\\", "/"), "/") {
		if seg == ".." {
			return "", &APIError{Kind: ErrorKindValidation, Message: "attachment_export_dir не должен содержать сегменты '..'"}
		}
	}
	return filepath.Clean(trimmed), nil
}

func validateControlFreeText(val, field string, maxBytes int, allowEmpty bool) error {
	if !utf8.ValidString(val) || strings.ContainsAny(val, "\x00\r\n") {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s содержит недопустимые символы", field)}
	}
	if !allowEmpty && strings.TrimSpace(val) == "" {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s не может быть пустым", field)}
	}
	if len(val) > maxBytes {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s превышает лимит %d байт", field, maxBytes)}
	}
	return nil
}

func stringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func boolField(m map[string]any, key string, def bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		return def
	}
	return b
}

func intField(m map[string]any, key string, def, minVal, maxVal int) (int, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return def, nil
	}
	n, ok := toInt64(v)
	if !ok || n < int64(minVal) || n > int64(maxVal) {
		return 0, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s должно быть целым числом от %d до %d", key, minVal, maxVal)}
	}
	return int(n), nil
}

func int64Field(m map[string]any, key string, def, minVal, maxVal int64) (int64, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return def, nil
	}
	n, ok := toInt64(v)
	if !ok || n < minVal || n > maxVal {
		return 0, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s должно быть целым числом от %d до %d", key, minVal, maxVal)}
	}
	return n, nil
}

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		if math.Trunc(x) != x || math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func stringListField(m map[string]any, key string, maxItemLen int) ([]string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	var raw []string
	switch list := v.(type) {
	case []string:
		raw = list
	case []any:
		raw = make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s должно содержать список строк", key)}
			}
			raw = append(raw, s)
		}
	default:
		return nil, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s должно содержать список строк", key)}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if err := validateControlFreeText(trimmed, key, maxItemLen, false); err != nil {
			return nil, err
		}
		out = append(out, trimmed)
	}
	return out, nil
}
