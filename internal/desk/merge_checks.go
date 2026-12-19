package desk

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type mergeSuite = merge.Suite

type mergePart = merge.Part
type mergeReview = merge.Review

// Resolve before deduplication so each part has to prove its own scenarios.
func integrationSuite(ctx context.Context, repo gitcheck.Repository, plan gitcheck.Integration, data json.RawMessage) (mergeSuite, error) {
	return merge.IntegrationSuite(ctx, repo, plan.TargetHead, []gitcheck.Integration{plan}, data, false)
}

// batchIntegrationSuite resolves mandatory merge checks across all branches in a batch
// and runs `git diff --check <targetHead> HEAD --` so every branch in the chain is verified.
func batchIntegrationSuite(ctx context.Context, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, data json.RawMessage) (mergeSuite, error) {
	return merge.IntegrationSuite(ctx, repo, targetHead, plans, data, true)
}

type preparedMerge struct {
	plan     gitcheck.Integration
	suite    mergeSuite
	verified gitcheck.VerifiedIntegration
	ffProof  gitcheck.IntegrationProof
	hasPlan  bool
}

func verifyFastForwardSuite(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, data json.RawMessage) (mergeSuite, gitcheck.IntegrationProof, error) {
	var emptyProof gitcheck.IntegrationProof
	suite, err := integrationSuite(ctx, repo, p, data)
	if err != nil {
		return mergeSuite{}, emptyProof, err
	}
	proof, err := suite.FastForwardProof(ctx, repo, p, emptyProof)
	if err != nil {
		return mergeSuite{}, emptyProof, mergeProblem(err)
	}
	return suite, proof, nil
}

const (
	l4CodeMissingCmd  = mergediag.MissingCmd
	l4CodeCheckFailed = mergediag.CheckFailed
	l4CodeDirtyEval   = mergediag.DirtyEval

	l4ArtifactGroupKey       = "l4-merge-check"
	l4ArtifactPersistTimeout = 5 * time.Second
)

type mergeCheckError = merge.CheckError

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

func limitMergeArtifact(log, caption string) (string, string) {
	return mergediag.LimitLog(log), mergediag.SingleLine(caption, artifacts.MaxCaptionRunes)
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
	reqID, taskKey, partKey := merge.ResolveArtifactScope(data, repo.Key, p)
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

	dto, status, errMsg := a.reviewArtifacts().Persist(persistCtx, artifacts.Input{
		RequestID:        reqID,
		TaskKey:          taskKey,
		PartKey:          partKey,
		TreeSHA:          treeSHA,
		Kind:             "command_log",
		Provenance:       "harness_captured",
		Caption:          mce.Diagnostic.ArtifactCaption(artifacts.MaxCaptionRunes),
		Data:             []byte(mce.Diagnostic.ArtifactLog()),
		ApplyMergeLimits: limitMergeArtifact,
		GroupKey:         l4ArtifactGroupKey,
		MediaType:        "text/plain",
	})
	if status != http.StatusOK || dto.ID <= 0 {
		log.Printf("Не удалось сохранить review_artifact для сбоя A4 (%d): %s", status, errMsg)
		return err
	}
	cloned := *mce
	cloned.Diagnostic.ArtifactID = dto.ID
	cloned.Diagnostic.ArtifactURL = dto.ContentURL
	return &cloned
}

func isValidHexSHA40(s string) bool { return merge.ValidSHA(s) }

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	return merge.RunReadOnlyGit(ctx, dir, args...)
}
func candidateFromCommand(c Command) merge.Candidate {
	return merge.Candidate{Task: c.Task, Part: c.Part, Branch: c.Branch, SHA: c.SHA, Action: c.Action}
}

func preflightCandidate(ctx context.Context, q *dbgen.Queries, c Command, r gitcheck.Repository, scope []string, submitting bool) (gitcheck.Divergence, string, error) {
	parts, err := merge.LoadPendingParts(ctx, q, r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return gitcheck.Divergence{}, "", err
	}
	digest := merge.PendingPartsDigest(parts)
	d, err := merge.EvaluateCandidate(ctx, candidateFromCommand(c), r, scope, parts, submitting)
	return d, digest, err
}

func (w work) checkCandidate(c Command, r gitcheck.Repository, scope []string, submitting bool) error {
	parts, err := merge.LoadPendingParts(w.Context, dbgen.New(w.Tx), r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return err
	}
	if pf := actionPreflightFromContext(w.Context); pf.matchesCandidate(c, r.Key, scope, submitting) {
		if pf.candDigest == merge.PendingPartsDigest(parts) {
			if pf.candErr != nil {
				return pf.candErr
			}
			if !r.StillCurrent(w.Context, pf.candDiv) {
				return stale
			}
			return nil
		}
	}
	_, err = merge.EvaluateCandidate(w.Context, candidateFromCommand(c), r, scope, parts, submitting)
	return err
}
