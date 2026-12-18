package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// next projects the current task. It never advances a phase or claims a checkout.
func (c client) next(ctx context.Context, s state, t task) (object, error) {
	return c.nextWithOptions(ctx, s, t, false)
}

func (c client) nextWithOptions(ctx context.Context, s state, t task, compact bool) (object, error) {
	var checkout object
	if t.Repo != "" && s.Project != "" {
		var err error
		checkout, err = workingCopy(ctx, s, t)
		if err != nil {
			return nil, err
		}
	}
	out, err := c.projectNextCtx(ctx, s, t, checkout)
	if err != nil || !compact {
		return out, err
	}
	return compactNextOutput(out), nil
}

func (c client) projectNext(s state, t task, checkout object) (object, error) {
	return c.projectNextCtx(context.Background(), s, t, checkout)
}

func (c client) projectNextCtx(ctx context.Context, s state, t task, checkout object) (object, error) {
	levels := participation{}
	out := c.describe(t, levels, s.Project)
	out["project"], out["rev"] = s.Project, s.Data.Rev
	if len(t.MergeCheckWarnings) > 0 {
		out["warnings"] = t.MergeCheckWarnings
	}
	if t.Request > 0 {
		out["plan_url"] = c.link("review", t.Request)
	}
	parts := make([]object, 0, len(t.Parts))
	for _, p := range t.Parts {
		parts = append(parts, object{"key": p.Key, "paths": p.Paths})
	}
	out["parts"] = parts
	if pins, _, _ := c.projectSources(s, t); len(pins) > 0 {
		out["sources"] = pins
	}
	if checks := c.inputCheckHistory(t); len(checks) > 0 {
		out["input_checks"] = checks
	}
	if t.Repo != "" {
		out["target"] = t.Branch
	}
	if checkout != nil {
		out["checkout"] = checkout
	}
	out["participation"] = levels
	var questions []object
	for _, l := range s.Data.Letters {
		if l.Task == t.ID && l.Private != nil && !*l.Private && len(l.Options) > 0 && l.Answer == "" && !l.Obsolete {
			questions = append(questions, object{"letter": l.ID, "url": c.link("msg", l.ID)})
		}
	}
	if len(questions) > 0 {
		out["questions"] = questions
		levels["clarify"] = "L1"
	}
	switch {
	case t.Kind == "group":
		out["next"] = "children"
		out["children"] = c.show(s, t)["children"]
	case t.State == "plan_review":
		out["next"] = "wait_plan"
	case t.State == "needs_plan" || t.State == "plan_return":
		out["next"] = "plan"
	case t.State == "merge_due":
		out["next"] = "developer_merge"
	case t.State == "evidence_complete":
		out["next"] = "done"
	case t.State == "checks_due":
		out["next"] = "checks"
	case t.State == "results_due" && t.Verdict == "approve":
		runs := map[string]binding{}
		for _, u := range t.Runs {
			runs[u.Part] = u
		}
		active := false
		ready := []string{}
		waiting := []int64{}
		var critical string
		for _, p := range t.Parts {
			if step := p.criticalStep(); step != "" {
				if critical == "" || critical == "wait_critical" || step == "request_critical" {
					critical = step
				}
				continue
			}
			switch {
			case p.unfinished():
				u, found := runs[p.Key]
				if !found {
					ready = append(ready, p.Key)
					continue
				}
				active = true
				if checkout["root"] == u.Root && checkout["branch"] == u.Branch {
					out["resume"] = u.ID
					if u.Holder != "" {
						out["holder"] = u.Holder
					}
				}
			case p.State == "review":
				waiting = append(waiting, p.Request)
			case p.State == "accepted":
			default:
				return nil, errors.New("неизвестное состояние части")
			}
		}
		out["parts_due"], out["reviews"] = ready, waiting
		switch {
		case active && len(questions) > 0:
			out["next"] = "review_questions"
		case out["resume"] != nil:
			out["next"] = "resume"
		case active && len(ready) == 0:
			out["next"] = "locate_checkout"
		case len(ready) == 0 && critical != "":
			out["next"] = critical
		case len(ready) == 0 && len(waiting) > 0:
			out["next"] = "wait_result"
		case len(questions) > 0:
			out["next"] = "review_questions"
		case len(ready) > 0:
			out["next"] = "prepare_result"
		default:
			out["next"] = "inspect"
		}
		enrichNextPreflight(ctx, s, t, ready, out)
	default:
		out["next"] = "inspect"
	}
	return out, nil
}

func enrichNextPreflight(ctx context.Context, s state, t task, ready []string, out object) {
	if len(ready) == 0 || t.Repo == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	preflightCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	headCache := targetHeadCache{}
	var firstStack *scheduleStackBase
	var driftParts []object
	var driftedKeys []string
	var driftMessages []string

	for _, key := range ready {
		p := lookupPart(t, key)
		sb := stackBaseForPart(preflightCtx, s, t, p)
		if firstStack == nil && sb != nil {
			firstStack = sb
		}
		if reason := checkPartPathDrift(preflightCtx, s, t, p, sb, headCache); reason != nil && len(reason.Drifts) > 0 {
			driftedKeys = append(driftedKeys, p.Key)
			driftMessages = append(driftMessages, reason.Message)
			driftParts = append(driftParts, object{
				"part":    p.Key,
				"paths":   reason.Paths,
				"drifts":  reason.Drifts,
				"message": reason.Message,
			})
		}
	}
	if firstStack != nil {
		out["stack_base"] = firstStack
	}
	if len(driftParts) > 0 {
		var changeSlug string
		if bundle, _ := t.approvedOpenSpec(); bundle != nil {
			changeSlug = bundle.Change
		}
		replanCmd := fmt.Sprintf("vrn agent %s", replanHint(s, t, driftedKeys, changeSlug))
		out["plan_path_drift"] = object{
			"drifted":        true,
			"affected_parts": driftedKeys,
			"parts":          driftParts,
			"replan":         replanCmd,
			"message":        strings.Join(driftMessages, "; "),
		}
		if out["next"] == "prepare_result" && len(driftedKeys) == len(ready) && slices.Equal(driftedKeys, ready) {
			out["next"] = "replan"
		}
	}
}

func workingCopy(ctx context.Context, s state, t task) (object, error) {
	info, _, err := workingCopyChanges(ctx, s, t)
	return info, err
}

func workingCopyChanges(ctx context.Context, s state, t task) (object, []string, error) {
	repo := s.Repos[t.Repo]
	if s.Project == "" || repo.Path == "" || s.Project != t.Repo || t.Branch == "" {
		return nil, nil, errors.New("проверьте проект и целевую ветку задачи")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	return inspectCheckoutChanges(ctx, repo.Path, cwd)
}

func (c client) thread(s state, id int64) (object, error) {
	var key string
	for _, l := range s.Data.Letters {
		if l.ID == id && l.Private != nil && !*l.Private {
			key = l.Thread
			break
		}
	}
	if key == "" {
		return nil, errors.New("письмо недоступно")
	}
	visible := map[int64]bool{}
	for _, l := range s.Data.Letters {
		if l.Thread == key && l.Private != nil && !*l.Private {
			visible[l.ID] = true
		}
	}
	list := []object{}
	for _, l := range s.Data.Letters {
		if !visible[l.ID] {
			continue
		}
		row := object{"id": l.ID, "status": letterStatus(l), "title": l.Title, "body": l.Body, "sender": l.Sender, "url": c.link("msg", l.ID)}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if crit := c.letterCriterionView(l); crit != nil {
			row["criterion"] = crit
		}
		if l.Critical != nil {
			row["critical"], row["obsolete"] = l.Critical, l.Obsolete
		}
		if len(l.Options) > 0 {
			row["options"], row["answer"], row["obsolete"] = l.Options, l.Answer, l.Obsolete
		}
		list = append(list, row)
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["id"].(int64) < list[j]["id"].(int64) })
	return object{"rev": s.Data.Rev, "project": s.Project, "messages": list}, nil
}

func (c client) search(ctx context.Context, query string) (object, error) {
	resp, err := c.searchDiagnostics(ctx, query)
	if err != nil {
		return nil, err
	}
	return formatSearchObject(resp, len(resp.Hits), false), nil
}

func (c client) searchDiagnostics(ctx context.Context, query string) (searchResponse, error) {
	if strings.TrimSpace(query) == "" || len(query) > 1000 || strings.ContainsRune(query, 0) {
		return searchResponse{
			Available: false,
			Status:    "bad_query",
			Reason:    "Некорректный запрос поиска: нужна непустая фраза до 1000 байт.",
			Hits:      []object{},
		}, nil
	}
	payload, _ := json.Marshal(object{"query": strings.TrimSpace(query)})
	return c.requestSearch(ctx, payload)
}

func formatSearchObject(resp searchResponse, maxHits int, includeOmitted bool) object {
	out := object{
		"available": resp.Available,
		"status":    resp.Status,
	}
	if resp.Scope != "" {
		out["scope"] = resp.Scope
	}
	if resp.RequestedScope != "" {
		out["requested_scope"] = resp.RequestedScope
	}
	if resp.Backend != "" {
		out["backend"] = resp.Backend
	}
	if resp.Mode != "" {
		out["mode"] = resp.Mode
	}
	if resp.Reason != "" {
		out["reason"] = resp.Reason
	}
	if resp.Limitation != "" {
		out["limitation"] = resp.Limitation
	}
	if resp.FilteredOut > 0 {
		out["filtered_out"] = resp.FilteredOut
	}
	if resp.Truncated > 0 {
		out["truncated"] = resp.Truncated
	}
	limit := min(len(resp.Hits), maxHits)
	rows := make([]object, 0, limit)
	for _, h := range resp.Hits[:limit] {
		row := object{}
		for _, k := range []string{"URI", "Title", "Abstract", "Version", "Score", "Digest", "Verification"} {
			if value, ok := h[k]; ok {
				if str, ok := value.(string); ok {
					value = excerpt(str, 300)
				}
				row[k] = value
			}
		}
		rows = append(rows, row)
	}
	out["hits"] = rows
	if includeOmitted {
		out["omitted"] = len(resp.Hits) - len(rows)
	}
	if resp.GitRef != nil {
		gitRef := *resp.GitRef
		if len(gitRef.Refs) > limit && includeOmitted {
			gitRef.Refs = gitRef.Refs[:limit]
		}
		out["git_ref"] = gitRef
	}
	return out
}
