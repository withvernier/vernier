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
	deps := transitiveSameTaskDeps(t, p)
	var parents []stackCandidate
	for _, cand := range required {
		if deps[strings.ToUpper(cand.part.Key)] {
			parents = append(parents, cand)
		}
	}
	if len(parents) < 2 {
		return nil
	}
	tips := requiredStackTips(ctx, st, parents)
	if len(tips) < 2 {
		return nil
	}
	// An overlapping sibling is covered only if it is already in a parent's history.
	for _, cand := range required {
		if !slices.ContainsFunc(tips, func(tip stackCandidate) bool {
			return st.containsCommit(ctx, cand.sha, tip.sha)
		}) {
			return nil
		}
	}
	primary := tips[0]
	sb := buildStackBaseOnlineCached(ctx, st, t, p, primary.part, false)
	for _, tip := range tips[1:] {
		sb.ExtraParents = append(sb.ExtraParents, tip.sha)
	}
	// Match the order used by CheckBatchCompatibility.
	slices.Sort(sb.ExtraParents)
	if !st.probes.diamondStackClean(ctx, st.repo, st.targetHead, sb) {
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

func newStackPreview(ctx context.Context, repo gitcheck.Repository, sb *StackBase) (_ *stackPreview, err error) {
	source := gitcmd.Repo{Path: repo.Path}
	objects, err := source.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return nil, errors.New("could not locate the source Git object store")
	}
	format, err := source.Run(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "vrn-stack-preview-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	scratch := gitcmd.Repo{Path: dir}
	if _, err := scratch.Run(ctx, "init", "--bare", "--template=", "--object-format="+format); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0600); err != nil {
		return nil, err
	}
	preview := gitcheck.Repository{Key: repo.Key, Path: dir, Branch: repo.Branch}
	plans := make([]gitcheck.Integration, 0, len(sb.ExtraParents))
	for _, sha := range sb.ExtraParents {
		plans = append(plans, gitcheck.Integration{SHA: sha, CanMerge: true})
	}
	batch := preview.CheckBatchCompatibility(ctx, sb.SHA, plans)
	if len(batch.Compatible) != len(plans) {
		return nil, errors.New("could not merge all additional stack parents")
	}
	return &stackPreview{repo: preview, head: batch.CombinedCommit}, nil
}
