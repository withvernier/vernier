package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/agentcli/delivery"
	"vernier/internal/gitcheck"
)

type HandoffWatch struct {
	task, part, from, to string
	run                  int64
	idle                 time.Duration
	offer, accept        bool
	digest, checks       string
	since, sampled       time.Time
	pending              int64
}

func (w *HandoffWatch) Configure(task, part, from, to string, run int64, idle time.Duration, offer, accept bool, pending int64) {
	w.task, w.part, w.from, w.to = task, part, from, to
	w.run, w.idle, w.offer, w.accept = run, idle, offer, accept
	if pending != 0 {
		w.pending = pending
	}
}

func (w *HandoffWatch) Pending() int64 { return w.pending }

// A long gap in observations (e.g. laptop sleep) is not evidence of inactivity.
func (w *HandoffWatch) IdleAt(now time.Time, digest string) bool {
	if digest != w.digest || w.sampled.IsZero() || now.Sub(w.sampled) > max(5*time.Second, 2*watchInterval(w.idle)) {
		w.digest, w.since = digest, now
	}
	w.sampled = now
	return now.Sub(w.since) >= w.idle
}

func watchInterval(idle time.Duration) time.Duration { return min(30*time.Second, idle/2) }

func (w *HandoffWatch) activity(ctx context.Context, s state, t task) (string, object, error) {
	u := slices.IndexFunc(t.Runs, func(r binding) bool { return r.ID == w.run && r.Part == w.part && r.Plan == t.Plan })
	p := slices.IndexFunc(t.Parts, func(p part) bool { return p.Key == w.part })
	if u < 0 || p < 0 || t.State != "results_due" || t.Verdict != "approve" || !t.Parts[p].Unfinished() {
		return "", nil, errors.New("запуск или план изменился, проверьте next")
	}
	run, part := t.Runs[u], t.Parts[p]
	if w.from != "" && run.Holder != w.from {
		return "", nil, errors.New("проверьте владельца запуска")
	}
	work, paths, err := workflow.WorkingCopyChanges(ctx, s, t)
	if err != nil {
		return "", nil, err
	}
	if work["root"] != run.Root || work["branch"] != run.Branch || run.Branch == "" || run.Branch == t.Branch || work["head"] == "" {
		return "", nil, errors.New("наблюдение нужно запустить в рабочей копии указанного запуска")
	}
	if part.CriticalStep() != "" || len(part.Paths) == 0 {
		return "", nil, errors.New("проверьте A3 и пути части через next")
	}
	files, warnings, err := gitcheck.ScopeFingerprints(run.Root, part.Paths)
	if err != nil || len(warnings) > 0 {
		return "", nil, errors.New("не все рабочие файлы удалось проверить, передача приостановлена")
	}
	var progress []letter
	for _, l := range s.Data.Letters {
		if l.Task != t.ID || l.Private == nil || *l.Private {
			continue
		}
		if !l.Obsolete && len(l.Options) > 0 && l.Answer == "" {
			return "", nil, errors.New("задача ожидает ответа, проверьте next")
		}
		progress = append(progress, l)
	}
	// Exclude the global revision and the offer itself: neither implies work on this part.
	return delivery.Fingerprint([]any{t.ID, run, part, work, paths, files, progress, w.checks}), work, nil
}

// Read activity fields omitted from the compact CLI binding from the same snapshot.
func (w *HandoffWatch) Snapshot(ctx context.Context, c deskclient.Client) (state, error) {
	var raw json.RawMessage
	var s state
	if err := c.Request(ctx, "GET", deskclient.SummaryStateOptions(0, false).QueryPath(), nil, &raw); err != nil {
		return s, err
	}
	var meta struct {
		Data struct {
			Tasks []struct {
				Runs []struct {
					ID     int64
					Mode   string          `json:"session_mode"`
					Checks json.RawMessage `json:"check_outcomes"`
					Guard  json.RawMessage `json:"test_guard"`
				}
			}
		}
	}
	if json.Unmarshal(raw, &s) != nil || s.Data.Rev < 1 || json.Unmarshal(raw, &meta) != nil {
		return s, errors.New("нет снимка запуска")
	}
	s.FilterCriticalLinks()
	for _, t := range meta.Data.Tasks {
		for _, r := range t.Runs {
			if r.ID == w.run {
				if (w.offer || w.accept) && r.Mode != "standard" {
					return s, errors.New("автопередача доступна только для обычных запусков")
				}
				w.checks = delivery.Fingerprint(r)
				return s, nil
			}
		}
	}
	return s, errors.New("запуск завершён или недоступен")
}
