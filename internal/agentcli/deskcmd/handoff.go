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

type HandoffPrepareOptions struct {
	Sub    string
	Task   string
	RunID  int64
	Part   string
	To     string
	Holder string
	Rev    int64
	Body   string
}

func RunHandoffPrepare(c deskclient.Client, ctx context.Context, opts HandoffPrepareOptions, in io.Reader) (object, error) {
	if !taskKeyPattern.MatchString(opts.Task) || opts.RunID < 1 || !deskclient.PartKey.MatchString(opts.Part) {
		return nil, errors.New(deskclient.UsageText)
	}
	to := strings.TrimSpace(opts.To)
	if to == "" {
		return nil, errors.New("укажите получателя передачи через -to")
	}
	holder := strings.TrimSpace(opts.Holder)
	body, err := readBodyInput(opts.Body, in)
	if err != nil {
		return nil, err
	}
	if opts.Sub == "offer" && opts.Rev <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}

	s, err := c.ReadSummary(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(opts.Task)
	if err != nil {
		return nil, err
	}
	if opts.Sub == "offer" && deskclient.CheckTaskRev(s, t, opts.Rev) != nil {
		return nil, deskclient.ErrStale
	}
	uIdx := slices.IndexFunc(t.Runs, func(u binding) bool {
		return u.ID == opts.RunID && u.Part == opts.Part && u.Plan == t.Plan
	})
	if uIdx < 0 {
		return nil, fmt.Errorf("активный запуск %d для части %s не найден в %s, проверьте next", opts.RunID, opts.Part, t.Key())
	}
	u := t.Runs[uIdx]
	pIdx := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == opts.Part })
	if pIdx < 0 || t.Verdict != "approve" {
		return nil, fmt.Errorf("проверьте утверждённый план и часть %s через next", opts.Part)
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

	work, changedPaths, err := workflow.WorkingCopyChangesForOrigin(ctx, c.Origin, s, t)
	if err != nil {
		return nil, err
	}
	brief := BuildHandoffBrief(c, s, t, u, p, to, work, changedPaths, body)
	if opts.Sub == "show" {
		return brief, nil
	}

	if p.CriticalStep() != "" {
		return nil, fmt.Errorf("для %s требуется решение A3, проверьте next", p.Key)
	}
	if work["branch"] == "" || work["branch"] == t.Branch || work["head"] == "" || work["root"] != u.Root || work["branch"] != u.Branch {
		return nil, errors.New("проверьте номер запуска, часть, каталог и ветку через next")
	}
	msg := object{
		"action": "handoff_offer", "rev": opts.Rev, "task": t.ID,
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
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, opts.Rev)),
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

type HandoffAcceptOptions struct {
	Task      string
	Rev       int64
	HandoffID int64
	Holder    string
	Accept    bool
	Body      string
}

func RunHandoffAccept(c deskclient.Client, ctx context.Context, opts HandoffAcceptOptions, in io.Reader) (object, error) {
	return handoffAcceptWithWatch(c, ctx, opts, in, nil)
}

func handoffAcceptWithWatch(c deskclient.Client, ctx context.Context, opts HandoffAcceptOptions, in io.Reader, watch *HandoffWatch) (object, error) {
	if !taskKeyPattern.MatchString(opts.Task) || opts.Rev <= 0 || opts.HandoffID <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	holder := strings.TrimSpace(opts.Holder)
	if holder == "" {
		return nil, errors.New("укажите получателя через -holder")
	}
	if !opts.Accept {
		return nil, errors.New("для принятия передачи укажите явное подтверждение -accept")
	}
	body, err := readBodyInput(opts.Body, in)
	if err != nil {
		return nil, err
	}

	s, err := c.ReadSummary(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(opts.Task)
	if err != nil {
		return nil, err
	}
	if err := deskclient.CheckTaskRev(s, t, opts.Rev); err != nil {
		return nil, err
	}
	hIdx := slices.IndexFunc(t.Handoffs, func(h handoff) bool { return h.ID == opts.HandoffID && h.Status == "pending" })
	if hIdx < 0 {
		return nil, fmt.Errorf("открытое предложение передачи %d не найдено в %s, проверьте next", opts.HandoffID, t.Key())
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
		"action": "handoff_accept", "rev": opts.Rev, "task": t.ID,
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
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, opts.Rev)),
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

type HandoffResolveOptions struct {
	Sub       string
	Task      string
	Rev       int64
	HandoffID int64
	Holder    string
	Body      string
}

func RunHandoffResolve(c deskclient.Client, ctx context.Context, opts HandoffResolveOptions, in io.Reader) (object, error) {
	if !taskKeyPattern.MatchString(opts.Task) || opts.Rev <= 0 || opts.HandoffID <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	holder := strings.TrimSpace(opts.Holder)
	if holder == "" {
		return nil, errors.New("укажите исполнителя через -holder")
	}
	body, err := readBodyInput(opts.Body, in)
	if err != nil {
		return nil, err
	}

	s, err := c.ReadSummary(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(opts.Task)
	if err != nil {
		return nil, err
	}
	if err := deskclient.CheckTaskRev(s, t, opts.Rev); err != nil {
		return nil, err
	}
	action := "handoff_" + opts.Sub
	msg := object{"action": action, "rev": opts.Rev, "task": t.ID, "handoff": opts.HandoffID, "holder": holder}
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
	if opts.Sub == "cancel" {
		status = "cancelled"
	}
	return object{
		"action":  action,
		"rev":     deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, opts.Rev)),
		"task":    t.Key(),
		"handoff": res.Handoff,
		"run":     res.Run,
		"status":  status,
	}, nil
}
