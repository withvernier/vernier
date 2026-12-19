package mail

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"vernier/internal/desk/core/action"
)

type UnblockedTask struct {
	Task   string `json:"task"`
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	Reason string `json:"reason,omitempty"`
}

type OptionUnblocks struct {
	Option string          `json:"option"`
	Count  int             `json:"count"`
	Tasks  []UnblockedTask `json:"tasks"`
}

type DecisionUnblocks struct {
	Count           int              `json:"count"`
	DependsOnOption bool             `json:"depends_on_option,omitempty"`
	Tasks           []UnblockedTask  `json:"tasks"`
	ByOption        []OptionUnblocks `json:"by_option,omitempty"`
}

type UnblockSnapshot struct {
	Tasks   []UnblockTask   `json:"tasks"`
	Letters []UnblockLetter `json:"letters"`
}

type UnblockTask struct {
	ID      string          `json:"id"`
	Title   string          `json:"title"`
	Kind    string          `json:"kind"`
	Number  int             `json:"number"`
	Repo    string          `json:"repo"`
	Branch  string          `json:"branch"`
	State   string          `json:"state"`
	Plan    int             `json:"plan"`
	Request int64           `json:"request"`
	Verdict string          `json:"verdict"`
	Parts   []unblockPart   `json:"parts"`
	History []unblockReview `json:"history"`
}

type unblockPart struct {
	Key      string   `json:"key"`
	State    string   `json:"state"`
	Request  int64    `json:"request"`
	Due      []string `json:"due"`
	Critical *struct {
		Letter int64  `json:"letter"`
		Status string `json:"status"`
	} `json:"critical"`
}

type unblockReview struct {
	ID       int64  `json:"id"`
	Plan     int    `json:"plan"`
	Key      string `json:"key"`
	Decision string `json:"decision"`
}

type UnblockLetter struct {
	ID       int64                   `json:"id"`
	Title    string                  `json:"title"`
	Status   string                  `json:"status"`
	Task     string                  `json:"task"`
	Private  bool                    `json:"private"`
	Imported bool                    `json:"imported"`
	Obsolete bool                    `json:"obsolete"`
	Options  []string                `json:"options"`
	Answer   string                  `json:"answer"`
	Impacts  []action.QuestionImpact `json:"impacts"`
	Critical *struct {
		Part    string `json:"part"`
		Plan    int    `json:"plan"`
		Allowed bool   `json:"allowed"`
		Verdict string `json:"verdict"`
	} `json:"critical"`
}

func (t UnblockTask) eligible() bool {
	return t.Kind == "work" &&
		t.State != "evidence_complete" &&
		t.State != "merge_due" &&
		t.State != "checks_due"
}

func msgKey(id int64) string    { return "msg-" + strconv.FormatInt(id, 10) }
func reviewKey(id int64) string { return "review-" + strconv.FormatInt(id, 10) }
func taskCode(number int) string {
	return "VRN-" + strconv.Itoa(number)
}

func ComputeUnblocks(data json.RawMessage) map[string]DecisionUnblocks {
	out := map[string]DecisionUnblocks{}
	var snap UnblockSnapshot
	if len(data) == 0 || json.Unmarshal(data, &snap) != nil {
		return out
	}

	index := indexBlockers(snap)
	for _, l := range snap.Letters {
		if l.Private || l.Obsolete {
			continue
		}
		key := msgKey(l.ID)
		switch {
		case l.Critical != nil:
			if l.Critical.Allowed && l.Critical.Verdict == "" {
				reason := fmt.Sprintf("Согласование A3 для %s снимает последнее препятствие", l.Critical.Part)
				out[key] = index.approval(index.tasks[l.Task], key, "Подтвердить", reason)
			}
		case len(l.Options) > 0 && l.Answer == "":
			out[key] = index.question(key, l)
		case !l.Imported && l.Status == "pending" && len(l.Options) == 0:
			out[key] = noUnblocks()
		}
	}
	for _, t := range snap.Tasks {
		if t.eligible() {
			index.addReviews(t, out)
		}
	}
	return out
}

// Collect all blockers before evaluating any decision, regardless of mailbox order.
type unblockIndex struct {
	tasks    map[string]*UnblockTask
	blockers map[string]map[string]bool
}

func indexBlockers(snap UnblockSnapshot) unblockIndex {
	idx := unblockIndex{
		tasks:    make(map[string]*UnblockTask, len(snap.Tasks)),
		blockers: make(map[string]map[string]bool),
	}
	for i := range snap.Tasks {
		t := &snap.Tasks[i]
		idx.tasks[t.ID] = t
	}
	for _, t := range snap.Tasks {
		if t.eligible() {
			idx.blockReviews(t)
		}
	}
	for _, l := range snap.Letters {
		if !l.Private && !l.Obsolete {
			idx.blockLetter(l)
		}
	}
	return idx
}

func (idx unblockIndex) block(id, key string) {
	t := idx.tasks[id]
	if t == nil || !t.eligible() {
		return
	}
	if idx.blockers[id] == nil {
		idx.blockers[id] = make(map[string]bool)
	}
	idx.blockers[id][key] = true
}

func (idx unblockIndex) otherBlocker(id, key string) bool {
	keys := idx.blockers[id]
	return len(keys) > 1 || (len(keys) == 1 && !keys[key])
}

func (idx unblockIndex) blockReviews(t UnblockTask) {
	if t.State == "plan_review" {
		key := "plan_review:" + t.ID
		for _, r := range t.History {
			if r.Key == "" && r.Decision == "" && r.ID == t.Request && r.Plan == t.Plan {
				key = reviewKey(r.ID)
				break
			}
		}
		idx.block(t.ID, key)
	}
	if t.Verdict != "approve" {
		return
	}
	for _, p := range t.Parts {
		if p.State == "review" && p.Request > 0 {
			idx.block(t.ID, reviewKey(p.Request))
		}
		if gate := p.Critical; gate != nil && gate.Status != "approved" {
			if gate.Status == "pending" && gate.Letter > 0 {
				idx.block(t.ID, msgKey(gate.Letter))
			} else {
				idx.block(t.ID, "critical_gate:"+t.ID+":"+p.Key)
			}
		}
	}
}

func (idx unblockIndex) blockLetter(l UnblockLetter) {
	key := msgKey(l.ID)
	if l.Critical != nil && l.Critical.Verdict == "" {
		if !l.Critical.Allowed {
			key = "critical_unauthorized:" + key
		}
		if l.Task != "" {
			idx.block(l.Task, key)
		}
		return
	}
	if len(l.Options) == 0 || l.Answer != "" {
		return
	}
	if l.Task != "" {
		idx.block(l.Task, key)
	}
	for _, imp := range l.Impacts {
		if imp.Task != "" {
			idx.block(imp.Task, key)
		}
	}
}

func (t UnblockTask) item(reason string) UnblockedTask {
	return UnblockedTask{Task: taskCode(t.Number), TaskID: t.ID, Title: t.Title, Reason: reason}
}

func noUnblocks() DecisionUnblocks {
	return DecisionUnblocks{Tasks: []UnblockedTask{}}
}

func (idx unblockIndex) approval(t *UnblockTask, key, option, reason string) DecisionUnblocks {
	if t == nil || !t.eligible() || idx.otherBlocker(t.ID, key) {
		return noUnblocks()
	}
	item := t.item(reason)
	return DecisionUnblocks{
		Count:           1,
		DependsOnOption: true,
		Tasks:           []UnblockedTask{item},
		ByOption: []OptionUnblocks{
			{Option: option, Count: 1, Tasks: []UnblockedTask{item}},
			{Option: "Вернуть на доработку", Tasks: []UnblockedTask{}},
		},
	}
}

func (idx unblockIndex) addReviews(t UnblockTask, out map[string]DecisionUnblocks) {
	for _, r := range t.History {
		if r.Decision != "" || r.Plan != t.Plan {
			continue
		}
		key := reviewKey(r.ID)
		if r.Key == "" {
			if r.ID == t.Request {
				out[key] = idx.approval(&t, key, "Утвердить план", "Утверждение плана позволяет начать работу")
			}
			continue
		}
		if t.Verdict != "approve" {
			continue
		}
		found, othersAccepted := false, true
		for _, p := range t.Parts {
			if p.Key == r.Key {
				found = found || p.Request == r.ID
			} else if p.State != "accepted" {
				othersAccepted = false
			}
		}
		if !found {
			continue
		}
		// The final result of a Git task still needs a merge.
		if (t.Repo != "" && othersAccepted) || idx.otherBlocker(t.ID, key) {
			out[key] = noUnblocks()
			continue
		}
		item := t.item(fmt.Sprintf("Приёмка %s снимает ожидание проверки", r.Key))
		out[key] = DecisionUnblocks{Count: 1, Tasks: []UnblockedTask{item}}
	}
}

func (idx unblockIndex) sortTasks(tasks []UnblockedTask) {
	slices.SortFunc(tasks, func(a, b UnblockedTask) int {
		if c := cmp.Compare(idx.tasks[a.TaskID].Number, idx.tasks[b.TaskID].Number); c != 0 {
			return c
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
}

func (idx unblockIndex) question(key string, l UnblockLetter) DecisionUnblocks {
	const waiting = "Ждёт ответа на уточнение"
	common := map[string]string{}
	specific := map[string][]action.QuestionImpact{}
	primaryHasImpact := false
	for _, imp := range l.Impacts {
		if imp.Task == "" {
			continue
		}
		if imp.Task == l.Task {
			primaryHasImpact = true
		}
		if imp.Option == "" {
			common[imp.Task] = cmp.Or(imp.Reason, waiting)
		} else {
			specific[imp.Option] = append(specific[imp.Option], imp)
		}
	}
	if l.Task != "" && !primaryHasImpact {
		common[l.Task] = waiting
	}

	options := make([]OptionUnblocks, 0, len(l.Options))
	for _, opt := range l.Options {
		reasons := common
		if impacts := specific[opt]; len(impacts) > 0 {
			reasons = maps.Clone(common)
			for _, imp := range impacts {
				reasons[imp.Task] = cmp.Or(imp.Reason, reasons[imp.Task], waiting)
			}
		}
		tasks := make([]UnblockedTask, 0, len(reasons))
		for id, reason := range reasons {
			t := idx.tasks[id]
			if t != nil && t.eligible() && !idx.otherBlocker(id, key) {
				tasks = append(tasks, t.item(reason))
			}
		}
		idx.sortTasks(tasks)
		options = append(options, OptionUnblocks{Option: opt, Count: len(tasks), Tasks: tasks})
	}
	return idx.summarizeOptions(options)
}

func (idx unblockIndex) summarizeOptions(options []OptionUnblocks) DecisionUnblocks {
	if len(options) == 0 {
		return noUnblocks()
	}
	first := options[0]
	varies := slices.ContainsFunc(options[1:], func(o OptionUnblocks) bool {
		return !slices.Equal(first.Tasks, o.Tasks)
	})
	if !varies {
		return DecisionUnblocks{Count: first.Count, Tasks: first.Tasks}
	}

	// The count is attainable with one answer. The list includes every possible task.
	seen := map[string]bool{}
	result := DecisionUnblocks{DependsOnOption: true, ByOption: options, Tasks: []UnblockedTask{}}
	for _, opt := range options {
		result.Count = max(result.Count, opt.Count)
		for _, item := range opt.Tasks {
			if !seen[item.TaskID] {
				seen[item.TaskID] = true
				result.Tasks = append(result.Tasks, item)
			}
		}
	}
	idx.sortTasks(result.Tasks)
	return result
}
