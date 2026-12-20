package mail

import (
	"encoding/json"
	"sort"
	"strings"
)

func projectStateData(raw json.RawMessage, opts StateOptions) (json.RawMessage, error) {
	summary := strings.EqualFold(strings.TrimSpace(opts.Mode), StateModeSummary)
	if len(raw) == 0 || (!summary && opts.ClosedLimit < 0 && opts.IncludeSources) {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	if !opts.IncludeSources {
		doc["sources"] = json.RawMessage("[]")
	}
	if rawTasks, ok := doc["tasks"]; ok && len(rawTasks) > 0 && string(rawTasks) != "null" {
		projectedTasks, err := projectStateTasks(rawTasks, summary, opts.ClosedLimit)
		if err != nil {
			return nil, err
		}
		doc["tasks"] = projectedTasks
	}
	return json.Marshal(doc)
}

type taskSortEntry struct {
	index      int
	updatedRev int64
	number     int64
}

func projectStateTasks(rawTasks json.RawMessage, summary bool, closedLimit int) (json.RawMessage, error) {
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal(rawTasks, &tasks); err != nil {
		return rawTasks, nil
	}
	keepClosed := selectKeptClosedIndices(tasks, closedLimit)
	out := make([]map[string]json.RawMessage, 0, len(tasks))
	for i, task := range tasks {
		if isClosedTaskJSON(task) && closedLimit >= 0 && !keepClosed[i] {
			continue
		}
		if summary {
			slimTaskPayload(task)
		}
		out = append(out, task)
	}
	return json.Marshal(out)
}

func selectKeptClosedIndices(tasks []map[string]json.RawMessage, closedLimit int) map[int]bool {
	if closedLimit <= 0 {
		return nil
	}
	var closed []taskSortEntry
	for i, task := range tasks {
		if !isClosedTaskJSON(task) {
			continue
		}
		closed = append(closed, taskSortEntry{
			index:      i,
			updatedRev: jsonInt64Field(task, "updated_rev"),
			number:     jsonInt64Field(task, "number"),
		})
	}
	sort.Slice(closed, func(i, j int) bool {
		if closed[i].updatedRev != closed[j].updatedRev {
			return closed[i].updatedRev > closed[j].updatedRev
		}
		return closed[i].number > closed[j].number
	})
	keep := make(map[int]bool, min(closedLimit, len(closed)))
	for i := 0; i < len(closed) && i < closedLimit; i++ {
		keep[closed[i].index] = true
	}
	return keep
}

func isClosedTaskJSON(task map[string]json.RawMessage) bool {
	if jsonStringField(task, "closed_status") != "" {
		return true
	}
	switch jsonStringField(task, "state") {
	case "evidence_complete", "cancelled", "superseded", "closed", "done", "merged":
		return true
	default:
		return false
	}
}

func slimTaskPayload(task map[string]json.RawMessage) {
	if rawHistory, ok := task["history"]; ok && len(rawHistory) > 0 && string(rawHistory) != "null" {
		if slimmed, changed := slimHistoryArray(rawHistory); changed {
			task["history"] = slimmed
		}
	}
	if rawParts, ok := task["parts"]; ok && len(rawParts) > 0 && string(rawParts) != "null" {
		if slimmed, changed := slimCheckOutcomeOwnerArray(rawParts); changed {
			task["parts"] = slimmed
		}
	}
	if rawRuns, ok := task["runs"]; ok && len(rawRuns) > 0 && string(rawRuns) != "null" {
		if slimmed, changed := slimCheckOutcomeOwnerArray(rawRuns); changed {
			task["runs"] = slimmed
		}
	}
}

func slimHistoryArray(raw json.RawMessage) (json.RawMessage, bool) {
	var history []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &history); err != nil {
		return raw, false
	}
	changed := false
	for _, entry := range history {
		if _, has := entry["openspec"]; has {
			delete(entry, "openspec")
			changed = true
		}
		if _, has := entry["spec"]; has {
			delete(entry, "spec")
			changed = true
		}
		if rawEv, has := entry["evidence"]; has && len(rawEv) > 0 && string(rawEv) != "null" {
			if slimEv, evChanged := slimEvidenceArray(rawEv); evChanged {
				entry["evidence"] = slimEv
				changed = true
			}
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(history)
	if err != nil {
		return raw, false
	}
	return out, true
}

func slimEvidenceArray(raw json.RawMessage) (json.RawMessage, bool) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw, false
	}
	changed := false
	for _, item := range items {
		if _, has := item["report"]; has {
			delete(item, "report")
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(items)
	if err != nil {
		return raw, false
	}
	return out, true
}

func slimCheckOutcomeOwnerArray(raw json.RawMessage) (json.RawMessage, bool) {
	var owners []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &owners); err != nil {
		return raw, false
	}
	changed := false
	for _, owner := range owners {
		rawOutcomes, has := owner["check_outcomes"]
		if !has || len(rawOutcomes) == 0 || string(rawOutcomes) == "null" {
			continue
		}
		var outcomes []map[string]json.RawMessage
		if err := json.Unmarshal(rawOutcomes, &outcomes); err != nil {
			continue
		}
		itemChanged := false
		for _, outcome := range outcomes {
			if _, hasExcerpt := outcome["output_excerpt"]; hasExcerpt {
				delete(outcome, "output_excerpt")
				itemChanged = true
			}
		}
		if itemChanged {
			if encoded, err := json.Marshal(outcomes); err == nil {
				owner["check_outcomes"] = encoded
				changed = true
			}
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(owners)
	if err != nil {
		return raw, false
	}
	return out, true
}

func jsonStringField(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func jsonInt64Field(obj map[string]json.RawMessage, key string) int64 {
	raw, ok := obj[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0
	}
	return n
}
