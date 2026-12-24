package deskcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/hooks"
)

func writeJSONOut(out io.Writer, res object, err error) error {
	if res != nil {
		_ = json.NewEncoder(out).Encode(res)
	}
	return err
}

// RunOperatorSetup executes operator-only `vrn setup`.
func RunOperatorSetup(args []string, out io.Writer) error {
	res, err := SetupCmd(args)
	return writeJSONOut(out, res, err)
}

// RunOperatorInit executes operator-only `vrn init`.
func RunOperatorInit(ctx context.Context, args []string, out io.Writer) error {
	res, err := InitCmd(ctx, args)
	return writeJSONOut(out, res, err)
}

// RunOperatorDoctor executes operator `vrn doctor`.
func RunOperatorDoctor(ctx context.Context, port int, args []string, out io.Writer) error {
	c := deskclient.LocalWithActor(port, "operator")
	defer c.HTTP.CloseIdleConnections()
	res, err := DoctorCmd(ctx, c, args)
	return writeJSONOut(out, res, err)
}

func resolveOperatorDefaultPort() int {
	raw := strings.TrimSpace(os.Getenv("VRN_PORT"))
	if raw == "" {
		return deskclient.DefaultPort
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 {
		return deskclient.DefaultPort
	}
	return p
}

// RunOperatorWorktree executes operator `vrn worktree audit|prune`.
func RunOperatorWorktree(ctx context.Context, args []string, out io.Writer, ports ...int) error {
	port := resolveOperatorDefaultPort()
	if len(ports) > 0 && ports[0] > 0 {
		port = ports[0]
	}
	// Audit only needs the same project run data available to agents.
	c := deskclient.Local(port)
	defer c.HTTP.CloseIdleConnections()
	res, err := WorktreeCommand(c, ctx, args, true)
	return writeJSONOut(out, res, err)
}

// RunOperatorHook executes hidden system `vrn hook`.
func RunOperatorHook(ctx context.Context, port int, args []string, in io.Reader, out io.Writer) error {
	c := deskclient.LocalWithActor(port, "agent")
	defer c.HTTP.CloseIdleConnections()
	return hooks.Cmd(ctx, c, args, in, out)
}

// RunOperatorStatus prints a concise human-readable (or JSON) operator overview of Mail/tasks.
func RunOperatorStatus(ctx context.Context, port int, asJSON bool, out io.Writer) error {
	c := deskclient.LocalWithActor(port, "operator")
	defer c.HTTP.CloseIdleConnections()
	if !asJSON {
		if actionability, ok := readStatusActionability(ctx, &c); ok {
			s, err := c.FetchStateSummary(ctx, len(actionability.groups["past"]), false)
			if err != nil {
				return err
			}
			writeStatusHeader(out, c.EffectiveBaseURL(), s.Project, actionability.rev)
			writeStatusActionability(out, c, s.Data.Tasks, actionability)
			return nil
		}
	}
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return err
	}
	res := Brief(c, s)
	if asJSON {
		return json.NewEncoder(out).Encode(res)
	}
	baseURL := c.EffectiveBaseURL()
	writeStatusHeader(out, baseURL, s.Project, s.Data.Rev)
	writeStatusTasks(out, baseURL, res)
	writeStatusSchedule(out, res)
	writeStatusDecisions(out, res)
	writeStatusMerges(out, res)
	return nil
}

func writeStatusHeader(out io.Writer, baseURL, project string, rev int64) {
	fmt.Fprintf(out, "Vernier  %s/#inbox  (rev %d)\n", baseURL, rev)
	if project != "" {
		fmt.Fprintf(out, "Проект:      %s\n", project)
	}
}

type statusActionabilityItem struct {
	TaskID      string `json:"task_id"`
	Group       string `json:"group"`
	Phase       string `json:"phase"`
	PrimaryPart string `json:"primary_part"`
}

type statusActionability struct {
	rev       int64
	pastCount int
	groups    map[string][]statusActionabilityItem
}

type statusActionabilityPage struct {
	Items  []statusActionabilityItem       `json:"items"`
	Counts struct{ Mine, Other, Past int } `json:"counts"`
	Rev    int64                           `json:"rev"`
}

func readStatusActionabilityPage(ctx context.Context, c *deskclient.Client, path string, rev int64) (statusActionabilityPage, bool) {
	var page statusActionabilityPage
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &page); err != nil {
		return page, false
	}
	// Avoid combining pages from different Desk snapshots.
	return page, page.Items != nil && page.Rev > 0 && (rev == 0 || page.Rev == rev)
}

func readStatusActionability(ctx context.Context, c *deskclient.Client) (statusActionability, bool) {
	const pageSize = 100
	const historyLimit = 5
	status := statusActionability{groups: make(map[string][]statusActionabilityItem)}
	for offset := 0; ; {
		path := fmt.Sprintf("/api/actionability?include_closed=false&limit=%d&offset=%d", pageSize, offset)
		page, ok := readStatusActionabilityPage(ctx, c, path, status.rev)
		if !ok {
			return statusActionability{}, false
		}
		status.rev = page.Rev
		status.pastCount = page.Counts.Past
		for _, item := range page.Items {
			switch item.Group {
			case "mine", "other":
				status.groups[item.Group] = append(status.groups[item.Group], item)
			default:
				return statusActionability{}, false
			}
		}
		offset += len(page.Items)
		if offset >= page.Counts.Mine+page.Counts.Other {
			break
		}
		if len(page.Items) == 0 {
			return statusActionability{}, false
		}
	}
	if limit := min(historyLimit, status.pastCount); limit > 0 {
		// Desk returns each group in descending update order.
		path := fmt.Sprintf("/api/actionability?group=past&limit=%d", limit)
		page, ok := readStatusActionabilityPage(ctx, c, path, status.rev)
		if !ok || len(page.Items) != limit {
			return statusActionability{}, false
		}
		for _, item := range page.Items {
			if item.Group != "past" {
				return statusActionability{}, false
			}
		}
		status.groups["past"] = page.Items
	}
	return status, true
}

func writeStatusActionability(out io.Writer, c deskclient.Client, tasks []task, status statusActionability) {
	byID := make(map[string]task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	for _, group := range []struct{ key, title string }{
		{"mine", "Ваше решение"},
		{"other", "Без вашего участия"},
		{"past", "История"},
	} {
		items := status.groups[group.key]
		count := len(items)
		if group.key == "past" {
			count = status.pastCount
		}
		fmt.Fprintf(out, "%s: %d\n", group.title, count)
		for _, item := range items {
			t := byID[item.TaskID]
			ref := item.TaskID
			if t.Number > 0 {
				ref = t.Key()
			}
			if item.PrimaryPart != "" {
				ref += " " + item.PrimaryPart
			}
			line := fmt.Sprintf("  - %s [%s]", ref, item.Phase)
			if t.Title != "" {
				line += " " + t.Title
			}
			if t.Number > 0 {
				line += "  " + c.Link("task", t.Number)
			}
			fmt.Fprintln(out, line)
		}
	}
}

func writeStatusTasks(out io.Writer, baseURL string, res object) {
	tasks, ok := res["tasks"].([]object)
	if !ok {
		return
	}
	fmt.Fprintf(out, "Задачи:      %d\n", len(tasks))
	for _, t := range tasks {
		key, _ := t["task"].(string)
		state, _ := t["state"].(string)
		title, _ := t["title"].(string)
		link := ""
		if num := strings.TrimPrefix(key, "VRN-"); num != key && num != "" {
			link = fmt.Sprintf("  %s/#task-%s", baseURL, num)
		}
		if title != "" {
			fmt.Fprintf(out, "  - %s [%s] %s%s\n", key, state, title, link)
		} else {
			fmt.Fprintf(out, "  - %s [%s]%s\n", key, state, link)
		}
	}
}

func writeStatusSchedule(out io.Writer, res object) {
	sched, ok := res["schedule"].(scheduleReport)
	if !ok {
		return
	}
	if len(sched.Active) > 0 {
		fmt.Fprintf(out, "В работе:    %d\n", len(sched.Active))
		for _, a := range sched.Active {
			fmt.Fprintf(out, "  - %s %s  holder=%s  branch=%s  run=%d\n", a.Task, a.Part, a.Holder, a.Branch, a.Run)
		}
	}
	if len(sched.Compatible) > 0 {
		fmt.Fprintf(out, "Готово к старту: %d\n", len(sched.Compatible))
		for _, p := range sched.Compatible {
			fmt.Fprintf(out, "  - %s %s  (%s)\n", p.Task, p.Part, p.State)
		}
	}
	if len(sched.Waiting) > 0 {
		fmt.Fprintf(out, "Ожидают:     %d\n", len(sched.Waiting))
		for _, w := range sched.Waiting {
			if w.Reason != "" {
				fmt.Fprintf(out, "  - %s %s  %s\n", w.Task, w.Part, w.Reason)
			} else {
				fmt.Fprintf(out, "  - %s %s  (%s)\n", w.Task, w.Part, w.State)
			}
		}
	}
}

func writeStatusDecisions(out io.Writer, res object) {
	decisions, ok := res["decisions"].([]object)
	if !ok {
		return
	}
	fmt.Fprintf(out, "Решения:     %d\n", len(decisions))
	for _, d := range decisions {
		ref, _ := d["task"].(string)
		if ref == "" {
			ref, _ = d["key"].(string)
		}
		kind, _ := d["kind"].(string)
		title, _ := d["title"].(string)
		urlStr, _ := d["url"].(string)
		if title != "" {
			fmt.Fprintf(out, "  - %s  [%s] %s  %s\n", ref, kind, title, urlStr)
		} else {
			fmt.Fprintf(out, "  - %s  [%s]  %s\n", ref, kind, urlStr)
		}
	}
}

func writeStatusMerges(out io.Writer, res object) {
	merges := statusMergeRows(res["merges"])
	if len(merges) == 0 {
		return
	}
	fmt.Fprintf(out, "К слиянию:   %d\n", len(merges))
	for _, m := range merges {
		source := stringField(m, "source")
		target := stringField(m, "target")
		branchLabel := target
		if source != "" && target != "" {
			branchLabel = source + " → " + target
		} else if source != "" {
			branchLabel = source
		}
		if branchLabel == "" {
			branchLabel = stringField(m, "sha")
		}
		mode := stringField(m, "mergeMode")
		if mode == "" {
			mode = stringField(m, "merge_mode")
		}
		modeSuffix := ""
		if mode != "" {
			modeSuffix = " [" + mode + "]"
		}
		fmt.Fprintf(out, "  - %s%s  %v  %s\n", branchLabel, modeSuffix, m["tasks"], stringField(m, "url"))
	}
}

func statusMergeRows(raw any) []object {
	if raw == nil {
		return nil
	}
	if rows, ok := raw.([]object); ok {
		return rows
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var rows []object
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil
	}
	return rows
}

func stringField(m object, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// RunOperatorClose executes operator-only `vrn close [-status cancelled|superseded] [-by VRN-N] [-reason TEXT] VRN-162 [VRN-163 ...]`.
func RunOperatorClose(ctx context.Context, port int, args []string, out io.Writer) error {
	c := deskclient.LocalWithActor(port, "operator")
	defer c.HTTP.CloseIdleConnections()
	res, err := closeCmd(c, ctx, args)
	return writeJSONOut(out, res, err)
}

func parseCloseArgs(args []string) (status, by, reason string, tasks []string, err error) {
	seen := map[string]bool{}
	stopFlags := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !stopFlags {
			if arg == "--" {
				stopFlags = true
				continue
			}
			if strings.HasPrefix(arg, "-") && arg != "-" {
				name := strings.TrimLeft(arg, "-")
				val := ""
				hasVal := false
				if k, v, ok := strings.Cut(name, "="); ok {
					name = k
					val = v
					hasVal = true
				}
				switch name {
				case "status", "by", "reason":
					if !hasVal {
						if i+1 >= len(args) {
							return "", "", "", nil, fmt.Errorf("флаг -%s требует значение", name)
						}
						i++
						val = args[i]
					}
					switch name {
					case "status":
						status = strings.ToLower(strings.TrimSpace(val))
					case "by":
						by = strings.ToUpper(strings.TrimSpace(val))
					case "reason":
						reason = strings.TrimSpace(val)
					}
					continue
				default:
					return "", "", "", nil, fmt.Errorf("неизвестный флаг %q; используйте: vrn close [-status cancelled|superseded] [-by VRN-N] [-reason TEXT] VRN-162 ...", arg)
				}
			}
		}
		key := strings.ToUpper(strings.TrimSpace(arg))
		if !deskclient.TaskKey.MatchString(key) {
			return "", "", "", nil, fmt.Errorf("укажите задачу в формате VRN-N, получено %q", arg)
		}
		if !seen[key] {
			seen[key] = true
			tasks = append(tasks, key)
		}
	}
	if len(tasks) == 0 {
		return "", "", "", nil, errors.New("укажите хотя бы одну задачу в формате VRN-N")
	}
	if status == "" {
		if by != "" {
			status = "superseded"
		} else {
			status = "cancelled"
		}
	}
	if status != "cancelled" && status != "superseded" {
		return "", "", "", nil, errors.New("укажите статус закрытия: cancelled или superseded")
	}
	if by != "" {
		if !deskclient.TaskKey.MatchString(by) {
			return "", "", "", nil, fmt.Errorf("укажите основную задачу в формате VRN-N в -by, получено %q", by)
		}
		if slices.Contains(tasks, by) {
			return "", "", "", nil, fmt.Errorf("задача %s не может быть дубликатом самой себя", by)
		}
	}
	return status, by, reason, tasks, nil
}

func postOperatorAction(c deskclient.Client, ctx context.Context, payload object) error {
	if c.ConfigErr != nil {
		return c.ConfigErr
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.EffectiveBaseURL()+"/api/action", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	c.ApplyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w: POST /api/action: HTTP %d", deskclient.ErrUnauthorized, res.StatusCode)
	}
	if res.StatusCode == http.StatusConflict {
		return deskclient.ErrStale
	}
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnprocessableEntity {
		if detail := deskclient.RefusalReason(res); detail != "" {
			return errors.New(detail)
		}
		return fmt.Errorf("POST /api/action: HTTP %d", res.StatusCode)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", deskclient.ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("POST /api/action: HTTP %d", res.StatusCode)
	}
	var ack object
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&ack); err != nil {
		return errors.New("не удалось прочитать ответ Vernier")
	}
	return nil
}

func closeCmd(c deskclient.Client, ctx context.Context, args []string) (object, error) {
	status, by, reason, tasks, err := parseCloseArgs(args)
	if err != nil {
		return nil, err
	}
	closed := make([]string, 0, len(tasks))
	for _, key := range tasks {
		s, target, err := c.ReadTaskSummary(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if by != "" {
			if _, err := s.Lookup(by); err != nil {
				if _, _, herr := c.HydrateTaskFromSummary(ctx, s, by, false); herr != nil {
					return nil, fmt.Errorf("основная задача %s не найдена", by)
				}
			}
		}
		payload := object{
			"action": "close_task",
			"rev":    s.Data.Rev,
			"task":   target.ID,
			"status": status,
		}
		if by != "" {
			payload["superseded_by"] = by
		}
		if reason != "" {
			payload["reason"] = reason
		}
		if err := postOperatorAction(c, ctx, payload); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		closed = append(closed, key)
	}
	return object{
		"ok":            true,
		"closed":        closed,
		"status":        status,
		"superseded_by": by,
		"reason":        reason,
	}, nil
}
