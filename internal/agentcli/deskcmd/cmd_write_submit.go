package deskcmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/deskclient"

	"github.com/alecthomas/kong"

	"vernier/internal/gitcheck"
)

type StartCmd struct {
	Task   string `arg:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `help:"Ревизия состояния vrn-desk."`
	Part   string `help:"Ключ части плана (например R1)."`
	Holder string `help:"Имя агента-исполнителя."`
}

func (c *StartCmd) Run(r *Context) error {
	if err := deskclient.ValidateTaskRevFlags("start", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckPartRev(s, t, c.Rev); err != nil {
		return err
	}
	if err := validatePartNotCritical(t, c.Part); err != nil {
		return err
	}
	work, err := workingBranch(r.Ctx, s, t)
	if err != nil {
		return err
	}
	if t.Verdict != "approve" || !slices.ContainsFunc(t.Parts, func(p part) bool {
		return p.Key == c.Part && (p.Unfinished() || (p.State != "review" && len(p.ChecksDue) > 0))
	}) {
		return errors.New("нужна незавершенная часть утвержденного плана")
	}
	holder := strings.TrimSpace(c.Holder)
	msg := object{
		"plan":   t.Plan,
		"action": "start",
		"rev":    c.Rev,
		"task":   t.ID,
		"root":   work["root"],
		"branch": work["branch"],
		"sha":    work["head"],
		"part":   c.Part,
	}
	if holder != "" {
		msg["holder"] = holder
	}
	return postWriteAction(r, "start", deskclient.EffectiveWriteRev(s, c.Rev), t, c.Part, holder, msg)
}

type StopCmd struct {
	Task   string `arg:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `help:"Ревизия состояния vrn-desk."`
	RunID  int64  `name:"run" help:"Идентификатор запуска."`
	Holder string `help:"Имя агента-исполнителя."`
}

func (c *StopCmd) Run(r *Context) error {
	if err := deskclient.ValidateTaskRevFlags("stop", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	holder := strings.TrimSpace(c.Holder)
	msg := object{
		"action": "stop",
		"rev":    c.Rev,
		"task":   t.ID,
	}
	if holder != "" {
		msg["holder"] = holder
	}
	if !taskMatchesRun(t, c.RunID, "", msg) {
		return errors.New("проверьте номер запуска, часть, каталог и ветку через next")
	}
	msg["run"] = c.RunID
	return postWriteAction(r, "stop", deskclient.EffectiveWriteRev(s, c.Rev), t, "", holder, msg)
}

type SubmitCmd struct {
	Task       string `arg:"" help:"Ключ задачи VRN-N."`
	Rev        int64  `help:"Ревизия состояния vrn-desk."`
	Part       string `help:"Ключ части плана (например R1)."`
	Body       string `help:"Описание результата или '-' для чтения из stdin."`
	RunID      int64  `name:"run" help:"Идентификатор запуска."`
	SHA        string `name:"sha" help:"Полный SHA коммита."`
	Holder     string `help:"Имя агента-исполнителя."`
	Evidence   string `name:"evidence" help:"Путь к JSON-файлу с доказательствами или '-' для stdin."`
	Issue      string `name:"issue" help:"Ключ задачи Jira."`
	JiraBody   string `name:"jira-body" help:"Черновик комментария Jira."`
	Proof      string `name:"proof" hidden:""`
	Summary    string `name:"summary" hidden:""`
	hasProof   bool
	hasSummary bool
}

func (c *SubmitCmd) AfterApply(kctx *kong.Context) error {
	c.hasProof = isKongFlagExplicit(kctx, "proof")
	c.hasSummary = isKongFlagExplicit(kctx, "summary")
	return nil
}

func (c *SubmitCmd) checkFlagMistakes() error {
	var args []string
	if c.hasProof || c.Proof != "" {
		args = append(args, "--proof")
	}
	if c.hasSummary || c.Summary != "" {
		args = append(args, "--summary")
	}
	return deskclient.CheckCommonFlagMistakes("submit", args)
}

func (c *SubmitCmd) Run(r *Context) error {
	if err := c.checkFlagMistakes(); err != nil {
		return err
	}
	if err := deskclient.ValidateTaskRevFlags("submit", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckPartRev(s, t, c.Rev); err != nil {
		return err
	}
	body, err := deskclient.ReadBodyFlag(c.Body, c.Evidence, r.In)
	if err != nil {
		return err
	}
	if body == "" {
		return deskclient.SubcommandUsageError("submit", "укажите непустое описание результата в -body")
	}
	if err := validatePartNotCritical(t, c.Part); err != nil {
		return err
	}
	if s.Project != "" && t.Repo != "" && c.RunID <= 0 {
		return fmt.Errorf("для %s укажите -run из next и полный -sha", c.Part)
	}
	holder := strings.TrimSpace(c.Holder)
	msg := object{
		"plan":   t.Plan,
		"action": "submit",
		"rev":    c.Rev,
		"task":   t.ID,
		"body":   body,
	}
	if holder != "" {
		msg["holder"] = holder
	}
	var workRoot string
	if c.RunID != 0 {
		work, err := workingBranch(r.Ctx, s, t)
		if err != nil {
			return err
		}
		workRoot, _ = work["root"].(string)
		msg["root"], msg["branch"] = work["root"], work["branch"]
		if work["head"] != c.SHA {
			return errors.New("SHA не совпадает с текущим HEAD")
		}
		if !taskMatchesRun(t, c.RunID, c.Part, msg) {
			return errors.New("проверьте номер запуска, часть, каталог и ветку через next")
		}
		msg["run"] = c.RunID
	}
	idx := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == c.Part })
	if t.Verdict != "approve" || idx < 0 || t.Parts[idx].State == "review" {
		return errors.New("проверьте утверждение плана, часть и открытые запросы")
	}
	if t.Repo != "" && !deskclient.FullSHAPattern.MatchString(c.SHA) || t.Repo == "" && c.SHA != "" {
		return errors.New("для задачи с кодом нужен полный SHA, для отчета оставьте -sha пустым")
	}
	msg["part"], msg["sha"] = c.Part, c.SHA
	if evidencePath := strings.TrimSpace(c.Evidence); evidencePath != "" {
		items, err := deskclient.ReadEvidence(evidencePath, r.In)
		if err != nil {
			return err
		}
		if t.Repo == "" {
			for _, item := range items {
				if item.TreeSHA != "" {
					return errors.New("для отчета без кода tree_sha не нужен")
				}
			}
		} else if c.SHA != "" {
			treeDir := workRoot
			if treeDir == "" {
				if repoInfo, ok := s.Repos[t.Repo]; ok && repoInfo.Path != "" {
					treeDir = repoInfo.Path
				}
			}
			if treeDir == "" {
				return errors.New("не удалось определить рабочий каталог для сверки tree_sha доказательств")
			}
			commitTree, err := gitcheck.CommitTreeSHA(r.Ctx, treeDir, c.SHA)
			if err != nil {
				return fmt.Errorf("не удалось определить tree_sha коммита %s: %w", c.SHA, err)
			}
			for _, item := range items {
				if err := codecheck.ValidateCodeScenarioEvidence(item, c.SHA, commitTree); err != nil {
					return err
				}
			}
		}
		msg["evidence"] = items
	}
	if c.Issue != "" || c.JiraBody != "" {
		if strings.TrimSpace(c.Issue) == "" || strings.TrimSpace(c.JiraBody) == "" {
			return errors.New("укажите -issue и -jira-body вместе")
		}
		msg["issue"], msg["jiraBody"] = c.Issue, c.JiraBody
	}
	return postWriteAction(r, "submit", deskclient.EffectiveWriteRev(s, c.Rev), t, c.Part, holder, msg)
}
