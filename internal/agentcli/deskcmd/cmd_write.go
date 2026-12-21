package deskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/openspec"
)

var proposalTaskRef = regexp.MustCompile(`(?i)VRN-[0-9]+`)

type ProposalCmd struct {
	Args []string `arg:"" optional:""`
}

type ProposalPlanRow struct {
	Text           string   `json:"text"`
	Paths          []string `json:"paths,omitempty"`
	RequiredChecks []string `json:"required_checks,omitempty"`
}

type parsedProposal struct {
	rev   int64
	title string
	body  string
	rows  []ProposalPlanRow
}

func isSafeRelativePlanPath(path string) bool {
	if !validPath(path) || filepath.IsAbs(path) {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(path))
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func parseProposalCommand(args []string) (*parsedProposal, error) {
	p := &parsedProposal{}
	f := deskclient.Flags("proposal")
	f.Int64Var(&p.rev, "rev", 0, "")
	f.StringVar(&p.title, "title", "", "")
	f.StringVar(&p.body, "body", "", "")
	var validationErr error
	f.Func("row", "", func(v string) error {
		text := strings.TrimSpace(v)
		if text == "" {
			validationErr = errors.New("пустой критерий")
			return validationErr
		}
		p.rows = append(p.rows, ProposalPlanRow{Text: text})
		return nil
	})
	f.Func("path", "", func(path string) error {
		if len(p.rows) == 0 || !isSafeRelativePlanPath(path) {
			validationErr = errors.New("укажите относительный путь после -row")
			return validationErr
		}
		cur := &p.rows[len(p.rows)-1]
		cur.Paths = append(cur.Paths, path)
		return nil
	})
	f.Func("check", "", func(v string) error {
		v = strings.TrimSpace(v)
		if len(p.rows) == 0 || v == "" || strings.ContainsAny(v, "\r\n\x00") || utf8.RuneCountInString(v) > 200 {
			validationErr = errors.New("укажите обязательную проверку сценария после -row")
			return validationErr
		}
		cur := &p.rows[len(p.rows)-1]
		if slices.Contains(cur.RequiredChecks, v) {
			validationErr = errors.New("повтор обязательной проверки сценария")
			return validationErr
		}
		cur.RequiredChecks = append(cur.RequiredChecks, v)
		return nil
	})
	if err := f.Parse(args); err != nil {
		if validationErr != nil {
			return nil, validationErr
		}
		return nil, deskclient.SubcommandUsageError("proposal", err.Error())
	}
	if err := deskclient.ValidateParsedFlags("proposal", f.NArg(), p.rev); err != nil {
		return nil, err
	}
	if len(p.rows) > 24 {
		return nil, errors.New("укажите от 1 до 24 частей плана")
	}
	return p, nil
}

func (c *ProposalCmd) Run(r *Context) error {
	p, err := parseProposalCommand(c.Args)
	if err != nil {
		return err
	}
	s, err := r.Client.ReadSummary(r.Ctx)
	if err != nil {
		return err
	}
	if p.rev < 1 || p.rev > s.Data.Rev {
		return deskclient.ErrStale
	}
	title, body, err := deskclient.ReadTitleBody("proposal", p.title, p.body, r.In)
	if err != nil {
		return err
	}
	body, err = appendProposalPlanBlock(body, p.rows)
	if err != nil {
		return err
	}
	if proposalTaskRef.MatchString(title + " " + body) {
		return errors.New("уберите номер VRN из новой просьбы, иначе сервер привяжет ее к задаче")
	}
	msg := object{
		"action": "receive",
		"rev":    p.rev,
		"sender": "Агент",
		"title":  title,
		"body":   body,
	}
	return postWriteAction(r, "proposal", deskclient.EffectiveWriteRev(s, p.rev), task{}, "", "", msg)
}

type ProgressCmd struct {
	Task  string `arg:"" help:"Ключ задачи VRN-N."`
	Rev   int64  `help:"Ревизия состояния vrn-desk."`
	Body  string `help:"Текст сообщения или '-' для чтения из stdin."`
	Part  string `help:"Ключ части плана (например R1)."`
	Reply int64  `help:"Номер письма для ответа."`
}

func (c *ProgressCmd) Run(r *Context) error {
	if err := deskclient.ValidateTaskRevFlags("progress", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	body, err := deskclient.ReadBodyFlag(c.Body, "", r.In)
	if err != nil {
		return err
	}
	if body == "" {
		return deskclient.SubcommandUsageError("progress", "укажите непустой текст в -body")
	}
	msg := object{
		"action": "receive",
		"rev":    c.Rev,
		"task":   t.ID,
		"sender": "Агент",
		"body":   body,
	}
	title := "Ход разработки"
	if c.Part != "" && c.Reply != 0 {
		return errors.New("нельзя указывать -part вместе с -reply: ответ наследует привязку родителя")
	}
	if c.Part != "" {
		if !deskclient.PartKey.MatchString(c.Part) || t.Plan < 1 || !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == c.Part }) {
			return errors.New("укажите существующую часть текущего плана в виде R1")
		}
		msg["part"] = c.Part
	}
	if c.Reply != 0 {
		i := slices.IndexFunc(s.Data.Letters, func(l letter) bool {
			return l.ID == c.Reply && l.Task == t.ID && l.Private != nil && !*l.Private
		})
		if i < 0 {
			return errors.New("для ответа выберите доступное письмо этой задачи")
		}
		msg["id"] = c.Reply
		if s.Data.Letters[i].Title != "" {
			title = s.Data.Letters[i].Title
		}
	}
	msg["title"] = title
	return postWriteAction(r, "progress", deskclient.EffectiveWriteRev(s, c.Rev), t, "", "", msg)
}

type CriticalCmd struct {
	Task   string `arg:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `help:"Ревизия состояния vrn-desk."`
	Part   string `help:"Ключ части плана (например R2)."`
	Change string `help:"Описание критичного изменения."`
	Body   string `help:"Последствия изменения или '-' для чтения из stdin."`
}

func (c *CriticalCmd) Run(r *Context) error {
	if err := deskclient.ValidateTaskRevFlags("critical", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.ReadTask(c.Task)
	if err != nil {
		return err
	}
	if err := deskclient.CheckTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	body, err := deskclient.ReadBodyFlag(c.Body, "", r.In)
	if err != nil {
		return err
	}
	if body == "" {
		return deskclient.SubcommandUsageError("critical", "укажите последствия изменения в -body")
	}
	change := strings.TrimSpace(c.Change)
	if change == "" || t.Plan < 1 || t.Verdict != "approve" || !slices.ContainsFunc(t.Parts, func(p part) bool {
		step := p.CriticalStep()
		return p.Key == c.Part && p.Unfinished() && (step == "" || step == "request_critical")
	}) {
		return errors.New("укажите изменение и незавершённую часть утверждённого плана без открытого запроса A3")
	}
	msg := object{
		"action": "critical",
		"rev":    c.Rev,
		"task":   t.ID,
		"body":   body,
		"part":   c.Part,
		"plan":   t.Plan,
		"change": change,
	}
	return postWriteAction(r, "critical", deskclient.EffectiveWriteRev(s, c.Rev), t, c.Part, "", msg)
}

func validatePartNotCritical(t task, key string) error {
	if !deskclient.PartKey.MatchString(key) {
		return errors.New("укажите часть в виде R1")
	}
	for _, p := range t.Parts {
		if p.Key == key && p.CriticalStep() != "" {
			return fmt.Errorf("для %s требуется решение A3, проверьте next", key)
		}
	}
	return nil
}

func postWriteAction(r *Context, cmd string, rev int64, t task, partKeyStr, holder string, msg object) error {
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("команда превышает 128 КиБ")
	}
	var res struct {
		Rev                  int64
		Letter, Request, Run int64
		Warnings             []openspec.PlanPreflightWarning
	}
	switch cmd {
	case "start", "submit":
		err = r.Client.RequestForPart(r.Ctx, "POST", "/api/action", raw, &res, partKeyStr)
	case "plan":
		err = r.Client.RequestForPart(r.Ctx, "POST", "/api/action", raw, &res, "plan")
	default:
		err = r.Client.Exchange(r.Ctx, raw, &res)
	}
	if err != nil {
		return fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	out := object{"action": cmd, "rev": deskclient.CommittedRev(res.Rev, rev)}
	if t.ID != "" {
		out["task"] = t.Key()
	}
	switch cmd {
	case "start", "stop":
		if res.Run < 1 {
			return errors.New("проверьте запуск через next")
		}
		out["run"] = res.Run
		if cmd == "start" {
			out["branch"], out["base"], out["part"], out["plan"] = msg["branch"], msg["sha"], partKeyStr, t.Plan
			if holder != "" {
				out["holder"] = holder
			}
			deskclient.DecorateStartResult(out, t.Key(), partKeyStr, res.Run)
		}
	case "plan", "submit":
		if res.Request < 1 {
			return errors.New("нет номера запроса, проверьте историю до повтора")
		}
		out["request"], out["url"] = res.Request, r.Client.Link("review", res.Request)
	default:
		if res.Letter < 1 {
			return errors.New("нет номера письма, проверьте почту до повтора")
		}
		out["letter"], out["url"] = res.Letter, r.Client.Link("msg", res.Letter)
		if cmd == "critical" {
			out["part"], out["plan"] = partKeyStr, t.Plan
		}
	}
	if len(res.Warnings) > 0 {
		out["warnings"] = res.Warnings
	}
	return r.WriteJSON(out, nil)
}
