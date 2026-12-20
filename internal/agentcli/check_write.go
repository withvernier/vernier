package agentcli

import (
	"errors"

	"vernier/internal/agentcli/deskcmd"
)

type CheckWriteCmd struct {
	Task  string   `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	RunID int64    `name:"run" help:"Идентификатор активного запуска."`
	Part  string   `name:"part" help:"Ключ части плана (например R1)."`
	All   bool     `name:"all" help:"Проверить все разрешённые пути части плана."`
	Paths []string `name:"path" sep:"none" help:"Проверяемый путь относительно корня репозитория (повторяемый)."`
}

func (c *CheckWriteCmd) Run(r *cliContext) error {
	if !taskKey.MatchString(c.Task) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	res, err := deskcmd.CheckWriteWithOptions(r.client.deskVal(), r.ctx, s, t, deskcmd.CheckWriteOptions{
		RunID: c.RunID,
		Part:  c.Part,
		All:   c.All,
		Paths: c.Paths,
	})
	return r.writeJSON(res, err)
}
