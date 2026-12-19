package transaction

import (
	"context"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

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

func (w Work) checkCandidate(c Command, r gitcheck.Repository, scope []string, submitting bool) error {
	parts, err := merge.LoadPendingParts(w.Context, dbgen.New(w.Tx), r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return err
	}
	if pf := ActionPreflightFromContext(w.Context); pf.matchesCandidate(c, r.Key, scope, submitting) {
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
