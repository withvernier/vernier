package deskclient

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"

	"vernier/internal/projectid"
)

// ErrNoLiveDesk indicates that local discovery found no live vrn-desk for the
// working directory and no explicit port (--port, VRN_PORT, .vernier/port) was configured.
var ErrNoLiveDesk = errors.New("живой vrn-desk не найден")

// RemoteConfig configures a remote vrn-desk HTTP/SSE client.
type RemoteConfig struct {
	ServerURL string
	Project   string
	Token     string
	CACert    string
	Actor     string
}

// TargetOptions describes CLI/env inputs used to resolve the target Desk endpoint.
type TargetOptions struct {
	Server         string
	ServerExplicit bool
	Project        string
	Repo           string
	Token          string
	CACert         string
	Profile        string
	Port           int
	PortExplicit   bool
	Actor          string
	CWD            string
}

// TargetConfig is the resolved endpoint target (either remote HTTPS/HTTP or local loopback).
type TargetConfig struct {
	BaseURL      string
	Origin       string
	ProjectID    string
	RepoHash     string
	RepoFullName string
	DataDir      string
	Token        string
	CACert       string
	ProfileName  string
	Port         int
	PortPinned   bool
	Remote       bool
}

// ActiveTarget stores process-scoped CLI overrides for operator/agent subcommands
// invoked through legacy port-based entrypoints.
type ActiveTarget TargetOptions

func (t ActiveTarget) options() TargetOptions {
	return TargetOptions(t)
}

var (
	activeTargetMu sync.RWMutex
	activeTarget   *ActiveTarget
)

// PushActiveTarget installs process-scoped CLI target flags and returns a restore callback.
func PushActiveTarget(t ActiveTarget) func() {
	activeTargetMu.Lock()
	prev := activeTarget
	cp := t
	// The legacy agent parser pushes its own flags after the root parser.
	// It has no --repo field, so keep the enclosing selector.
	if prev != nil && cp.Repo == "" && cp.Actor == "" {
		cp.Repo = prev.Repo
	}
	activeTarget = &cp
	activeTargetMu.Unlock()
	return func() {
		activeTargetMu.Lock()
		activeTarget = prev
		activeTargetMu.Unlock()
	}
}

// ClearActiveTarget resets the process-scoped active target override.
func ClearActiveTarget() {
	activeTargetMu.Lock()
	activeTarget = nil
	activeTargetMu.Unlock()
}

func currentActiveTarget() (ActiveTarget, bool) {
	activeTargetMu.RLock()
	defer activeTargetMu.RUnlock()
	if activeTarget == nil {
		return ActiveTarget{}, false
	}
	return *activeTarget, true
}

// LocalBaseURL returns the canonical loopback base URL for a local Desk port.
func LocalBaseURL(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// IsLoopbackHost reports whether hostname refers to a local loopback interface.
func IsLoopbackHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.Trim(hostname, "[]")))
	if h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackURL reports whether rawURL is a plain HTTP URL targeting loopback.
func IsLoopbackURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "http") && IsLoopbackHost(u.Hostname())
}

// IsRemote reports whether c targets a remote vrn-desk server, including remote
// servers accessed via an HTTPS or localhost SSH tunnel.
func (c Client) IsRemote() bool {
	if c.Remote {
		return true
	}
	origin := c.EffectiveOrigin()
	return origin != "" && !IsLoopbackURL(origin)
}

// OriginFromURL extracts the canonical "scheme://host[:port]" origin without path or default port.
func OriginFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return strings.TrimRight(trimmed, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	port := strings.TrimSpace(u.Port())
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return scheme + "://" + host
}

// NormalizeBaseURL validates serverURL, extracts canonical origin, and joins optional /p/<project>.
func NormalizeBaseURL(serverURL, project string) (baseURL, origin, projectID string, err error) {
	trimmed := strings.TrimSpace(serverURL)
	if trimmed == "" {
		return "", "", "", errors.New("пустой URL сервера (--server / VRN_SERVER_URL)")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", "", fmt.Errorf("некорректный URL сервера %q: %w", serverURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("URL сервера должен начинаться с https:// или http://: %q", serverURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(trimmed, "#") {
		return "", "", "", fmt.Errorf("URL сервера не должен содержать userinfo, query или fragment: %q", serverURL)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return "", "", "", fmt.Errorf("в URL сервера отсутствует хост: %q", serverURL)
	}

	origin = OriginFromURL(trimmed)
	cleanPath := strings.TrimRight(u.Path, "/")
	project = strings.TrimSpace(project)

	if strings.HasPrefix(cleanPath, "/p/") {
		rest := strings.TrimPrefix(cleanPath, "/p/")
		slug, tail, _ := strings.Cut(rest, "/")
		if slug == "" || tail != "" {
			return "", "", "", fmt.Errorf("некорректный путь проекта в URL %q (ожидается /p/<project>)", serverURL)
		}
		decoded, decErr := url.PathUnescape(slug)
		if decErr == nil && decoded != "" {
			slug = decoded
		}
		if project != "" && project != slug {
			cleanPath = "/p/" + url.PathEscape(project)
			projectID = project
		} else {
			projectID = slug
		}
	} else if project != "" {
		if strings.Contains(project, "/") || strings.Contains(project, "..") {
			return "", "", "", fmt.Errorf("некорректный идентификатор проекта %q", project)
		}
		cleanPath += "/p/" + url.PathEscape(project)
		projectID = project
	}

	baseURL = origin + cleanPath
	return baseURL, origin, projectID, nil
}

// ResolveRemoteTarget resolves remote server configuration from --server, VRN_SERVER_URL,
// or ~/.config/vernier/config.yaml without touching local git/port discovery.
// It returns (cfg, true, nil) when a remote server target is active, or (zero, false, nil) for local fallback.
func ResolveRemoteTarget(opts TargetOptions) (TargetConfig, bool, error) {
	actor := strings.TrimSpace(opts.Actor)
	if actor == "" {
		actor = "agent"
	}
	project := strings.TrimSpace(opts.Project)
	if project == "" {
		project = strings.TrimSpace(os.Getenv("VRN_PROJECT"))
	}
	caCert := strings.TrimSpace(opts.CACert)
	if caCert == "" {
		caCert = strings.TrimSpace(os.Getenv("VRN_CA_CERT"))
	}

	serverURL, profName, profProject, profCACert, err := selectRemoteSource(opts)
	if err != nil {
		return TargetConfig{}, false, err
	}
	if serverURL == "" {
		return TargetConfig{}, false, nil
	}
	if project == "" {
		project = profProject
	}
	if caCert == "" {
		caCert = profCACert
	}
	baseURL, origin, projectID, err := NormalizeBaseURL(serverURL, project)
	if err != nil {
		return TargetConfig{}, false, err
	}
	token := ResolveBearerToken(opts.Token, origin, actor, true)
	return TargetConfig{
		BaseURL:     baseURL,
		Origin:      origin,
		ProjectID:   projectID,
		Token:       token,
		CACert:      caCert,
		ProfileName: profName,
		Remote:      true,
	}, true, nil
}

// LocalTargetConfig constructs a local loopback TargetConfig for an already-resolved port.
func LocalTargetConfig(port int, pinned bool, token, caCert, actor string) TargetConfig {
	if strings.TrimSpace(actor) == "" {
		actor = "agent"
	}
	if !ValidPort(port) {
		port = DefaultPort
	}
	baseURL := LocalBaseURL(port)
	var bearer string
	var dataDir string
	if actor == "operator" {
		if dir, err := dataDirForPort(port); err == nil {
			dataDir = strings.TrimSpace(dir)
			bearer = localBearerToken(token, baseURL, actor, dataDir)
		}
	} else {
		bearer = ResolveBearerToken(token, baseURL, actor, false)
	}
	return TargetConfig{
		BaseURL:    baseURL,
		Origin:     baseURL,
		DataDir:    dataDir,
		Token:      bearer,
		CACert:     strings.TrimSpace(caCert),
		Port:       port,
		PortPinned: pinned,
		Remote:     false,
	}
}

// ResolveTarget resolves the Desk endpoint using the strict addressing priority:
// 1. --server flag
// 2. VRN_SERVER_URL env
// 3. Profile in ~/.config/vernier/config.yaml (when --port is not explicitly forced)
// 4. Local --port / VRN_PORT, then live selectors or cwd, .vernier/port (without silent fallback to 8791).
func ResolveTarget(opts TargetOptions) (TargetConfig, error) {
	if remoteCfg, ok, err := ResolveRemoteTarget(opts); err != nil || ok {
		return remoteCfg, err
	}
	actor := strings.TrimSpace(opts.Actor)
	if actor == "" {
		actor = "agent"
	}
	return resolveLocalTarget(opts, actor)
}

func selectRemoteSource(opts TargetOptions) (serverURL, profName, profProject, profCACert string, err error) {
	if opts.ServerExplicit && strings.TrimSpace(opts.Server) != "" {
		return strings.TrimSpace(opts.Server), "", "", "", nil
	}
	if envURL := strings.TrimSpace(os.Getenv("VRN_SERVER_URL")); envURL != "" && !opts.PortExplicit {
		return envURL, "", "", "", nil
	}
	if strings.TrimSpace(opts.Server) != "" && !opts.PortExplicit {
		return strings.TrimSpace(opts.Server), "", "", "", nil
	}
	explicitProfile := strings.TrimSpace(opts.Profile)
	if opts.PortExplicit && explicitProfile == "" {
		return "", "", "", "", nil
	}

	profileName := explicitProfile
	if profileName == "" {
		profileName = strings.TrimSpace(os.Getenv("VRN_PROFILE"))
	}
	cfg, cfgErr := LoadCLIConfig()
	if cfgErr != nil {
		if profileName != "" {
			return "", "", "", "", cfgErr
		}
		return "", "", "", "", nil
	}
	if profileName == "" {
		profileName = strings.TrimSpace(cfg.CurrentProfile)
	}
	if profileName == "" {
		return "", "", "", "", nil
	}
	prof, ok := cfg.Profiles[profileName]
	if !ok {
		if strings.TrimSpace(opts.Profile) != "" || strings.TrimSpace(os.Getenv("VRN_PROFILE")) != "" {
			return "", "", "", "", fmt.Errorf("профиль %q не найден в %s", profileName, ConfigPath())
		}
		return "", "", "", "", nil
	}
	if strings.TrimSpace(prof.URL) == "" {
		return "", "", "", "", nil
	}
	return strings.TrimSpace(prof.URL), profileName, strings.TrimSpace(prof.Project), strings.TrimSpace(prof.CACert), nil
}

func (opts TargetOptions) selector() localSelector {
	s := localSelector{
		cwd:     strings.TrimSpace(opts.CWD),
		project: strings.TrimSpace(opts.Project),
		repo:    strings.TrimSpace(opts.Repo),
	}
	if s.cwd == "" {
		s.cwd, _ = os.Getwd()
	}
	if s.project == "" {
		s.project = strings.TrimSpace(os.Getenv("VRN_PROJECT"))
	}
	if s.repo == "" {
		s.repo = strings.TrimSpace(os.Getenv("VRN_REPO"))
	}
	return s
}

func resolveLocalAddress(opts TargetOptions, lookup PortLookup) (RuntimePortRecord, bool, error) {
	port := opts.Port
	if !opts.PortExplicit || !ValidPort(port) {
		port, _ = parsePortString(os.Getenv("VRN_PORT"))
	}
	if ValidPort(port) {
		rec := RuntimePortRecord{Port: port}
		if opts.Actor == "operator" {
			var err error
			rec.DataDir, err = dataDirForPort(port)
			if err != nil {
				return RuntimePortRecord{}, true, err
			}
		}
		return rec, true, nil
	}
	s := opts.selector()
	rec, err := s.live(lookup)
	if err != nil || rec.Port != 0 {
		return rec, false, err
	}
	if port, ok := readDotVernierPort(s.cwd); ok {
		rec.Port = port
		return rec, false, nil
	}
	return RuntimePortRecord{}, false, noLiveDeskError(s.cwd)
}

func noLiveDeskError(cwd string) error {
	portsDir := projectid.PortsDir()
	if portsDir == "" {
		portsDir = "~/.vernier/runtime/ports"
	}
	if root, ok := CanonicalGitRepoRoot(cwd); ok {
		return fmt.Errorf("%w для репозитория %s в %s (запустите vrn desk start или укажите --port / VRN_PORT)", ErrNoLiveDesk, root, portsDir)
	}
	if cwd != "" {
		return fmt.Errorf("%w для каталога %s в %s (запустите vrn desk start или укажите --port / VRN_PORT / --project)", ErrNoLiveDesk, cwd, portsDir)
	}
	return fmt.Errorf("%w в %s (запустите vrn desk start или укажите --port / VRN_PORT / --project)", ErrNoLiveDesk, portsDir)
}

func dataDirForPort(port int) (string, error) {
	var dir string
	found := false
	for _, rec := range LiveRuntimePorts() {
		if rec.Port == port {
			if found {
				return "", fmt.Errorf("ambiguous Desk credentials for port %d", port)
			}
			dir, found = rec.DataDir, true
		}
	}
	return dir, nil
}

func resolveLocalTarget(opts TargetOptions, actor string) (TargetConfig, error) {
	opts.Actor = actor
	rec, pinned, err := resolveLocalAddress(opts, DefaultLookupPort)
	if err != nil {
		return TargetConfig{}, err
	}
	baseURL := LocalBaseURL(rec.Port)
	dataDir := strings.TrimSpace(rec.DataDir)
	return TargetConfig{
		BaseURL: baseURL, Origin: baseURL,
		ProjectID: rec.ProjectID, RepoHash: rec.RepoHash, RepoFullName: rec.RepoFullName,
		DataDir: dataDir,
		Token:   localBearerToken(opts.Token, baseURL, actor, dataDir),
		CACert:  strings.TrimSpace(opts.CACert),
		Port:    rec.Port, PortPinned: pinned,
	}, nil
}

// NewRemoteClient constructs a Client targeting a remote vrn-desk URL (with optional /p/<project>).
func NewRemoteClient(cfg RemoteConfig) (Client, error) {
	baseURL, origin, projectID, err := NormalizeBaseURL(cfg.ServerURL, cfg.Project)
	if err != nil {
		return Client{}, err
	}
	actor := strings.TrimSpace(cfg.Actor)
	if actor == "" {
		actor = "agent"
	}
	caCert := strings.TrimSpace(cfg.CACert)
	if caCert == "" {
		caCert = strings.TrimSpace(os.Getenv("VRN_CA_CERT"))
	}
	bearer := ResolveBearerToken(cfg.Token, origin, actor, true)
	httpClient, streamClient, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{
		Origin:            origin,
		Remote:            true,
		ExpectedProjectID: projectID,
		CACertPath:        caCert,
	})
	if err != nil {
		return Client{}, err
	}
	return Client{
		Origin:     origin,
		BaseURL:    baseURL,
		ProjectID:  projectID,
		Actor:      actor,
		Bearer:     bearer,
		CACert:     caCert,
		Remote:     true,
		AutoPort:   false,
		HTTP:       httpClient,
		Stream:     streamClient,
		LookupPort: DefaultLookupPort,
	}, nil
}

// ResolveClient resolves target options into a ready-to-use local or remote Client.
func ResolveClient(opts TargetOptions) (Client, error) {
	target, err := ResolveTarget(opts)
	if err != nil {
		return Client{}, err
	}
	actor := strings.TrimSpace(opts.Actor)
	if actor == "" {
		actor = "agent"
	}
	if target.Remote {
		return NewRemoteClient(RemoteConfig{
			ServerURL: target.BaseURL,
			Project:   target.ProjectID,
			Token:     target.Token,
			CACert:    target.CACert,
			Actor:     actor,
		})
	}
	return newLocalClient(target, actor, opts.selector(), opts.Token), nil
}
