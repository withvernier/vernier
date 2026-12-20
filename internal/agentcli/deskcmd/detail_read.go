package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"

	"vernier/internal/agentcli/deskclient"
)

var (
	mailKeyPattern   = regexp.MustCompile(`(?i)^MAIL-([1-9][0-9]*)$`)
	reviewKeyPattern = regexp.MustCompile(`(?i)^review-([1-9][0-9]*)$`)
)

func parseMailKey(raw string) (int64, bool) {
	m := mailKeyPattern.FindStringSubmatch(raw)
	if len(m) != 2 {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	return id, err == nil && id > 0
}

func parseReviewKey(raw string) (int64, bool) {
	m := reviewKeyPattern.FindStringSubmatch(raw)
	if len(m) != 2 {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	return id, err == nil && id > 0
}

func showLetterDetail(ctx context.Context, c *deskclient.Client, id int64) (object, error) {
	detail, err := c.FetchLetterDetail(ctx, id)
	if err == nil {
		if detail.Letter.Private != nil && *detail.Letter.Private {
			return nil, errors.New("письмо недоступно")
		}
		return formatLetterDetail(*c, detail.Rev, "", detail.Letter, nil, ""), nil
	}
	if !errors.Is(err, deskclient.ErrDetailNotFound) {
		return nil, err
	}
	s, ferr := c.FetchState(ctx)
	if ferr != nil {
		return nil, ferr
	}
	visible := s.VisibleLetters()
	for _, l := range s.Data.Letters {
		if l.ID != id || !visible[l.ID] {
			continue
		}
		taskKey := ""
		for _, t := range s.Data.Tasks {
			if t.ID == l.Task {
				taskKey = t.Key()
				break
			}
		}
		return formatLetterDetail(*c, s.Data.Rev, s.Project, l, visible, taskKey), nil
	}
	return nil, errors.New("письмо недоступно")
}

func formatLetterDetail(c deskclient.Client, rev int64, project string, l letter, visible map[int64]bool, taskKey string) object {
	out := object{
		"kind":   "letter",
		"rev":    rev,
		"id":     l.ID,
		"status": deskclient.LetterStatus(l),
		"title":  l.Title,
		"body":   l.Body,
		"sender": l.Sender,
		"url":    c.Link("msg", l.ID),
	}
	if project != "" {
		out["project"] = project
	}
	if l.Thread != "" {
		out["thread"] = l.Thread
	}
	if taskKey != "" {
		out["task"] = taskKey
	} else if l.Task != "" {
		out["task_id"] = l.Task
	}
	if l.Parent > 0 && (visible == nil || visible[l.Parent]) {
		out["parent"] = l.Parent
	}
	if crit := c.LetterCriterionView(l); crit != nil {
		out["criterion"] = crit
	}
	if l.Critical != nil {
		out["critical"], out["obsolete"] = l.Critical, l.Obsolete
	}
	if len(l.Options) > 0 {
		out["options"], out["answer"], out["obsolete"] = l.Options, l.Answer, l.Obsolete
	}
	if l.RecommendedOption != "" {
		out["recommended_option"] = l.RecommendedOption
	}
	if l.RecommendReason != "" {
		out["recommend_reason"] = l.RecommendReason
	}
	if l.AnsweredBy != "" {
		out["answered_by"] = l.AnsweredBy
	}
	if len(l.Impacts) > 0 {
		out["impacts"] = l.Impacts
	}
	return out
}

func showReviewDetail(ctx context.Context, c *deskclient.Client, id int64) (object, error) {
	detail, err := c.FetchReviewDetail(ctx, id)
	if err == nil {
		ref := detail.Task
		if ref == "" {
			ref = detail.TaskID
		}
		if ref != "" {
			if td, terr := c.FetchTaskDetail(ctx, ref); terr == nil {
				var syn state
				syn.Data.Rev = max(detail.Rev, td.Rev)
				upsertTaskReview(&td.Task, detail.Review)
				syn.Data.Tasks = []task{td.Task}
				if out, rerr := c.Review(syn, id); rerr == nil {
					return out, nil
				}
			}
		}
		return formatStandaloneReviewDetail(*c, detail), nil
	}
	if !errors.Is(err, deskclient.ErrDetailNotFound) {
		return nil, err
	}
	s, ferr := c.FetchState(ctx)
	if ferr != nil {
		return nil, ferr
	}
	return c.Review(s, id)
}

func formatStandaloneReviewDetail(c deskclient.Client, detail deskclient.ReviewDetail) object {
	r := detail.Review
	status := r.Decision
	if status == "" {
		status = "pending"
	}
	out := object{
		"kind":     "review",
		"rev":      detail.Rev,
		"task":     detail.Task,
		"request":  r.ID,
		"plan":     r.Plan,
		"status":   status,
		"url":      c.Link("review", r.ID),
		"body":     r.Body,
		"reason":   r.Reason,
		"ref":      r.Ref,
		"at":       r.At,
		"when":     r.When,
		"commits":  r.Commits,
		"checkout": r.Checkout,
	}
	if r.Key != "" {
		out["part"] = r.Key
	}
	if r.Decision != "" {
		out["decision"] = r.Decision
	}
	if r.Proof != "" {
		out["proof"] = r.Proof
	}
	var planRows []row
	if r.Key == "" {
		out["plan_request"], out["spec"], out["files"] = r.ID, r.Spec, r.Files
		if r.OpenSpec != nil {
			out["openspec"] = r.OpenSpec
		}
		if json.Unmarshal([]byte(r.Body), &planRows) == nil {
			out["criteria"] = planRows
		}
	}
	deskclient.AttachReviewEvidence(out, r, planRows)
	return out
}

func readReviewState(ctx context.Context, c *deskclient.Client, reqID int64) (state, error) {
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return state{}, err
	}
	if !s.DetailSupported {
		return s, nil
	}
	detail, derr := c.FetchReviewDetail(ctx, reqID)
	if derr != nil {
		if errors.Is(derr, deskclient.ErrDetailNotFound) {
			return c.FetchState(ctx)
		}
		return state{}, derr
	}
	if detail.Rev > s.Data.Rev {
		s.Data.Rev = detail.Rev
	}
	ref := detail.Task
	if ref == "" {
		ref = detail.TaskID
	}
	if ref != "" {
		if td, terr := c.FetchTaskDetail(ctx, ref); terr == nil {
			if td.Rev > s.Data.Rev {
				s.Data.Rev = td.Rev
			}
			upsertTaskReview(&td.Task, detail.Review)
			deskclient.ReplaceOrAppendTask(&s, td.Task)
			s.FilterCriticalLinks()
			return s, nil
		}
	}
	for i := range s.Data.Tasks {
		t := &s.Data.Tasks[i]
		if (detail.TaskID != "" && t.ID == detail.TaskID) || (detail.Task != "" && t.Key() == detail.Task) {
			upsertTaskReview(t, detail.Review)
			return s, nil
		}
	}
	return s, nil
}

func stateContainsReview(s state, reqID int64) bool {
	for _, t := range s.Data.Tasks {
		for _, r := range t.History {
			if r.ID == reqID {
				return true
			}
		}
	}
	return false
}

func upsertTaskReview(t *task, r review) {
	for i := range t.History {
		if t.History[i].ID == r.ID {
			t.History[i] = r
			return
		}
	}
	t.History = append(t.History, r)
}
