package schedule

import (
	"context"
	"errors"
	"os"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

// One serial assessment owns these probes for one repository, branch and
// acceptance map. Standalone queries use temporary, uncached previews.
type stackProbes struct {
	verified map[[2]string]bool
	previews map[previewKey]*stackPreview
}

type previewKey struct{ primary, extra string }

type stackPreview struct {
	repo        gitcheck.Repository
	head        string
	cleanTarget string
}

func newStackProbes() *stackProbes {
	return &stackProbes{verified: make(map[[2]string]bool), previews: make(map[previewKey]*stackPreview)}
}

func (p *stackProbes) close() {
	for _, preview := range p.previews {
		os.RemoveAll(preview.repo.Path)
	}
	clear(p.previews)
	clear(p.verified)
}

func (g *pendingGroup) verifyLineage(ctx context.Context, r gitcheck.Repository, target, sha string) bool {
	if ctx.Err() != nil {
		return false
	}
	key := [2]string{target, sha}
	if g.probes != nil && g.probes.verified[key] {
		return true
	}
	if r.VerifyAcceptedLineage(ctx, target, sha, g.accepted) != nil {
		return false
	}
	if g.probes != nil {
		g.probes.verified[key] = true
	}
	return true
}

func (p *stackProbes) withDiamondStack(ctx context.Context, repo gitcheck.Repository, sb *StackBase, check func(context.Context, *stackPreview) error) error {
	ctx, cancel := context.WithTimeout(ctx, gitcmd.DefaultTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	key := previewKey{sb.SHA, strings.Join(sb.ExtraParents, "\x00")}
	if p != nil {
		if preview := p.previews[key]; preview != nil {
			return check(ctx, preview)
		}
	}
	preview, err := newStackPreview(ctx, repo, sb)
	if err != nil {
		return err
	}
	if p == nil {
		defer os.RemoveAll(preview.repo.Path)
	} else {
		p.previews[key] = preview
	}
	return check(ctx, preview)
}

func (p *stackProbes) diamondStackClean(ctx context.Context, repo gitcheck.Repository, targetHead string, sb *StackBase) bool {
	return p.withDiamondStack(ctx, repo, sb, func(ctx context.Context, preview *stackPreview) error {
		if targetHead != "" && preview.cleanTarget == targetHead {
			return nil
		}
		d := preview.repo.CheckDivergence(ctx, targetHead, preview.head, preview.head)
		if d.Status != gitcheck.DivergenceSynced && d.Status != gitcheck.DivergenceNonFastForward {
			return errors.New("combined stack base does not merge cleanly with the target")
		}
		preview.cleanTarget = targetHead
		return nil
	}) == nil
}

func (p *stackProbes) checkStackPathDrift(ctx context.Context, repo gitcheck.Repository, sb *StackBase, paths []string, cache *gitcheck.PlanDriftCache) ([]gitcheck.PathDrift, error) {
	if len(sb.ExtraParents) == 0 {
		return repo.CheckPlanPathDriftWithCache(ctx, "", sb.SHA, paths, cache)
	}
	var drifts []gitcheck.PathDrift
	err := p.withDiamondStack(ctx, repo, sb, func(ctx context.Context, preview *stackPreview) error {
		var err error
		drifts, err = preview.repo.CheckPlanPathDriftWithCache(ctx, "", preview.head, paths, cache)
		return err
	})
	return drifts, err
}

func newAssessmentIndex(tasks []Task) PendingIndex {
	index := NewPendingIndex(tasks)
	for _, g := range index {
		g.probes = newStackProbes()
	}
	return index
}

func (idx PendingIndex) closeStackProbes() {
	for _, g := range idx {
		g.probes.close()
	}
}
