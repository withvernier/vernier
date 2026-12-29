package mail

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"vernier/pkg/pluginapi"
)

const (
	MethodSignalMapMail = "signal/map_mail"
	MethodSensorPoll    = "sensor/poll"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

var (
	canaryScrubRe = regexp.MustCompile(`(?i)(X-OWA-CANARY\s*[:=]\s*)([^\s;,"'&]+)`)
	cookieScrubRe = regexp.MustCompile(`(?i)((?:Set-)?Cookie\s*:\s*)([^\r\n]+)`)
	authScrubRe   = regexp.MustCompile(`(?i)(Authorization\s*:\s*)([^\r\n]+)`)
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// SecretScrubber wraps an io.Writer and redacts configured secrets plus OWA auth headers/tokens.
type SecretScrubber struct {
	mu      sync.Mutex
	dst     io.Writer
	secrets []string
}

// NewSecretScrubber constructs a writer that strips known secrets, X-OWA-CANARY, Cookie, and Authorization values.
func NewSecretScrubber(dst io.Writer, secrets ...string) *SecretScrubber {
	filtered := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if trimmed := strings.TrimSpace(s); len(trimmed) >= 3 {
			filtered = append(filtered, trimmed)
		}
	}
	return &SecretScrubber{dst: dst, secrets: filtered}
}

// Scrub replaces secret tokens and sensitive headers inside text with [REDACTED].
func (s *SecretScrubber) Scrub(text string) string {
	out := text
	if s != nil {
		s.mu.Lock()
		secs := append([]string(nil), s.secrets...)
		s.mu.Unlock()
		for _, sec := range secs {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	out = canaryScrubRe.ReplaceAllString(out, `${1}[REDACTED]`)
	out = cookieScrubRe.ReplaceAllString(out, `${1}[REDACTED]`)
	out = authScrubRe.ReplaceAllString(out, `${1}[REDACTED]`)
	return out
}

func (s *SecretScrubber) Write(p []byte) (int, error) {
	if s == nil || s.dst == nil {
		return len(p), nil
	}
	cleaned := s.Scrub(string(p))
	_, err := io.WriteString(s.dst, cleaned)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// Plugin wires the Exchange OWA mail client, tools, RAG sources, and Signal v1 poller to pluginapi.Server.
type Plugin struct {
	server        *pluginapi.Server
	fdSecrets     map[string]string
	clientFactory func(Config) (MailClient, error)

	mu         sync.RWMutex
	cfg        Config
	client     MailClient
	scratchDir string
}

// NewPlugin constructs a Plugin with lifecycle and capability RPC handlers.
func NewPlugin(fdSecrets map[string]string) (*Plugin, error) {
	return newPluginWithFactory(fdSecrets, func(cfg Config) (MailClient, error) {
		return NewOWAClient(cfg)
	})
}

func newPluginWithFactory(fdSecrets map[string]string, factory func(Config) (MailClient, error)) (*Plugin, error) {
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	p := &Plugin{
		fdSecrets:     cloneStringMap(fdSecrets),
		clientFactory: factory,
	}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
		Secrets:      cloneStringMap(fdSecrets),
		OnInitialize: p.onInitialize,
		OnHealth:     p.onHealth,
		OnShutdown:   p.onShutdown,
	})
	if err != nil {
		return nil, err
	}
	handlers := map[string]pluginapi.HandlerFunc{
		pluginapi.MethodToolsList:   p.handleToolsList,
		pluginapi.MethodToolsCall:   p.handleToolsCall,
		pluginapi.MethodSourceList:  p.handleSourceList,
		pluginapi.MethodSourceFetch: p.handleSourceFetch,
		MethodSensorPoll:            p.handleSensorPoll,
		MethodSignalMapMail:         p.handleSignalMapMail,
	}
	for method, fn := range handlers {
		if err := srv.Handle(method, fn); err != nil {
			return nil, err
		}
	}
	p.server = srv
	return p, nil
}

// Server returns the underlying pluginapi.Server.
func (p *Plugin) Server() *pluginapi.Server { return p.server }

func (p *Plugin) runtimeState() (MailClient, Config, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client, p.cfg, p.scratchDir
}

func (p *Plugin) onInitialize(_ context.Context, init pluginapi.InitContext) error {
	mergedSecrets := cloneStringMap(p.fdSecrets)
	if mergedSecrets == nil {
		mergedSecrets = make(map[string]string)
	}
	maps.Copy(mergedSecrets, init.Secrets)

	cfg, err := ParseConfig(init.Config, mergedSecrets)
	if err != nil {
		return ToRPCError(err)
	}
	cfg.ScratchDir = strings.TrimSpace(init.TempDir)
	if cfg.AttachmentExportDir != "" && !filepath.IsAbs(cfg.AttachmentExportDir) && strings.TrimSpace(init.WorkspaceDir) != "" {
		cfg.AttachmentExportDir = filepath.Join(init.WorkspaceDir, cfg.AttachmentExportDir)
	}
	client, err := p.clientFactory(cfg)
	if err != nil {
		return ToRPCError(err)
	}

	p.mu.Lock()
	p.cfg = cfg
	p.client = client
	p.scratchDir = cfg.ScratchDir
	p.fdSecrets = nil
	p.mu.Unlock()
	return nil
}

func (p *Plugin) onHealth(_ context.Context) (pluginapi.HealthResult, error) {
	client, cfg, _ := p.runtimeState()
	if client == nil {
		return pluginapi.HealthResult{
			Status:  pluginapi.HealthStatusDegraded,
			Message: "mail client not initialized",
		}, nil
	}
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Message: "ready",
		Details: map[string]any{
			"configured":            true,
			"poll_enabled":          cfg.PollEnabled,
			"export_dir_configured": cfg.AttachmentExportDir != "",
		},
	}, nil
}

func (p *Plugin) onShutdown(_ context.Context) error {
	p.mu.Lock()
	client := p.client
	p.client = nil
	p.fdSecrets = nil
	p.cfg.Password = ""
	p.mu.Unlock()
	if closer, ok := client.(interface{ Close() }); ok && closer != nil {
		closer.Close()
	}
	return nil
}

// ToRPCError maps Mail APIError values to sanitized JSON-RPC errors.
func ToRPCError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *pluginapi.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Kind {
		case ErrorKindValidation:
			return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, apiErr.Message)
		case ErrorKindAuth, ErrorKindForbidden:
			return pluginapi.NewRPCError(pluginapi.ErrCodeCapabilityDenied, apiErr.Message)
		case ErrorKindLimit:
			return pluginapi.NewRPCError(pluginapi.ErrCodePayloadTooLarge, apiErr.Message)
		case ErrorKindNotFound:
			return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, apiErr.Message)
		default:
			return pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, apiErr.Message)
		}
	}
	return pluginapi.NewRPCError(pluginapi.ErrCodeInternal, "внутренняя ошибка почтового плагина")
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	maps.Copy(out, in)
	return out
}
