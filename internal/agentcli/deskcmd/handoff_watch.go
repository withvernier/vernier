package deskcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"vernier/internal/agentcli/deskclient"
)

func watchHandoff(c deskclient.Client, ctx context.Context, key string, args []string) (object, error) {
	f := deskclient.Flags("handoff watch")
	w := HandoffWatch{task: key}
	f.Int64Var(&w.run, "run", 0, "")
	f.StringVar(&w.part, "part", "", "")
	f.DurationVar(&w.idle, "idle", 30*time.Minute, "")
	f.BoolVar(&w.offer, "offer", false, "")
	f.BoolVar(&w.accept, "accept", false, "")
	holder := f.String("holder", "", "")
	from := f.String("from", "", "")
	to := f.String("to", "", "")
	timeout := f.Duration("timeout", 8*time.Hour, "")
	if f.Parse(args) != nil || f.NArg() != 0 || w.run < 1 || !deskclient.PartKey.MatchString(w.part) || w.idle < time.Second || *timeout <= w.idle {
		return nil, errors.New("проверьте -run, -part и интервалы 1s ≤ idle < timeout")
	}
	if w.offer || w.accept {
		if w.offer == w.accept || w.idle < time.Minute || strings.TrimSpace(*holder) == "" || w.offer && *from != "" || w.accept && *to != "" {
			return nil, errors.New("выберите одну роль, укажите -holder и простой от 1m")
		}
		w.from, w.to = *holder, *to
		if w.accept {
			w.from, w.to = *from, *holder
		}
		w.from, w.to = strings.TrimSpace(w.from), strings.TrimSpace(w.to)
		if w.from == "" || w.to == "" || w.from == w.to {
			return nil, errors.New("укажите разных владельца и получателя через -holder и -to или -from")
		}
	} else if *holder != "" || *to != "" || *from != "" {
		return nil, errors.New("для передачи явно укажите -offer или -accept")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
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
	rev := fmt.Sprint(s.Data.Rev)
	if w.offer {
		return handoffPrepare(c, ctx, "offer", w.task, []string{"-rev", rev, "-run", fmt.Sprint(w.run), "-part", w.part, "-holder", w.from, "-to", w.to, "-body", note}, nil)
	}
	return handoffAcceptCmd(c, ctx, w.task, []string{"-rev", rev, "-handoff", fmt.Sprint(id), "-holder", w.to, "-accept"}, nil, w)
}
