package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var depTaskNumberPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-([1-9][0-9]{0,17})(?::R[1-9][0-9]?)?$`)

func projectStateData(raw json.RawMessage, opts StateOptions) (json.RawMessage, error) {
	summary := strings.EqualFold(strings.TrimSpace(opts.Mode), StateModeSummary)
	if len(raw) == 0 || (!summary && opts.ClosedLimit < 0 && opts.IncludeSources && !opts.OmitLetterBodies) {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	if !opts.IncludeSources {
		doc["sources"] = json.RawMessage("[]")
	}
	var selectedTaskIDs map[string]bool
	if rawTasks, ok := doc["tasks"]; ok && len(rawTasks) > 0 && string(rawTasks) != "null" {
		projectedTasks, keptIDs, err := projectStateTasks(rawTasks, summary, opts.ClosedLimit)
		if err != nil {
			return nil, err
		}
		doc["tasks"] = projectedTasks
		selectedTaskIDs = keptIDs
	}
	if opts.ClosedLimit >= 0 || opts.OmitLetterBodies {
		if rawLetters, ok := doc["letters"]; ok && hasNonNullJSON(rawLetters) {
			if projectedLetters, changed := projectStateLetters(rawLetters, selectedTaskIDs, opts.ClosedLimit, opts.OmitLetterBodies); changed {
				doc["letters"] = projectedLetters
			}
		}
	}
	return json.Marshal(doc)
}

func omitLetterBodiesFromStateData(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	rawLetters, ok := doc["letters"]
	if !ok || !hasNonNullJSON(rawLetters) {
		return raw, nil
	}
	slimmed, changed := slimLettersArray(rawLetters)
	if !changed {
		return raw, nil
	}
	doc["letters"] = slimmed
	return json.Marshal(doc)
}

func slimLettersArray(raw json.RawMessage) (json.RawMessage, bool) {
	return projectStateLetters(raw, nil, -1, true)
}

func projectStateLetters(raw json.RawMessage, selectedTaskIDs map[string]bool, closedLimit int, omitBodies bool) (json.RawMessage, bool) {
	if closedLimit < 0 && !omitBodies {
		return raw, false
	}
	var letters []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &letters); err != nil {
		return raw, false
	}
	filterByTasks := closedLimit >= 0
	out := make([]map[string]json.RawMessage, 0, len(letters))
	changed := false
	for _, letter := range letters {
		if filterByTasks && !keepLetterInSummary(letter, selectedTaskIDs) {
			changed = true
			continue
		}
		if omitBodies {
			if _, has := letter["body"]; has {
				delete(letter, "body")
				changed = true
			}
		}
		out = append(out, letter)
	}
	if !changed {
		return raw, false
	}
	outBytes, err := json.Marshal(out)
	if err != nil {
		return raw, false
	}
	return outBytes, true
}

func keepLetterInSummary(letter map[string]json.RawMessage, selectedTaskIDs map[string]bool) bool {
	if jsonStringField(letter, "status") == "pending" {
		return true
	}
	taskID := jsonStringField(letter, "task")
	if taskID == "" {
		return true
	}
	return selectedTaskIDs[taskID]
}

type taskSortEntry struct {
	index      int
	updatedRev int64
	number     int64
}

func projectStateTasks(rawTasks json.RawMessage, summary bool, closedLimit int) (json.RawMessage, map[string]bool, error) {
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal(rawTasks, &tasks); err != nil {
		return rawTasks, nil, nil
	}
	keepClosed := selectKeptClosedIndices(tasks, closedLimit)
	var depNumbers map[int64]bool
	var keptIDs map[string]bool
	if closedLimit >= 0 {
		depNumbers = referencedClosedTaskNumbers(tasks)
		keptIDs = make(map[string]bool, len(tasks))
	}
	out := make([]map[string]json.RawMessage, 0, len(tasks))
	for i, task := range tasks {
		closed := isClosedTaskJSON(task)
		if closed && closedLimit >= 0 && !keepClosed[i] && !depNumbers[jsonInt64Field(task, "number")] {
			continue
		}
		if summary {
			slimTaskPayload(task, closed)
		}
		if keptIDs != nil {
			if id := jsonStringField(task, "id"); id != "" {
				keptIDs[id] = true
			}
		}
		out = append(out, task)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, nil, err
	}
	return encoded, keptIDs, nil
}

func referencedClosedTaskNumbers(tasks []map[string]json.RawMessage) map[int64]bool {
	var refs map[int64]bool
	for _, task := range tasks {
		if isClosedTaskJSON(task) {
			continue
		}
		rawParts, ok := task["parts"]
		if !ok || len(rawParts) == 0 || string(rawParts) == "null" {
			continue
		}
		var parts []struct {
			Depends []string `json:"depends"`
		}
		if err := json.Unmarshal(rawParts, &parts); err != nil {
			continue
		}
		for _, part := range parts {
			for _, rawDep := range part.Depends {
				m := depTaskNumberPattern.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(rawDep)))
				if len(m) != 2 {
					continue
				}
				num, err := strconv.ParseInt(m[1], 10, 64)
				if err != nil {
					continue
				}
				if refs == nil {
					refs = make(map[int64]bool)
				}
				refs[num] = true
			}
		}
	}
	return refs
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

func slimTaskPayload(task map[string]json.RawMessage, closed bool) {
	if rawHistory, ok := task["history"]; ok && len(rawHistory) > 0 && string(rawHistory) != "null" {
		if slimmed, changed := slimHistoryArray(rawHistory, closed); changed {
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

type slimOpenSpecFile struct {
	Path       string `json:"path"`
	BodySHA256 string `json:"body_sha256,omitempty"`
}

type rawOpenSpecFile struct {
	Path       string  `json:"path"`
	Body       *string `json:"body"`
	BodySHA256 string  `json:"body_sha256"`
}

type rawOpenSpecManifest struct {
	Change string            `json:"change"`
	Files  []rawOpenSpecFile `json:"files"`
}

type slimOpenSpecManifest struct {
	Change string             `json:"change"`
	Files  []slimOpenSpecFile `json:"files"`
}

func slimOpenSpecBundle(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var src rawOpenSpecManifest
	if err := json.Unmarshal(trimmed, &src); err != nil {
		return nil, false
	}
	files := make([]slimOpenSpecFile, len(src.Files))
	for i, f := range src.Files {
		sha := f.BodySHA256
		if f.Body != nil {
			sha = fmt.Sprintf("%x", sha256.Sum256([]byte(*f.Body)))
		}
		files[i] = slimOpenSpecFile{
			Path:       f.Path,
			BodySHA256: sha,
		}
	}
	manifest := slimOpenSpecManifest{
		Change: src.Change,
		Files:  files,
	}
	out, err := json.Marshal(manifest)
	if err != nil {
		return nil, false
	}
	return out, true
}

func slimHistoryArray(raw json.RawMessage, closed bool) (json.RawMessage, bool) {
	var history []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &history); err != nil {
		return raw, false
	}
	changed := false
	for _, entry := range history {
		if rawOS, has := entry["openspec"]; has {
			if closed {
				delete(entry, "openspec")
				changed = true
			} else if slimOS, ok := slimOpenSpecBundle(rawOS); ok {
				entry["openspec"] = slimOS
				changed = true
			} else {
				delete(entry, "openspec")
				changed = true
			}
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
