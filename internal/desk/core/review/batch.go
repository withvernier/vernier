// Package review validates review requests against immutable snapshots.
package review

import (
	"encoding/json"
	"strings"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
)

const MaxBatchDecisions = 24

type batchSnapshot struct {
	Tasks   []batchSnapshotTask   `json:"tasks"`
	Letters []batchSnapshotLetter `json:"letters"`
}

type batchSnapshotTask struct {
	ID           string                `json:"id"`
	Repo         string                `json:"repo"`
	ClosedStatus string                `json:"closed_status"`
	Parts        []batchSnapshotPart   `json:"parts"`
	History      []batchSnapshotReview `json:"history"`
}

type batchSnapshotPart struct {
	Key      string                 `json:"key"`
	State    string                 `json:"state"`
	Request  int64                  `json:"request"`
	Critical *batchSnapshotCritical `json:"critical"`
}

type batchSnapshotCritical struct {
	Letter int64  `json:"letter"`
	Status string `json:"status"`
}

type batchSnapshotReview struct {
	ID          int64           `json:"id"`
	Key         string          `json:"key"`
	Decision    string          `json:"decision"`
	Publication json.RawMessage `json:"publication"`
}

type batchSnapshotLetter struct {
	ID       int64           `json:"id"`
	Critical json.RawMessage `json:"critical"`
}

type batchReviewCandidate struct {
	task                batchSnapshotTask
	part                batchSnapshotPart
	review              *batchSnapshotReview
	taskHasOpenCritical bool
}

func PrepareBatch(c action.Command) ([]action.PartDecision, error) {
	if len(c.Decisions) == 0 || len(c.Decisions) > MaxBatchDecisions {
		return nil, deskkit.Problem("Выберите от 1 до 24 результатов для пакетного решения")
	}
	if c.Publish || c.Issue != "" || c.JiraBody != "" {
		return nil, deskkit.Problem("Публикацию в Jira нужно подтвердить отдельно")
	}
	if c.SHA != "" || c.Branch != "" || c.Repo != "" {
		return nil, deskkit.Problem("Слияние в Git выполняется отдельным действием")
	}
	seen := make(map[int64]struct{}, len(c.Decisions))
	cleaned := make([]action.PartDecision, 0, len(c.Decisions))
	for _, d := range c.Decisions {
		if d.Publish {
			return nil, deskkit.Problem("Публикацию в Jira нужно подтвердить отдельно")
		}
		if d.ID <= 0 || (d.Verdict != "approve" && d.Verdict != "return") {
			return nil, deskkit.Problem("Проверьте решение по каждой части")
		}
		if _, dup := seen[d.ID]; dup {
			return nil, deskkit.Stale
		}
		seen[d.ID] = struct{}{}
		if d.Verdict != "return" && len(d.DiffComments) > 0 {
			return nil, deskkit.Problem("Построчные комментарии к diff указываются только при возврате результата")
		}
		reason := ""
		if d.Verdict == "return" {
			reason = strings.TrimSpace(d.Reason)
			if reason == "" && len(d.DiffComments) == 0 {
				return nil, deskkit.Problem("Укажите, что доработать")
			}
		}
		cleaned = append(cleaned, action.PartDecision{
			ID:           d.ID,
			Task:         strings.TrimSpace(d.Task),
			Verdict:      d.Verdict,
			Reason:       reason,
			DiffComments: d.DiffComments,
		})
	}
	return cleaned, nil
}

type Batch struct {
	candidates      map[int64]batchReviewCandidate
	criticalLetters map[int64]bool
}

// ParseBatch uses the snapshot read by the caller inside the review transaction.
func ParseBatch(raw json.RawMessage) (*Batch, error) {
	var snap batchSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}

	criticalLetters := make(map[int64]bool)
	for _, l := range snap.Letters {
		if len(l.Critical) > 0 && string(l.Critical) != "null" {
			criticalLetters[l.ID] = true
		}
	}
	candidates := make(map[int64]batchReviewCandidate)
	for _, t := range snap.Tasks {
		taskHasOpenCritical := false
		for _, p := range t.Parts {
			if p.Critical != nil && (p.Critical.Status == "pending" || p.Critical.Status == "unauthorized") {
				taskHasOpenCritical = true
				break
			}
		}
		reviewByID := make(map[int64]*batchSnapshotReview, len(t.History))
		for i := range t.History {
			reviewByID[t.History[i].ID] = &t.History[i]
		}
		for _, p := range t.Parts {
			if p.Request <= 0 {
				continue
			}
			candidates[p.Request] = batchReviewCandidate{
				task:                t,
				part:                p,
				review:              reviewByID[p.Request],
				taskHasOpenCritical: taskHasOpenCritical,
			}
		}
	}
	return &Batch{candidates: candidates, criticalLetters: criticalLetters}, nil
}

// Target identifies the task and part whose live gate and risk still need checking.
type Target struct{ TaskID, Part, Repo string }

func (b *Batch) Target(d action.PartDecision) (Target, error) {
	if b.criticalLetters[d.ID] {
		return Target{}, deskkit.Problem("Критическое изменение A3 нельзя принять в пакете")
	}
	cand, ok := b.candidates[d.ID]
	if !ok || cand.task.ClosedStatus != "" || cand.part.State != "review" {
		return Target{}, deskkit.Stale
	}
	if cand.review == nil || cand.review.Key != cand.part.Key || cand.review.Decision != "" {
		return Target{}, deskkit.Stale
	}
	if d.Task != "" && d.Task != cand.task.ID {
		return Target{}, deskkit.Stale
	}
	if len(cand.review.Publication) > 0 && string(cand.review.Publication) != "null" {
		return Target{}, deskkit.Problem("Публикацию в Jira нужно подтвердить отдельно")
	}
	if cand.part.Critical != nil || cand.taskHasOpenCritical {
		return Target{}, deskkit.Problem("Элемент с критическим изменением A3 нельзя принять в пакете")
	}
	return Target{TaskID: cand.task.ID, Part: cand.part.Key, Repo: cand.task.Repo}, nil
}
