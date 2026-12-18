package agentcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"vernier/internal/openspec"
)

var (
	proposalTaskRef = regexp.MustCompile(`(?i)VRN-[0-9]+`)
	fullSHAPattern  = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)
)

type row struct {
	Text           string     `json:"text"`
	Source         int64      `json:"source"`
	Paths          []string   `json:"paths,omitempty"`
	Depends        []string   `json:"depends,omitempty"`
	Inputs         []inputRef `json:"inputs,omitempty"`
	RequiredChecks []string   `json:"required_checks,omitempty"`
}

type ProposalCmd struct {
	Args []string `arg:"" optional:""`
}

type proposalPlanRow struct {
	Text           string   `json:"text"`
	Paths          []string `json:"paths,omitempty"`
	RequiredChecks []string `json:"required_checks,omitempty"`
}

type parsedProposal struct {
	rev   int64
	title string
	body  string
	rows  []proposalPlanRow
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
	f := flags("proposal")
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
		p.rows = append(p.rows, proposalPlanRow{Text: text})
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
		return nil, subcommandUsageError("proposal", err.Error())
	}
	if err := validateParsedFlags("proposal", f.NArg(), p.rev); err != nil {
		return nil, err
	}
	if len(p.rows) > 24 {
		return nil, errors.New("укажите от 1 до 24 частей плана")
	}
	return p, nil
}

func (c *ProposalCmd) Run(r *cliContext) error {
	p, err := parseProposalCommand(c.Args)
	if err != nil {
		return err
	}
	s, err := r.client.read(r.ctx)
	if err != nil {
		return err
	}
	if p.rev != s.Data.Rev {
		return stale
	}
	title, body, err := readTitleBody("proposal", p.title, p.body, r.in)
	if err != nil {
		return err
	}
	body, err = appendProposalPlanBlock(body, p.rows)
	if err != nil {
		return err
	}
	if proposalTaskRef.MatchString(title + " " + body) {
		return errors.New("уберите номер CTX из новой просьбы, иначе сервер привяжет ее к задаче")
	}
	msg := object{
		"action": "receive",
		"rev":    p.rev,
		"sender": "Агент",
		"title":  title,
		"body":   body,
	}
	return postWriteAction(r, "proposal", p.rev, task{}, "", "", msg)
}

type ProgressCmd struct {
	Task  string `arg:"" help:"Ключ задачи VRN-N."`
	Rev   int64  `help:"Ревизия состояния vrn-desk."`
	Body  string `help:"Текст сообщения или '-' для чтения из stdin."`
	Part  string `help:"Ключ части плана (например R1)."`
	Reply int64  `help:"Номер письма для ответа."`
}

func (c *ProgressCmd) Run(r *cliContext) error {
	if err := validateTaskRevFlags("progress", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	if err := checkTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	body, err := readBodyFlag(c.Body, "", r.in)
	if err != nil {
		return err
	}
	if body == "" {
		return subcommandUsageError("progress", "укажите непустой текст в -body")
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
		if !partKey.MatchString(c.Part) || t.Plan < 1 || !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == c.Part }) {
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
	return postWriteAction(r, "progress", effectiveWriteRev(s, c.Rev), t, "", "", msg)
}

type AskCmd struct {
	Task    string   `arg:"" help:"Ключ задачи VRN-N."`
	Rev     int64    `help:"Ревизия состояния vrn-desk."`
	Part    string   `help:"Ключ части плана (например R1)."`
	Title   string   `help:"Заголовок вопроса."`
	Body    string   `help:"Текст вопроса или '-' для чтения из stdin."`
	Option  []string `name:"option" sep:"none" help:"Вариант ответа (повторяемый флаг)."`
	Affects []string `name:"affects" sep:"none" help:"Влияние на задачу (VRN-M[=OPTION][:REASON])."`
}

func (c *AskCmd) Run(r *cliContext) error {
	if err := validateTaskRevFlags("ask", c.Task, c.Rev); err != nil {
		return err
	}
	options, affects, err := parseAskFlags(c.Option, c.Affects)
	if err != nil {
		return err
	}
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	if err := checkTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	title, body, err := readTitleBody("ask", c.Title, c.Body, r.in)
	if err != nil {
		return err
	}
	if len(options) < 2 || len(options) > 8 {
		return errors.New("укажите разные варианты -option")
	}
	msg := object{
		"action":  "ask",
		"rev":     c.Rev,
		"task":    t.ID,
		"title":   title,
		"body":    body,
		"options": options,
	}
	if c.Part != "" {
		if !partKey.MatchString(c.Part) || t.Plan < 1 || !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == c.Part }) {
			return errors.New("укажите существующую часть текущего плана в виде R1")
		}
		msg["part"] = c.Part
	}
	impacts, err := resolveAffects(s, affects, options)
	if err != nil {
		return err
	}
	if len(impacts) > 0 {
		msg["impacts"] = impacts
	}
	return postWriteAction(r, "ask", effectiveWriteRev(s, c.Rev), t, "", "", msg)
}

func parseAskFlags(rawOptions, rawAffects []string) ([]string, []affectSpec, error) {
	options := make([]string, 0, len(rawOptions))
	for _, raw := range rawOptions {
		v := strings.TrimSpace(raw)
		if v == "" || utf8.RuneCountInString(v) > 120 || strings.ContainsAny(v, "\r\n") || slices.ContainsFunc(options, func(item string) bool { return strings.EqualFold(item, v) }) {
			return nil, nil, errors.New("пустой или повторный вариант")
		}
		options = append(options, v)
	}
	affects := make([]affectSpec, 0, len(rawAffects))
	for _, raw := range rawAffects {
		spec, err := parseAffectsFlag(raw)
		if err != nil {
			return nil, nil, err
		}
		affects = append(affects, spec)
	}
	return options, affects, nil
}

type CriticalCmd struct {
	Task   string `arg:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `help:"Ревизия состояния vrn-desk."`
	Part   string `help:"Ключ части плана (например R2)."`
	Change string `help:"Описание критичного изменения."`
	Body   string `help:"Последствия изменения или '-' для чтения из stdin."`
}

func (c *CriticalCmd) Run(r *cliContext) error {
	if err := validateTaskRevFlags("critical", c.Task, c.Rev); err != nil {
		return err
	}
	s, t, err := r.readTask(c.Task)
	if err != nil {
		return err
	}
	if err := checkTaskRev(s, t, c.Rev); err != nil {
		return err
	}
	body, err := readBodyFlag(c.Body, "", r.in)
	if err != nil {
		return err
	}
	if body == "" {
		return subcommandUsageError("critical", "укажите последствия изменения в -body")
	}
	change := strings.TrimSpace(c.Change)
	if change == "" || t.Plan < 1 || t.Verdict != "approve" || !slices.ContainsFunc(t.Parts, func(p part) bool {
		step := p.criticalStep()
		return p.Key == c.Part && p.unfinished() && (step == "" || step == "request_critical")
	}) {
		return errors.New("укажите изменение и незавершённую часть утверждённого плана без открытого запроса L3")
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
	return postWriteAction(r, "critical", effectiveWriteRev(s, c.Rev), t, c.Part, "", msg)
}

func validatePartNotCritical(t task, key string) error {
	if !partKey.MatchString(key) {
		return errors.New("укажите часть в виде R1")
	}
	for _, p := range t.Parts {
		if p.Key == key && p.criticalStep() != "" {
			return fmt.Errorf("для %s требуется решение L3, проверьте next", key)
		}
	}
	return nil
}

func readBodyFlag(body, evidencePath string, in io.Reader) (string, error) {
	if body == "-" && strings.TrimSpace(evidencePath) == "-" {
		return "", errors.New("нельзя читать -body и -evidence из stdin одновременно")
	}
	if body == "-" {
		data, err := io.ReadAll(io.LimitReader(in, 128<<10))
		if err != nil || len(data) >= 128<<10 {
			return "", errors.New("проверьте размер и формат ввода")
		}
		body = string(data)
	}
	return strings.TrimSpace(body), nil
}

func postWriteAction(r *cliContext, cmd string, rev int64, t task, partKeyStr, holder string, msg object) error {
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("команда превышает 128 КиБ")
	}
	var res struct {
		Letter, Request, Run int64
		Warnings             []openspec.PlanPreflightWarning
	}
	switch cmd {
	case "start", "submit":
		err = r.client.requestForPart(r.ctx, "POST", "/api/action", raw, &res, partKeyStr)
	case "plan":
		err = r.client.requestForPart(r.ctx, "POST", "/api/action", raw, &res, "plan")
	default:
		err = r.client.exchange(r.ctx, raw, &res)
	}
	if err != nil {
		return fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	out := object{"action": cmd, "rev": rev + 1}
	if t.ID != "" {
		out["task"] = t.key()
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
			decorateStartResult(out, t.key(), partKeyStr, res.Run)
		}
	case "plan", "submit":
		if res.Request < 1 {
			return errors.New("нет номера запроса, проверьте историю до повтора")
		}
		out["request"], out["url"] = res.Request, r.client.link("review", res.Request)
	default:
		if res.Letter < 1 {
			return errors.New("нет номера письма, проверьте почту до повтора")
		}
		out["letter"], out["url"] = res.Letter, r.client.link("msg", res.Letter)
		if cmd == "critical" {
			out["part"], out["plan"] = partKeyStr, t.Plan
		}
	}
	if len(res.Warnings) > 0 {
		out["warnings"] = res.Warnings
	}
	return r.writeJSON(out, nil)
}

type DiscoverCmd struct {
	Rev    int64    `help:"Ревизия состояния vrn-desk (если не указана, берётся из свежего снимка)."`
	Title  string   `help:"Заголовок предложения по найденной проблеме."`
	Body   string   `help:"Описание находки или '-' для чтения из stdin."`
	Task   string   `help:"Исходная задача VRN-N (по умолчанию из активного запуска)."`
	Part   string   `help:"Исходная часть плана (например R1; по умолчанию из активного запуска)."`
	RunID  int64    `name:"run" help:"Номер исходного запуска (по умолчанию из активного запуска)."`
	Holder string   `help:"Имя агента-исполнителя."`
	Path   []string `name:"path" sep:"none" help:"Затронутый путь вне write-scope (для path_hints, не расширяет write-scope)."`
}

type discoverSource struct {
	Task, Part, Branch, Root, Holder string
	Run, Plan                        int64
}

func (c *DiscoverCmd) Run(r *cliContext) error {
	if c.Rev < 0 || c.RunID < 0 {
		return subcommandUsageError("discover", "флаги -rev и -run не могут быть отрицательными")
	}
	title, body, err := readTitleBody("discover", c.Title, c.Body, r.in)
	if err != nil {
		return err
	}
	paths, err := validateDiscoverPaths(c.Path)
	if err != nil {
		return err
	}
	s, err := r.client.read(r.ctx)
	if err != nil {
		return err
	}
	rev := s.Data.Rev
	if c.Rev > 0 {
		if c.Rev != s.Data.Rev {
			return stale
		}
		rev = c.Rev
	}
	cwd, _ := os.Getwd()
	src, err := resolveDiscoverSource(s, cwd, c.Task, c.Part, c.Holder, c.RunID)
	if err != nil {
		return err
	}
	hintsDir := src.Root
	if hintsDir == "" {
		hintsDir = cwd
	}
	hints := openspec.ResolvePathHintsFromDir(hintsDir, paths)
	msg := object{
		"action": "receive",
		"rev":    rev,
		"run":    src.Run,
		"sender": "Агент",
		"title":  title,
		"body":   formatDiscoverBody(body, src, paths, hints),
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Letter int64 }
	if err := r.client.exchange(r.ctx, raw, &res); err != nil {
		return fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Letter < 1 {
		return errors.New("нет номера письма, проверьте почту до повтора")
	}
	from := object{
		"task": src.Task, "part": src.Part, "run": src.Run, "plan": src.Plan,
		"branch": src.Branch, "ref": fmt.Sprintf("%s:%s#run-%d", src.Task, src.Part, src.Run),
	}
	if src.Holder != "" {
		from["holder"] = src.Holder
	}
	out := object{
		"action": "discover", "rev": rev + 1, "letter": res.Letter,
		"url": r.client.link("msg", res.Letter), "write_scope_expanded": false, "discovered_from": from,
	}
	if len(paths) > 0 {
		out["paths"] = paths
	}
	if len(hints) > 0 {
		out["path_hints"] = hints
	}
	return r.writeJSON(out, nil)
}

func validateDiscoverPaths(raw []string) ([]string, error) {
	var out []string
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if !isSafeRelativePlanPath(p) {
			return nil, errors.New("укажите относительный путь в -path")
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

func resolveDiscoverSource(s state, cwd, taskFlag, partFlag, holderFlag string, runFlag int64) (discoverSource, error) {
	taskFlag, partFlag, holderFlag = strings.TrimSpace(taskFlag), strings.TrimSpace(partFlag), strings.TrimSpace(holderFlag)
	if taskFlag != "" && !taskKey.MatchString(taskFlag) {
		return discoverSource{}, errors.New("укажите задачу в виде VRN-N")
	}
	if partFlag != "" && !partKey.MatchString(partFlag) {
		return discoverSource{}, errors.New("укажите часть в виде R1")
	}
	var matches []discoverSource
	for _, t := range s.Data.Tasks {
		key := t.key()
		if taskFlag != "" && key != taskFlag {
			continue
		}
		for _, u := range t.Runs {
			if (runFlag > 0 && u.ID != runFlag) || (partFlag != "" && u.Part != partFlag) || (holderFlag != "" && u.Holder != holderFlag) {
				continue
			}
			matches = append(matches, discoverSource{Task: key, Part: u.Part, Branch: u.Branch, Root: u.Root, Holder: u.Holder, Run: u.ID, Plan: u.Plan})
		}
	}
	if len(matches) == 0 {
		return discoverSource{}, errors.New("активный исходный запуск не найден; проверьте next или укажите -task/-part/-run")
	}
	if len(matches) > 1 && strings.TrimSpace(cwd) != "" {
		if narrowed := filterDiscoverSourcesByDir(matches, cwd); len(narrowed) > 0 {
			matches = narrowed
		}
	}
	if len(matches) > 1 {
		return discoverSource{}, errors.New("найдено несколько активных запусков; уточните исходный запуск через -run или -task/-part")
	}
	return matches[0], nil
}

func filterDiscoverSourcesByDir(items []discoverSource, cwd string) []discoverSource {
	norm := func(d string) string {
		if d = strings.TrimSpace(d); d == "" {
			return ""
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		if eval, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Clean(eval)
		}
		return filepath.Clean(d)
	}
	normCwd := norm(cwd)
	var out []discoverSource
	for _, item := range items {
		if normRoot := norm(item.Root); normRoot != "" && (normCwd == normRoot || strings.HasPrefix(normCwd, normRoot+string(filepath.Separator))) {
			out = append(out, item)
		}
	}
	return out
}

func formatDiscoverBody(body string, src discoverSource, paths []string, hints []openspec.PathHint) string {
	meta := fmt.Sprintf("%s:%s (run %d, plan %d", src.Task, src.Part, src.Run, src.Plan)
	if src.Branch != "" {
		meta += ", branch " + src.Branch
	}
	if src.Holder != "" {
		meta += ", holder " + src.Holder
	}
	var b strings.Builder
	b.WriteString(body + "\n\n---\ndiscovered-from: " + meta + ")")
	if len(paths) > 0 {
		b.WriteString("\ndiscovered-paths: " + strings.Join(paths, ", "))
	}
	if summary := openspec.FormatPathHintsSummary(hints); summary != "" {
		b.WriteString("\n" + summary)
	}
	return b.String()
}
