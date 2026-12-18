package main

import (
	"context"

	"vernier/internal/agentcli"
)

// checkWrite delegates to internal/agentcli and preserves the C4 trace symbol in cmd/vrn-agent.
func checkWrite(ctx context.Context, port int, args []string) error {
	return agentcli.RunAgent(ctx, "vrn-agent", append([]string{"-port", formatPort(port), "check-write"}, args...), nil, nil)
}
