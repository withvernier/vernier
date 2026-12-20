package agentcli

import (
	"context"

	"vernier/internal/agentcli/deskcmd"
)

type FrictionCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *FrictionCmd) Run(r *cliContext) error {
	res, err := r.client.frictionCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

func (c client) frictionCommand(ctx context.Context, args []string) (object, error) {
	return deskcmd.FrictionCommand(c.deskVal(), ctx, args)
}
