package prpublish

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"vernier/internal/runtimeconfig"
)

func prRemoteAuthority(scheme, host, port string) string {
	host = strings.ToLower(host)
	if (scheme == "https" || scheme == "http") && port != "" &&
		!(scheme == "https" && port == "443" || scheme == "http" && port == "80") {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func resolveConfiguredPRHost(cfg runtimeconfig.Integrations, authority, hostname, port, rawPath string, hint PRProvider) (PRProvider, string) {
	if profile, ok := cfg.PRHosts[authority]; ok {
		return PRProvider(profile.Provider), profile.APIBase
	}
	if hint != "" {
		return hint, ""
	}
	host := strings.ToLower(hostname)
	path := strings.ToLower(strings.TrimPrefix(rawPath, "/"))
	switch {
	case strings.HasPrefix(path, "scm/") || (strings.HasPrefix(path, "projects/") && strings.Contains(path, "/repos/")):
		return PRProviderBitbucket, ""
	case strings.Contains(host, "github"):
		return PRProviderGitHub, ""
	case strings.Contains(host, "bitbucket") || strings.Contains(host, "stash") || port == "7999":
		return PRProviderBitbucket, ""
	case strings.Contains(host, "gitlab"):
		return PRProviderGitLab, ""
	case strings.Contains(host, "gitea") || strings.Contains(host, "forgejo") || strings.Contains(host, "codeberg"):
		return PRProviderGitea, ""
	default:
		return PRProviderUnknown, ""
	}
}

func defaultPRAPIBase(provider PRProvider, hostname, authority string) string {
	if provider == PRProviderGitHub {
		if hostname == "github.com" && authority == "github.com" {
			return "https://api.github.com"
		}
		return "https://" + authority + "/api/v3"
	}
	return "https://" + authority
}

// LoadOperatorPRToken loads an operator-owned PAT for host from ~/.vernier/pr-tokens.json
// (requiring regular file, current UID ownership, and 0600 mode) or falls back to VRN_PR_TOKEN.
func LoadOperatorPRToken(host string) (string, error) {
	return loadOperatorPRToken(host, true)
}

// LoadOperatorPRTokenForRemote permits unscoped legacy credentials only for the project origin.
func LoadOperatorPRTokenForRemote(host, origin string) (string, error) {
	return loadOperatorPRToken(host, host != "" && strings.EqualFold(host, origin))
}

func loadOperatorPRToken(host string, allowFallback bool) (string, error) {
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dir := filepath.Join(home, ".vernier")
		if info, err := os.Lstat(dir); err == nil {
			if !info.IsDir() || !isOwnedByCurrentUser(info) || info.Mode().Perm()&0022 != 0 {
				return "", errors.New("operator token directory permissions or ownership check failed")
			}
			if tok, found, fileErr := readOperatorPRTokenFile(filepath.Join(dir, "pr-tokens.json"), host, allowFallback); fileErr != nil || found {
				return tok, fileErr
			}
		} else if !os.IsNotExist(err) {
			return "", errors.New("failed to inspect operator token directory")
		}
	}
	if !allowFallback {
		return "", ErrPRTokenNotConfigured
	}
	tok := strings.TrimSpace(os.Getenv("VRN_PR_TOKEN"))
	return tok, validatePRToken(tok)
}

// HasOperatorPRToken reports whether a valid operator PAT is configured for host.
func HasOperatorPRToken(host string) bool {
	tok, err := LoadOperatorPRToken(host)
	return err == nil && tok != ""
}
func readOperatorPRTokenFile(path, host string, allowFallback bool) (string, bool, error) {
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil || !before.Mode().IsRegular() || !isOwnedByCurrentUser(before) || before.Mode().Perm()&0077 != 0 {
		return "", false, errors.New("operator token file must be a regular file owned by current user with 0600 permissions")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, errors.New("failed to open operator token file")
	}
	defer f.Close()
	if after, err := f.Stat(); err != nil || !os.SameFile(after, before) || !isOwnedByCurrentUser(after) || after.Mode().Perm()&0077 != 0 {
		return "", false, errors.New("operator token file verification failed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	var entries map[string]string
	if err != nil || len(raw) == 0 || len(raw) > 64<<10 || json.Unmarshal(raw, &entries) != nil {
		return "", false, errors.New("operator token file is empty, oversized, or invalid JSON")
	}
	norm := strings.ToLower(strings.TrimSpace(host))
	hostOnly := norm
	if parsedHost, _, err := net.SplitHostPort(norm); err == nil {
		hostOnly = parsedHost
	}
	hostOnly = strings.Trim(hostOnly, "[]")
	lower := make(map[string]string, len(entries))
	for k, v := range entries {
		lower[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	keys := []string{norm, hostOnly}
	if allowFallback {
		keys = append(keys, "*", "default")
	}
	for _, key := range keys {
		if tok := lower[key]; key != "" && tok != "" {
			return tok, true, validatePRToken(tok)
		}
	}
	return "", false, nil
}
func isOwnedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || stat.Nlink == 1)
}
