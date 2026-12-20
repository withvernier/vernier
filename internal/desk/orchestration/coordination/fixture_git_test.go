package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func (a *App) integrationsFromState(ctx context.Context, data json.RawMessage) []gitcheck.Integration {
	repo, ok := a.activeRepo()
	if !ok || a.project == "" {
		return nil
	}
	var view struct {
		Tasks []struct {
			Number              int
			Repo, Branch, State string
			Parts               []struct {
				Request    int64
				State, Key string
				Commits    map[string]string
				Due        []string
			}
			History []struct {
				ID       int64
				Checkout *struct{ Branch string }
			}
		}
	}
	if json.Unmarshal(data, &view) != nil {
		return nil
	}
	pending := map[string]*gitcheck.Candidate{}
	for _, tk := range view.Tasks {
		if tk.Repo != repo.Key || tk.State != "merge_due" {
			continue
		}
		code := fmt.Sprintf("VRN-%d", tk.Number)
		for _, p := range tk.Parts {
			sha := p.Commits[tk.Repo]
			if sha == "" || p.State != "accepted" || !slices.Contains(p.Due, tk.Repo) {
				continue
			}
			c := pending[sha]
			if c == nil {
				c = &gitcheck.Candidate{}
				pending[sha] = c
			}
			if !slices.Contains(c.Tasks, code) {
				c.Tasks = append(c.Tasks, code)
			}
			for _, r := range tk.History {
				if r.ID == p.Request && r.Checkout != nil && !slices.Contains(c.Branches, r.Checkout.Branch) {
					c.Branches = append(c.Branches, r.Checkout.Branch)
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}
	plans := repo.Integrations(ctx, pending, nil)
	checkout, err := repo.CheckoutTarget(ctx)
	for i := range plans {
		if len(plans[i].Warnings) > 0 || len(plans[i].Conflicts) > 0 {
			continue
		}
		if err != nil {
			plans[i].MergeBlocked = err.Error()
		} else {
			plans[i].UpdateCheckout = checkout
			plans[i].CanMerge = true
		}
	}
	return plans
}

func (a *App) mergeFromMail(ctx context.Context, r coordination.MergeRequest) (coordination.MergeResult, error) {
	repo, ok := a.repoForBranch(r.Repo, r.Target)
	if !ok {
		return coordination.MergeResult{}, deskkit.Problem("Проверьте проект и целевую ветку.")
	}
	var raw json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
		return coordination.MergeResult{}, err
	}
	for _, plan := range a.integrationsFromState(ctx, raw) {
		if plan.Source != r.Source || plan.Target != r.Target || plan.SHA != r.SHA {
			continue
		}
		if !plan.CanMerge {
			return coordination.MergeResult{}, deskkit.Problem(plan.MergeBlocked)
		}
		if err := repo.Integrate(ctx, plan); err != nil {
			return coordination.MergeResult{}, deskkit.Problem(err.Error())
		}
		mode := plan.MergeMode
		if mode == "" {
			mode = gitcheck.MergeModeFastForward
		}
		return coordination.MergeResult{Mode: mode, Verified: true}, nil
	}
	return coordination.MergeResult{}, deskkit.Problem("Ветка не готова к слиянию.")
}

func (a *App) revertAutoMerge(ctx context.Context, target, preMerge, merged string) (string, error) {
	repo, ok := a.repoForBranch(a.project, target)
	if !ok {
		return "", deskkit.Problem("Проверьте проект и целевую ветку.")
	}
	head, err := repo.Head(ctx, target)
	if err != nil {
		return "", err
	}
	return coordination.RevertAutoMergeGit(ctx, repo, head, preMerge, merged)
}

func resolvePreLockTaskIDs(a *App, ctx context.Context, c Command) []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	q := dbgen.New(a.db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if numStr, ok := strings.CutPrefix(upper, "VRN-"); ok {
			if num, err := strconv.Atoi(numStr); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}
	if task := strings.TrimSpace(c.Task); deskkit.IsUUID(task) {
		add(task)
	}
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "answer", "link", "dismiss":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "close_task":
		addRef(c.Task)
	case "decide":
		for _, id := range a.transactions().ResolveBatchDecisionTaskIDs(ctx, c.Decisions) {
			add(id)
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
			}
		} else if len(ids) == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
			text := c.Body
			if start := transaction.QuoteStart.FindStringIndex(text); start != nil {
				text = text[:start[0]]
			}
			if found := transaction.Ticket.FindAllStringSubmatch(c.Title+" "+text, -1); len(found) > 0 {
				num, _ := strconv.Atoi(found[0][1])
				for _, f := range found {
					if f[1] != found[0][1] {
						num = 0
					}
				}
				if num > 0 {
					n32 := int32(num)
					if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
						add(id)
					}
				}
			}
		}
	}
	slices.Sort(ids)
	return ids
}
