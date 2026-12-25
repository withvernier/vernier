package transaction

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/mergediag"

	"github.com/jackc/pgx/v5"
)

type mergeReturnHistoryEntry struct {
	ID   int64  `json:"id"`
	Key  string `json:"key"`
	Ref  string `json:"ref"`
	Body string `json:"body"`
}

type mergeReturnCandidate struct {
	requestID   int64
	part        string
	sha         string
	artifactRef string
	subBody     string
}

func (w Work) applyReturnMerge(c Command, out *Result) (string, error) {
	if c.Publish {
		return "", problem("Для публикации нужна приемка результата")
	}
	taskRef := strings.TrimSpace(c.Task)
	partRef := strings.TrimSpace(c.Part)
	shaRef := strings.TrimSpace(c.SHA)
	if taskRef == "" && c.ID <= 0 && shaRef == "" {
		return "", problem("Укажите задачу или запрос на слияние")
	}
	body := strings.TrimSpace(c.Body)
	if body == "" {
		body = strings.TrimSpace(c.Reason)
	}
	if body == "" && len(c.DiffComments) == 0 {
		return "", problem("Укажите, что доработать")
	}

	taskID, partRef, err := w.ResolveReturnMergeTask(c, taskRef, partRef, shaRef)
	if err != nil {
		return "", err
	}
	target, err := w.selectReturnMergeTarget(taskID, c.ID, partRef, shaRef)
	if err != nil {
		return "", err
	}
	body, diffComments, err := w.prepareReturnDiffComments(target.requestID, body, c.DiffComments)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(body) == "" {
		return "", problem("Укажите, что доработать")
	}

	q := dbgen.New(w.Tx)
	planRev, err := q.RecheckGetApprovedPlanRev(w.Context, taskID)
	if err != nil {
		return "", err
	}
	commits, err := q.SubmitGetReviewCommits(w.Context, target.requestID)
	if err != nil {
		return "", err
	}
	if len(commits) == 0 || string(commits) == "null" {
		return "", stale
	}
	subBody := strings.TrimSpace(target.subBody)
	if subBody == "" {
		subBody = "Возвращено из очереди слияния"
	}
	artifactRef := strings.TrimSpace(target.artifactRef)
	if artifactRef == "" {
		artifactRef = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(subBody+"\x00"+target.sha)))
	}
	part := target.part
	newReqID, err := q.WorkInsertResultReviewRequest(w.Context, dbgen.WorkInsertResultReviewRequestParams{
		TaskID:      taskID,
		PlanRev:     planRev,
		Part:        &part,
		ArtifactRef: artifactRef,
		Commits:     commits,
		Reviewer:    defaultReviewAssignee(),
		RequestedBy: currentActorID(w.Context),
	})
	if err != nil {
		return "", err
	}
	if err := q.WorkInsertSubmission(w.Context, dbgen.WorkInsertSubmissionParams{
		RequestID: newReqID,
		Body:      subBody,
	}); err != nil {
		return "", err
	}
	if err := w.copyOrBuildReviewGitSnapshot(target.requestID, newReqID, commits); err != nil {
		return "", err
	}
	if l4Diag, ok, l4Err := w.linkLatestL4DiagnosticArtifact(target.requestID, newReqID); l4Err != nil {
		return "", l4Err
	} else if ok {
		body = enrichReturnMergeBodyWithL4(body, l4Diag)
	}
	if err := w.decide(newReqID, "return", body); err != nil {
		return "", err
	}
	if len(diffComments) > 0 {
		if err := w.saveDiffComments(newReqID, diffComments, c.Sender); err != nil {
			return "", err
		}
	}
	out.Request = newReqID
	return taskID, nil
}

func (w Work) ResolveReturnMergeTask(c Command, taskRef, partRef, shaRef string) (string, string, error) {
	q := dbgen.New(w.Tx)
	var reqTaskID, reqPart string
	if c.ID > 0 {
		rows, err := q.RecheckListApprovedReviewRequests(w.Context, []int64{c.ID})
		if err != nil {
			return "", "", err
		}
		if len(rows) == 0 || rows[0].Part == "" {
			return "", "", stale
		}
		reqTaskID, reqPart = rows[0].TaskID, rows[0].Part
	}
	lookupRef := taskRef
	if lookupRef == "" {
		lookupRef = reqTaskID
	}
	if lookupRef == "" {
		repoKey := strings.TrimSpace(c.Repo)
		if repoKey == "" && w.Services != nil {
			repoKey = w.Services.Project
		}
		if w.Services == nil {
			return "", "", stale
		}
		repo, ok := w.Services.Repos[repoKey]
		if !ok {
			return "", "", stale
		}
		targetBranch := w.Services.ActiveBranch()
		if targetBranch == "" {
			targetBranch = repo.Branch
		}
		rows, err := q.MergeListPendingRequestsByCommits(w.Context, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo:    repo.Key,
			Branch:  targetBranch,
			Commits: []string{shaRef},
		})
		if err != nil {
			return "", "", err
		}
		if len(rows) == 0 && targetBranch != repo.Branch {
			rows, err = q.MergeListPendingRequestsByCommits(w.Context, dbgen.MergeListPendingRequestsByCommitsParams{
				Repo:    repo.Key,
				Branch:  repo.Branch,
				Commits: []string{shaRef},
			})
			if err != nil {
				return "", "", err
			}
		}
		if len(rows) == 0 {
			return "", "", stale
		}
		firstTask := rows[0].TaskID
		for _, r := range rows[1:] {
			if r.TaskID != firstTask {
				return "", "", problem("Укажите задачу или запрос для возврата из очереди слияния")
			}
		}
		lookupRef = firstTask
	}
	taskID, _, kind, workState, closedStatus, err := w.resolveTaskForClose(lookupRef, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", stale
	}
	if err != nil {
		return "", "", err
	}
	if kind != "work" || closedStatus != "" || (workState != "merge_due" && workState != "checks_due") {
		return "", "", stale
	}
	if reqTaskID != "" && reqTaskID != taskID {
		return "", "", stale
	}
	if partRef != "" && reqPart != "" && partRef != reqPart {
		return "", "", stale
	}
	if partRef == "" {
		partRef = reqPart
	}
	return taskID, partRef, nil
}

func (w Work) selectReturnMergeTarget(taskID string, reqID int64, partRef, shaRef string) (mergeReturnCandidate, error) {
	q := dbgen.New(w.Tx)
	items, err := q.WorkListMergeDueItems(w.Context, taskID)
	if err != nil {
		return mergeReturnCandidate{}, err
	}
	if len(items) == 0 {
		checksItems, cErr := q.WorkListChecksDueReturnItems(w.Context, taskID)
		if cErr != nil {
			return mergeReturnCandidate{}, cErr
		}
		for _, ci := range checksItems {
			items = append(items, dbgen.WorkListMergeDueItemsRow{
				RequestID: ci.RequestID,
				Repo:      ci.Repo,
				Sha:       ci.Sha,
			})
		}
	}
	if len(items) == 0 {
		return mergeReturnCandidate{}, stale
	}
	historyByID, err := w.readMergeReturnHistory(taskID)
	if err != nil {
		return mergeReturnCandidate{}, err
	}
	var matched []mergeReturnCandidate
	for _, it := range items {
		h, ok := historyByID[it.RequestID]
		if !ok || h.Key == "" {
			continue
		}
		if reqID > 0 && it.RequestID != reqID {
			continue
		}
		if partRef != "" && h.Key != partRef {
			continue
		}
		if shaRef != "" && !strings.EqualFold(it.Sha, shaRef) {
			continue
		}
		matched = append(matched, mergeReturnCandidate{
			requestID:   it.RequestID,
			part:        h.Key,
			sha:         it.Sha,
			artifactRef: h.Ref,
			subBody:     h.Body,
		})
	}
	if len(matched) == 0 {
		return mergeReturnCandidate{}, stale
	}
	if len(matched) > 1 {
		return mergeReturnCandidate{}, problem("Укажите часть или запрос для возврата из очереди слияния")
	}
	return matched[0], nil
}

func (w Work) readMergeReturnHistory(taskID string) (map[int64]mergeReturnHistoryEntry, error) {
	rows, err := dbgen.New(w.Tx).WorkListTaskReviewHistorySummary(w.Context, taskID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]mergeReturnHistoryEntry, len(rows))
	for _, r := range rows {
		out[r.ID] = mergeReturnHistoryEntry{
			ID:   r.ID,
			Key:  r.PartKey,
			Ref:  r.ArtifactRef,
			Body: r.Body,
		}
	}
	return out, nil
}

func (w Work) linkLatestL4DiagnosticArtifact(sourceReqID, newReqID int64) (mergediag.Diagnostic, bool, error) {
	q := dbgen.New(w.Tx)
	rows, err := q.ReviewArtifactListByRequest(w.Context, sourceReqID)
	if err != nil {
		return mergediag.Diagnostic{}, false, err
	}
	var latest *dbgen.ReviewArtifactListByRequestRow
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].GroupKey == l4ArtifactGroupKey && rows[i].Provenance == "harness_captured" {
			latest = &rows[i]
			break
		}
	}
	if latest == nil {
		return mergediag.Diagnostic{}, false, nil
	}
	contentRow, err := q.ReviewArtifactGetContent(w.Context, latest.ID)
	if err != nil {
		return mergediag.Diagnostic{}, false, err
	}
	linked, err := q.ReviewArtifactInsert(w.Context, dbgen.ReviewArtifactInsertParams{
		RequestID:  newReqID,
		RunID:      latest.RunID,
		TaskKey:    latest.TaskKey,
		PartKey:    latest.PartKey,
		TreeSha:    latest.TreeSha,
		Kind:       latest.Kind,
		Provenance: latest.Provenance,
		Caption:    latest.Caption,
		GroupKey:   latest.GroupKey,
		Variant:    latest.Variant,
		MediaType:  latest.MediaType,
		SizeBytes:  latest.SizeBytes,
		BlobSha256: latest.BlobSha256,
	})
	if err != nil {
		return mergediag.Diagnostic{}, false, err
	}
	diag, ok := mergediag.ParseLog(string(contentRow.Data))
	if !ok {
		return mergediag.Diagnostic{}, false, nil
	}
	if linked.ID > 0 {
		diag.ArtifactID = linked.ID
		diag.ArtifactURL = fmt.Sprintf("/api/review-artifacts/%d/content", linked.ID)
	}
	return diag, true, nil
}

func enrichReturnMergeBodyWithL4(body string, diag mergediag.Diagnostic) string {
	if diag.Code == "" {
		return body
	}
	hasStructured := strings.Contains(body, diag.Code) &&
		(diag.TreeSHA == "" || strings.Contains(body, diag.TreeSHA))
	if hasStructured {
		if diag.ArtifactID > 0 && !strings.Contains(body, "artifact_id=") && !strings.Contains(body, "/api/review-artifacts/") {
			return fmt.Sprintf("%s\nЛог: artifact_id=%d (%s).", body, diag.ArtifactID, diag.ArtifactURL)
		}
		return body
	}
	summary := diag.Format()
	if strings.TrimSpace(body) == "" {
		return summary
	}
	return body + "\n\n" + summary
}
