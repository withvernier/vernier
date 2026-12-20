package agentcli

import "vernier/internal/agentcli/codecheck"

type CodeCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CodeCmd) Run(r *cliContext) error {
	res, err := codecheck.CodeCommand(r.ctx, r.client.deskVal(), c.Args)
	return r.writeJSON(res, err)
}
