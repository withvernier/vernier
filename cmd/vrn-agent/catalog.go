package main

import "vernier/internal/agentcli"

// trace delegates to internal/agentcli and preserves the C4 trace symbol in cmd/vrn-agent.
func trace(args []string) (agentcli.Object, error) {
	return agentcli.TraceCatalog(args)
}
