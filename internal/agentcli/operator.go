package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

func writeJSONOut(out io.Writer, res object, err error) error {
	if res != nil {
		_ = json.NewEncoder(out).Encode(res)
	}
	return err
}

// NormalizeLegacyFlags converts single-dash long flags (-port, -rev, -dry-run) to double-dash flags.
func NormalizeLegacyFlags(args []string) []string {
	return normalizeLegacyFlags(args)
}

// RunOperatorSetup executes operator-only `vrn setup`.
func RunOperatorSetup(args []string, out io.Writer) error {
	res, err := setupCmd(args)
	return writeJSONOut(out, res, err)
}

// RunOperatorInit executes operator-only `vrn init`.
func RunOperatorInit(ctx context.Context, args []string, out io.Writer) error {
	res, err := initCmd(ctx, args)
	return writeJSONOut(out, res, err)
}

// RunOperatorDoctor executes operator `vrn doctor`.
func RunOperatorDoctor(ctx context.Context, port int, args []string, out io.Writer) error {
	c := localWithActor(port, "operator")
	defer c.http.CloseIdleConnections()
	res, err := c.doctorCmd(ctx, args)
	return writeJSONOut(out, res, err)
}

// RunOperatorWorktree executes operator `vrn worktree audit|prune`.
func RunOperatorWorktree(ctx context.Context, args []string, out io.Writer, ports ...int) error {
	port := 8791
	if len(ports) > 0 {
		port = ports[0]
	}
	// Audit only needs the same project run data available to agents.
	c := local(port)
	defer c.http.CloseIdleConnections()
	res, err := c.worktreeCommand(ctx, args, true)
	return writeJSONOut(out, res, err)
}

// RunOperatorHook executes hidden system `vrn hook`.
func RunOperatorHook(ctx context.Context, port int, args []string, in io.Reader, out io.Writer) error {
	c := localWithActor(port, "agent")
	defer c.http.CloseIdleConnections()
	return c.hookCmd(ctx, args, in, out)
}

// RunOperatorStatus prints a concise human-readable (or JSON) operator overview of Mail/tasks.
func RunOperatorStatus(ctx context.Context, port int, asJSON bool, out io.Writer) error {
	c := localWithActor(port, "operator")
	defer c.http.CloseIdleConnections()
	s, err := c.read(ctx)
	if err != nil {
		return err
	}
	res := c.brief(s)
	if asJSON {
		return json.NewEncoder(out).Encode(res)
	}
	fmt.Fprintf(out, "Vernier  http://127.0.0.1:%d/#inbox  (rev %v)\n", port, res["rev"])
	if proj, _ := res["project"].(string); proj != "" {
		fmt.Fprintf(out, "Проект:      %s\n", proj)
	}
	writeStatusTasks(out, port, res)
	writeStatusSchedule(out, res)
	writeStatusDecisions(out, res)
	writeStatusMerges(out, res)
	return nil
}

func writeStatusTasks(out io.Writer, port int, res object) {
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
			link = fmt.Sprintf("  http://127.0.0.1:%d/#task-%s", port, num)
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
	c := localWithActor(port, "operator")
	defer c.http.CloseIdleConnections()
	res, err := c.closeCmd(ctx, args)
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
		if !taskKey.MatchString(key) {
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
		if !taskKey.MatchString(by) {
			return "", "", "", nil, fmt.Errorf("укажите основную задачу в формате VRN-N в -by, получено %q", by)
		}
		if slices.Contains(tasks, by) {
			return "", "", "", nil, fmt.Errorf("задача %s не может быть дубликатом самой себя", by)
		}
	}
	return status, by, reason, tasks, nil
}

func (c client) postOperatorAction(ctx context.Context, payload object) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/api/action", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return stale
	}
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnprocessableEntity {
		if detail := refusalReason(res); detail != "" {
			return errors.New(detail)
		}
		return fmt.Errorf("POST /api/action: HTTP %d", res.StatusCode)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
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

func (c client) closeCmd(ctx context.Context, args []string) (object, error) {
	status, by, reason, tasks, err := parseCloseArgs(args)
	if err != nil {
		return nil, err
	}
	closed := make([]string, 0, len(tasks))
	for _, key := range tasks {
		s, err := c.read(ctx)
		if err != nil {
			return nil, err
		}
		target, err := s.lookup(key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if by != "" {
			if _, err := s.lookup(by); err != nil {
				return nil, fmt.Errorf("основная задача %s не найдена", by)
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
		if err := c.postOperatorAction(ctx, payload); err != nil {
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
