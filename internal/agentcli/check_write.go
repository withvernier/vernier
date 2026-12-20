package agentcli

import (
	"context"
	"errors"

	"vernier/internal/agentcli/deskcmd"
)

type CheckWriteCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CheckWriteCmd) Run(r *cliContext) error {
	if len(c.Args) == 0 || !taskKey.MatchString(c.Args[0]) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Args[0])
	if err != nil {
		return err
	}
	res, err := r.client.checkWrite(r.ctx, s, t, c.Args[1:])
	return r.writeJSON(res, err)
}

func (c client) checkWrite(ctx context.Context, s state, t task, args []string) (object, error) {
	return deskcmd.CheckWrite(c.deskVal(), ctx, s, t, args)
}
