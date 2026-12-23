package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

func buildDiamondStackBase(ctx context.Context, st *taskStackState, t Task, p PartSpec, required []stackCandidate) *StackBase {
	if len(required) < 2 || st.targetHead == "" {
		return nil
	}
	tips := requiredStackTips(ctx, st, required)
	if len(tips) < 2 {
		return nil
	}
	primary := tips[0]
	sb := buildStackBaseOnlineCached(ctx, st, t, p, primary.part, false)
	for _, tip := range tips[1:] {
		sb.ExtraParents = append(sb.ExtraParents, tip.sha)
	}
	// Match the order used by CheckBatchCompatibility.
	slices.Sort(sb.ExtraParents)
	if !diamondStackClean(ctx, st.repo, st.targetHead, sb) {
		return nil
	}
	slug := strings.ToLower(t.Key() + "-" + p.Key)
	for _, sha := range sb.ExtraParents {
		sb.Command += fmt.Sprintf(" && git -C .worktrees/%s merge --no-ff --no-edit %s", slug, sha)
	}
	sb.Hint = fmt.Sprintf("Create the worktree for %s from accepted part %s and merge the additional accepted parents. %s", p.Key, sb.Part, sb.Command)
	return sb
}

// requiredStackTips keeps one representative per SHA and drops ancestors
// already covered by another required tip. The highest part order leads.
func requiredStackTips(ctx context.Context, st *taskStackState, required []stackCandidate) []stackCandidate {
	ordered := slices.Clone(required)
	slices.SortFunc(ordered, func(a, b stackCandidate) int {
		if a.order != b.order {
			return b.order - a.order
		}
		return strings.Compare(a.part.Key, b.part.Key)
	})
	seen := make(map[string]bool, len(ordered))
	var tips []stackCandidate
	for _, cand := range ordered {
		if seen[cand.sha] {
			continue
		}
		seen[cand.sha] = true
		if slices.ContainsFunc(ordered, func(other stackCandidate) bool {
			return cand.sha != other.sha && st.containsCommit(ctx, cand.sha, other.sha)
		}) {
			continue
		}
		if !cand.verified {
			return nil
		}
		tips = append(tips, cand)
	}
	return tips
}

func diamondStackClean(ctx context.Context, repo gitcheck.Repository, targetHead string, sb *StackBase) bool {
	return withDiamondStack(ctx, repo, sb, func(ctx context.Context, preview gitcheck.Repository, head string) error {
		d := preview.CheckDivergence(ctx, targetHead, head, head)
		if d.Status != gitcheck.DivergenceSynced && d.Status != gitcheck.DivergenceNonFastForward {
			return errors.New("combined stack base does not merge cleanly with the target")
		}
		return nil
	}) == nil
}

func checkStackPathDrift(ctx context.Context, repo gitcheck.Repository, sb *StackBase, paths []string, cache *gitcheck.PlanDriftCache) ([]gitcheck.PathDrift, error) {
	if len(sb.ExtraParents) == 0 {
		return repo.CheckPlanPathDriftWithCache(ctx, "", sb.SHA, paths, cache)
	}
	var drifts []gitcheck.PathDrift
	err := withDiamondStack(ctx, repo, sb, func(ctx context.Context, preview gitcheck.Repository, head string) error {
		var err error
		drifts, err = preview.CheckPlanPathDrift(ctx, "", head, paths)
		return err
	})
	return drifts, err
}

// withDiamondStack previews the merge in a disposable object store backed by
// the source repository. Schedule probes leave source refs and objects alone.
func withDiamondStack(ctx context.Context, repo gitcheck.Repository, sb *StackBase, check func(context.Context, gitcheck.Repository, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, gitcmd.DefaultTimeout)
	defer cancel()
	source := gitcmd.Repo{Path: repo.Path}
	objects, err := source.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return errors.New("could not locate the source Git object store")
	}
	format, err := source.Run(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "vrn-stack-preview-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	scratch := gitcmd.Repo{Path: dir}
	if _, err := scratch.Run(ctx, "init", "--bare", "--template=", "--object-format="+format); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0600); err != nil {
		return err
	}
	preview := gitcheck.Repository{Key: repo.Key, Path: dir, Branch: repo.Branch}
	plans := make([]gitcheck.Integration, 0, len(sb.ExtraParents))
	for _, sha := range sb.ExtraParents {
		plans = append(plans, gitcheck.Integration{SHA: sha, CanMerge: true})
	}
	batch := preview.CheckBatchCompatibility(ctx, sb.SHA, plans)
	if len(batch.Compatible) != len(plans) {
		return errors.New("could not merge all additional stack parents")
	}
	return check(ctx, preview, batch.CombinedCommit)
}
