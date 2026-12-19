package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/mergediag"
	"vernier/internal/gitcheck"
)

const (
	l4CodeMissingCmd  = mergediag.MissingCmd
	l4CodeCheckFailed = mergediag.CheckFailed
	l4CodeDirtyEval   = mergediag.DirtyEval

	l4ArtifactGroupKey       = "l4-merge-check"
	l4ArtifactPersistTimeout = 5 * time.Second
)

type mergeCheckError struct {
	Diagnostic mergediag.Diagnostic
}

func (e *mergeCheckError) Error() string {
	if e == nil {
		return ""
	}
	return e.Diagnostic.Format()
}

func (e *mergeCheckError) Unwrap() error {
	if e == nil {
		return nil
	}
	return problem(e.Error())
}

func mergeProblem(err error) error {
	if err == nil {
		return nil
	}
	var mce *mergeCheckError
	if errors.As(err, &mce) {
		return err
	}
	var p problem
	if errors.As(err, &p) {
		return err
	}
	return problem(err.Error())
}

func newMissingMergeCheckError(scenario string) error {
	return &mergeCheckError{
		Diagnostic: mergediag.Diagnostic{
			Code:     l4CodeMissingCmd,
			Scenario: strings.TrimSpace(scenario),
		},
	}
}

func resolveMergeArtifactScope(data json.RawMessage, repoKey string, p gitcheck.Integration) (reqID int64, taskKey, partKey string) {
	if len(data) == 0 {
		return 0, "", ""
	}
	var snap struct {
		Tasks []struct {
			Number int `json:"number"`
			Parts  []struct {
				Key     string            `json:"key"`
				Request int64             `json:"request"`
				Commits map[string]string `json:"commits"`
			} `json:"parts"`
		} `json:"tasks"`
	}
	if json.Unmarshal(data, &snap) != nil {
		return 0, "", ""
	}
	commitSet := make(map[string]struct{}, len(p.Commits)+1)
	for _, c := range p.Commits {
		if c != "" {
			commitSet[c] = struct{}{}
		}
	}
	if p.SHA != "" {
		commitSet[p.SHA] = struct{}{}
	}
	for _, task := range snap.Tasks {
		for _, part := range task.Parts {
			sha := part.Commits[repoKey]
			if sha == "" || part.Request <= 0 {
				continue
			}
			if _, ok := commitSet[sha]; !ok {
				continue
			}
			tKey := ""
			if task.Number > 0 {
				tKey = fmt.Sprintf("VRN-%d", task.Number)
			}
			if sha == p.SHA {
				return part.Request, tKey, part.Key
			}
			if reqID == 0 {
				reqID, taskKey, partKey = part.Request, tKey, part.Key
			}
		}
	}
	return reqID, taskKey, partKey
}

func (a *App) attachMergeFailureArtifact(
	ctx context.Context,
	repo gitcheck.Repository,
	p gitcheck.Integration,
	data json.RawMessage,
	err error,
) error {
	if err == nil || a == nil || a.db == nil {
		return err
	}
	var mce *mergeCheckError
	if !errors.As(err, &mce) || mce.Diagnostic.ArtifactID > 0 || !mce.Diagnostic.HasArtifact() {
		return err
	}
	treeSHA := strings.ToLower(strings.TrimSpace(mce.Diagnostic.TreeSHA))
	if !isValidHexSHA40(treeSHA) {
		return err
	}
	reqID, taskKey, partKey := resolveMergeArtifactScope(data, repo.Key, p)
	if reqID == 0 && len(p.Commits) > 0 {
		qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l4ArtifactPersistTimeout)
		rows, qErr := dbgen.New(a.db).MergeListPendingRequestsByCommits(qCtx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo:    repo.Key,
			Branch:  repo.Branch,
			Commits: p.Commits,
		})
		cancel()
		if qErr == nil && len(rows) > 0 {
			reqID = rows[0].RequestID
		}
	}
	if reqID == 0 && (taskKey == "" || partKey == "") {
		return err
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l4ArtifactPersistTimeout)
	defer cancel()

	rawLog := mce.Diagnostic.ArtifactLog()
	scrubbed, scrubErr := scrubArtifactText(persistCtx, rawLog, false)
	if scrubErr != nil {
		log.Printf("Не удалось очистить лог A4 перед сохранением артефакта: %v", scrubErr)
		return err
	}
	scrubbed = mergediag.LimitLog(scrubbed)
	caption := mce.Diagnostic.ArtifactCaption(reviewArtifactMaxCaptionRunes)
	if scrubbedCaption, capErr := scrubArtifactText(persistCtx, caption, false); capErr == nil {
		caption = mergediag.SingleLine(scrubbedCaption, reviewArtifactMaxCaptionRunes)
	}
	dto, status, errMsg := a.persistReviewArtifact(persistCtx, validatedArtifactInput{
		requestID:  reqID,
		taskKey:    taskKey,
		partKey:    partKey,
		treeSHA:    treeSHA,
		kind:       "command_log",
		provenance: "harness_captured",
		caption:    caption,
		groupKey:   l4ArtifactGroupKey,
		mediaType:  "text/plain",
	}, []byte(scrubbed))
	if status != http.StatusOK || dto.ID <= 0 {
		log.Printf("Не удалось сохранить review_artifact для сбоя A4 (%d): %s", status, errMsg)
		return err
	}
	cloned := *mce
	cloned.Diagnostic.ArtifactID = dto.ID
	cloned.Diagnostic.ArtifactURL = dto.ContentURL
	return &cloned
}
