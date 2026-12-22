package schedule

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type openSpecBaseCheck struct {
	matched    map[string]bool
	extraFiles []string
	verified   bool
}

// ApprovedOpenSpec returns the approved OpenSpec bundle for the active plan of task t.
func ApprovedOpenSpec(t Task) *openspec.Bundle {
	for _, r := range t.History {
		if r.Key == "" && r.OpenSpec != nil && r.Plan == t.Plan && (t.Request == 0 || r.ID == t.Request) {
			return r.OpenSpec
		}
	}
	return nil
}

// ScopeCoversPath reports whether any declared scope entry covers target.
func ScopeCoversPath(scope []string, target string) bool {
	for _, entry := range scope {
		if entry == target {
			return true
		}
		if strings.HasSuffix(entry, "/") && strings.HasPrefix(target, entry) {
			return true
		}
	}
	return false
}

func buildOpenSpecTaskState(ctx context.Context, s Snapshot, t Task, bundle *openspec.Bundle, headCache TargetHeadCache) *openSpecTaskState {
	if bundle == nil || len(bundle.Files) == 0 || t.Repo == "" {
		return nil
	}
	probe := matchPinnedFilesOnBase(ctx, s, t, bundle, headCache)
	effectiveBundle := bundle
	if len(probe.extraFiles) > 0 {
		cloned := *bundle
		cloned.Files = make([]openspec.File, len(bundle.Files), len(bundle.Files)+len(probe.extraFiles))
		copy(cloned.Files, bundle.Files)
		for _, extra := range probe.extraFiles {
			cloned.Files = append(cloned.Files, openspec.File{Path: extra})
		}
		effectiveBundle = &cloned
	}
	return buildOpenSpecTaskStateWithBase(t, effectiveBundle, probe.matched, probe.verified)
}

func missingOpenSpecOwners(t Task, unaccepted []openspec.File) []string {
	var missing []string
	for _, f := range unaccepted {
		if !slices.ContainsFunc(t.Parts, func(part PartSpec) bool { return ScopeCoversPath(part.Paths, f.Path) }) {
			missing = append(missing, f.Path)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

func matchPinnedFilesOnBase(ctx context.Context, s Snapshot, t Task, bundle *openspec.Bundle, headCache TargetHeadCache) openSpecBaseCheck {
	repo, ok := s.Repos[t.Repo]
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return openSpecBaseCheck{}
	}
	branch := strings.TrimSpace(t.Branch)
	if branch == "" {
		branch = strings.TrimSpace(repo.Branch)
	}
	if branch == "" {
		return openSpecBaseCheck{}
	}
	tForHead := t
	tForHead.Branch = branch
	head := ResolveTargetHead(ctx, s, tForHead, headCache)
	if head == "" {
		return openSpecBaseCheck{}
	}

	wantSet := make(map[string]bool, len(bundle.Files))
	specsPrefix := ""
	if change := strings.TrimSpace(bundle.Change); change != "" {
		specsPrefix = "openspec/changes/" + change + "/specs/"
	}
	dirs := make([]string, 0, len(bundle.Files)+1)
	for _, f := range bundle.Files {
		wantSet[f.Path] = true
		if specsPrefix == "" || !strings.HasPrefix(f.Path, specsPrefix) {
			dirs = append(dirs, f.Path)
		}
	}
	if specsPrefix != "" {
		dirs = append(dirs, specsPrefix)
	}

	include := func(p string) bool {
		if wantSet[p] {
			return true
		}
		return specsPrefix != "" && strings.HasPrefix(p, specsPrefix) && strings.EqualFold(path.Ext(p), ".md")
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repo.Path, Branch: branch}
	docs, err := r.Documents(ctx, head, include, dirs...)
	if err != nil {
		return openSpecBaseCheck{}
	}

	matched := make(map[string]bool, len(bundle.Files))
	for _, f := range bundle.Files {
		if body, exists := docs[f.Path]; exists && bundle.MatchesFileBody(f, body) {
			matched[f.Path] = true
		}
	}
	var extraFiles []string
	if specsPrefix != "" {
		for p := range docs {
			if !wantSet[p] && strings.HasPrefix(p, specsPrefix) && strings.EqualFold(path.Ext(p), ".md") {
				extraFiles = append(extraFiles, p)
			}
		}
		slices.Sort(extraFiles)
	}
	return openSpecBaseCheck{
		matched:    matched,
		extraFiles: extraFiles,
		verified:   true,
	}
}

// OpenSpecReadinessBlocker reports if pinned OpenSpec files can only be authored by an unaccepted sibling part.
func OpenSpecReadinessBlocker(t Task, p PartSpec, bundle *openspec.Bundle) *Reason {
	return openSpecReadinessBlockerWithState(t, p, buildOpenSpecTaskStateWithBase(t, bundle, nil, false))
}

func openSpecReadinessBlockerWithState(t Task, p PartSpec, state *openSpecTaskState) *Reason {
	if state == nil || len(state.unaccepted) == 0 {
		return nil
	}
	if len(state.missingOwner) > 0 {
		files := slices.Clone(state.missingOwner)
		return &Reason{
			Code:    "openspec_missing_owner",
			Message: fmt.Sprintf("закреплённые файлы OpenSpec (%s) отсутствуют на целевой ветке и не покрыты ни одной частью плана", strings.Join(files, ", ")),
			Files:   files,
			Next:    "replan",
		}
	}
	allowed := state.allowed[p.Key]
	if len(allowed) == 0 {
		return nil
	}
	var blockedFiles []string
	providerSet := map[string]bool{}
	for _, f := range state.unaccepted {
		if ScopeCoversPath(p.Paths, f.Path) {
			continue
		}
		var providers []string
		for _, other := range t.Parts {
			if other.Key != p.Key && allowed[other.Key] && ScopeCoversPath(other.Paths, f.Path) {
				providers = append(providers, other.Key)
			}
		}
		if len(providers) == 0 {
			continue
		}
		blockedFiles = append(blockedFiles, f.Path)
		for _, key := range providers {
			providerSet[key] = true
		}
	}
	if len(blockedFiles) == 0 {
		return nil
	}
	slices.Sort(blockedFiles)
	blockedFiles = slices.Compact(blockedFiles)
	providers := make([]string, 0, len(providerSet))
	for key := range providerSet {
		providers = append(providers, key)
	}
	slices.SortFunc(providers, func(a, b string) int {
		return PartOrder(a) - PartOrder(b)
	})
	verb := "ещё не принята"
	if len(providers) > 1 {
		verb = "ещё не приняты"
	}
	return &Reason{
		Code:      "openspec_not_ready",
		Message:   fmt.Sprintf("закреплённые файлы OpenSpec (%s) могут быть внесены только в %s (%s)", strings.Join(blockedFiles, ", "), strings.Join(providers, ", "), verb),
		Files:     blockedFiles,
		Providers: providers,
	}
}
