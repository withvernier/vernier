package agentcli

import (
	"context"
	"errors"
	"flag"
	"slices"
	"strings"
	"time"
)

var waitInterval = 2 * time.Second

func (c client) wait(ctx context.Context, args []string) (object, error) {
	f := flags("wait")
	letterID := f.Int64("letter", 0, "")
	requestID := f.Int64("request", 0, "")
	replyToID := f.Int64("reply-to", 0, "")
	limit := f.Duration("timeout", 2*time.Minute, "")
	if f.Parse(args) != nil || f.NArg() != 0 || *limit <= 0 || *letterID < 0 || *requestID < 0 || *replyToID < 0 {
		return nil, errors.New(usage)
	}
	targets := 0
	f.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "letter", "request", "reply-to":
			targets++
		}
	})
	if targets != 1 || (*letterID == 0 && *requestID == 0 && *replyToID == 0) {
		return nil, errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(ctx, *limit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var updates revisionWaiter
	if time.Until(deadline) <= waitInterval {
		updates.retryAt = deadline
	}
	for {
		s, e := updates.next(ctx, &c)
		if e != nil {
			return nil, e
		}
		var answer object
		if *replyToID > 0 {
			answer, e = c.inspectReply(s, *replyToID)
		} else {
			answer, e = s.inspect(*letterID, *requestID)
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

func (c client) inspectReply(s state, replyToID int64) (object, error) {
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
		"status":   letterStatus(*best),
		"url":      c.link("msg", best.ID),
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
				out["task"] = t.key()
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

func (s state) inspect(letterID, requestID int64) (object, error) {
	if requestID > 0 {
		for _, t := range s.Data.Tasks {
			for _, r := range t.History {
				if r.ID != requestID {
					continue
				}
				status := r.Decision
				if !t.current(r) {
					status = "obsolete"
				}
				if status == "" {
					return nil, nil
				}
				return object{"task": t.key(), "request": r.ID, "plan": r.Plan, "part": r.Key, "status": status}, nil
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
				out["task"] = t.key()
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
