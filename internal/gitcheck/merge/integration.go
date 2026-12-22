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
	AcceptedRange   *AcceptedPairRange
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
	AuthorName      string     `json:"-"`
	AuthorEmail     string     `json:"-"`
}

type integrationSnapshot struct {
	head        string
	headErr     error
	shallow     string
	dirty       bool
	dirtyErr    error
	dirtyBranch string
	dirtyPaths  []string
	tips        map[string]string
}

func (r Engine) Integrations(ctx context.Context, pending map[string]*Candidate, blocked map[string]string) []Integration {
	if len(pending) == 0 {
		return []Integration{}
	}
	snap := r.collectIntegrationSnapshot(ctx, pending)
	shas := sortedPendingSHAs(pending)
	out := r.buildIntegrationEntries(ctx, shas, pending, blocked, snap)
	return r.finalizeIntegrationPlans(ctx, out, pending, snap)
}

func (r Engine) collectIntegrationSnapshot(ctx context.Context, pending map[string]*Candidate) integrationSnapshot {
	head, headErr := r.Head(ctx, r.Branch)
	shallow, _ := r.Run(ctx, "rev-parse", "--is-shallow-repository")
	changes, dirtyErr := r.gitStatusPorcelain(ctx, "normal")
	dirtyPaths, _ := parseDirtyPaths(changes, maxDirtyPaths)
	dirtyBranch := ""
	if changes != "" {
		dirtyBranch, _ = r.Run(ctx, "branch", "--show-current")
	}
	return integrationSnapshot{
		head:        head,
		headErr:     headErr,
		shallow:     shallow,
		dirty:       changes != "",
		dirtyErr:    dirtyErr,
		dirtyBranch: dirtyBranch,
		dirtyPaths:  dirtyPaths,
		tips:        r.collectBranchTips(ctx, pending),
	}
}

func (r Engine) collectBranchTips(ctx context.Context, pending map[string]*Candidate) map[string]string {
	tips := map[string]string{}
	for _, p := range pending {
		for _, branch := range p.Branches {
			if _, known := tips[branch]; !known {
				tips[branch], _ = r.Head(ctx, branch)
			}
		}
	}
	return tips
}

func sortedPendingSHAs(pending map[string]*Candidate) []string {
	shas := make([]string, 0, len(pending))
	for sha := range pending {
		shas = append(shas, sha)
	}
	sort.Strings(shas)
	return shas
}

func (r Engine) buildIntegrationEntries(
	ctx context.Context,
	shas []string,
	pending map[string]*Candidate,
	blocked map[string]string,
	snap integrationSnapshot,
) []Integration {
	out := make([]Integration, len(shas))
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
			out[i] = r.buildIntegrationEntry(ctx, sha, p, pending, blocked, snap)
		}(idx, sha, p)
	}
	wg.Wait()
	return out
}

func (r Engine) buildIntegrationEntry(
	ctx context.Context,
	sha string,
	p *Candidate,
	pending map[string]*Candidate,
	blocked map[string]string,
	snap integrationSnapshot,
) Integration {
	entry := Integration{
		Repo:        r.Key,
		Target:      r.Branch,
		TargetHead:  snap.head,
		SHA:         sha,
		Commits:     []string{sha},
		Tasks:       slices.Clone(p.Tasks),
		Dirty:       snap.dirty,
		DirtyBranch: snap.dirtyBranch,
		DirtyPaths:  slices.Clone(snap.dirtyPaths),
	}
	entry.Source, entry.SyncHead = r.resolveIntegrationSource(ctx, sha, p.Branches, pending, blocked, snap)
	warn := func(msg string) { entry.Warnings = append(entry.Warnings, msg) }
	switch {
	case snap.headErr != nil || !gitcmd.SHAPattern.MatchString(sha) || snap.shallow != "false":
		warn("Не удалось проверить полную историю локальной ветки.")
	case snap.dirtyErr != nil:
		warn("Не удалось проверить рабочую копию.")
	case blocked[sha] != "":
		warn(blocked[sha])
	case entry.Source == "":
		warn(missingSourceWarning(sha, p.Branches, snap.tips))
	default:
		r.evaluateIntegrationCandidate(ctx, snap.head, sha, pending, blocked, &entry)
	}
	return entry
}

func (r Engine) resolveIntegrationSource(
	ctx context.Context,
	sha string,
	branches []string,
	pending map[string]*Candidate,
	blocked map[string]string,
	snap integrationSnapshot,
) (string, string) {
	for _, branch := range branches {
		if branch != r.Branch && snap.tips[branch] == sha {
			return branch, ""
		}
	}
	if snap.headErr != nil || snap.shallow != "false" {
		return "", ""
	}
	for _, branch := range branches {
		tip := snap.tips[branch]
		if branch != r.Branch && blocked[tip] == "" && pending[tip] == nil && r.sameReviewedTree(ctx, sha, snap.head, tip) {
			return branch, tip
		}
	}
	return "", ""
}

func missingSourceWarning(sha string, branches []string, tips map[string]string) string {
	if len(branches) > 0 && tips[branches[0]] != "" {
		return "Ветка " + branches[0] + " изменилась. Принят " + sha[:7] + ", сейчас " + tips[branches[0]][:7] + ". Проверьте разницу."
	}
	return "Не найдена ветка с принятой версией " + sha[:7] + ". Проверьте исходную ветку."
}

func (r Engine) finalizeIntegrationPlans(
	ctx context.Context,
	out []Integration,
	pending map[string]*Candidate,
	snap integrationSnapshot,
) []Integration {
	// Prefer the longest fully checked chain. Sibling tips remain distinct.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Commits) == len(out[j].Commits) {
			return out[i].SHA < out[j].SHA
		}
		return len(out[i].Commits) > len(out[j].Commits)
	})
	cleanSHAs := make(map[string]bool, len(out))
	for _, entry := range out {
		if len(entry.Warnings) == 0 && len(entry.Conflicts) == 0 && entry.MergeMode != "" {
			cleanSHAs[entry.SHA] = true
		}
	}
	covered := map[string]bool{}
	plans := make([]Integration, 0, len(out))
	for _, entry := range out {
		if covered[entry.SHA] {
			continue
		}
		collectCoveredTasks(&entry, covered, cleanSHAs, pending)
		r.maybeAttachPatchMatch(ctx, &entry, snap)
		plans = append(plans, entry)
	}
	return plans
}

func collectCoveredTasks(entry *Integration, covered, cleanSHAs map[string]bool, pending map[string]*Candidate) {
	blocked := len(entry.Conflicts) > 0 || len(entry.Warnings) > 0
	for _, id := range entry.Commits {
		if id == entry.SHA || !blocked || !cleanSHAs[id] {
			covered[id] = true
		}
		cand := pending[id]
		if cand == nil {
			continue
		}
		for _, task := range cand.Tasks {
			if !slices.Contains(entry.Tasks, task) {
				entry.Tasks = append(entry.Tasks, task)
			}
		}
	}
	slices.Sort(entry.Tasks)
}

func (r Engine) maybeAttachPatchMatch(ctx context.Context, entry *Integration, snap integrationSnapshot) {
	needsPatchHint := len(entry.Warnings) > 0 || len(entry.Conflicts) > 0 || entry.MergeMode == ""
	if !needsPatchHint || snap.headErr != nil || snap.shallow != "false" || snap.head == "" || !gitcmd.SHAPattern.MatchString(entry.SHA) {
		return
	}
	patchCtx, patchCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	entry.PatchMatch = r.FindPatchMatch(patchCtx, entry.SHA, snap.head, defaultPatchMatchScan)
	patchCancel()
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
	if checkErr := r.checkIncomingCommits(ctx, sha, commits, pending, blocked); checkErr != nil {
		warn(checkErr.Error())
		return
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
