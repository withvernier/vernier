package merge

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	// MergeModeFastForward indicates target head is an ancestor of source SHA.
	MergeModeFastForward = "fast_forward"
	// MergeModeThreeWay indicates target diverged cleanly and can be merged via merge-tree + 2-parent commit-tree.
	MergeModeThreeWay = "three_way"
	// MaxDirtyPaths caps dirty path entries reported in merge-blocked diagnostics.
	MaxDirtyPaths = 12
	maxDirtyPaths = MaxDirtyPaths
)

// Candidate is one accepted SHA awaiting inclusion in the local target.
type Candidate struct {
	Branches, Tasks []string
}

// Integration is a read-only suggestion. It never grants approval or records a proof.
type Integration struct {
	Repo            string     `json:"repo"`
	Target          string     `json:"target"`
	TargetHead      string     `json:"targetHead,omitempty"`
	SHA             string     `json:"sha"`
	SyncHead        string     `json:"syncHead,omitempty"`
	UpdateCheckout  bool       `json:"updateCheckout,omitempty"`
	Source          string     `json:"source,omitempty"`
	Commits         []string   `json:"commits"`
	Tasks           []string   `json:"tasks"`
	Warnings        []string   `json:"warnings,omitempty"`
	Dirty           bool       `json:"dirty,omitempty"`
	DirtyBranch     string     `json:"dirtyBranch,omitempty"`
	DirtyPaths      []string   `json:"dirtyPaths,omitempty"`
	CanMerge        bool       `json:"canMerge,omitempty"`
	MergeBlocked    string     `json:"mergeBlocked,omitempty"`
	MergeMode       string     `json:"mergeMode,omitempty"`
	Conflicts       []string   `json:"conflicts,omitempty"`
	PatchMatch      *PatchHint `json:"patchMatch,omitempty"`
	BatchCompatible bool       `json:"batchCompatible,omitempty"`
	BatchConflicts  []string   `json:"batchConflicts,omitempty"`
	BatchReason     string     `json:"batchReason,omitempty"`
	BatchSize       int        `json:"batchSize,omitempty"`
}

func (r Engine) Integrations(ctx context.Context, pending map[string]*Candidate, blocked map[string]string) []Integration {
	out := []Integration{}
	if len(pending) == 0 {
		return out
	}
	head, err := r.Head(ctx, r.Branch)
	shallow, _ := r.Run(ctx, "rev-parse", "--is-shallow-repository")
	changes, dirtyErr := r.gitStatusPorcelain(ctx, "normal")
	dirtyPaths, _ := parseDirtyPaths(changes, maxDirtyPaths)
	dirtyBranch := ""
	if changes != "" {
		dirtyBranch, _ = r.Run(ctx, "branch", "--show-current")
	}
	tips := map[string]string{}
	for _, p := range pending {
		for _, branch := range p.Branches {
			if _, known := tips[branch]; !known {
				tips[branch], _ = r.Head(ctx, branch)
			}
		}
	}
	shas := make([]string, 0, len(pending))
	for sha := range pending {
		shas = append(shas, sha)
	}
	sort.Strings(shas)
	out = make([]Integration, len(shas))
	workers := min(len(shas), 4)
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for idx, sha := range shas {
		p := pending[sha]
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, sha string, p *Candidate) {
			defer wg.Done()
			defer func() { <-sem }()
			entry := Integration{
				Repo: r.Key, Target: r.Branch, TargetHead: head, SHA: sha,
				Commits: []string{sha}, Tasks: slices.Clone(p.Tasks),
				Dirty: changes != "", DirtyBranch: dirtyBranch, DirtyPaths: slices.Clone(dirtyPaths),
			}
			for _, branch := range p.Branches {
				if branch != r.Branch && tips[branch] == sha {
					entry.Source = branch
					break
				}
			}
			if entry.Source == "" && err == nil && shallow == "false" {
				for _, branch := range p.Branches {
					tip := tips[branch]
					if branch != r.Branch && blocked[tip] == "" && pending[tip] == nil && r.sameReviewedTree(ctx, sha, head, tip) {
						entry.Source = branch
						entry.SyncHead = tip
						break
					}
				}
			}
			warn := func(msg string) { entry.Warnings = append(entry.Warnings, msg) }
			switch {
			case err != nil || !gitcmd.SHAPattern.MatchString(sha) || shallow != "false":
				warn("Не удалось проверить полную историю локальной ветки.")
			case dirtyErr != nil:
				warn("Не удалось проверить рабочую копию.")
			case blocked[sha] != "":
				warn(blocked[sha])
			case entry.Source == "":
				if len(p.Branches) > 0 && tips[p.Branches[0]] != "" {
					warn("Ветка " + p.Branches[0] + " изменилась. Принят " + sha[:7] + ", сейчас " + tips[p.Branches[0]][:7] + ". Проверьте разницу.")
				} else {
					warn("Не найдена ветка с принятой версией " + sha[:7] + ". Проверьте исходную ветку.")
				}
			default:
				r.evaluateIntegrationCandidate(ctx, head, sha, pending, blocked, &entry)
			}
			out[i] = entry
		}(idx, sha, p)
	}
	wg.Wait()
	// Prefer the longest fully checked chain. Sibling tips remain distinct.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Commits) == len(out[j].Commits) {
			return out[i].SHA < out[j].SHA
		}
		return len(out[i].Commits) > len(out[j].Commits)
	})
	covered := map[string]bool{}
	plans := make([]Integration, 0, len(out))
	for _, entry := range out {
		if covered[entry.SHA] {
			continue
		}
		for _, id := range entry.Commits {
			covered[id] = true
			for _, task := range pending[id].Tasks {
				if !slices.Contains(entry.Tasks, task) {
					entry.Tasks = append(entry.Tasks, task)
				}
			}
		}
		slices.Sort(entry.Tasks)
		needsPatchHint := len(entry.Warnings) > 0 || len(entry.Conflicts) > 0 || entry.MergeMode == ""
		if needsPatchHint && err == nil && shallow == "false" && head != "" && gitcmd.SHAPattern.MatchString(entry.SHA) {
			patchCtx, patchCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			entry.PatchMatch = r.FindPatchMatch(patchCtx, entry.SHA, head, defaultPatchMatchScan)
			patchCancel()
		}
		plans = append(plans, entry)
	}
	return plans
}

func (r Engine) evaluateIntegrationCandidate(
	ctx context.Context,
	head, sha string,
	pending map[string]*Candidate,
	blocked map[string]string,
	entry *Integration,
) {
	warn := func(msg string) { entry.Warnings = append(entry.Warnings, msg) }
	// Bound the history scan even if a branch has no common base with the target.
	list, e := r.Run(ctx, "rev-list", "--topo-order", "--max-count=4097", sha, "^"+head, "--")
	commits := strings.Fields(list)
	switch {
	case e != nil || len(commits) > 4096:
		warn("Не удалось проверить все входящие коммиты.")
		return
	case len(commits) == 0:
		warn("Коммит уже в целевой ветке. Ожидается запись подтверждения.")
		return
	}
	for _, id := range commits {
		if reason := blocked[id]; reason != "" {
			warn(reason)
			return
		}
		if pending[id] == nil {
			warn("В ветке есть коммит без подтверждённой приёмки " + id[:7] + ".")
			return
		}
	}
	// All incoming commits are reviewed and unblocked; keep the full chain so diverged
	// intermediate commits collapse into a single card.
	entry.Commits = commits
	if entry.SyncHead != "" || r.Contains(ctx, head, sha) {
		entry.MergeMode = MergeModeFastForward
		return
	}
	if _, err := r.MergeBase(ctx, head, sha); err != nil {
		warn("История целевой ветки разошлась с принятой версией. Требуется сверка.")
		return
	}
	status, conflicts, mtErr := r.mergeTreeReadOnly(ctx, head, sha)
	if mtErr != nil {
		warn("История целевой ветки разошлась с принятой версией. Требуется сверка.")
		return
	}
	switch status {
	case DivergenceNonFastForward:
		entry.MergeMode = MergeModeThreeWay
	case DivergenceConflict:
		entry.Conflicts = conflicts
		warn(formatConflictWarning(conflicts))
	default:
		warn("История целевой ветки разошлась с принятой версией. Требуется сверка.")
	}
}

func formatConflictWarning(conflicts []string) string {
	if len(conflicts) == 0 {
		return "История целевой ветки разошлась с принятой версией. Выполните синхронизацию через vrn-agent merge-sync."
	}
	return fmt.Sprintf(
		"История целевой ветки разошлась: обнаружены конфликты (%d). Выполните синхронизацию через vrn-agent merge-sync.",
		len(conflicts),
	)
}

func (r Engine) gitStatusPorcelain(ctx context.Context, untrackedMode string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.EffectiveTimeout())
	defer cancel()
	cmd := r.Command(ctx,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.quotePath=false",
		"status", "--porcelain=v1", "--untracked-files="+untrackedMode, "--ignore-submodules=none",
	)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := gitcmd.CommandOutput(ctx, cmd)
	return strings.TrimRight(string(out), "\r\n"), err
}

func parseDirtyPaths(porcelain string, limit int) ([]string, int) {
	if strings.TrimSpace(porcelain) == "" {
		return nil, 0
	}
	var paths []string
	total := 0
	for rawLine := range strings.SplitSeq(porcelain, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var status, path string
		switch {
		case len(line) >= 3 && line[2] == ' ':
			status = line[:2]
			path = line[3:]
		case len(line) >= 2 && line[1] == ' ':
			status = line[:1]
			path = line[2:]
		default:
			path = strings.TrimSpace(line)
		}
		if strings.ContainsAny(status, "RC") {
			if _, dst, ok := strings.Cut(path, " -> "); ok {
				path = dst
			}
		}
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		total++
		if limit <= 0 || len(paths) < limit {
			paths = append(paths, path)
		}
	}
	return paths, total
}

// ParseDirtyPaths extracts repository-relative dirty paths from git status --porcelain output.
func ParseDirtyPaths(porcelain string, limit int) ([]string, int) {
	return parseDirtyPaths(porcelain, limit)
}
