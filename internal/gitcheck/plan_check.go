package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

type PlanMismatch struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// PlanCheck describes two immutable trees. It grants no permissions.
type PlanCheck struct {
	Base        string         `json:"base"`
	SHA         string         `json:"sha"`
	Changed     int            `json:"changed"`
	Directories []string       `json:"directories"`
	Outside     []string       `json:"outside"`
	Pinned      int            `json:"pinned"`
	Mismatches  []PlanMismatch `json:"mismatches"`
}

// CheckPlan reports path coverage independently of the frozen OpenSpec documents.
func (r Repository) CheckPlan(ctx context.Context, base, sha string, scope []string, markdownRoot string, files map[string]string) (PlanCheck, error) {
	allowed, err := exactScope(scope)
	if err != nil {
		return PlanCheck{}, err
	}
	for _, id := range []string{base, sha} {
		if err := r.CheckCommit(ctx, id); err != nil {
			return PlanCheck{}, err
		}
	}
	ancestor, err := r.isAncestor(ctx, base, sha)
	if err != nil || !ancestor {
		return PlanCheck{}, errors.New("не подтверждено, что база входит в историю коммита")
	}
	report := PlanCheck{Base: base, SHA: sha, Outside: []string{}, Directories: []string{}, Pinned: len(files), Mismatches: []PlanMismatch{}}
	for _, name := range slices.Sorted(maps.Keys(allowed)) {
		if strings.HasSuffix(name, "/") {
			report.Directories = append(report.Directories, name)
		}
	}

	// The raw header protects leading spaces in the first filename. Renames have two records.
	raw, err := r.git(ctx, "diff", "--raw", "--no-renames", "-z", "--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none", base, sha, "--")
	if err != nil {
		return PlanCheck{}, errors.New("не удалось сравнить деревья коммитов Git")
	}
	for raw != "" {
		header, tail, _ := strings.Cut(raw, "\x00")
		name, rest, ok := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !ok || len(fields) != 5 || !strings.HasPrefix(header, ":") || !utf8.ValidString(name) || !validPath(name) {
			return PlanCheck{}, errors.New("не удалось разобрать путь изменения Git")
		}
		switch fields[1] {
		case "000000", "100644", "100755":
		default:
			return PlanCheck{}, fmt.Errorf("неподдерживаемый тип файла %q", name)
		}
		report.Changed++
		if !allowed.contains(name) {
			report.Outside = append(report.Outside, name)
		}
		raw = rest
	}
	slices.Sort(report.Outside)
	if len(files) == 0 && markdownRoot == "" {
		return report, nil
	}
	if len(files) == 0 || !validPath(markdownRoot) {
		return PlanCheck{}, errors.New("нужны снимок документов и каталог требований")
	}
	listing, err := r.git(ctx, "--literal-pathspecs", "ls-tree", "-rz", "--full-tree", "--name-only", sha, "--", markdownRoot+"/")
	if err != nil {
		return PlanCheck{}, errors.New("не удалось проверить состав требований в коммите")
	}
	for name := range strings.SplitSeq(listing, "\x00") {
		if _, pinned := files[name]; !pinned && strings.EqualFold(path.Ext(name), ".md") {
			report.Mismatches = append(report.Mismatches, PlanMismatch{Path: name, Reason: "Файл требований отсутствует в снимке плана"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !validPath(name) {
			return PlanCheck{}, errors.New("некорректный путь документа")
		}
		if err := r.checkPinnedFile(ctx, sha, name, files[name]); err != nil {
			if ctx.Err() != nil {
				return PlanCheck{}, ctx.Err()
			}
			report.Mismatches = append(report.Mismatches, PlanMismatch{Path: name, Reason: err.Error()})
		}
	}
	return report, nil
}

// PathDrift describes a planned scope path that was deleted or renamed in the target commit.
type PathDrift struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	NewPath string `json:"new_path,omitempty"`
}

type drRecord struct {
	oldPath string
	kind    string
	newPath string
}

// CommitChangedPaths returns the sorted list of exact file paths changed in commit sha
// relative to base (or merge-base with r.Branch, or parent commit when base is empty).
func (r Repository) CommitChangedPaths(ctx context.Context, base, sha string) ([]string, error) {
	if err := r.CheckCommit(ctx, sha); err != nil {
		return nil, err
	}
	var out []byte
	var err error
	cmpBase := strings.TrimSpace(base)
	if cmpBase != "" {
		if err := r.CheckCommit(ctx, cmpBase); err != nil {
			return nil, err
		}
		anc, ancErr := r.isAncestor(ctx, cmpBase, sha)
		if ancErr != nil || !anc {
			return nil, errors.New("не подтверждено, что база входит в историю коммита")
		}
	} else if r.Branch != "" {
		if targetHead, headErr := r.Head(ctx, r.Branch); headErr == nil {
			if mb, mbErr := r.git(ctx, "merge-base", targetHead, sha); mbErr == nil && shaPattern.MatchString(mb) {
				cmpBase = mb
			}
		}
	}
	if cmpBase != "" {
		if cmpBase == sha {
			return []string{}, nil
		}
		out, err = r.gitRaw(ctx, "diff", "--name-only", "--no-renames", "-z",
			"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
			cmpBase, sha, "--")
	} else {
		out, err = r.gitRaw(ctx, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", "--no-renames", "-z",
			"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", sha)
	}
	if err != nil {
		return nil, errors.New("не удалось прочитать изменённые файлы коммита Git")
	}
	return parseNulPathList(out)
}

func parseNulPathList(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := map[string]bool{}
	var paths []string
	for rest := string(raw); rest != ""; {
		name, tail, ok := strings.Cut(rest, "\x00")
		if !ok {
			name, tail = rest, ""
		}
		rest = tail
		if name == "" {
			continue
		}
		if !utf8.ValidString(name) || !validPath(name) {
			return nil, errors.New("не удалось разобрать путь изменения Git")
		}
		if !seen[name] {
			seen[name] = true
			paths = append(paths, name)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// CheckPlanPathDrift checks whether any planned scope path was deleted or renamed
// between baseSHA and targetHead. When baseSHA is empty, it falls back to inspecting
// targetHead and its Git history so newly planned files are not falsely flagged.
func (r Repository) CheckPlanPathDrift(ctx context.Context, baseSHA, targetHead string, scope []string) ([]PathDrift, error) {
	return r.CheckPlanPathDriftWithCache(ctx, baseSHA, targetHead, scope, nil)
}

// CheckPlanPathDriftWithCache behaves like CheckPlanPathDrift while reusing
// cached tree listings and Git history probes across parts in the same pass.
func (r Repository) CheckPlanPathDriftWithCache(ctx context.Context, baseSHA, targetHead string, scope []string, cache *PlanDriftCache) ([]PathDrift, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	normalized, err := NormalizeScope(scope)
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(targetHead)
	if head == "" {
		head, err = r.Head(ctx, r.Branch)
		if err != nil {
			return nil, err
		}
	} else if cache == nil {
		if err := r.CheckCommit(ctx, head); err != nil {
			return nil, err
		}
	}
	base := strings.TrimSpace(baseSHA)
	if base != "" {
		if cache != nil {
			if err := r.CheckCommit(ctx, head); err != nil {
				return nil, err
			}
		}
		if err := r.CheckCommit(ctx, base); err != nil {
			return nil, err
		}
		if base == head {
			return nil, nil
		}
		records, err := r.diffDeletedRenamed(ctx, base, head)
		if err != nil {
			return nil, err
		}
		return r.matchScopePathDrifts(ctx, head, normalized, records)
	}
	return r.checkPlanPathDriftFallback(ctx, head, normalized, cache)
}

func (r Repository) diffDeletedRenamed(ctx context.Context, base, head string) ([]drRecord, error) {
	raw, err := r.gitRaw(ctx, "diff", "--name-status", "--diff-filter=DR", "--find-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, head, "--")
	if err != nil {
		return nil, errors.New("не удалось проверить переименования и удаления путей в Git")
	}
	var records []drRecord
	for rest := string(raw); rest != ""; {
		status, tail, ok := strings.Cut(rest, "\x00")
		if !ok || status == "" {
			return nil, errors.New("не удалось разобрать статус изменений Git")
		}
		oldPath, tail, ok := strings.Cut(tail, "\x00")
		if !ok || !utf8.ValidString(oldPath) || !validPath(oldPath) {
			return nil, errors.New("не удалось разобрать путь изменений Git")
		}
		switch {
		case status == "D":
			records = append(records, drRecord{oldPath: oldPath, kind: "deleted"})
			rest = tail
		case strings.HasPrefix(status, "R"):
			newPath, next, ok := strings.Cut(tail, "\x00")
			if !ok || !utf8.ValidString(newPath) || !validPath(newPath) {
				return nil, errors.New("не удалось разобрать переименованный путь Git")
			}
			records = append(records, drRecord{oldPath: oldPath, kind: "renamed", newPath: newPath})
			rest = next
		default:
			rest = tail
		}
	}
	return records, nil
}

func (r Repository) matchScopePathDrifts(ctx context.Context, head string, scope []string, records []drRecord) ([]PathDrift, error) {
	if len(records) == 0 {
		return nil, nil
	}
	byOld := make(map[string]drRecord, len(records))
	for _, rec := range records {
		byOld[rec.oldPath] = rec
	}
	var drifts []PathDrift
	for _, entry := range scope {
		if !strings.HasSuffix(entry, "/") {
			if rec, ok := byOld[entry]; ok {
				drifts = append(drifts, PathDrift{Path: entry, Kind: rec.kind, NewPath: rec.newPath})
			}
			continue
		}
		if d, ok, err := r.matchDirDrift(ctx, head, entry, records); err != nil {
			return nil, err
		} else if ok {
			drifts = append(drifts, d)
		}
	}
	sortPathDrifts(drifts)
	return drifts, nil
}

func (r Repository) matchDirDrift(ctx context.Context, head, dir string, records []drRecord) (PathDrift, bool, error) {
	var matched []drRecord
	for _, rec := range records {
		if strings.HasPrefix(rec.oldPath, dir) {
			matched = append(matched, rec)
		}
	}
	if len(matched) == 0 {
		return PathDrift{}, false, nil
	}
	exists, err := r.treeHasPath(ctx, head, dir)
	if err != nil {
		return PathDrift{}, false, err
	}
	if exists {
		return PathDrift{}, false, nil
	}
	if newDir := inferRenamedDir(dir, matched); newDir != "" {
		return PathDrift{Path: dir, Kind: "renamed", NewPath: newDir}, true, nil
	}
	return PathDrift{Path: dir, Kind: "deleted"}, true, nil
}

func inferRenamedDir(oldDir string, records []drRecord) string {
	var candidate string
	for _, rec := range records {
		if rec.kind != "renamed" || rec.newPath == "" {
			continue
		}
		rel := strings.TrimPrefix(rec.oldPath, oldDir)
		if rel == rec.oldPath || !strings.HasSuffix(rec.newPath, rel) {
			continue
		}
		prefix := strings.TrimSuffix(rec.newPath, rel)
		if prefix == "" || !strings.HasSuffix(prefix, "/") {
			continue
		}
		if candidate == "" {
			candidate = prefix
		} else if candidate != prefix {
			return ""
		}
	}
	return candidate
}

func (r Repository) treeHasPath(ctx context.Context, commit, entry string) (bool, error) {
	args := []string{"--literal-pathspecs", "ls-tree", "-z", "--name-only"}
	if strings.HasSuffix(entry, "/") {
		args = append(args, "-r")
	}
	args = append(args, commit, "--", entry)
	out, err := r.gitRaw(ctx, args...)
	if err != nil {
		return false, errors.New("не удалось проверить наличие пути в дереве Git")
	}
	return len(out) > 0, nil
}

func (r Repository) checkPlanPathDriftFallback(ctx context.Context, head string, scope []string, cache *PlanDriftCache) ([]PathDrift, error) {
	if cache != nil {
		return r.checkPlanPathDriftFallbackCached(ctx, head, scope, cache)
	}
	var missing []string
	for _, entry := range scope {
		exists, err := r.treeHasPath(ctx, head, entry)
		if err != nil {
			return nil, err
		}
		if !exists {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	lastCommits := make(map[string]string, len(missing))
	if err := batchProbeLastCommits(ctx, r, head, missing, lastCommits); err != nil {
		return nil, err
	}
	var drifts []PathDrift
	drCache := map[string][]drRecord{}
	for _, entry := range missing {
		lastCommit := lastCommits[entry]
		if lastCommit == "" {
			continue
		}
		drift, ok, err := r.resolveFallbackDrift(ctx, head, lastCommit, entry, drCache)
		if err != nil {
			return nil, err
		}
		if ok {
			drifts = append(drifts, drift)
		}
	}
	sortPathDrifts(drifts)
	return drifts, nil
}

func (r Repository) checkPlanPathDriftFallbackCached(ctx context.Context, head string, scope []string, cache *PlanDriftCache) ([]PathDrift, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	st := cache.headState(r.Path, head)
	if err := ensureVerifiedAndTree(ctx, r, head, st); err != nil {
		return nil, err
	}
	var missing, uncached []string
	for _, entry := range scope {
		if st.hasPath(entry) {
			continue
		}
		missing = append(missing, entry)
		if _, ok := st.lastCommit[entry]; !ok {
			uncached = append(uncached, entry)
		}
	}
	if len(uncached) > 0 {
		if err := batchProbeLastCommits(ctx, r, head, uncached, st.lastCommit); err != nil {
			return nil, err
		}
	}
	var drifts []PathDrift
	for _, entry := range missing {
		lastCommit := st.lastCommit[entry]
		if lastCommit == "" {
			continue
		}
		drift, ok, err := r.resolveFallbackDrift(ctx, head, lastCommit, entry, st.drRecords)
		if err != nil {
			return nil, err
		}
		if ok {
			drifts = append(drifts, drift)
		}
	}
	sortPathDrifts(drifts)
	return drifts, nil
}

func (r Repository) resolveFallbackDrift(ctx context.Context, head, lastCommit, entry string, cache map[string][]drRecord) (PathDrift, bool, error) {
	parentsOut, err := r.git(ctx, "rev-list", "--parents", "-n", "1", lastCommit)
	if err != nil {
		return PathDrift{}, false, errors.New("не удалось проверить родителя коммита в Git")
	}
	fields := strings.Fields(parentsOut)
	if len(fields) < 2 {
		return PathDrift{}, false, nil
	}
	for _, parent := range fields[1:] {
		records, cached := cache[parent]
		if !cached {
			records, err = r.diffDeletedRenamed(ctx, parent, head)
			if err != nil {
				return PathDrift{}, false, err
			}
			cache[parent] = records
		}
		matched, err := r.matchScopePathDrifts(ctx, head, []string{entry}, records)
		if err != nil {
			return PathDrift{}, false, err
		}
		if len(matched) > 0 {
			return matched[0], true, nil
		}
	}
	return PathDrift{Path: entry, Kind: "deleted"}, true, nil
}

func sortPathDrifts(drifts []PathDrift) {
	slices.SortFunc(drifts, func(a, b PathDrift) int {
		if a.Path != b.Path {
			return strings.Compare(a.Path, b.Path)
		}
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.NewPath, b.NewPath)
	})
}
