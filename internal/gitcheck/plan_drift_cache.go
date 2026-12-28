package gitcheck

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
)

type driftCacheKey struct {
	repoPath string
	head     string
}

type driftHeadState struct {
	verified      bool
	treeLoaded    bool
	treeFiles     map[string]struct{}
	treeDirs      map[string]struct{}
	deletedLoaded bool
	deletedFiles  map[string]string
	deletedDirs   map[string]string
	deletedBase   *driftHeadState
	lastCommit    map[string]string
	drRecords     map[string][]drRecord
}

// PlanDriftCache memoizes tree listings and single-pass Git deletion history
// across multiple CheckPlanPathDrift calls against the same repository and commit.
type PlanDriftCache struct {
	mu    sync.Mutex
	heads map[driftCacheKey]*driftHeadState
}

// NewPlanDriftCache constructs an empty cache scoped to a scheduling pass.
func NewPlanDriftCache() *PlanDriftCache {
	return &PlanDriftCache{heads: map[driftCacheKey]*driftHeadState{}}
}

func (c *PlanDriftCache) headState(repoPath, head string) *driftHeadState {
	key := driftCacheKey{repoPath: repoPath, head: head}
	st, ok := c.heads[key]
	if !ok {
		st = &driftHeadState{
			lastCommit: map[string]string{},
			drRecords:  map[string][]drRecord{},
		}
		c.heads[key] = st
	}
	return st
}

// Prewarm loads the tree listing once for head and runs a single-pass deletion
// history index if any planned scope path is absent from head's tree.
func (c *PlanDriftCache) Prewarm(ctx context.Context, r Repository, head string, scopes [][]string) error {
	if c == nil || r.Path == "" || strings.TrimSpace(head) == "" || len(scopes) == 0 {
		return nil
	}
	head = strings.TrimSpace(head)
	c.mu.Lock()
	defer c.mu.Unlock()

	st := c.headState(r.Path, head)
	if err := ensureVerifiedAndTree(ctx, r, head, st); err != nil {
		return err
	}
	missing := collectUncheckedMissing(st, scopes)
	if len(missing) == 0 {
		return nil
	}
	return ensureDeletedHistory(ctx, r, head, st)
}

// WarmDerivedHead derives a cached head state for derivedHead (e.g. stackBase.SHA)
// incrementally from an already-loaded baseHead (e.g. target branch HEAD) using
// one small diff and range log instead of re-scanning the entire repository history.
func (c *PlanDriftCache) WarmDerivedHead(ctx context.Context, r Repository, baseHead, derivedHead string) error {
	if c == nil || r.Path == "" {
		return nil
	}
	baseHead = strings.TrimSpace(baseHead)
	derivedHead = strings.TrimSpace(derivedHead)
	if baseHead == "" || derivedHead == "" || baseHead == derivedHead {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	baseSt, ok := c.heads[driftCacheKey{repoPath: r.Path, head: baseHead}]
	if !ok || !baseSt.treeLoaded {
		return nil
	}
	st := c.headState(r.Path, derivedHead)
	if st.treeLoaded && (st.deletedLoaded || !baseSt.deletedLoaded) {
		return nil
	}
	if !st.verified {
		if err := r.CheckCommit(ctx, derivedHead); err != nil {
			return err
		}
		st.verified = true
	}
	if !st.treeLoaded {
		if err := deriveTreeFromBase(ctx, r, baseHead, derivedHead, baseSt, st); err != nil {
			return err
		}
	}
	if !st.deletedLoaded && baseSt.deletedLoaded {
		if err := deriveDeletedHistoryFromBase(ctx, r, baseHead, derivedHead, baseSt, st); err != nil {
			return err
		}
	}
	return nil
}

func deriveTreeFromBase(ctx context.Context, r Repository, baseHead, derivedHead string, baseSt, dst *driftHeadState) error {
	raw, err := r.gitRaw(ctx, "diff", "--name-status", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		baseHead, derivedHead, "--")
	if err != nil {
		return ensureVerifiedAndTree(ctx, r, derivedHead, dst)
	}
	files := maps.Clone(baseSt.treeFiles)
	if files == nil {
		files = map[string]struct{}{}
	}
	var added []string
	removedAny := false
	for rest := string(raw); rest != ""; {
		status, tail, ok := strings.Cut(rest, "\x00")
		if !ok || status == "" {
			break
		}
		p, next, ok := strings.Cut(tail, "\x00")
		if !ok {
			break
		}
		rest = next
		switch status[0] {
		case 'D':
			delete(files, p)
			removedAny = true
		case 'A', 'M', 'T', 'C':
			files[p] = struct{}{}
			added = append(added, p)
		}
	}
	var dirs map[string]struct{}
	if removedAny {
		dirs = buildTreeDirs(files)
	} else {
		dirs = maps.Clone(baseSt.treeDirs)
		if dirs == nil {
			dirs = map[string]struct{}{}
		}
		for _, p := range added {
			addFileAncestors(dirs, p)
		}
	}
	dst.treeFiles = files
	dst.treeDirs = dirs
	dst.treeLoaded = true
	return nil
}

func deriveDeletedHistoryFromBase(ctx context.Context, r Repository, baseHead, derivedHead string, baseSt, dst *driftHeadState) error {
	isAnc, err := r.isAncestor(ctx, baseHead, derivedHead)
	if err != nil || !isAnc {
		return ensureDeletedHistory(ctx, r, derivedHead, dst)
	}
	raw, err := r.gitRaw(ctx, "log", "-m", "--diff-filter=D", "--no-renames", "--name-only", "-z", "--format=%x1e%H%x00", baseHead+".."+derivedHead)
	if err != nil {
		return errors.New("не удалось проверить историю пути в Git")
	}
	delFiles, delDirs := parseDeletedHistoryLog(raw)
	dst.deletedFiles = delFiles
	dst.deletedDirs = delDirs
	dst.deletedBase = baseSt
	dst.deletedLoaded = true
	return nil
}

func ensureVerifiedAndTree(ctx context.Context, r Repository, head string, st *driftHeadState) error {
	if !st.verified {
		if err := r.CheckCommit(ctx, head); err != nil {
			return err
		}
		st.verified = true
	}
	if st.treeLoaded {
		return nil
	}
	raw, err := r.gitRaw(ctx, "ls-tree", "-r", "-z", "--name-only", head)
	if err != nil {
		return errors.New("не удалось проверить наличие пути в дереве Git")
	}
	files := make(map[string]struct{}, 1024)
	dirs := make(map[string]struct{}, 256)
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		files[entry] = struct{}{}
		addFileAncestors(dirs, entry)
	}
	st.treeFiles = files
	st.treeDirs = dirs
	st.treeLoaded = true
	return nil
}

func buildTreeDirs(files map[string]struct{}) map[string]struct{} {
	dirs := make(map[string]struct{}, 256)
	for entry := range files {
		addFileAncestors(dirs, entry)
	}
	return dirs
}

func addFileAncestors(dirs map[string]struct{}, entry string) {
	for i := 0; i < len(entry); i++ {
		if entry[i] == '/' {
			dirs[entry[:i+1]] = struct{}{}
		}
	}
}

func ensureDeletedHistory(ctx context.Context, r Repository, head string, st *driftHeadState) error {
	if st.deletedLoaded {
		return nil
	}
	raw, err := r.gitRaw(ctx, "log", "-m", "--diff-filter=D", "--no-renames", "--name-only", "-z", "--format=%x1e%H%x00", head)
	if err != nil {
		return errors.New("не удалось проверить историю пути в Git")
	}
	st.deletedFiles, st.deletedDirs = parseDeletedHistoryLog(raw)
	st.deletedBase = nil
	st.deletedLoaded = true
	return nil
}

func parseDeletedHistoryLog(raw []byte) (map[string]string, map[string]string) {
	delFiles := make(map[string]string, 128)
	delDirs := make(map[string]string, 64)
	for rec := range strings.SplitSeq(string(raw), "\x1e") {
		if rec == "" {
			continue
		}
		shaRaw, rest, ok := strings.Cut(rec, "\x00")
		if !ok {
			continue
		}
		sha := strings.TrimSpace(shaRaw)
		if !shaPattern.MatchString(sha) {
			continue
		}
		for p := range strings.SplitSeq(rest, "\x00") {
			p = strings.TrimLeft(p, "\r\n")
			if p == "" {
				continue
			}
			if _, exists := delFiles[p]; !exists {
				delFiles[p] = sha
			}
			for i := 0; i < len(p); i++ {
				if p[i] == '/' {
					dir := p[:i+1]
					if _, exists := delDirs[dir]; !exists {
						delDirs[dir] = sha
					}
				}
			}
		}
	}
	return delFiles, delDirs
}

func (st *driftHeadState) hasPath(entry string) bool {
	if strings.HasSuffix(entry, "/") {
		_, ok := st.treeDirs[entry]
		return ok
	}
	_, ok := st.treeFiles[entry]
	return ok
}

func (st *driftHeadState) lookupDeletedCommit(entry string) string {
	isDir := strings.HasSuffix(entry, "/")
	for cur := st; cur != nil; cur = cur.deletedBase {
		if isDir {
			if sha := cur.deletedDirs[entry]; sha != "" {
				return sha
			}
		} else {
			if sha := cur.deletedFiles[entry]; sha != "" {
				return sha
			}
		}
	}
	return ""
}

func collectUncheckedMissing(st *driftHeadState, scopes [][]string) []string {
	seen := make(map[string]struct{})
	var missing []string
	for _, scope := range scopes {
		normalized, err := NormalizeScope(scope)
		if err != nil {
			continue
		}
		for _, entry := range normalized {
			if st.hasPath(entry) {
				continue
			}
			if st.deletedLoaded {
				continue
			}
			if _, cached := st.lastCommit[entry]; cached {
				continue
			}
			if _, dup := seen[entry]; dup {
				continue
			}
			seen[entry] = struct{}{}
			missing = append(missing, entry)
		}
	}
	slices.Sort(missing)
	return missing
}

func batchProbeLastCommits(ctx context.Context, r Repository, head string, paths []string, dst map[string]string) error {
	if len(paths) == 0 {
		return nil
	}
	raw, err := r.gitRaw(ctx, "log", "-m", "--diff-filter=D", "--no-renames", "--name-only", "-z", "--format=%x1e%H%x00", head)
	if err != nil {
		return errors.New("не удалось проверить историю пути в Git")
	}
	delFiles, delDirs := parseDeletedHistoryLog(raw)
	for _, p := range paths {
		if strings.HasSuffix(p, "/") {
			dst[p] = delDirs[p]
		} else {
			dst[p] = delFiles[p]
		}
	}
	return nil
}
