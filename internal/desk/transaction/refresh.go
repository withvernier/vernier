package transaction

import (
	"errors"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const KnowledgeRefreshTitle = "Обновить знания проекта после слияния"

// The desk revision lock serializes selection and creation of a knowledge thread.
func (w Work) UpsertKnowledgeRefreshLetter(repo, branch, body string) (int64, error) {
	q := dbgen.New(w.Tx)
	var parentID int64
	var threadKey, taskID string
	found, err := q.RefreshFindKnowledgeLetterThread(w.Context, dbgen.RefreshFindKnowledgeLetterThreadParams{
		Title:  KnowledgeRefreshTitle,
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
		Title:     KnowledgeRefreshTitle,
		Body:      body,
		Status:    status,
		ThreadKey: threadKey,
	})
	if err != nil {
		return 0, err
	}
	if err := w.insertMessageProvenance(id, ProvenanceInput{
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
