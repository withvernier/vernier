package transaction

import (
	"vernier/internal/desk/dbgen"
	"vernier/internal/jira"
)

func (w Work) attachComment(c Command, id int64) error {
	if w.Services.Jira == nil {
		return problem("Jira не подключена")
	}
	if err := jira.ValidateComment(c.Issue, c.JiraBody); err != nil {
		return problem(err.Error())
	}
	return dbgen.New(w.Tx).PubInsertJiraCommentDraft(w.Context, dbgen.PubInsertJiraCommentDraftParams{
		RequestID: id,
		Server:    w.Services.Jira.BaseURL(),
		Issue:     c.Issue,
		Body:      c.JiraBody,
	})
}

// A committed claim is never retried, even when the response was lost.
func (w Work) claimComment(id int64) error {
	if w.Services.Jira == nil {
		return problem("Jira не подключена")
	}
	_, err := dbgen.New(w.Tx).PubClaimJiraComment(w.Context, dbgen.PubClaimJiraCommentParams{
		RequestID: id,
		Server:    w.Services.Jira.BaseURL(),
	})
	return err
}
