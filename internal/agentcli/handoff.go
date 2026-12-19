package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var taskKeyPattern = regexp.MustCompile(`^VRN-[1-9][0-9]*$`)

func readBodyInput(body string, in io.Reader) (string, error) {
	if body != "-" {
		return strings.TrimSpace(body), nil
	}
	data, err := io.ReadAll(io.LimitReader(in, 128<<10))
	if err != nil || len(data) >= 128<<10 {
		return "", errors.New("проверьте размер и формат ввода")
	}
	return strings.TrimSpace(string(data)), nil
}

// consultCmd opens the public task discussion for a colleague without granting write rights
// or altering the active work_run owner.
func (c client) consultCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	if len(args) == 0 || !taskKeyPattern.MatchString(args[0]) {
		return nil, errors.New(usage)
	}
	key, rest := args[0], args[1:]
	f := flags("consult")
	partFilter := f.String("part", "", "")
	recipient := f.String("to", "", "")
	rev := f.Int64("rev", 0, "")
	bodyFlag := f.String("body", "", "")
	reply := f.Int64("reply", 0, "")
	holder := f.String("holder", "", "")
	if f.Parse(rest) != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	if *partFilter != "" && !partKey.MatchString(*partFilter) {
		return nil, errors.New("укажите часть в виде R1")
	}
	body, err := readBodyInput(*bodyFlag, in)
	if err != nil {
		return nil, err
	}
	to := strings.TrimSpace(*recipient)
	actor := strings.TrimSpace(*holder)

	s, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.lookup(key)
	if err != nil {
		return nil, err
	}
	if *partFilter != "" && !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == *partFilter }) {
		return nil, fmt.Errorf("часть %s не найдена в действующем плане задачи %s", *partFilter, t.key())
	}

	if body == "" {
		if *rev != 0 || *reply != 0 {
			return nil, errors.New(usage)
		}
		return c.buildConsultPacket(s, t, *partFilter, to), nil
	}

	if *rev <= 0 {
		return nil, errors.New(usage)
	}
	if err := checkTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	if *reply != 0 {
		i := slices.IndexFunc(s.Data.Letters, func(l letter) bool {
			return l.ID == *reply && l.Task == t.ID && l.Private != nil && !*l.Private
		})
		if i < 0 {
			return nil, errors.New("для консультации выберите публичное письмо этой задачи")
		}
	}
	msg := object{"action": "consult", "rev": *rev, "task": t.ID, "body": body}
	if *partFilter != "" {
		msg["part"] = *partFilter
	}
	if to != "" {
		msg["recipient"] = to
	}
	if actor != "" {
		msg["holder"] = actor
	}
	if *reply != 0 {
		msg["id"] = *reply
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Letter int64 }
	if err := c.requestForPart(ctx, "POST", "/api/action", raw, &res, "consult"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Letter < 1 {
		return nil, errors.New("нет номера письма, проверьте почту до повтора")
	}
	outRev := committedRev(res.Rev, effectiveWriteRev(s, *rev))
	if fresh, err := c.read(ctx); err == nil {
		if ft, err := fresh.lookup(key); err == nil {
			s, t = fresh, ft
		}
	}
	out := c.buildConsultPacket(s, t, *partFilter, to)
	out["action"], out["letter"], out["url"], out["rev"] = "consult", res.Letter, c.link("msg", res.Letter), outRev
	return out, nil
}

func (c client) buildConsultPacket(s state, t task, partFilter, recipient string) object {
	levels := participation{}
	out := c.describe(t, levels, s.Project)
	out["mode"] = "consult"
	out["write_access"] = false
	out["rev"] = s.Data.Rev
	out["project"] = s.Project
	out["participation"] = levels
	if recipient != "" {
		out["recipient"] = recipient
	}
	parts := make([]object, 0, len(t.Parts))
	for _, p := range t.Parts {
		item := object{"key": p.Key, "state": p.State, "version": p.Version, "criterion": p.Text, "paths": p.Paths}
		if p.Critical != nil {
			item["critical"] = p.Critical
		}
		parts = append(parts, item)
		if partFilter != "" && p.Key == partFilter {
			out["part"] = item
		}
	}
	out["parts"] = parts
	if pins, _, _ := c.projectSources(s, t); len(pins) > 0 {
		out["sources"] = pins
	}
	// Strictly include only public task messages and exclude hidden parent references.
	visible := s.visibleLetters()
	discussion := []object{}
	for _, l := range s.Data.Letters {
		if !visible[l.ID] || l.Task != t.ID {
			continue
		}
		row := object{
			"id": l.ID, "thread": l.Thread, "status": letterStatus(l),
			"title": l.Title, "body": l.Body, "sender": l.Sender, "url": c.link("msg", l.ID),
		}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if l.Critical != nil {
			row["critical"], row["obsolete"] = l.Critical, l.Obsolete
		}
		if len(l.Options) > 0 {
			row["options"], row["answer"], row["obsolete"] = l.Options, l.Answer, l.Obsolete
		}
		discussion = append(discussion, row)
	}
	sort.Slice(discussion, func(i, j int) bool { return discussion[i]["id"].(int64) < discussion[j]["id"].(int64) })
	out["discussion"] = discussion
	return out
}

func (c client) handoffCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	if len(args) < 2 || !taskKeyPattern.MatchString(args[1]) {
		return nil, errors.New(usage)
	}
	sub, key, rest := args[0], args[1], args[2:]
	switch sub {
	case "watch":
		return c.watchHandoff(ctx, key, rest)
	case "show", "offer":
		return c.handoffPrepare(ctx, sub, key, rest, in)
	case "accept":
		return c.handoffAcceptCmd(ctx, key, rest, in, nil)
	case "decline", "cancel":
		return c.handoffResolveCmd(ctx, sub, key, rest, in)
	default:
		return nil, errors.New(usage)
	}
}

func (c client) handoffPrepare(ctx context.Context, sub, key string, args []string, in io.Reader) (object, error) {
	f := flags("handoff " + sub)
	runID := f.Int64("run", 0, "")
	partFlag := f.String("part", "", "")
	toFlag := f.String("to", "", "")
	holderFlag := f.String("holder", "", "")
	var rev int64
	var bodyFlag string
	if sub == "offer" {
		f.Int64Var(&rev, "rev", 0, "")
		f.StringVar(&bodyFlag, "body", "", "")
	}
	if f.Parse(args) != nil || f.NArg() != 0 || *runID < 1 || !partKey.MatchString(*partFlag) {
		return nil, errors.New(usage)
	}
	to := strings.TrimSpace(*toFlag)
	if to == "" {
		return nil, errors.New("укажите получателя передачи через -to")
	}
	holder := strings.TrimSpace(*holderFlag)
	body, err := readBodyInput(bodyFlag, in)
	if err != nil {
		return nil, err
	}
	if sub == "offer" && rev <= 0 {
		return nil, errors.New(usage)
	}

	s, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.lookup(key)
	if err != nil {
		return nil, err
	}
	if sub == "offer" && checkTaskRev(s, t, rev) != nil {
		return nil, stale
	}
	uIdx := slices.IndexFunc(t.Runs, func(u binding) bool {
		return u.ID == *runID && u.Part == *partFlag && u.Plan == t.Plan
	})
	if uIdx < 0 {
		return nil, fmt.Errorf("активный запуск %d для части %s не найден в %s, проверьте next", *runID, *partFlag, t.key())
	}
	u := t.Runs[uIdx]
	pIdx := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == *partFlag })
	if pIdx < 0 || t.Verdict != "approve" {
		return nil, fmt.Errorf("проверьте утверждённый план и часть %s через next", *partFlag)
	}
	p := t.Parts[pIdx]
	if holder == "" {
		holder = u.Holder
	}
	if holder != "" && u.Holder != "" && holder != u.Holder {
		return nil, fmt.Errorf("передать запуск %d может только его текущий владелец %s", u.ID, u.Holder)
	}
	if holder != "" && holder == to {
		return nil, errors.New("получатель передачи должен отличаться от текущего владельца запуска")
	}

	work, changedPaths, err := workingCopyChanges(ctx, s, t)
	if err != nil {
		return nil, err
	}
	brief := c.buildHandoffBrief(s, t, u, p, to, work, changedPaths, body)
	if sub == "show" {
		return brief, nil
	}

	if p.criticalStep() != "" {
		return nil, fmt.Errorf("для %s требуется решение A3, проверьте next", p.Key)
	}
	if work["branch"] == "" || work["branch"] == t.Branch || work["head"] == "" || work["root"] != u.Root || work["branch"] != u.Branch {
		return nil, errors.New("проверьте номер запуска, часть, каталог и ветку через next")
	}
	msg := object{
		"action": "handoff_offer", "rev": rev, "task": t.ID,
		"run": u.ID, "part": p.Key, "recipient": to,
		"root": work["root"], "branch": work["branch"], "sha": work["head"],
		"handoff_summary": object{
			"dirty":  work["dirty"],
			"staged": work["staged"],
			"paths":  changedPaths,
		},
	}
	if holder != "" {
		msg["holder"] = holder
	}
	if body != "" {
		msg["body"] = body
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Run, Handoff int64 }
	if err := c.requestForPart(ctx, "POST", "/api/action", raw, &res, p.Key); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Handoff < 1 {
		return nil, errors.New("не получен номер предложения передачи, проверьте next")
	}
	return object{
		"action":  "handoff_offer",
		"rev":     committedRev(res.Rev, effectiveWriteRev(s, rev)),
		"task":    t.key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"status":  "pending",
		"summary": brief,
	}, nil
}

func (c client) buildHandoffBrief(s state, t task, u binding, p part, recipient string, work object, changedPaths []string, note string) object {
	levels := participation{}
	c.describe(t, levels, s.Project)
	activeRuns := make([]object, 0, len(t.Runs))
	for _, r := range t.Runs {
		activeRuns = append(activeRuns, object{
			"id": r.ID, "part": r.Part, "holder": r.Holder,
			"root": r.Root, "branch": r.Branch, "current": r.ID == u.ID,
		})
	}
	critical := c.criticalBlocks(t)
	if critical == nil {
		critical = []object{}
	}
	// Strictly include only public unanswered questions (never private mail or hidden parents).
	questions := []object{}
	for _, l := range s.Data.Letters {
		if l.Task == t.ID && l.Private != nil && !*l.Private && len(l.Options) > 0 && l.Answer == "" && !l.Obsolete {
			questions = append(questions, object{"letter": l.ID, "title": l.Title, "url": c.link("msg", l.ID)})
		}
	}
	if len(questions) > 0 {
		levels["clarify"] = "A1"
	}
	if changedPaths == nil {
		changedPaths = []string{}
	}
	worktree := object{"root": u.Root, "branch": u.Branch, "base": u.Base}
	uncommitted := object{"dirty": false, "staged": false, "paths": []string{}}
	if work != nil {
		worktree["head"] = work["head"]
		if work["root"] == u.Root && work["branch"] == u.Branch {
			uncommitted["dirty"] = work["dirty"]
			uncommitted["staged"] = work["staged"]
			uncommitted["paths"] = changedPaths
		} else {
			worktree["checkout_mismatch"] = true
		}
	}
	paths := p.Paths
	if paths == nil {
		paths = []string{}
	}
	out := object{
		"mode":          "handoff",
		"rev":           s.Data.Rev,
		"project":       s.Project,
		"task":          t.key(),
		"title":         t.Title,
		"state":         t.State,
		"run":           u.ID,
		"from":          u.Holder,
		"recipient":     recipient,
		"part":          p.Key,
		"plan":          t.Plan,
		"verdict":       t.Verdict,
		"criterion":     p.Text,
		"paths":         paths,
		"worktree":      worktree,
		"uncommitted":   uncommitted,
		"blockers":      object{"active_runs": activeRuns, "critical": critical, "questions": questions},
		"participation": levels,
	}
	if note != "" {
		out["note"] = note
	}
	return out
}

func (c client) handoffAcceptCmd(ctx context.Context, key string, args []string, in io.Reader, watch *handoffWatch) (object, error) {
	f := flags("handoff accept")
	rev := f.Int64("rev", 0, "")
	handoffID := f.Int64("handoff", 0, "")
	holderFlag := f.String("holder", "", "")
	accept := f.Bool("accept", false, "")
	bodyFlag := f.String("body", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || *rev <= 0 || *handoffID <= 0 {
		return nil, errors.New(usage)
	}
	holder := strings.TrimSpace(*holderFlag)
	if holder == "" {
		return nil, errors.New("укажите получателя через -holder")
	}
	if !*accept {
		return nil, errors.New("для принятия передачи укажите явное подтверждение -accept")
	}
	body, err := readBodyInput(*bodyFlag, in)
	if err != nil {
		return nil, err
	}

	s, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.lookup(key)
	if err != nil {
		return nil, err
	}
	if err := checkTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	hIdx := slices.IndexFunc(t.Handoffs, func(h handoff) bool { return h.ID == *handoffID && h.Status == "pending" })
	if hIdx < 0 {
		return nil, fmt.Errorf("открытое предложение передачи %d не найдено в %s, проверьте next", *handoffID, t.key())
	}
	h := t.Handoffs[hIdx]
	if h.To != holder {
		return nil, fmt.Errorf("принять передачу %d может только указанный получатель %s", h.ID, h.To)
	}
	for _, p := range t.Parts {
		if p.Key == h.Part && p.criticalStep() != "" {
			return nil, fmt.Errorf("для %s требуется решение A3, проверьте next", h.Part)
		}
	}
	work, err := workingBranch(ctx, s, t)
	if err != nil {
		return nil, err
	}
	if watch != nil {
		digest, current, err := watch.activity(ctx, s, t)
		if err != nil {
			return nil, err
		}
		if digest != watch.digest || current["head"] != work["head"] || h.ID != watch.pending || h.Run != watch.run {
			return nil, stale
		}
	}
	msg := object{
		"action": "handoff_accept", "rev": *rev, "task": t.ID,
		"handoff": h.ID, "run": h.Run, "part": h.Part, "plan": h.Plan,
		"holder": holder, "accept": true,
		"root": work["root"], "branch": work["branch"], "sha": work["head"],
	}
	if body != "" {
		msg["body"] = body
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Run, Handoff int64 }
	if err := c.requestForPart(ctx, "POST", "/api/action", raw, &res, h.Part); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Run < 1 {
		return nil, errors.New("не получен номер нового запуска, проверьте next")
	}
	return object{
		"action":  "handoff_accept",
		"rev":     committedRev(res.Rev, effectiveWriteRev(s, *rev)),
		"task":    t.key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"holder":  holder,
		"part":    h.Part,
		"plan":    h.Plan,
		"root":    work["root"],
		"branch":  work["branch"],
		"head":    work["head"],
		"status":  "accepted",
	}, nil
}

func (c client) handoffResolveCmd(ctx context.Context, sub, key string, args []string, in io.Reader) (object, error) {
	f := flags("handoff " + sub)
	rev := f.Int64("rev", 0, "")
	handoffID := f.Int64("handoff", 0, "")
	holderFlag := f.String("holder", "", "")
	bodyFlag := f.String("body", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || *rev <= 0 || *handoffID <= 0 {
		return nil, errors.New(usage)
	}
	holder := strings.TrimSpace(*holderFlag)
	if holder == "" {
		return nil, errors.New("укажите исполнителя через -holder")
	}
	body, err := readBodyInput(*bodyFlag, in)
	if err != nil {
		return nil, err
	}

	s, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.lookup(key)
	if err != nil {
		return nil, err
	}
	if err := checkTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	action := "handoff_" + sub
	msg := object{"action": action, "rev": *rev, "task": t.ID, "handoff": *handoffID, "holder": holder}
	if body != "" {
		msg["body"] = body
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Run, Handoff int64 }
	if err := c.requestForPart(ctx, "POST", "/api/action", raw, &res, "handoff"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	status := "declined"
	if sub == "cancel" {
		status = "cancelled"
	}
	return object{
		"action":  action,
		"rev":     committedRev(res.Rev, effectiveWriteRev(s, *rev)),
		"task":    t.key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"status":  status,
	}, nil
}
