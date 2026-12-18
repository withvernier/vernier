package main

import (
	"context"

	"vernier/internal/agentcli"
)

// acknowledge delegates to internal/agentcli and preserves the C4 trace symbol in cmd/vrn-agent.
func acknowledge(ctx context.Context, port int, args []string) error {
	return agentcli.RunAgent(ctx, "vrn-agent", append([]string{"-port", formatPort(port), "ack"}, args...), nil, nil)
}

func formatPort(port int) string {
	if port <= 0 {
		return "8791"
	}
	var buf [12]byte
	i := len(buf)
	for port > 0 {
		i--
		buf[i] = byte('0' + port%10)
		port /= 10
	}
	return string(buf[i:])
}
