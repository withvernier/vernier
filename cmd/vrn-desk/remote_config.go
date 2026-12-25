package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk"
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
}

type resolvedServeConfig struct {
	Network            string
	BindAddr           string
	ExpectedHost       string
	PublicOrigin       string
	DatabaseURL        string
	DBMaxConns         int
	ContainerMode      bool
	WorktreeGCInterval time.Duration
	WorktreeGCAge      time.Duration
	ServerConfig       desk.ServerConfig
	Notify             bool
}

func resolveServeConfig(opts serveOptions) (resolvedServeConfig, error) {
	mode, err := desk.ParseServerMode(opts.Mode)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	trustedProxies, err := desk.ParseTrustedProxies(opts.TrustedProxies)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	bind, network, err := resolveListenBind(mode, opts.Listen)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	if opts.Port < 0 || opts.Port > 65535 {
		return resolvedServeConfig{}, errors.New("некорректный номер порта")
	}
	bindAddr := net.JoinHostPort(bind, strconv.Itoa(opts.Port))

	expectedHost, publicOrigin, err := resolvePublicTarget(mode, bind, opts.Port, opts.PublicHost, opts.PublicURL)
	if err != nil {
		return resolvedServeConfig{}, err
	}
	notify := opts.Notify
	if mode == desk.ModeRemote && !opts.NotifyExplicit {
		notify = false
	}

	dbMaxConns := opts.DBMaxConns
	containerMode := opts.ContainerMode || mode == desk.ModeRemote
	gcInterval := defaultWorktreeGCInterval
	gcAge := defaultWorktreeGCAge
	if rc, rcErr := runtimeconfig.Load(); rcErr == nil {
		if dbMaxConns <= 0 && rc.Server.DBMaxConns > 0 {
			dbMaxConns = rc.Server.DBMaxConns
		}
		if rc.Server.ContainerMode {
			containerMode = true
		}
		if rc.Server.WorktreeGCInterval > 0 {
			gcInterval = rc.Server.WorktreeGCInterval
		}
		if rc.Server.WorktreeGCAge > 0 {
			gcAge = rc.Server.WorktreeGCAge
		}
	}

	cfg := desk.ServerConfig{
		Mode:                  mode,
		PublicOrigin:          publicOrigin,
		TrustedProxies:        trustedProxies,
		RAGAllowedRoots:       desk.ParseCSVList(opts.RAGAllowedRoots),
		RunnerAllowedBinaries: desk.ParseCSVList(opts.RunnerAllowedBinaries),
		MCPAllowedOrigins:     desk.ParseCSVList(opts.MCPAllowedOrigins),
	}
	return resolvedServeConfig{
		Network:            network,
		BindAddr:           bindAddr,
		ExpectedHost:       expectedHost,
		PublicOrigin:       publicOrigin,
		DatabaseURL:        strings.TrimSpace(opts.DatabaseURL),
		DBMaxConns:         dbMaxConns,
		ContainerMode:      containerMode,
		WorktreeGCInterval: gcInterval,
		WorktreeGCAge:      gcAge,
		ServerConfig:       cfg,
		Notify:             notify,
	}, nil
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
					log.Printf("worktree GC warning: %v", err)
					continue
				}
				if len(report.PrunedWorktrees) > 0 || len(report.PrunedBranches) > 0 {
					log.Printf("worktree GC pruned %d worktrees, %d branches", len(report.PrunedWorktrees), len(report.PrunedBranches))
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
