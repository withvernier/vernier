package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

func HandoffCmd(c deskclient.Client, ctx context.Context, args []string, in io.Reader) (object, error) {
	if len(args) < 2 || !taskKeyPattern.MatchString(args[1]) {
		return nil, errors.New(deskclient.UsageText)
	}
	sub, key, rest := args[0], args[1], args[2:]
	switch sub {
	case "watch":
		return watchHandoff(c, ctx, key, rest)
	case "show", "offer":
		return handoffPrepare(c, ctx, sub, key, rest, in)
	case "accept":
		return handoffAcceptCmd(c, ctx, key, rest, in, nil)
	case "decline", "cancel":
		return handoffResolveCmd(c, ctx, sub, key, rest, in)
	default:
		return nil, errors.New(deskclient.UsageText)
	}
}

func handoffPrepare(c deskclient.Client, ctx context.Context, sub, key string, args []string, in io.Reader) (object, error) {
	f := deskclient.Flags("handoff " + sub)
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
	if f.Parse(args) != nil || f.NArg() != 0 || *runID < 1 || !deskclient.PartKey.MatchString(*partFlag) {
		return nil, errors.New(deskclient.UsageText)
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
		return nil, errors.New(deskclient.UsageText)
	}

	s, err := c.Read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(key)
	if err != nil {
		return nil, err
	}
	if sub == "offer" && deskclient.CheckTaskRev(s, t, rev) != nil {
		return nil, deskclient.ErrStale
	}
	uIdx := slices.IndexFunc(t.Runs, func(u binding) bool {
		return u.ID == *runID && u.Part == *partFlag && u.Plan == t.Plan
	})
	if uIdx < 0 {
		return nil, fmt.Errorf("активный запуск %d для части %s не найден в %s, проверьте next", *runID, *partFlag, t.Key())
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

	work, changedPaths, err := workflow.WorkingCopyChanges(ctx, s, t)
	if err != nil {
		return nil, err
	}
	brief := BuildHandoffBrief(c, s, t, u, p, to, work, changedPaths, body)
	if sub == "show" {
		return brief, nil
	}

	if p.CriticalStep() != "" {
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
	if err := c.RequestForPart(ctx, "POST", "/api/action", raw, &res, p.Key); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Handoff < 1 {
		return nil, errors.New("не получен номер предложения передачи, проверьте next")
	}
	return object{
		"action":  "handoff_offer",
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, rev)),
		"task":    t.Key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"status":  "pending",
		"summary": brief,
	}, nil
}

func BuildHandoffBrief(c deskclient.Client, s state, t task, u binding, p part, recipient string, work object, changedPaths []string, note string) object {
	levels := participation{}
	Describe(c, t, levels, s.Project)
	activeRuns := make([]object, 0, len(t.Runs))
	for _, r := range t.Runs {
		activeRuns = append(activeRuns, object{
			"id": r.ID, "part": r.Part, "holder": r.Holder,
			"root": r.Root, "branch": r.Branch, "current": r.ID == u.ID,
		})
	}
	critical := c.CriticalBlocks(t)
	if critical == nil {
		critical = []object{}
	}
	questions := openQuestions(c, s.Data.Letters, t.ID, true, levels)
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
		"task":          t.Key(),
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

func handoffAcceptCmd(c deskclient.Client, ctx context.Context, key string, args []string, in io.Reader, watch *HandoffWatch) (object, error) {
	f := deskclient.Flags("handoff accept")
	rev := f.Int64("rev", 0, "")
	handoffID := f.Int64("handoff", 0, "")
	holderFlag := f.String("holder", "", "")
	accept := f.Bool("accept", false, "")
	bodyFlag := f.String("body", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || *rev <= 0 || *handoffID <= 0 {
		return nil, errors.New(deskclient.UsageText)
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

	s, err := c.Read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(key)
	if err != nil {
		return nil, err
	}
	if err := deskclient.CheckTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	hIdx := slices.IndexFunc(t.Handoffs, func(h handoff) bool { return h.ID == *handoffID && h.Status == "pending" })
	if hIdx < 0 {
		return nil, fmt.Errorf("открытое предложение передачи %d не найдено в %s, проверьте next", *handoffID, t.Key())
	}
	h := t.Handoffs[hIdx]
	if h.To != holder {
		return nil, fmt.Errorf("принять передачу %d может только указанный получатель %s", h.ID, h.To)
	}
	for _, p := range t.Parts {
		if p.Key == h.Part && p.CriticalStep() != "" {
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
			return nil, deskclient.ErrStale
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
	if err := c.RequestForPart(ctx, "POST", "/api/action", raw, &res, h.Part); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Run < 1 {
		return nil, errors.New("не получен номер нового запуска, проверьте next")
	}
	return object{
		"action":  "handoff_accept",
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, *rev)),
		"task":    t.Key(),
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

func handoffResolveCmd(c deskclient.Client, ctx context.Context, sub, key string, args []string, in io.Reader) (object, error) {
	f := deskclient.Flags("handoff " + sub)
	rev := f.Int64("rev", 0, "")
	handoffID := f.Int64("handoff", 0, "")
	holderFlag := f.String("holder", "", "")
	bodyFlag := f.String("body", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || *rev <= 0 || *handoffID <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	holder := strings.TrimSpace(*holderFlag)
	if holder == "" {
		return nil, errors.New("укажите исполнителя через -holder")
	}
	body, err := readBodyInput(*bodyFlag, in)
	if err != nil {
		return nil, err
	}

	s, err := c.Read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(key)
	if err != nil {
		return nil, err
	}
	if err := deskclient.CheckTaskRev(s, t, *rev); err != nil {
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
	if err := c.RequestForPart(ctx, "POST", "/api/action", raw, &res, "handoff"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	status := "declined"
	if sub == "cancel" {
		status = "cancelled"
	}
	return object{
		"action":  action,
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, *rev)),
		"task":    t.Key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"status":  status,
	}, nil
}
