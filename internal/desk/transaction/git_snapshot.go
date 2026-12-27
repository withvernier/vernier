package transaction

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

var snapshotFullSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func (w Work) saveReviewGitSnapshot(c Command, requestID int64, repoKey string, repo gitcheck.Repository, commitTree string) error {
	if requestID <= 0 {
		return nil
	}
	resolvedRepo := strings.TrimSpace(repoKey)
	if resolvedRepo == "" {
		resolvedRepo = strings.TrimSpace(repo.Key)
	}
	headSHA := strings.ToLower(strings.TrimSpace(c.SHA))
	if resolvedRepo == "" || !snapshotFullSHAPattern.MatchString(headSHA) {
		return nil
	}
	q := dbgen.New(w.Tx)
	baseSHA := ""
	if c.Run > 0 {
		row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{
			ID:     c.Run,
			TaskID: c.Task,
			Part:   c.Part,
		})
		if err == nil {
			baseSHA = strings.ToLower(strings.TrimSpace(row.BaseSha))
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return w.persistReviewGitSnapshot(q, requestID, resolvedRepo, repo, baseSHA, headSHA, commitTree)
}

func (w Work) copyOrBuildReviewGitSnapshot(sourceReqID, newReqID int64, commitsJSON json.RawMessage) error {
	if newReqID <= 0 {
		return nil
	}
	q := dbgen.New(w.Tx)
	if sourceReqID > 0 {
		prev, err := q.ReviewGitSnapshotGet(w.Context, sourceReqID)
		if err == nil {
			blobs := prev.FileBlobs
			if len(blobs) == 0 || string(blobs) == "null" {
				blobs = json.RawMessage(`{}`)
			}
			return q.ReviewGitSnapshotInsert(w.Context, dbgen.ReviewGitSnapshotInsertParams{
				RequestID:   newReqID,
				Repo:        prev.Repo,
				BaseSha:     prev.BaseSha,
				BaseTreeSha: prev.BaseTreeSha,
				HeadSha:     prev.HeadSha,
				TreeSha:     prev.TreeSha,
				FileBlobs:   blobs,
			})
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if w.Services == nil {
		return nil
	}
	repoKey, headSHA := firstDeterministicFullCommit(commitsJSON)
	if repoKey == "" || !snapshotFullSHAPattern.MatchString(headSHA) {
		return nil
	}
	repo, ok := w.Services.Repos[repoKey]
	if !ok {
		return nil
	}
	baseSHA := ""
	if sourceReqID > 0 {
		runRow, err := q.AutonomyGetRunByRequest(w.Context, sourceReqID)
		if err == nil {
			baseSHA = strings.ToLower(strings.TrimSpace(runRow.BaseSha))
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return w.persistReviewGitSnapshot(q, newReqID, repoKey, repo, baseSHA, headSHA, "")
}

func (w Work) persistReviewGitSnapshot(
	q *dbgen.Queries,
	requestID int64,
	repoKey string,
	repo gitcheck.Repository,
	baseSHA, headSHA, commitTree string,
) error {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		repoKey = strings.TrimSpace(repo.Key)
	}
	headSHA = strings.ToLower(strings.TrimSpace(headSHA))
	if repoKey == "" || !snapshotFullSHAPattern.MatchString(headSHA) {
		return nil
	}
	treeSHA := strings.ToLower(strings.TrimSpace(commitTree))
	if !snapshotFullSHAPattern.MatchString(treeSHA) {
		resolvedTree, err := repo.CommitTreeSHA(w.Context, headSHA)
		if err != nil {
			return nil
		}
		treeSHA = strings.ToLower(strings.TrimSpace(resolvedTree))
		if !snapshotFullSHAPattern.MatchString(treeSHA) {
			return nil
		}
	}
	baseSHA = strings.ToLower(strings.TrimSpace(baseSHA))
	if !snapshotFullSHAPattern.MatchString(baseSHA) {
		baseSHA = ""
	}
	pf := ActionPreflightFromContext(w.Context)
	pfBlobsMatched := pf.matchesDiffBlobs(repoKey, baseSHA, headSHA)
	baseTreeSHA := ""
	if baseSHA != "" {
		if pfBlobsMatched && snapshotFullSHAPattern.MatchString(pf.baseTreeSHA) {
			baseTreeSHA = pf.baseTreeSHA
		} else if resolvedBaseTree, err := repo.CommitTreeSHA(w.Context, baseSHA); err == nil {
			resolvedBaseTree = strings.ToLower(strings.TrimSpace(resolvedBaseTree))
			if snapshotFullSHAPattern.MatchString(resolvedBaseTree) {
				baseTreeSHA = resolvedBaseTree
			}
		}
	}
	var blobs map[string]string
	var err error
	if pfBlobsMatched {
		blobs, err = pf.diffBlobs, pf.diffBlobsErr
	} else {
		blobs, err = repo.DiffFileBlobs(w.Context, baseSHA, headSHA)
	}
	if err != nil && baseSHA != "" {
		blobs, err = repo.DiffFileBlobs(w.Context, "", headSHA)
	}
	if err != nil || blobs == nil {
		blobs = map[string]string{}
	}
	blobsJSON, err := json.Marshal(blobs)
	if err != nil {
		return err
	}
	if len(blobsJSON) == 0 || blobsJSON[0] != '{' {
		blobsJSON = []byte(`{}`)
	}
	return q.ReviewGitSnapshotInsert(w.Context, dbgen.ReviewGitSnapshotInsertParams{
		RequestID:   requestID,
		Repo:        repoKey,
		BaseSha:     baseSHA,
		BaseTreeSha: baseTreeSHA,
		HeadSha:     headSHA,
		TreeSha:     treeSHA,
		FileBlobs:   json.RawMessage(blobsJSON),
	})
}

func firstDeterministicFullCommit(raw json.RawMessage) (string, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	var commits map[string]string
	if err := json.Unmarshal(raw, &commits); err != nil || len(commits) == 0 {
		return "", ""
	}
	keys := make([]string, 0, len(commits))
	for k := range commits {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		sha := strings.ToLower(strings.TrimSpace(commits[k]))
		if snapshotFullSHAPattern.MatchString(sha) {
			return strings.TrimSpace(k), sha
		}
	}
	return "", ""
}

func selectDeterministicCommitSHA(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var commits map[string]string
	if err := json.Unmarshal(raw, &commits); err != nil || len(commits) == 0 {
		return ""
	}
	keys := make([]string, 0, len(commits))
	for k := range commits {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		trimmed := strings.TrimSpace(commits[k])
		if diffCommentSHAPattern.MatchString(trimmed) {
			return trimmed
		}
	}
	return ""
}
