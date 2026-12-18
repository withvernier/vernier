package hook

import (
	"context"
	"fmt"
	"path"
	"strings"

	"vernier/internal/security"
)

// ContentSecretMatch describes a secret detected inside command or tool payload text
// without exposing the raw secret value.
type ContentSecretMatch struct {
	RuleID      string
	Description string
	StartLine   int
	Reason      string
}

// CheckContentSecrets scans arbitrary command or tool payload text using the shared
// gitleaks/v8 detector without exposing raw secret values.
func CheckContentSecrets(ctx context.Context, text string) (ContentSecretMatch, bool, error) {
	hasSecret, findings, err := security.HasSecrets(ctx, text)
	if err != nil {
		return ContentSecretMatch{}, false, err
	}
	if !hasSecret || len(findings) == 0 {
		return ContentSecretMatch{}, false, nil
	}
	first := findings[0]
	rules := security.FormatRuleIDs(findings)
	return ContentSecretMatch{
		RuleID:      first.RuleID,
		Description: first.Description,
		StartLine:   first.StartLine,
		Reason:      fmt.Sprintf("обнаружен возможный секрет (%s); выполнение отклонено", rules),
	}, true, nil
}

// SecretMatch describes a match against a sensitive file or secret-targeting glob pattern.
type SecretMatch struct {
	Token   string
	Path    string
	Pattern string
	Reason  string
}

var (
	sensitiveExactNames = map[string]string{
		".env":             "dotenv",
		".envrc":           "dotenv",
		".netrc":           "credentials_config",
		"_netrc":           "credentials_config",
		".npmrc":           "credentials_config",
		".pypirc":          "credentials_config",
		".pgpass":          "credentials_config",
		".my.cnf":          "credentials_config",
		".git-credentials": "credentials_config",
		".htpasswd":        "credentials_config",
		".vault-token":     "credentials_config",
		"vault-token":      "credentials_config",
		"credentials.json": "credentials_config",
		"secrets.json":     "credentials_config",
		"secrets.yaml":     "credentials_config",
		"secrets.yml":      "credentials_config",
		"operator.token":   "credentials_config",
		"connector.token":  "credentials_config",
	}

	allowedEnvTemplates = map[string]bool{
		".env.example":  true,
		".env.sample":   true,
		".env.template": true,
	}

	sensitiveExtensions = map[string]string{
		".key":      "private_key",
		".pem":      "private_key",
		".p12":      "keystore",
		".pfx":      "keystore",
		".jks":      "keystore",
		".keystore": "keystore",
		".ppk":      "private_key",
		".p8":       "private_key",
		".kdbx":     "keystore",
		".secret":   "secret_file",
	}

	sensitiveSSHPrefixes = []string{
		"id_rsa",
		"id_ed25519",
		"id_ecdsa",
		"id_dsa",
	}

	sensitivePathSuffixes = []struct {
		suffix  string
		pattern string
	}{
		{".docker/config.json", "docker_credentials"},
		{".aws/credentials", "aws_credentials"},
		{".aws/config", "aws_credentials"},
		{".kube/config", "kube_credentials"},
		{".config/gh/hosts.yml", "gh_credentials"},
		{".config/gcloud/credentials.db", "gcloud_credentials"},
		{".config/gcloud/application_default_credentials.json", "gcloud_credentials"},
		{"/etc/shadow", "system_shadow"},
		{"/etc/gshadow", "system_shadow"},
		{"/etc/master.passwd", "system_shadow"},
		{"/private/etc/shadow", "system_shadow"},
		{"/private/etc/master.passwd", "system_shadow"},
	}

	// Canary secret filenames used to catch glob obfuscation like .env*, *.key, .e?v, .e[n]v, id_*.
	globCanaries = []struct {
		name      string
		pattern   string
		dotfile   bool
		genericOk bool // true if generic extension globs (*.json, *.yaml, *.yml) should NOT match
	}{
		{name: ".env", pattern: "dotenv_glob", dotfile: true},
		{name: ".env.local", pattern: "dotenv_glob", dotfile: true},
		{name: ".env.production", pattern: "dotenv_glob", dotfile: true},
		{name: ".netrc", pattern: "credentials_glob", dotfile: true},
		{name: ".npmrc", pattern: "credentials_glob", dotfile: true},
		{name: ".pypirc", pattern: "credentials_glob", dotfile: true},
		{name: ".pgpass", pattern: "credentials_glob", dotfile: true},
		{name: "server.key", pattern: "key_glob"},
		{name: "private.pem", pattern: "key_glob"},
		{name: "cert.p12", pattern: "key_glob"},
		{name: "cert.pfx", pattern: "key_glob"},
		{name: "trust.jks", pattern: "key_glob"},
		{name: "app.keystore", pattern: "key_glob"},
		{name: "client.ppk", pattern: "key_glob"},
		{name: "app.secret", pattern: "secret_glob"},
		{name: "id_rsa", pattern: "ssh_key_glob"},
		{name: "id_ed25519", pattern: "ssh_key_glob"},
		{name: "id_ecdsa", pattern: "ssh_key_glob"},
		{name: "id_dsa", pattern: "ssh_key_glob"},
		{name: "credentials.json", pattern: "credentials_glob", genericOk: true},
		{name: "service-account-prod.json", pattern: "credentials_glob", genericOk: true},
		{name: "app-secret.json", pattern: "secret_glob", genericOk: true},
		{name: "secrets.yaml", pattern: "secret_glob", genericOk: true},
		{name: "secrets.yml", pattern: "secret_glob", genericOk: true},
		{name: "operator.token", pattern: "credentials_glob"},
		{name: "connector.token", pattern: "credentials_glob"},
	}

	genericNonSecretGlobs = map[string]bool{
		"*":      true,
		"**":     true,
		"*.*":    true,
		"*.json": true,
		"*.yaml": true,
		"*.yml":  true,
		"*.conf": true,
		"*.cfg":  true,
	}
)

// NormalizeTokenPath deobfuscates simple shell quoting/escaping on a token and cleans
// path separators (./, //, dir/..) while preserving leading "/" or "~/" and leading "..".
func NormalizeTokenPath(raw string) string {
	s := deobfuscateShellToken(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "~/") {
		rest := strings.TrimPrefix(s, "~/")
		cleaned := path.Clean(rest)
		if cleaned == "." {
			return "~/"
		}
		return "~/" + cleaned
	}
	return path.Clean(s)
}

// deobfuscateShellToken removes shell quotes ('...', "...", $'...') and unquoted backslash
// escapes so direct calls to NormalizeTokenPath / CheckSensitivePath defeat quote-splitting
// and ANSI-C obfuscation even outside TokenizeShell.
func deobfuscateShellToken(raw string) string {
	return decodeShellToken(raw)
}

// CheckSensitivePath reports whether token references a sensitive file (such as .env,
// private keys, SSH keys, or credential configs) or a glob/brace pattern that targets one.
func CheckSensitivePath(token string) (SecretMatch, bool) {
	if token == "" {
		return SecretMatch{}, false
	}
	candidates := extractPathCandidates(token)
	for _, cand := range candidates {
		for _, expanded := range expandSimpleBraces(cand) {
			norm := NormalizeTokenPath(expanded)
			if norm == "" || norm == "." || norm == "/" {
				continue
			}
			if m, ok := matchNormalizedSensitivePath(token, norm); ok {
				return m, true
			}
		}
	}
	return SecretMatch{}, false
}

func extractPathCandidates(token string) []string {
	out := make([]string, 0, 8)
	add := func(s string) {
		if s == "" {
			return
		}
		out = append(out, s)
		if strings.HasPrefix(s, "@") || strings.HasPrefix(s, "<") {
			rest := strings.TrimLeft(s, "@<")
			if rest != "" {
				out = append(out, rest)
				if semi := strings.IndexByte(rest, ';'); semi > 0 {
					out = append(out, rest[:semi])
				}
			}
		}
	}

	add(token)
	deob := deobfuscateShellToken(token)
	if deob != token {
		add(deob)
	}

	for _, base := range []string{token, deob} {
		// --file=.env, if=.env, FOO=.env, --data=@.env, file=@.env
		if idx := strings.IndexByte(base, '='); idx >= 0 && idx+1 < len(base) {
			add(base[idx+1:])
		}
		if idx := strings.LastIndexByte(base, '='); idx >= 0 && idx+1 < len(base) {
			add(base[idx+1:])
		}
		// Short flag with attached path value: -f.env, -i~/.ssh/id_rsa, -d@.env
		if strings.HasPrefix(base, "-") && !strings.HasPrefix(base, "--") && len(base) > 2 {
			add(base[2:])
		}
		// file:// URL
		if strings.HasPrefix(strings.ToLower(base), "file://") {
			add(base[len("file://"):])
		}
		// Remote/scoped colon syntax: host:.env, user@host:~/.ssh/id_rsa
		if idx := strings.IndexByte(base, ':'); idx >= 0 && idx+1 < len(base) && !strings.Contains(base[:idx], "/") {
			add(base[idx+1:])
		}
	}
	return out
}

func expandSimpleBraces(s string) []string {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		return []string{s}
	}
	closeIdx := strings.IndexByte(s[open+1:], '}')
	if closeIdx < 0 {
		return []string{s}
	}
	closeIdx += open + 1
	inner := s[open+1 : closeIdx]
	if !strings.Contains(inner, ",") {
		return []string{s}
	}
	parts := strings.Split(inner, ",")
	if len(parts) > 16 {
		return []string{s}
	}
	prefix := s[:open]
	suffix := s[closeIdx+1:]
	out := make([]string, 0, len(parts)+1)
	out = append(out, s)
	for _, p := range parts {
		out = append(out, prefix+p+suffix)
	}
	return out
}

func matchNormalizedSensitivePath(origToken, norm string) (SecretMatch, bool) {
	lower := strings.ToLower(norm)
	trimmed := strings.TrimSuffix(lower, "/")
	base := path.Base(trimmed)

	// 1. Exact sensitive basenames (.env, .netrc, .npmrc, credentials.json, ...).
	if pat, ok := sensitiveExactNames[base]; ok {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: pat,
			Reason:  fmt.Sprintf("sensitive file %q matches %s", norm, pat),
		}, true
	}

	// 2. .env.* variants (only explicit safe templates are exempted).
	if strings.HasPrefix(base, ".env.") {
		if !allowedEnvTemplates[base] {
			return SecretMatch{
				Token:   origToken,
				Path:    norm,
				Pattern: "dotenv",
				Reason:  fmt.Sprintf("sensitive environment file %q is blocked", norm),
			}, true
		}
		return SecretMatch{}, false
	}

	// 3. SSH directory access (e.g. ~/.ssh/..., /home/u/.ssh/..., .ssh/...).
	if trimmed == ".ssh" || strings.HasPrefix(trimmed, ".ssh/") || strings.HasPrefix(trimmed, "~/.ssh/") ||
		strings.Contains(trimmed, "/.ssh/") || strings.HasSuffix(trimmed, "/.ssh") {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: "ssh_directory",
			Reason:  fmt.Sprintf("sensitive SSH path %q is blocked", norm),
		}, true
	}

	// 4. SSH key basenames (id_rsa, id_rsa.*, id_ed25519, id_ed25519.*, id_ecdsa, id_dsa).
	for _, pref := range sensitiveSSHPrefixes {
		if base == pref || strings.HasPrefix(base, pref+".") {
			return SecretMatch{
				Token:   origToken,
				Path:    norm,
				Pattern: "ssh_key",
				Reason:  fmt.Sprintf("sensitive SSH key %q is blocked", norm),
			}, true
		}
	}

	// 5. Private key / keystore / secret extensions (*.key, *.pem, *.p12, *.pfx, *.jks, ...).
	ext := path.Ext(base)
	if pat, ok := sensitiveExtensions[ext]; ok && base != ext {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: pat,
			Reason:  fmt.Sprintf("sensitive key/certificate file %q matches *%s", norm, ext),
		}, true
	}

	// 6. Path suffix matches (.aws/credentials, .docker/config.json, .kube/config, /etc/shadow).
	for _, entry := range sensitivePathSuffixes {
		if strings.HasPrefix(entry.suffix, "/") {
			if trimmed == entry.suffix {
				return SecretMatch{
					Token:   origToken,
					Path:    norm,
					Pattern: entry.pattern,
					Reason:  fmt.Sprintf("sensitive system/credential path %q is blocked", norm),
				}, true
			}
			continue
		}
		if trimmed == entry.suffix || strings.HasSuffix(trimmed, "/"+entry.suffix) {
			return SecretMatch{
				Token:   origToken,
				Path:    norm,
				Pattern: entry.pattern,
				Reason:  fmt.Sprintf("sensitive credential config %q is blocked", norm),
			}, true
		}
	}

	// 7. Service account & secret JSON/YAML files.
	if strings.HasPrefix(base, "service-account") && ext == ".json" {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: "service_account",
			Reason:  fmt.Sprintf("sensitive service account file %q is blocked", norm),
		}, true
	}
	if strings.Contains(base, "secret") && (ext == ".json" || ext == ".yaml" || ext == ".yml") {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: "secret_config",
			Reason:  fmt.Sprintf("sensitive secret config %q is blocked", norm),
		}, true
	}

	// 8. Glob bypass masks (.env*, *.key, *.pem, .e?v, .e[n]v, id_*, .*).
	if strings.ContainsAny(base, "*?[") {
		if m, ok := matchSensitiveGlob(origToken, norm, base); ok {
			return m, true
		}
	}

	return SecretMatch{}, false
}

func matchSensitiveGlob(origToken, norm, lowerBase string) (SecretMatch, bool) {
	if genericNonSecretGlobs[lowerBase] {
		return SecretMatch{}, false
	}
	if lowerBase == ".*" {
		return SecretMatch{
			Token:   origToken,
			Path:    norm,
			Pattern: "dotfile_glob",
			Reason:  fmt.Sprintf("wildcard %q can match hidden secret files", norm),
		}, true
	}

	for _, canary := range globCanaries {
		if canary.genericOk && isPureExtensionGlob(lowerBase) {
			continue
		}
		matched, err := path.Match(lowerBase, canary.name)
		if err == nil && matched {
			return SecretMatch{
				Token:   origToken,
				Path:    norm,
				Pattern: canary.pattern,
				Reason:  fmt.Sprintf("glob %q matches sensitive file %q", norm, canary.name),
			}, true
		}
	}
	return SecretMatch{}, false
}

func isPureExtensionGlob(pattern string) bool {
	if !strings.HasPrefix(pattern, "*.") {
		return false
	}
	rest := pattern[2:]
	return rest != "" && !strings.ContainsAny(rest, "*?[]/.")
}

// IsProtectedContractPath reports whether relPath targets a protected contract location
// (openspec/ including openspec/architecture.yaml, openspec/specs/, openspec/changes/,
// or docs/adr/), after deobfuscation, path cleaning (./ and ..), and case folding.
func IsProtectedContractPath(relPath string) bool {
	norm := NormalizeTokenPath(relPath)
	if norm == "" || norm == "." || norm == "/" {
		return false
	}
	lower := strings.ToLower(strings.TrimSuffix(norm, "/"))
	if lower == "openspec" || strings.HasPrefix(lower, "openspec/") {
		return true
	}
	if lower == "docs/adr" || strings.HasPrefix(lower, "docs/adr/") {
		return true
	}
	return false
}
