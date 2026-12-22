package main

import (
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/mcp"
)

// MCPCmd runs the local stdio-to-HTTP JSON-RPC 2.0 proxy for `vrn mcp`.
type MCPCmd struct{}

func (c *MCPCmd) Run(env *ctxRunEnv) error {
	client, err := env.deskClient("agent")
	if err != nil {
		return err
	}
	if client.HTTP != nil {
		defer client.HTTP.CloseIdleConnections()
	}
	if client.Stream != nil {
		defer client.Stream.CloseIdleConnections()
	}
	proxy := mcp.NewProxy(mcp.Config{
		Endpoint:     client.EffectiveBaseURL() + "/mcp",
		HTTPClient:   client.HTTP,
		ApplyHeaders: client.ApplyHeaders,
		UnwrapError:  deskclient.UnwrapProjectIsolationError,
		ErrOut:       env.errOut,
	})
	return proxy.Run(env.ctx, env.in, env.out)
}
