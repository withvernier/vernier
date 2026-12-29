package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/routes"
	"vernier/internal/runtimeconfig"
)

const (
	defaultWorktreeGCInterval = 10 * time.Minute
	defaultWorktreeGCAge      = 24 * time.Hour
	worktreeGCRunTimeout      = 2 * time.Minute
)

type serveOptions struct {
	Dir                   string
	Listen                string
	Port                  int
	Mode                  string
	PublicHost            string
	PublicURL             string
	TrustedProxies        string
	RAGAllowedRoots       string
	RunnerAllowedBinaries string
	MCPAllowedOrigins     string
	DatabaseURL           string
	DBMaxConns            int
	ContainerMode         bool
	Repo                  string
	Branch                string
	Project               bool
	Maildir               string
	Notify                bool
	NotifyExplicit        bool
	UIDir                 string
	ConfigPath            string
	ProjectKey            string
	LookupEnv             func(string) (string, bool)
}

type resolvedServeConfig struct {
	Network            string
	BindAddr           string
	ExpectedHost       string
	PublicOrigin       string
	DatabaseURL        string
	DatabaseMode       string
	DBMaxConns         int
	ContainerMode      bool
	WorktreeGCInterval time.Duration
	WorktreeGCAge      time.Duration
	ServerConfig       desk.ServerConfig
	AuthConfig         runtimeconfig.Auth
	OAuthConfig        auth.OAuthConfig
	UIDir              string
	Notify             bool
	Snapshot           *runtimeconfig.ConfigSnapshot
}

func validateServeOptionsBounds(opts serveOptions) error {
	if opts.Port < 0 || opts.Port > 65535 {
		return errors.New("некорректный номер порта")
	}
	if opts.DBMaxConns < 0 {
		return errors.New("server.db_max_conns: от 1 до 256")
	}
	if strings.TrimSpace(opts.Mode) != "" {
		if _, err := desk.ParseServerMode(opts.Mode); err != nil {
			return err
		}
	}
	if strings.TrimSpace(opts.TrustedProxies) != "" {
		if _, err := desk.ParseTrustedProxies(opts.TrustedProxies); err != nil {
			return err
		}
	}
	return nil
}

func resolveServeConfig(opts serveOptions) (resolvedServeConfig, error) {
	if err := validateServeOptionsBounds(opts); err != nil {
		return resolvedServeConfig{}, err
	}

	loadOpts := runtimeconfig.LoadOptions{
		ConfigPath: opts.ConfigPath,
		Project:    opts.ProjectKey,
		Flags:      buildServeFlagOverrides(opts),
		LookupEnv:  opts.LookupEnv,
	}
	if opts.ContainerMode || strings.EqualFold(strings.TrimSpace(opts.Mode), string(desk.ModeRemote)) {
		loadOpts.ContainerMode = runtimeconfig.BoolPtr(true)
	}
	snap, err := runtimeconfig.LoadAndCache(loadOpts)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	rc := snap.Config

	mode, err := desk.ParseServerMode(rc.Server.Mode)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	trustedProxies, err := parseTrustedProxyList(rc.Server.TrustedProxies)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	bind, network, err := resolveListenBind(mode, rc.Server.Listen)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	port := rc.Server.Port
	bindAddr := net.JoinHostPort(bind, strconv.Itoa(port))

	effectivePublicURL := rc.Server.PublicURL
	if strings.TrimSpace(opts.PublicURL) == "" && strings.TrimSpace(opts.PublicHost) != "" {
		effectivePublicURL = ""
	}
	expectedHost, publicOrigin, err := resolvePublicTarget(mode, bind, port, rc.Server.PublicHost, effectivePublicURL)
	if err != nil {
		return resolvedServeConfig{}, err
	}

	authCfg, err := resolveAuthConfig(rc.Auth)
	if err != nil {
		return resolvedServeConfig{}, err
	}

	notify := opts.Notify
	if mode == desk.ModeRemote && !opts.NotifyExplicit {
		notify = false
	}

	dbMaxConns := rc.Server.DBMaxConns
	if dbMaxConns <= 0 {
		dbMaxConns = rc.Database.MaxConns
	}
	containerMode := rc.Server.ContainerMode || mode == desk.ModeRemote
	coordinator.SetDefaultContainerMode(containerMode)

	gcInterval, gcAge := rc.Server.WorktreeGCInterval, rc.Server.WorktreeGCAge
	if gcInterval <= 0 {
		gcInterval = defaultWorktreeGCInterval
	}
	if gcAge <= 0 {
		gcAge = defaultWorktreeGCAge
	}

	cfg := desk.ServerConfig{
		Mode:                  mode,
		PublicOrigin:          publicOrigin,
		TrustedProxies:        trustedProxies,
		RAGAllowedRoots:       effectiveSliceFromSnapshot(snap, "server.rag_allowed_roots", "rag.allowed_roots", rc.Server.RAGAllowedRoots, rc.RAG.AllowedRoots),
		RunnerAllowedBinaries: effectiveSliceFromSnapshot(snap, "server.runner_allowed_binaries", "coordinator.runner_allowed_binaries", rc.Server.RunnerAllowedBinaries, rc.Coordinator.RunnerAllowedBinaries),
		MCPAllowedOrigins:     effectiveSliceFromSnapshot(snap, "server.mcp_allowed_origins", "coordinator.trusted_mcp_origins", rc.Server.MCPAllowedOrigins, rc.Coordinator.TrustedMCPOrigins),
	}
	return resolvedServeConfig{
		Network:            network,
		BindAddr:           bindAddr,
		ExpectedHost:       expectedHost,
		PublicOrigin:       publicOrigin,
		DatabaseURL:        strings.TrimSpace(rc.Database.URL),
		DatabaseMode:       strings.TrimSpace(rc.Database.Mode),
		DBMaxConns:         dbMaxConns,
		ContainerMode:      containerMode,
		WorktreeGCInterval: gcInterval,
		WorktreeGCAge:      gcAge,
		ServerConfig:       cfg,
		AuthConfig:         authCfg,
		OAuthConfig:        buildOAuthConfigFromAuth(authCfg),
		UIDir:              strings.TrimSpace(rc.Server.UIDir),
		Notify:             notify,
		Snapshot:           snap,
	}, nil
}

func buildServeFlagOverrides(opts serveOptions) map[string]runtimeconfig.FlagOverride {
	flags := make(map[string]runtimeconfig.FlagOverride)
	if v := strings.TrimSpace(opts.Mode); v != "" {
		flags["server.mode"] = runtimeconfig.FlagOverride{Flag: "--mode", Value: strings.ToLower(v)}
	}
	if v := strings.TrimSpace(opts.Listen); v != "" {
		flags["server.listen"] = runtimeconfig.FlagOverride{Flag: "--listen", Value: v}
	}
	if opts.Port > 0 {
		flags["server.port"] = runtimeconfig.FlagOverride{Flag: "--port", Value: opts.Port}
	}
	if v := strings.TrimSpace(opts.PublicHost); v != "" {
		flags["server.public_host"] = runtimeconfig.FlagOverride{Flag: "--public-host", Value: v}
	}
	if v := strings.TrimSpace(opts.PublicURL); v != "" {
		flags["server.public_url"] = runtimeconfig.FlagOverride{Flag: "--public-url", Value: v}
	}
	if v := strings.TrimSpace(opts.TrustedProxies); v != "" {
		flags["server.trusted_proxies"] = runtimeconfig.FlagOverride{Flag: "--trusted-proxies", Value: desk.ParseCSVList(v)}
	}
	if v := strings.TrimSpace(opts.RAGAllowedRoots); v != "" {
		flags["server.rag_allowed_roots"] = runtimeconfig.FlagOverride{Flag: "--rag-allowed-roots", Value: desk.ParseCSVList(v)}
	}
	if v := strings.TrimSpace(opts.RunnerAllowedBinaries); v != "" {
		flags["server.runner_allowed_binaries"] = runtimeconfig.FlagOverride{Flag: "--runner-allowed-binaries", Value: desk.ParseCSVList(v)}
	}
	if v := strings.TrimSpace(opts.MCPAllowedOrigins); v != "" {
		flags["server.mcp_allowed_origins"] = runtimeconfig.FlagOverride{Flag: "--mcp-allowed-origins", Value: desk.ParseCSVList(v)}
	}
	if v := strings.TrimSpace(opts.DatabaseURL); v != "" {
		flags["database.url"] = runtimeconfig.FlagOverride{Flag: "--database-url", Value: v}
	}
	if opts.DBMaxConns > 0 {
		flags["server.db_max_conns"] = runtimeconfig.FlagOverride{Flag: "--db-max-conns", Value: opts.DBMaxConns}
	}
	if opts.ContainerMode {
		flags["server.container_mode"] = runtimeconfig.FlagOverride{Flag: "--container-mode", Value: true}
	}
	if v := strings.TrimSpace(opts.UIDir); v != "" {
		flags["server.ui_dir"] = runtimeconfig.FlagOverride{Flag: "--ui-dir", Value: v}
	}
	return flags
}

func parseTrustedProxyList(entries []string) ([]netip.Prefix, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	return desk.ParseTrustedProxies(strings.Join(entries, ","))
}

func effectiveSliceFromSnapshot(snap *runtimeconfig.ConfigSnapshot, serverKey, canonicalKey string, serverVal, canonicalVal []string) []string {
	if snap != nil {
		serverProv := snap.ProvenanceFor(serverKey)
		if serverProv.Kind == runtimeconfig.SourceFlag {
			return slices.Clone(serverVal)
		}
		canonicalProv := snap.ProvenanceFor(canonicalKey)
		if canonicalProv.Kind == runtimeconfig.SourceEnv && serverProv.Kind != runtimeconfig.SourceEnv {
			return slices.Clone(canonicalVal)
		}
	}
	if len(serverVal) > 0 {
		return slices.Clone(serverVal)
	}
	if len(canonicalVal) > 0 {
		return slices.Clone(canonicalVal)
	}
	return nil
}

func resolveAuthConfig(raw runtimeconfig.Auth) (runtimeconfig.Auth, error) {
	role := strings.ToLower(strings.TrimSpace(raw.OAuthDefaultRole))
	if role != "" {
		switch role {
		case "admin", "maintainer", "member", "viewer":
		default:
			return runtimeconfig.Auth{}, fmt.Errorf("auth.oauth_default_role: неподдерживаемая роль %q (допустимы: admin, maintainer, member, viewer)", raw.OAuthDefaultRole)
		}
	}
	var allowLocal *bool
	if raw.AllowLocalCookie != nil {
		allowLocal = runtimeconfig.BoolPtr(*raw.AllowLocalCookie)
	}
	return runtimeconfig.Auth{
		SessionTTL:          raw.SessionTTL,
		AllowLocalCookie:    allowLocal,
		AllowedOAuthIssuers: slices.Clone(raw.AllowedOAuthIssuers),
		OAuthDefaultRole:    role,
		AdminLogins:         slices.Clone(raw.AdminLogins),
	}, nil
}

func buildOAuthConfigFromAuth(rcAuth runtimeconfig.Auth) auth.OAuthConfig {
	return auth.OAuthConfig{
		IssuerAllowlist: slices.Clone(rcAuth.AllowedOAuthIssuers),
		DefaultRole:     rcAuth.OAuthDefaultRole,
		SessionTTL:      rcAuth.SessionTTL,
	}
}

func resolveListenBind(mode desk.ServerMode, listen string) (bind string, network string, err error) {
	bind = strings.TrimSpace(listen)
	if bind == "" {
		bind = "127.0.0.1"
	}
	if mode == desk.ModeLocal {
		if bind != "127.0.0.1" && bind != "0.0.0.0" {
			return "", "", errors.New("параметр -listen допускает только 127.0.0.1 или 0.0.0.0")
		}
		return bind, "tcp4", nil
	}
	if _, parseErr := netip.ParseAddr(strings.Trim(bind, "[]")); parseErr != nil {
		return "", "", fmt.Errorf("некорректный адрес -listen %q: %w", bind, parseErr)
	}
	return strings.Trim(bind, "[]"), "tcp", nil
}

func resolvePublicTarget(mode desk.ServerMode, bind string, port int, publicHost, publicURL string) (expectedHost, publicOrigin string, err error) {
	if rawURL := strings.TrimSpace(publicURL); rawURL != "" {
		origin, host, normErr := desk.NormalizePublicURL(rawURL)
		if normErr != nil {
			return "", "", normErr
		}
		if mode == desk.ModeLocal && !isLoopbackHost(host) {
			return "", "", errors.New("в локальном режиме -public-url допускает только loopback-адрес")
		}
		return host, origin, nil
	}
	if expected := strings.TrimSpace(publicHost); expected != "" {
		if mode == desk.ModeLocal {
			host, p, splitErr := net.SplitHostPort(expected)
			if splitErr != nil || p == "" || (host != "127.0.0.1" && host != "localhost") {
				return "", "", errors.New("параметр -public-host допускает только loopback-адрес 127.0.0.1:<port> или localhost:<port>")
			}
			return expected, "http://" + expected, nil
		}
		if strings.Contains(expected, "://") || strings.ContainsAny(expected, "/ \t\r\n") {
			return "", "", fmt.Errorf("некорректный -public-host %q (используйте -public-url для полного URL)", expected)
		}
		return expected, "https://" + expected, nil
	}
	if bind == "0.0.0.0" || bind == "::" {
		if port == 0 {
			return "", "", errors.New("для -listen 0.0.0.0 требуется ненулевой -port или явный -public-host")
		}
		expected := fmt.Sprintf("127.0.0.1:%d", port)
		return expected, "", nil
	}
	return "", "", nil
}

func isLoopbackHost(hostPort string) bool {
	h := hostPort
	if splitHost, _, err := net.SplitHostPort(hostPort); err == nil {
		h = splitHost
	}
	h = strings.ToLower(strings.Trim(strings.TrimSpace(h), "[]"))
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}

func withReadinessProbeConfig(host string, trustedProxies []netip.Prefix, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		eff := routes.ResolveEffectiveRequest(r, trustedProxies)
		if !routes.HostMatches(eff.Host, host) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func startWorktreeGCLoop(parent context.Context, app *desk.App, interval, olderThan time.Duration) func() {
	if interval <= 0 {
		interval = defaultWorktreeGCInterval
	}
	if olderThan <= 0 {
		olderThan = defaultWorktreeGCAge
	}
	gcCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-gcCtx.Done():
				return
			case <-ticker.C:
				runCtx, runCancel := context.WithTimeout(gcCtx, worktreeGCRunTimeout)
				report, err := desk.RunWorktreeGC(runCtx, app, olderThan)
				runCancel()
				if gcCtx.Err() != nil {
					return
				}
				if err != nil {
					slog.Warn(fmt.Sprintf("worktree GC warning: %v", err))
					continue
				}
				if len(report.PrunedWorktrees) > 0 || len(report.PrunedBranches) > 0 {
					slog.Info(fmt.Sprintf("worktree GC pruned %d worktrees, %d branches", len(report.PrunedWorktrees), len(report.PrunedBranches)))
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
