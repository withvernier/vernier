package desk

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"vernier/internal/desk/dbgen"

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

func (w work) applyReturnMerge(c Command, out *actionResult) (string, error) {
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

	taskID, partRef, err := w.resolveReturnMergeTask(c, taskRef, partRef, shaRef)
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

func (w work) resolveReturnMergeTask(c Command, taskRef, partRef, shaRef string) (string, string, error) {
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
		if repoKey == "" && w.app != nil {
			repoKey = w.app.project
		}
		if w.app == nil {
			return "", "", stale
		}
		repo, ok := w.app.repos[repoKey]
		if !ok {
			return "", "", stale
		}
		targetBranch := w.app.activeBranch()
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
	if kind != "work" || closedStatus != "" || workState != "merge_due" {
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

func (w work) selectReturnMergeTarget(taskID string, reqID int64, partRef, shaRef string) (mergeReturnCandidate, error) {
	items, err := dbgen.New(w.Tx).WorkListMergeDueItems(w.Context, taskID)
	if err != nil {
		return mergeReturnCandidate{}, err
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

func (w work) readMergeReturnHistory(taskID string) (map[int64]mergeReturnHistoryEntry, error) {
	var raw json.RawMessage
	if err := w.QueryRow(w.Context, stateQuery).Scan(&raw); err != nil {
		return nil, err
	}
	var snap struct {
		Tasks []struct {
			ID      string                    `json:"id"`
			History []mergeReturnHistoryEntry `json:"history"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	out := make(map[int64]mergeReturnHistoryEntry)
	for _, t := range snap.Tasks {
		if t.ID != taskID {
			continue
		}
		for _, h := range t.History {
			out[h.ID] = h
		}
		break
	}
	return out, nil
}

func (w work) linkLatestL4DiagnosticArtifact(sourceReqID, newReqID int64) (mergeCheckDiagnostic, bool, error) {
	q := dbgen.New(w.Tx)
	rows, err := q.ReviewArtifactListByRequest(w.Context, sourceReqID)
	if err != nil {
		return mergeCheckDiagnostic{}, false, err
	}
	var latest *dbgen.ReviewArtifactListByRequestRow
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].GroupKey == l4ArtifactGroupKey && rows[i].Provenance == "harness_captured" {
			latest = &rows[i]
			break
		}
	}
	if latest == nil {
		return mergeCheckDiagnostic{}, false, nil
	}
	contentRow, err := q.ReviewArtifactGetContent(w.Context, latest.ID)
	if err != nil {
		return mergeCheckDiagnostic{}, false, err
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
		return mergeCheckDiagnostic{}, false, err
	}
	diag, ok := parseL4ArtifactDiagnostic(string(contentRow.Data), linked.ID)
	if !ok {
		return mergeCheckDiagnostic{}, false, nil
	}
	return diag, true, nil
}

func parseL4ArtifactDiagnostic(raw string, artifactID int64) (mergeCheckDiagnostic, bool) {
	var d mergeCheckDiagnostic
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "--- output ---" {
			break
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "code":
			d.Code = val
		case "scenario":
			d.Scenario = val
		case "command":
			d.Command = val
		case "check":
			if idxStr, totStr, hasSlash := strings.Cut(val, "/"); hasSlash {
				if idx, err := strconv.Atoi(strings.TrimSpace(idxStr)); err == nil {
					d.Index = idx
				}
				if tot, err := strconv.Atoi(strings.TrimSpace(totStr)); err == nil {
					d.Total = tot
				}
			}
		case "exit_code":
			if code, err := strconv.Atoi(val); err == nil {
				d.ExitCode = code
			}
		case "commit_sha":
			d.CommitSHA = val
		case "tree_sha":
			d.TreeSHA = val
		case "first_failure":
			d.FirstFailure = val
		case "dirty_files":
			if val != "" {
				d.DirtyFiles = normalizeDirtyFiles(strings.Split(val, ","))
			}
		}
	}
	if d.Code == "" {
		return mergeCheckDiagnostic{}, false
	}
	if artifactID > 0 {
		d.ArtifactID = artifactID
		d.ArtifactURL = fmt.Sprintf("/api/review-artifacts/%d/content", artifactID)
	}
	return d, true
}

func enrichReturnMergeBodyWithL4(body string, diag mergeCheckDiagnostic) string {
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
	summary := formatMergeCheckDiagnostic(diag)
	if strings.TrimSpace(body) == "" {
		return summary
	}
	return body + "\n\n" + summary
}
