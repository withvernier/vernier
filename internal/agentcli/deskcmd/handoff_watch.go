package deskcmd

import (
	"context"
	"errors"
	"strings"
	"time"
	"vernier/internal/agentcli/deskclient"
)

type HandoffWatchOptions struct {
	Task    string
	RunID   int64
	Part    string
	Idle    time.Duration
	Offer   bool
	Accept  bool
	Holder  string
	From    string
	To      string
	Timeout time.Duration
}

func RunHandoffWatch(c deskclient.Client, ctx context.Context, opts HandoffWatchOptions) (object, error) {
	if !taskKeyPattern.MatchString(opts.Task) {
		return nil, errors.New(deskclient.UsageText)
	}
	w := HandoffWatch{
		task:   opts.Task,
		run:    opts.RunID,
		part:   opts.Part,
		idle:   opts.Idle,
		offer:  opts.Offer,
		accept: opts.Accept,
	}
	if w.run < 1 || !deskclient.PartKey.MatchString(w.part) || w.idle < time.Second || opts.Timeout <= w.idle {
		return nil, errors.New("проверьте -run, -part и интервалы 1s ≤ idle < timeout")
	}
	if w.offer || w.accept {
		if w.offer == w.accept || w.idle < time.Minute || strings.TrimSpace(opts.Holder) == "" || w.offer && opts.From != "" || w.accept && opts.To != "" {
			return nil, errors.New("выберите одну роль, укажите -holder и простой от 1m")
		}
		w.from, w.to = opts.Holder, opts.To
		if w.accept {
			w.from, w.to = opts.From, opts.Holder
		}
		w.from, w.to = strings.TrimSpace(w.from), strings.TrimSpace(w.to)
		if w.from == "" || w.to == "" || w.from == w.to {
			return nil, errors.New("укажите разных владельца и получателя через -holder и -to или -from")
		}
	} else if opts.Holder != "" || opts.To != "" || opts.From != "" {
		return nil, errors.New("для передачи явно укажите -offer или -accept")
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	for {
		out, err := w.Poll(ctx, c, time.Now())
		if out != nil || err != nil {
			return out, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(watchInterval(w.idle)):
		}
	}
}

func (w *HandoffWatch) Poll(ctx context.Context, c deskclient.Client, now time.Time) (object, error) {
	s, err := w.Snapshot(ctx, c)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(w.task)
	if err != nil {
		return nil, err
	}
	digest, work, err := w.activity(ctx, s, t)
	if err != nil {
		return nil, err
	}
	idle := w.IdleAt(now, digest)
	if !w.offer && !w.accept {
		if !idle {
			return nil, nil
		}
		return object{"status": "idle", "task": w.task, "run": w.run, "part": w.part, "observed": now.Sub(w.since).String(), "dirty": work["dirty"], "head": work["head"]}, nil
	}
	// Only a matching, purpose-specific offer may be accepted in the same checkout.
	note := "handoff-watch/v1 " + digest
	var id int64
	for _, h := range t.Handoffs {
		if h.Run != w.run || h.Status != "pending" {
			continue
		}
		if !w.accept || h.Part != w.part || h.Plan != t.Plan || h.From != w.from || h.To != w.to || h.Summary["note"] != note || id != 0 {
			return nil, errors.New("предложение или рабочие файлы отличаются, проверьте handoff вручную")
		}
		id = h.ID
	}
	if w.pending != 0 && w.pending != id {
		return nil, errors.New("предложение отменено или заменено")
	}
	w.pending = id
	if !idle || w.accept && id == 0 {
		return nil, nil
	}
	for _, task := range s.Data.Tasks {
		for _, run := range task.Runs {
			if run.Holder == w.to {
				return nil, errors.New("получатель занят другим запуском")
			}
		}
	}
	if w.offer {
		return RunHandoffPrepare(c, ctx, HandoffPrepareOptions{
			Sub:    "offer",
			Task:   w.task,
			Rev:    s.Data.Rev,
			RunID:  w.run,
			Part:   w.part,
			Holder: w.from,
			To:     w.to,
			Body:   note,
		}, nil)
	}
	return handoffAcceptWithWatch(c, ctx, HandoffAcceptOptions{
		Task:      w.task,
		Rev:       s.Data.Rev,
		HandoffID: id,
		Holder:    w.to,
		Accept:    true,
	}, nil, w)
}
