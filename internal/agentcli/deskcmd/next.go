package deskcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

// next projects the current task. It never advances a phase or claims a checkout.
func Next(c deskclient.Client, ctx context.Context, s state, t task) (object, error) {
	return nextWithOptions(c, ctx, s, t, false)
}

func nextWithOptions(c deskclient.Client, ctx context.Context, s state, t task, compact bool) (object, error) {
	var checkout object
	if t.Repo != "" && s.Project != "" {
		var err error
		checkout, err = workflow.WorkingCopyForOrigin(ctx, c.Origin, s, t)
		if err != nil {
			return nil, err
		}
	}
	proj, _ := readTaskActionability(ctx, &c, t)
	out, err := projectNextWithActionability(c, ctx, s, t, checkout, proj)
	if err != nil || !compact {
		return out, err
	}
	return CompactNextOutput(out), nil
}

func ProjectNext(c deskclient.Client, s state, t task, checkout object) (object, error) {
	return ProjectNextCtx(c, context.Background(), s, t, checkout)
}

func ProjectNextCtx(c deskclient.Client, ctx context.Context, s state, t task, checkout object) (object, error) {
	return projectNextWithActionability(c, ctx, s, t, checkout, nil)
}

func projectNextWithActionability(c deskclient.Client, ctx context.Context, s state, t task, checkout object, proj *nextActionabilityProjection) (object, error) {
	levels := participation{}
	out := Describe(c, t, levels, s.Project)
	out["project"], out["rev"] = s.Project, s.Data.Rev
	if len(t.MergeCheckWarnings) > 0 {
		out["warnings"] = t.MergeCheckWarnings
	}
	if t.Request > 0 {
		out["plan_url"] = c.Link("review", t.Request)
	}
	parts := make([]object, 0, len(t.Parts))
	for _, p := range t.Parts {
		parts = append(parts, object{"key": p.Key, "paths": p.Paths})
	}
	out["parts"] = parts
	if wait := ProjectMergeWait(s, t); wait != nil {
		out["merge_wait"] = wait
	}
	if pins, _, _ := contextpack.ProjectSources(c, s, t); len(pins) > 0 {
		out["sources"] = pins
	}
	if checks := c.InputCheckHistory(t); len(checks) > 0 {
		out["input_checks"] = checks
	}
	if t.Repo != "" {
		out["target"] = t.Branch
	}
	if checkout != nil {
		out["checkout"] = checkout
	}
	out["participation"] = levels
	questions := openQuestions(c, s.Data.Letters, t.ID, false, levels)
	if len(questions) > 0 {
		out["questions"] = questions
	}
	if proj != nil {
		out["rev"] = proj.rev
		out["actionability"] = proj.step
		if err := applyNextActionability(ctx, c.Origin, s, t, checkout, len(questions) > 0, proj.step, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	switch {
	case t.Kind == "group":
		out["next"] = "children"
		out["children"] = Show(c, s, t)["children"]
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
		progress, err := taskResultProgress(t, checkout)
		if err != nil {
			return nil, err
		}
		out["parts_due"], out["reviews"] = progress.ready, progress.reviews
		if run := progress.resume; run != nil {
			out["resume"] = run.ID
			if run.Holder != "" {
				out["holder"] = run.Holder
			}
		}
		out["next"] = progress.next(len(questions) > 0)
		enrichNextPreflight(ctx, c.Origin, s, t, progress.ready, out)
	default:
		out["next"] = "inspect"
	}
	return out, nil
}

// next returns links only. The handoff brief also displays the public question title.
func openQuestions(c deskclient.Client, letters []letter, taskID string, withTitle bool, levels participation) []object {
	questions := []object{}
	for _, l := range letters {
		if l.Task != taskID || l.Private == nil || *l.Private || len(l.Options) == 0 || l.Answer != "" || l.Obsolete {
			continue
		}
		q := object{"letter": l.ID, "url": c.Link("msg", l.ID)}
		if withTitle {
			q["title"] = l.Title
		}
		questions = append(questions, q)
	}
	if len(questions) > 0 {
		levels["clarify"] = "A1"
	}
	return questions
}

type resultProgress struct {
	ready    []string
	reviews  []int64
	active   bool
	resume   *binding
	critical string
}

func taskResultProgress(t task, checkout object) (resultProgress, error) {
	runs := make(map[string]*binding, len(t.Runs))
	for i := range t.Runs {
		runs[t.Runs[i].Part] = &t.Runs[i]
	}
	// Both lists are always arrays in the next response, including when empty.
	r := resultProgress{ready: []string{}, reviews: []int64{}}
	for _, p := range t.Parts {
		step := p.CriticalStep()
		switch {
		case step != "":
			if r.critical == "" || r.critical == "wait_critical" || step == "request_critical" {
				r.critical = step
			}
		case p.Unfinished():
			run := runs[p.Key]
			if run == nil {
				r.ready = append(r.ready, p.Key)
				continue
			}
			r.active = true
			if checkout["root"] == run.Root && checkout["branch"] == run.Branch {
				r.resume = run
			}
		case p.State == "review":
			r.reviews = append(r.reviews, p.Request)
		case p.State == "accepted":
		default:
			return resultProgress{}, errors.New("неизвестное состояние части")
		}
	}
	return r, nil
}

func (r resultProgress) next(hasQuestions bool) string {
	switch {
	case hasQuestions && (r.active || len(r.ready) > 0):
		return "review_questions"
	case r.resume != nil:
		return "resume"
	case len(r.ready) > 0:
		return "prepare_result"
	case r.active:
		return "locate_checkout"
	case r.critical != "":
		return r.critical
	case len(r.reviews) > 0:
		return "wait_result"
	case hasQuestions:
		return "review_questions"
	default:
		return "inspect"
	}
}

func enrichNextPreflight(ctx context.Context, origin string, s state, t task, ready []string, out object) {
	if len(ready) == 0 || t.Repo == "" {
		return
	}
	preflightCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if workflow.IsRemoteOrigin(origin) {
		cwd, _ := os.Getwd()
		s = workflow.ResolveStateForRemoteContext(preflightCtx, s, cwd, true)
	}

	headCache := targetHeadCache{}
	var firstStack *scheduleStackBase
	var stackBases map[string]*scheduleStackBase
	var driftParts []object
	var driftedKeys []string
	var driftMessages []string

	for _, key := range ready {
		p := workflow.LookupPart(t, key)
		sb := workflow.StackBaseForPart(preflightCtx, s, t, p)
		if sb != nil {
			if firstStack == nil {
				firstStack = sb
			}
			if stackBases == nil {
				stackBases = make(map[string]*scheduleStackBase, len(ready))
			}
			stackBases[p.Key] = sb
		}
		if reason := workflow.CheckPartPathDrift(preflightCtx, s, t, p, sb, headCache); reason != nil && len(reason.Drifts) > 0 {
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
	if len(ready) > 1 && len(stackBases) > 0 {
		out["stack_bases"] = stackBases
	}
	if len(driftParts) > 0 {
		var changeSlug string
		if bundle, _ := contextpack.TaskApprovedOpenSpec(t); bundle != nil {
			changeSlug = bundle.Change
		}
		replanCmd := fmt.Sprintf("vrn agent %s", contextpack.ReplanHint(s, t, driftedKeys, changeSlug))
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
