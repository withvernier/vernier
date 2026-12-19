package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type knowledgeCandidate struct {
	Number int
	Plan   int64
	SHA    string
	Bundle openspec.Bundle
}

// Run after the git_proof transaction, also on startup when there is no new merge.
func (a *App) refreshKnowledge(ctx context.Context) error {
	repo, ok := a.repos[a.project]
	if !ok || a.project == "" {
		return nil
	}
	q := dbgen.New(a.db)
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return err
	}
	pending, err := loadPendingKnowledgeCandidates(ctx, q, repo.Key, repo.Branch)
	if err != nil || len(pending) == 0 {
		return err
	}
	head, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return err
	}
	files, err := repo.Documents(ctx, head, func(p string) bool {
		return openspec.IsDocument(p) || strings.HasPrefix(p, "docs/diagrams/")
	}, "openspec/architecture.yaml", "openspec/specs", "docs/adr", "docs/diagrams/README.md", "docs/diagrams/atlas.html", "docs/diagrams/03-execution.md")
	if err != nil {
		return err
	}

	var checked []knowledgeCandidate
	byPlan := make(map[int64][]string)
	for _, c := range pending {
		if repo.Contains(ctx, c.SHA, head) {
			checked = append(checked, c)
			byPlan[c.Plan] = append(byPlan[c.Plan], c.SHA)
		}
	}
	if len(checked) == 0 {
		return ctx.Err()
	}
	activeChanges, err := activeChangeDirs(ctx, repo, head, checked)
	if err != nil {
		return err
	}
	sections, publishedByPlan, err := describeKnowledgeGaps(checked, byPlan, files, activeChanges)
	if err != nil {
		return err
	}
	// Discard the analysis if Git moved during the read. A new tick will retry.
	if current, err := repo.Head(ctx, repo.Branch); err != nil || current != head {
		return err
	}
	var (
		nextRev   int64
		letterID  *int64
		committed bool
	)
	err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		tq := dbgen.New(tx)
		w := work{ctx, tx, a}
		now, err := tq.LockDeskRevForUpdate(ctx)
		if err != nil || now != rev {
			return err
		}
		letterID = nil
		if len(sections) > 0 {
			body := fmt.Sprintf("Проверено в %s на %s.\n\n%s\n\nДокументы и статусы ADR пока не изменены.", repo.Branch, head, strings.Join(sections, "\n\n"))
			id, err := w.upsertKnowledgeRefreshLetter(repo.Key, repo.Branch, body)
			if err != nil {
				return err
			}
			letterID = &id
		}
		for _, c := range checked {
			if err := tq.RefreshInsertKnowledgeReviewed(ctx, dbgen.RefreshInsertKnowledgeReviewedParams{
				Repo:           repo.Key,
				Branch:         repo.Branch,
				ReviewedCommit: c.SHA,
				ChangeName:     c.Bundle.Change,
				ObservedHead:   head,
				LetterID:       letterID,
			}); err != nil {
				return err
			}
		}
		committed = true
		if letterID == nil {
			return nil
		}
		nextRev, err = tq.BumpDeskRev(ctx)
		return err
	})
	if err == nil && committed {
		a.recordKnowledgeRefreshFacts(checked, publishedByPlan, head, letterID)
	}
	if err == nil && nextRev > 0 {
		ev := StreamEvent{Rev: nextRev, Kind: "mail"}
		if letterID != nil {
			ev.Letter = *letterID
		}
		a.publishEvent(ev)
	}
	return err
}

func loadPendingKnowledgeCandidates(ctx context.Context, q *dbgen.Queries, repoKey, branch string) ([]knowledgeCandidate, error) {
	rows, err := q.RefreshListPendingKnowledge(ctx, dbgen.RefreshListPendingKnowledgeParams{
		Repo:   repoKey,
		Branch: branch,
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	pending := make([]knowledgeCandidate, 0, len(rows))
	for _, r := range rows {
		var bundle openspec.Bundle
		if err := json.Unmarshal(r.Bundle, &bundle); err != nil {
			return nil, err
		}
		pending = append(pending, knowledgeCandidate{
			Number: int(r.Number),
			Plan:   r.PlanID,
			SHA:    r.ReviewedCommit,
			Bundle: bundle,
		})
	}
	return pending, nil
}

func activeChangeDirs(ctx context.Context, repo gitcheck.Repository, head string, checked []knowledgeCandidate) (map[string]bool, error) {
	active := make(map[string]bool)
	seen := make(map[string]bool)
	var dirs []string
	for _, c := range checked {
		slug := strings.TrimSpace(c.Bundle.Change)
		if slug == "" || slug == "archive" || slug == "." || slug == ".." || strings.ContainsAny(slug, `/\`) {
			continue
		}
		if !seen[slug] {
			seen[slug] = true
			dirs = append(dirs, "openspec/changes/"+slug)
		}
	}
	if len(dirs) == 0 {
		return active, nil
	}
	_, err := repo.Documents(ctx, head, func(p string) bool {
		rest, ok := strings.CutPrefix(p, "openspec/changes/")
		if !ok {
			return false
		}
		slug, _, hasSlash := strings.Cut(rest, "/")
		if hasSlash && slug != "" && slug != "archive" {
			active[slug] = true
		}
		return false
	}, dirs...)
	if err != nil {
		return nil, err
	}
	return active, nil
}

func describeKnowledgeGaps(checked []knowledgeCandidate, byPlan map[int64][]string, files map[string]string, activeChanges map[string]bool) ([]string, map[int64]bool, error) {
	var changes, sections, readyToArchive []string
	archiveReadySeen := make(map[string]bool)
	publishedByPlan := make(map[int64]bool, len(byPlan))
	for _, c := range checked {
		commits, ok := byPlan[c.Plan]
		if !ok {
			continue
		}
		delete(byPlan, c.Plan)
		gaps, err := openspec.KnowledgeGaps(c.Bundle, files)
		if err != nil {
			return nil, nil, err
		}
		slug := strings.TrimSpace(c.Bundle.Change)
		unarchived := slug != "" && activeChanges[slug]
		changes = append(changes, c.Bundle.Change)
		if len(gaps) > 0 {
			publishedByPlan[c.Plan] = false
			lines := append([]string(nil), gaps...)
			if unarchived {
				lines = append(lines, fmt.Sprintf("После переноса требований выполните архивацию: vrn agent spec archive %s", slug))
			}
			sections = append(sections, fmt.Sprintf("VRN-%d · план #%d · %s\nopenspec/changes/%s\n%s", c.Number, c.Plan, strings.Join(commits, ", "), c.Bundle.Change, strings.Join(lines, "\n")))
			continue
		}
		if unarchived && !archiveReadySeen[slug] {
			publishedByPlan[c.Plan] = false
			archiveReadySeen[slug] = true
			readyToArchive = append(readyToArchive, fmt.Sprintf(
				"VRN-%d · план #%d · %s\nopenspec/changes/%s — требования уже перенесены, каталог ещё не в openspec/changes/archive/\nПроверьте: vrn agent spec archive %s --dry-run\nАрхивируйте: vrn agent spec archive %s",
				c.Number, c.Plan, strings.Join(commits, ", "), slug, slug, slug,
			))
			continue
		}
		publishedByPlan[c.Plan] = !unarchived
	}
	if len(readyToArchive) > 0 {
		sections = append(sections, "Готово к архивации\n"+strings.Join(readyToArchive, "\n\n"))
	}
	if warnings := openspec.GuideWarnings(files, changes); len(warnings) > 0 {
		sections = append(sections, "Руководства\n"+strings.Join(warnings, "\n"))
	}
	return sections, publishedByPlan, nil
}

func (a *App) recordKnowledgeRefreshFacts(checked []knowledgeCandidate, publishedByPlan map[int64]bool, head string, letterID *int64) {
	now := time.Now().UTC()
	store := a.completionStore()
	var letterVal int64
	if letterID != nil {
		letterVal = *letterID
	}
	for _, c := range checked {
		taskKey := fmt.Sprintf("VRN-%d", c.Number)
		revLabel := specRevisionLabel(c.Bundle.Change, c.Plan)
		if publishedByPlan[c.Plan] {
			store.RecordSpecFact(taskKey, c.Plan, c.SHA, SpecPublicationFact{
				Status:       SpecFactPublished,
				Revision:     revLabel,
				PublishedSHA: head,
				ReviewedSHA:  c.SHA,
				Change:       c.Bundle.Change,
				RequestID:    c.Plan,
				CanAutoRetry: false,
				UpdatedAt:    &now,
			})
			continue
		}
		store.RecordSpecFact(taskKey, c.Plan, c.SHA, SpecPublicationFact{
			Status:       SpecFactNeedsUpdate,
			Revision:     revLabel,
			ReviewedSHA:  c.SHA,
			Change:       c.Bundle.Change,
			RequestID:    c.Plan,
			LetterID:     letterVal,
			CanAutoRetry: false,
			UpdatedAt:    &now,
		})
	}
}

const knowledgeRefreshTitle = "Обновить знания проекта после слияния"

// The desk revision lock serializes selection and creation of a knowledge thread.
func (w work) upsertKnowledgeRefreshLetter(repo, branch, body string) (int64, error) {
	q := dbgen.New(w.Tx)
	var parentID int64
	var threadKey, taskID string
	found, err := q.RefreshFindKnowledgeLetterThread(w.Context, dbgen.RefreshFindKnowledgeLetterThreadParams{
		Title:  knowledgeRefreshTitle,
		Repo:   repo,
		Branch: branch,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if err == nil {
		parentID = found.ID
		threadKey = found.ThreadKey
		taskID = found.TaskID
	}

	status := "pending"
	if parentID == 0 {
		body += "\n\nПроверьте, какие требования и связи нужно перенести в документацию проекта."
	} else if taskID != "" {
		status = "linked"
	} else {
		status = "dismissed"
	}
	id, err := q.RefreshInsertKnowledgeLetter(w.Context, dbgen.RefreshInsertKnowledgeLetterParams{
		Title:     knowledgeRefreshTitle,
		Body:      body,
		Status:    status,
		ThreadKey: threadKey,
	})
	if err != nil {
		return 0, err
	}
	if err := w.insertMessageProvenance(id, provenanceInput{
		Channel:            "system",
		SenderKind:         "agent",
		IngressPrincipalID: "system:knowledge",
		Integrity:          "trusted",
		Confidentiality:    "public",
	}); err != nil {
		return 0, err
	}
	if taskID != "" {
		if err := q.RefreshInsertMessageTask(w.Context, dbgen.RefreshInsertMessageTaskParams{
			MessageID: id,
			TaskID:    taskID,
		}); err != nil {
			return 0, err
		}
	}
	if parentID != 0 {
		if err := q.RefreshInsertReply(w.Context, dbgen.RefreshInsertReplyParams{
			LetterID: id,
			ParentID: parentID,
		}); err != nil {
			return 0, err
		}
	}
	return id, nil
}
