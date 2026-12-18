package agentcli

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type questionImpact struct {
	Task   string `json:"task"`
	Option string `json:"option,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type unblockedTask struct {
	Task   string `json:"task"`
	TaskID string `json:"task_id,omitempty"`
	Title  string `json:"title"`
	Reason string `json:"reason,omitempty"`
}

type optionUnblocks struct {
	Option string          `json:"option"`
	Count  int             `json:"count"`
	Tasks  []unblockedTask `json:"tasks"`
}

type decisionUnblocks struct {
	Count           int              `json:"count"`
	DependsOnOption bool             `json:"depends_on_option,omitempty"`
	Tasks           []unblockedTask  `json:"tasks"`
	ByOption        []optionUnblocks `json:"by_option,omitempty"`
}

type affectSpec struct {
	taskRef string
	option  string
	reason  string
}

func parseAffectsFlag(raw string) (affectSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return affectSpec{}, errors.New("укажите задачу в виде VRN-N[=Вариант][:Причина]")
	}
	eqIdx := strings.IndexByte(raw, '=')
	colonIdx := strings.IndexByte(raw, ':')

	var spec affectSpec
	switch {
	case eqIdx < 0 && colonIdx < 0:
		spec.taskRef = raw
	case eqIdx >= 0 && (colonIdx < 0 || eqIdx < colonIdx):
		spec.taskRef = strings.TrimSpace(raw[:eqIdx])
		rest := raw[eqIdx+1:]
		if c := strings.IndexByte(rest, ':'); c >= 0 {
			spec.option = strings.TrimSpace(rest[:c])
			spec.reason = strings.TrimSpace(rest[c+1:])
		} else {
			spec.option = strings.TrimSpace(rest)
		}
		if spec.option == "" {
			return affectSpec{}, errors.New("укажите непустой вариант после '=' в -affects")
		}
	default:
		spec.taskRef = strings.TrimSpace(raw[:colonIdx])
		spec.reason = strings.TrimSpace(raw[colonIdx+1:])
	}
	if !taskKey.MatchString(spec.taskRef) {
		return affectSpec{}, errors.New("укажите номер задачи в виде VRN-N в -affects")
	}
	if strings.ContainsAny(spec.option, "\r\n") || utf8.RuneCountInString(spec.option) > 120 {
		return affectSpec{}, errors.New("вариант в -affects должен быть одной строкой до 120 символов")
	}
	if strings.ContainsAny(spec.reason, "\r\n") || utf8.RuneCountInString(spec.reason) > 240 {
		return affectSpec{}, errors.New("причина в -affects должна быть одной строкой до 240 символов")
	}
	return spec, nil
}

func resolveAffects(s state, specs []affectSpec, options []string) ([]questionImpact, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	type pair struct{ taskID, option string }
	seen := map[pair]bool{}
	out := make([]questionImpact, 0, len(specs))
	for _, spec := range specs {
		target, err := s.lookup(spec.taskRef)
		if err != nil {
			return nil, fmt.Errorf("задача %s из -affects не найдена", spec.taskRef)
		}
		if target.Kind != "work" {
			return nil, fmt.Errorf("задача %s в -affects должна быть рабочей", spec.taskRef)
		}
		if spec.option != "" && !slices.Contains(options, spec.option) {
			return nil, fmt.Errorf("вариант %q из -affects не входит в список -option", spec.option)
		}
		k := pair{target.ID, spec.option}
		if seen[k] {
			return nil, fmt.Errorf("повторяющаяся связь -affects для %s", spec.taskRef)
		}
		seen[k] = true
		out = append(out, questionImpact{
			Task:   target.ID,
			Option: spec.option,
			Reason: spec.reason,
		})
	}
	return out, nil
}

func unblocksLabel(count int) string {
	if count <= 0 {
		return ""
	}
	mod10 := count % 10
	mod100 := count % 100
	switch {
	case mod10 == 1 && mod100 != 11:
		return fmt.Sprintf("Ждёт %d задача", count)
	case mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14):
		return fmt.Sprintf("Ждут %d задачи", count)
	default:
		return fmt.Sprintf("Ждут %d задач", count)
	}
}

func (c client) taskLink(taskCode string, tasksByID map[string]task, taskID string) string {
	if t, ok := tasksByID[taskID]; ok && t.Number > 0 {
		return c.link("task", t.Number)
	}
	if num, err := strconv.ParseInt(strings.TrimPrefix(taskCode, "VRN-"), 10, 64); err == nil && num > 0 {
		return c.link("task", num)
	}
	return ""
}

func (c client) formatUnblockedTasks(list []unblockedTask, tasksByID map[string]task) []object {
	out := make([]object, 0, len(list))
	for _, u := range list {
		item := object{
			"task":  u.Task,
			"title": u.Title,
		}
		if url := c.taskLink(u.Task, tasksByID, u.TaskID); url != "" {
			item["url"] = url
		}
		if u.Reason != "" {
			item["reason"] = u.Reason
		}
		out = append(out, item)
	}
	return out
}

func (c client) briefDecisions(s state) []object {
	tasksByID := make(map[string]task, len(s.Data.Tasks))
	for _, t := range s.Data.Tasks {
		tasksByID[t.ID] = t
	}

	type entry struct {
		count int
		id    int64
		key   string
		row   object
	}
	entries := []entry{}

	addDecision := func(key, kind, url, title, taskRef, partKey string, id int64) {
		info := s.Unblocks[key]
		row := object{
			"key":            key,
			"kind":           kind,
			"url":            url,
			"title":          title,
			"unblocks_count": info.Count,
			"unblocks":       c.formatUnblockedTasks(info.Tasks, tasksByID),
		}
		if taskRef != "" {
			row["task"] = taskRef
		}
		if partKey != "" {
			row["part"] = partKey
		}
		if label := unblocksLabel(info.Count); label != "" {
			row["unblocks_label"] = label
		}
		if info.DependsOnOption && len(info.ByOption) > 0 {
			row["depends_on_option"] = true
			opts := make([]object, 0, len(info.ByOption))
			for _, opt := range info.ByOption {
				optRow := object{
					"option": opt.Option,
					"count":  opt.Count,
					"tasks":  c.formatUnblockedTasks(opt.Tasks, tasksByID),
				}
				if label := unblocksLabel(opt.Count); label != "" {
					optRow["label"] = label
				}
				opts = append(opts, optRow)
			}
			row["by_option"] = opts
		}
		entries = append(entries, entry{count: info.Count, id: id, key: key, row: row})
	}

	for _, l := range s.Data.Letters {
		if l.Private == nil || *l.Private || l.Obsolete {
			continue
		}
		key := fmt.Sprintf("msg-%d", l.ID)
		taskRef := ""
		if t, ok := tasksByID[l.Task]; ok {
			taskRef = t.key()
		}
		switch {
		case l.Critical != nil:
			if l.Critical.Verdict != "" || !l.Critical.Allowed {
				continue
			}
			addDecision(key, "critical", c.link("msg", l.ID), l.Title, taskRef, l.Critical.Part, l.ID)
		case len(l.Options) > 0 && l.Answer == "":
			addDecision(key, "question", c.link("msg", l.ID), l.Title, taskRef, "", l.ID)
		case l.Status == "pending":
			addDecision(key, "proposal", c.link("msg", l.ID), l.Title, taskRef, "", l.ID)
		}
	}

	for _, t := range s.Data.Tasks {
		if t.Kind == "group" || t.State == "evidence_complete" {
			continue
		}
		for _, r := range t.History {
			if r.Decision != "" || !t.current(r) {
				continue
			}
			kind := "plan"
			if r.Key != "" {
				kind = "result"
			}
			addDecision(fmt.Sprintf("review-%d", r.ID), kind, c.link("review", r.ID), t.Title, t.key(), r.Key, r.ID)
		}
	}

	slices.SortStableFunc(entries, func(a, b entry) int {
		if c := cmp.Compare(b.count, a.count); c != 0 {
			return c
		}
		if c := cmp.Compare(b.id, a.id); c != 0 {
			return c
		}
		return cmp.Compare(a.key, b.key)
	})

	decisions := make([]object, 0, len(entries))
	for _, e := range entries {
		decisions = append(decisions, e.row)
	}
	return decisions
}
