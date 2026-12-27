package deskclient

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

var prefixedTaskKeyCache sync.Map

func resolveTaskPrefix(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return defaultTaskPrefix, true
	}
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if !taskPrefixPattern.MatchString(norm) {
		return "", false
	}
	return norm, true
}

// TaskKeyForPrefix returns a cached regexp matching ^<PREFIX>-[1-9][0-9]*$ for the normalized prefix (default VRN).
func TaskKeyForPrefix(prefix string) *regexp.Regexp {
	norm := normalizeTaskPrefix(prefix)
	if cached, ok := prefixedTaskKeyCache.Load(norm); ok {
		return cached.(*regexp.Regexp)
	}
	compiled := regexp.MustCompile(`^` + norm + `-[1-9][0-9]*$`)
	actual, _ := prefixedTaskKeyCache.LoadOrStore(norm, compiled)
	return actual.(*regexp.Regexp)
}

// ValidTaskKey reports whether raw matches ^<PREFIX>-[1-9][0-9]*$ for prefix (defaulting empty prefix to VRN).
func ValidTaskKey(raw, prefix string) bool {
	norm, ok := resolveTaskPrefix(prefix)
	if !ok {
		return false
	}
	return TaskKeyForPrefix(norm).MatchString(strings.TrimSpace(raw))
}

// ParseTaskKeyNumber parses "<PREFIX>-<N>" for prefix (defaulting empty prefix to VRN) and returns N > 0.
func ParseTaskKeyNumber(raw, prefix string) (int64, bool) {
	norm, ok := resolveTaskPrefix(prefix)
	if !ok {
		return 0, false
	}
	trimmed := strings.TrimSpace(raw)
	if !TaskKeyForPrefix(norm).MatchString(trimmed) {
		return 0, false
	}
	num, err := strconv.ParseInt(strings.TrimPrefix(trimmed, norm+"-"), 10, 64)
	if err != nil || num <= 0 {
		return 0, false
	}
	return num, true
}

type AffectSpec struct {
	TaskRef string
	Option  string
	Reason  string
}

func ParseAffectsFlag(raw string) (AffectSpec, error) {
	return parseAffectsFlag(raw, "")
}

// ParseAffectsFlagForPrefix parses -affects and validates the task key strictly against taskPrefix (default VRN).
func ParseAffectsFlagForPrefix(raw, taskPrefix string) (AffectSpec, error) {
	norm, ok := resolveTaskPrefix(taskPrefix)
	if !ok {
		return AffectSpec{}, fmt.Errorf("некорректный префикс задачи %q", taskPrefix)
	}
	return parseAffectsFlag(raw, norm)
}

func parseAffectsFlag(raw, strictPrefix string) (AffectSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return AffectSpec{}, errors.New("укажите задачу в виде VRN-N[=Вариант][:Причина]")
	}
	eqIdx := strings.IndexByte(raw, '=')
	colonIdx := strings.IndexByte(raw, ':')

	var spec AffectSpec
	switch {
	case eqIdx < 0 && colonIdx < 0:
		spec.TaskRef = raw
	case eqIdx >= 0 && (colonIdx < 0 || eqIdx < colonIdx):
		spec.TaskRef = strings.TrimSpace(raw[:eqIdx])
		rest := raw[eqIdx+1:]
		if c := strings.IndexByte(rest, ':'); c >= 0 {
			spec.Option = strings.TrimSpace(rest[:c])
			spec.Reason = strings.TrimSpace(rest[c+1:])
		} else {
			spec.Option = strings.TrimSpace(rest)
		}
		if spec.Option == "" {
			return AffectSpec{}, errors.New("укажите непустой вариант после '=' в -affects")
		}
	default:
		spec.TaskRef = strings.TrimSpace(raw[:colonIdx])
		spec.Reason = strings.TrimSpace(raw[colonIdx+1:])
	}
	validRef := TaskKey.MatchString(spec.TaskRef)
	if strictPrefix != "" {
		validRef = TaskKeyForPrefix(strictPrefix).MatchString(spec.TaskRef)
	}
	if !validRef {
		return AffectSpec{}, errors.New("укажите номер задачи в виде VRN-N в -affects")
	}
	if strings.ContainsAny(spec.Option, "\r\n") || utf8.RuneCountInString(spec.Option) > 120 {
		return AffectSpec{}, errors.New("вариант в -affects должен быть одной строкой до 120 символов")
	}
	if strings.ContainsAny(spec.Reason, "\r\n") || utf8.RuneCountInString(spec.Reason) > 240 {
		return AffectSpec{}, errors.New("причина в -affects должна быть одной строкой до 240 символов")
	}
	return spec, nil
}

func ResolveAffects(s State, specs []AffectSpec, options []string) ([]QuestionImpact, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	type pair struct{ taskID, option string }
	seen := map[pair]bool{}
	out := make([]QuestionImpact, 0, len(specs))
	for _, spec := range specs {
		target, err := s.Lookup(spec.TaskRef)
		if err != nil {
			return nil, fmt.Errorf("задача %s из -affects не найдена", spec.TaskRef)
		}
		if target.Kind != "work" {
			return nil, fmt.Errorf("задача %s в -affects должна быть рабочей", spec.TaskRef)
		}
		if spec.Option != "" && !slices.Contains(options, spec.Option) {
			return nil, fmt.Errorf("вариант %q из -affects не входит в список -option", spec.Option)
		}
		k := pair{target.ID, spec.Option}
		if seen[k] {
			return nil, fmt.Errorf("повторяющаяся связь -affects для %s", spec.TaskRef)
		}
		seen[k] = true
		out = append(out, QuestionImpact{
			Task:   target.ID,
			Option: spec.Option,
			Reason: spec.Reason,
		})
	}
	return out, nil
}

func UnblocksLabel(count int) string {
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

func (c Client) taskLink(taskCode, taskPrefix string, tasksByID map[string]Task, taskID string) string {
	if t, ok := tasksByID[taskID]; ok && t.Number > 0 {
		return c.Link("task", t.Number)
	}
	if num, ok := ParseTaskKeyNumber(taskCode, taskPrefix); ok {
		return c.Link("task", num)
	}
	return ""
}

func (c Client) formatUnblockedTasks(list []UnblockedTask, taskPrefix string, tasksByID map[string]Task) []Object {
	out := make([]Object, 0, len(list))
	for _, u := range list {
		item := Object{
			"task":  u.Task,
			"title": u.Title,
		}
		if url := c.taskLink(u.Task, taskPrefix, tasksByID, u.TaskID); url != "" {
			item["url"] = url
		}
		if u.Reason != "" {
			item["reason"] = u.Reason
		}
		out = append(out, item)
	}
	return out
}

func (c Client) BriefDecisions(s State) []Object {
	tasksByID := make(map[string]Task, len(s.Data.Tasks))
	for _, t := range s.Data.Tasks {
		tasksByID[t.ID] = t
	}

	type entry struct {
		count int
		id    int64
		key   string
		row   Object
	}
	entries := []entry{}

	addDecision := func(key, kind, url, title, taskRef, partKey string, id int64) {
		info := s.Unblocks[key]
		row := Object{
			"key":            key,
			"kind":           kind,
			"url":            url,
			"title":          title,
			"unblocks_count": info.Count,
			"unblocks":       c.formatUnblockedTasks(info.Tasks, s.TaskPrefix, tasksByID),
		}
		if taskRef != "" {
			row["task"] = taskRef
		}
		if partKey != "" {
			row["part"] = partKey
		}
		if label := UnblocksLabel(info.Count); label != "" {
			row["unblocks_label"] = label
		}
		if info.DependsOnOption && len(info.ByOption) > 0 {
			row["depends_on_option"] = true
			opts := make([]Object, 0, len(info.ByOption))
			for _, opt := range info.ByOption {
				optRow := Object{
					"option": opt.Option,
					"count":  opt.Count,
					"tasks":  c.formatUnblockedTasks(opt.Tasks, s.TaskPrefix, tasksByID),
				}
				if label := UnblocksLabel(opt.Count); label != "" {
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
			taskRef = t.Key()
		}
		switch {
		case l.Critical != nil:
			if l.Critical.Verdict != "" || !l.Critical.Allowed {
				continue
			}
			addDecision(key, "critical", c.Link("msg", l.ID), l.Title, taskRef, l.Critical.Part, l.ID)
		case len(l.Options) > 0 && l.Answer == "":
			addDecision(key, "question", c.Link("msg", l.ID), l.Title, taskRef, "", l.ID)
		case l.Status == "pending":
			addDecision(key, "proposal", c.Link("msg", l.ID), l.Title, taskRef, "", l.ID)
		}
	}

	for _, t := range s.Data.Tasks {
		if t.Kind == "group" || t.State == "evidence_complete" {
			continue
		}
		for _, r := range t.History {
			if r.Decision != "" || !t.Current(r) {
				continue
			}
			kind := "plan"
			if r.Key != "" {
				kind = "result"
			}
			addDecision(fmt.Sprintf("review-%d", r.ID), kind, c.Link("review", r.ID), t.Title, t.Key(), r.Key, r.ID)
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

	decisions := make([]Object, 0, len(entries))
	for _, e := range entries {
		decisions = append(decisions, e.row)
	}
	return decisions
}
