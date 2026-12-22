package deskcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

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
	work, err := workingBranchForClient(r.Ctx, r.Client, s, t)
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
	if r.Client.IsRemote() {
		msg["source"] = "remote"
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
	NoPush     bool   `name:"no-push" help:"Не выполнять git push refs/vernier/runs/<id> перед отправкой на удалённый сервер."`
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
	s, t, body, err := c.prepareSubmit(r)
	if err != nil {
		return err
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
	workRoot, err := c.attachRunContext(r, s, t, msg)
	if err != nil {
		return err
	}
	if err := c.validateSubmitTarget(t); err != nil {
		return err
	}
	msg["part"], msg["sha"] = c.Part, c.SHA
	if err := c.attachEvidence(r, s, t, workRoot, msg); err != nil {
		return err
	}
	if err := c.attachJiraFields(msg); err != nil {
		return err
	}
	if err := c.attachRemoteSubmitRef(r, workRoot, msg); err != nil {
		return err
	}
	return postWriteAction(r, "submit", deskclient.EffectiveWriteRev(s, c.Rev), t, c.Part, holder, msg)
}

func remoteRunRef(runID int64) string {
	return fmt.Sprintf("refs/vernier/runs/%d", runID)
}

func workingBranchForClient(ctx context.Context, c *deskclient.Client, s state, t task) (object, error) {
	origin := ""
	if c != nil {
		origin = c.EffectiveOrigin()
		if c.IsRemote() && !workflow.IsRemoteOrigin(origin) {
			origin = "https://remote.vernier.invalid"
		}
	}
	return workingBranchForOrigin(ctx, origin, s, t)
}

func (c *SubmitCmd) attachRemoteSubmitRef(r *Context, workRoot string, msg object) error {
	if !r.Client.IsRemote() || c.RunID <= 0 || c.SHA == "" {
		return nil
	}
	ref := remoteRunRef(c.RunID)
	if !c.NoPush {
		if err := pushRunRefToRemote(r.Ctx, workRoot, c.SHA, ref); err != nil {
			return err
		}
	}
	msg["remote_ref"] = ref
	msg["target"] = ref
	msg["source"] = "remote"
	return nil
}

func pushRunRefToRemote(ctx context.Context, workRoot, sha, ref string) error {
	remote := strings.TrimSpace(os.Getenv("VRN_GIT_REMOTE"))
	if remote == "" {
		remote = "origin"
	}
	pushCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pushCtx, "git",
		"-C", workRoot,
		"-c", "core.hooksPath=/dev/null",
		"push", remote, "+"+sha+":"+ref,
	)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("не удалось отправить коммит %s в %s (%s): %w: %s", sha, remote, ref, err, detail)
		}
		return fmt.Errorf("не удалось отправить коммит %s в %s (%s): %w", sha, remote, ref, err)
	}
	return nil
}

func (c *SubmitCmd) prepareSubmit(r *Context) (state, task, string, error) {
	if err := c.checkFlagMistakes(); err != nil {
		return state{}, task{}, "", err
	}
	if err := deskclient.ValidateTaskRevFlags("submit", c.Task, c.Rev); err != nil {
		return state{}, task{}, "", err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return state{}, task{}, "", err
	}
	if err := deskclient.CheckPartRev(s, t, c.Rev); err != nil {
		return state{}, task{}, "", err
	}
	body, err := deskclient.ReadBodyFlag(c.Body, c.Evidence, r.In)
	if err != nil {
		return state{}, task{}, "", err
	}
	if body == "" {
		return state{}, task{}, "", deskclient.SubcommandUsageError("submit", "укажите непустое описание результата в -body")
	}
	if err := validatePartNotCritical(t, c.Part); err != nil {
		return state{}, task{}, "", err
	}
	if s.Project != "" && t.Repo != "" && c.RunID <= 0 {
		return state{}, task{}, "", fmt.Errorf("для %s укажите -run из next и полный -sha", c.Part)
	}
	return s, t, body, nil
}

func (c *SubmitCmd) attachRunContext(r *Context, s state, t task, msg object) (string, error) {
	if c.RunID == 0 {
		return "", nil
	}
	work, err := workingBranchForClient(r.Ctx, r.Client, s, t)
	if err != nil {
		return "", err
	}
	workRoot, _ := work["root"].(string)
	msg["root"], msg["branch"] = work["root"], work["branch"]
	if work["head"] != c.SHA {
		return "", errors.New("SHA не совпадает с текущим HEAD")
	}
	if !taskMatchesRun(t, c.RunID, c.Part, msg) {
		return "", errors.New("проверьте номер запуска, часть, каталог и ветку через next")
	}
	msg["run"] = c.RunID
	return workRoot, nil
}

func (c *SubmitCmd) validateSubmitTarget(t task) error {
	idx := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == c.Part })
	if t.Verdict != "approve" || idx < 0 || t.Parts[idx].State == "review" {
		return errors.New("проверьте утверждение плана, часть и открытые запросы")
	}
	if (t.Repo != "" && !deskclient.FullSHAPattern.MatchString(c.SHA)) || (t.Repo == "" && c.SHA != "") {
		return errors.New("для задачи с кодом нужен полный SHA, для отчета оставьте -sha пустым")
	}
	return nil
}

func (c *SubmitCmd) attachEvidence(r *Context, s state, t task, workRoot string, msg object) error {
	evidencePath := strings.TrimSpace(c.Evidence)
	if evidencePath == "" {
		return nil
	}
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
		msg["evidence"] = items
		return nil
	}
	if c.SHA == "" {
		msg["evidence"] = items
		return nil
	}
	treeDir, err := resolveEvidenceTreeDir(s, t.Repo, workRoot, r.Client.IsRemote())
	if err != nil {
		return err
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
	msg["evidence"] = items
	return nil
}

func resolveEvidenceTreeDir(s state, repo, workRoot string, remote bool) (string, error) {
	if workRoot != "" {
		return workRoot, nil
	}
	cwd, _ := os.Getwd()
	if resolved := workflow.ResolveLocalRepoRoot(s.Repos[repo].Path, cwd, remote); resolved != "" {
		return resolved, nil
	}
	return "", errors.New("не удалось определить рабочий каталог для сверки tree_sha доказательств")
}

func (c *SubmitCmd) attachJiraFields(msg object) error {
	if c.Issue == "" && c.JiraBody == "" {
		return nil
	}
	if strings.TrimSpace(c.Issue) == "" || strings.TrimSpace(c.JiraBody) == "" {
		return errors.New("укажите -issue и -jira-body вместе")
	}
	msg["issue"], msg["jiraBody"] = c.Issue, c.JiraBody
	return nil
}
