package hindsight

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// Plugin wires the Hindsight HTTP client to a pluginapi.Server exposing memory.index.
type Plugin struct {
	server *pluginapi.Server

	mu     sync.RWMutex
	client *Client
}

// NewPlugin creates a configured Hindsight plugin server with optional fd:3 secrets.
func NewPlugin(fdSecrets map[string]string) (*Plugin, error) {
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	p := &Plugin{}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{
		Secrets: fdSecrets,
		OnInitialize: func(_ context.Context, init pluginapi.InitContext) error {
			cfg, err := ConfigFromInit(init, fdSecrets)
			if err != nil {
				return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
			}
			client, err := NewClient(cfg)
			if err != nil {
				return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
			}
			p.mu.Lock()
			p.client = client
			p.mu.Unlock()
			return nil
		},
		OnHealth: func(_ context.Context) (pluginapi.HealthResult, error) {
			if p.getClient() == nil {
				return pluginapi.HealthResult{
					Status:  pluginapi.HealthStatusDegraded,
					Message: "not initialized",
				}, nil
			}
			return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK}, nil
		},
		OnShutdown: func(_ context.Context) error {
			if c := p.getClient(); c != nil {
				c.CloseIdleConnections()
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	p.server = srv
	if err := p.registerHandlers(); err != nil {
		return nil, err
	}
	return p, nil
}

// Server returns the underlying pluginapi.Server.
func (p *Plugin) Server() *pluginapi.Server {
	if p == nil {
		return nil
	}
	return p.server
}

func (p *Plugin) getClient() *Client {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client
}

func (p *Plugin) registerHandlers() error {
	if err := p.server.Handle(pluginapi.MethodMemoryRank, func(ctx context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseMemoryRankParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		client := p.getClient()
		if client == nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "plugin not initialized")
		}
		res, err := client.Rank(ctx, params)
		if err != nil {
			return nil, ToRPCError(err)
		}
		return res, nil
	}); err != nil {
		return err
	}
	if err := p.server.Handle(pluginapi.MethodMemoryRetain, func(ctx context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseMemoryRetainParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		client := p.getClient()
		if client == nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "plugin not initialized")
		}
		res, err := client.Retain(ctx, params)
		if err != nil {
			return nil, ToRPCError(err)
		}
		return res, nil
	}); err != nil {
		return err
	}
	return p.server.Handle(pluginapi.MethodMemoryInvalidate, func(ctx context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseMemoryInvalidateParams(raw)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
		}
		client := p.getClient()
		if client == nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "plugin not initialized")
		}
		res, err := client.Invalidate(ctx, params)
		if err != nil {
			return nil, ToRPCError(err)
		}
		return res, nil
	})
}

// ToRPCError converts a Hindsight client error into a fail-closed, redacted JSON-RPC error
// without leaking upstream response bodies, URLs, or credentials.
func ToRPCError(err error) *pluginapi.RPCError {
	if err == nil {
		return nil
	}
	var rpcErr *pluginapi.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	if errors.Is(err, pluginapi.ErrInvalidMemoryParams) || errors.Is(err, pluginapi.ErrInvalidConfig) {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return pluginapi.NewRPCError(pluginapi.ErrCodeTimeout, "Hindsight request timed out")
	}
	if errors.Is(err, context.Canceled) {
		return pluginapi.NewRPCError(pluginapi.ErrCodeTimeout, "Hindsight request canceled")
	}
	if errors.Is(err, ErrUnavailable) {
		return pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	return pluginapi.NewRPCError(pluginapi.ErrCodeInternal, "Hindsight plugin error")
}

// ConfigFromInit extracts Hindsight Config from validated pluginapi.InitContext
// and optional fd:3 secrets. Secrets are never read from plaintext Config or env.
func ConfigFromInit(init pluginapi.InitContext, fdSecrets map[string]string) (Config, error) {
	rawURL, _ := init.Config["base_url"].(string)
	apiKey := init.Secrets["api_key"]
	if apiKey == "" && fdSecrets != nil {
		apiKey = fdSecrets["api_key"]
	}
	recallTimeout := DefaultRecallTimeout
	if raw, ok := init.Config["recall_timeout"].(string); ok && strings.TrimSpace(raw) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || d < 0 {
			return Config{}, errors.New("invalid recall_timeout duration")
		}
		recallTimeout = d
	}
	writeTimeout := DefaultWriteTimeout
	if raw, ok := init.Config["write_timeout"].(string); ok && strings.TrimSpace(raw) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || d < 0 {
			return Config{}, errors.New("invalid write_timeout duration")
		}
		writeTimeout = d
	}
	return Config{
		BaseURL:       rawURL,
		APIKey:        apiKey,
		RecallTimeout: recallTimeout,
		WriteTimeout:  writeTimeout,
	}, nil
}

// ReadSecretsFD3 reads one-shot JSON secrets from file descriptor 3 when the
// Vernier host sets VRN_SECRETS_FD=3. When unset, it returns nil, nil.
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
	data, err := io.ReadAll(io.LimitReader(r, maxSecretsFDBytes+1))
	if err != nil {
		return nil, errors.New("failed to read secrets stream")
	}
	if len(data) > maxSecretsFDBytes {
		return nil, errors.New("secrets payload exceeds max size")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var secrets map[string]string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&secrets); err != nil {
		return nil, errors.New("invalid secrets JSON payload")
	}
	return secrets, nil
}
