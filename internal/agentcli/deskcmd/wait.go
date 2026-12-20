package deskcmd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"vernier/internal/agentcli/deskclient"
)

type WaitOptions struct {
	LetterID   int64
	RequestID  int64
	ReplyToID  int64
	HasLetter  bool
	HasRequest bool
	HasReplyTo bool
	Timeout    time.Duration
}

func WaitWithOptions(c *deskclient.Client, ctx context.Context, opts WaitOptions) (object, error) {
	if opts.Timeout <= 0 || opts.LetterID < 0 || opts.RequestID < 0 || opts.ReplyToID < 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	targets := 0
	if opts.HasLetter {
		targets++
	}
	if opts.HasRequest {
		targets++
	}
	if opts.HasReplyTo {
		targets++
	}
	if targets != 1 || (opts.LetterID == 0 && opts.RequestID == 0 && opts.ReplyToID == 0) {
		return nil, errors.New(deskclient.UsageText)
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var updates revisionWaiter
	if time.Until(deadline) <= deskclient.WaitIntervalFunc() {
		updates.RetryAt = deadline
	}
	for {
		s, e := updates.Next(ctx, c)
		if e != nil {
			return nil, e
		}
		var answer object
		if opts.ReplyToID > 0 {
			answer, e = inspectReply(*c, s, opts.ReplyToID)
		} else {
			answer, e = inspectState(s, opts.LetterID, opts.RequestID)
			if e != nil && opts.RequestID > 0 && !stateContainsReview(s, opts.RequestID) {
				if hydrated, herr := readReviewState(ctx, c, opts.RequestID); herr == nil {
					s = hydrated
					answer, e = inspectState(s, 0, opts.RequestID)
				}
			}
		}
		if e != nil {
			return nil, e
		}
		if answer != nil {
			answer["rev"] = s.Data.Rev
			return answer, nil
		}
	}
}

func inspectReply(c deskclient.Client, s state, replyToID int64) (object, error) {
	var target *letter
	for i := range s.Data.Letters {
		l := &s.Data.Letters[i]
		if l.ID == replyToID && l.Private != nil && !*l.Private {
			target = l
			break
		}
	}
	if target == nil {
		return nil, errors.New("письмо недоступно")
	}
	var best *letter
	for i := range s.Data.Letters {
		r := &s.Data.Letters[i]
		if !isDirectReply(*r, replyToID) {
			continue
		}
		if best == nil || r.ID > best.ID {
			best = r
		}
	}
	if best == nil {
		return nil, nil
	}
	out := object{
		"reply_to": replyToID,
		"letter":   best.ID,
		"reply":    best.ID,
		"status":   deskclient.LetterStatus(*best),
		"url":      c.Link("msg", best.ID),
	}
	if best.Sender != "" {
		out["sender"] = best.Sender
	}
	taskID := best.Task
	if taskID == "" {
		taskID = target.Task
	}
	if taskID != "" {
		for _, t := range s.Data.Tasks {
			if t.ID == taskID {
				out["task"] = t.Key()
				break
			}
		}
	}
	return out, nil
}

func isDirectReply(r letter, replyToID int64) bool {
	if r.ID <= 0 || r.ID == replyToID || r.Parent != replyToID {
		return false
	}
	if r.Private == nil || *r.Private {
		return false
	}
	if r.Critical != nil || len(r.Options) > 0 || r.Obsolete {
		return false
	}
	sender := strings.TrimSpace(r.Sender)
	return sender != "Vernier" && sender != "Агент"
}

func inspectState(s state, letterID, requestID int64) (object, error) {
	if requestID > 0 {
		for _, t := range s.Data.Tasks {
			for _, r := range t.History {
				if r.ID != requestID {
					continue
				}
				status := r.Decision
				if !t.Current(r) {
					status = "obsolete"
				}
				if status == "" {
					return nil, nil
				}
				return object{"task": t.Key(), "request": r.ID, "plan": r.Plan, "part": r.Key, "status": status}, nil
			}
		}
		return nil, errors.New("нет такого запроса решения")
	}
	for _, l := range s.Data.Letters {
		if l.ID != letterID || l.Private == nil || *l.Private {
			continue
		}
		out := object{"letter": letterID, "status": l.Status}
		for _, t := range s.Data.Tasks {
			if t.ID == l.Task {
				out["task"] = t.Key()
			}
		}
		if q := l.Critical; q != nil {
			out["plan"], out["part"] = q.Plan, q.Part
			switch {
			case l.Obsolete:
				out["status"] = "obsolete"
			case !q.Allowed:
				out["status"] = "unauthorized"
			case q.Verdict == "":
				return nil, nil
			case q.Verdict == "approve":
				out["status"] = "approve"
			case q.Verdict == "return":
				out["status"], out["reason"] = "return", q.Reason
			default:
				return nil, errors.New("неизвестное решение A3")
			}
			return out, nil
		}
		switch {
		case l.Obsolete:
			out["status"] = "obsolete"
		case len(l.Options) > 0:
			if l.Answer == "" {
				return nil, nil
			}
			if !slices.Contains(l.Options, l.Answer) {
				return nil, errors.New("выбор отсутствует в списке вариантов")
			}
			out["status"], out["answer"] = "answered", l.Answer
		case l.Status == "pending":
			return nil, nil
		case l.Status != "accepted" && l.Status != "linked" && l.Status != "dismissed":
			return nil, errors.New("неизвестное состояние предложения")
		}
		return out, nil
	}
	return nil, errors.New("письмо недоступно")
}
