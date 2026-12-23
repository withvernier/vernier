package gitcheck

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
)

const driftBatchChunkSize = 150

type driftCacheKey struct {
	repoPath string
	head     string
}

type driftHeadState struct {
	verified   bool
	treeLoaded bool
	treeFiles  map[string]struct{}
	treeDirs   map[string]struct{}
	lastCommit map[string]string
	drRecords  map[string][]drRecord
}

// PlanDriftCache memoizes tree listings and Git history probes across multiple
// CheckPlanPathDrift calls against the same repository and commit.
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

// Prewarm loads the tree listing once for head and batch-probes all missing
// scope paths across scopes in O(1) Git calls when paths are brand-new files.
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
	return batchProbeLastCommits(ctx, r, head, missing, st.lastCommit)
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
		for i := 0; i < len(entry); i++ {
			if entry[i] == '/' {
				dirs[entry[:i+1]] = struct{}{}
			}
		}
	}
	st.treeFiles = files
	st.treeDirs = dirs
	st.treeLoaded = true
	return nil
}

func (st *driftHeadState) hasPath(entry string) bool {
	if strings.HasSuffix(entry, "/") {
		_, ok := st.treeDirs[entry]
		return ok
	}
	_, ok := st.treeFiles[entry]
	return ok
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
	for start := 0; start < len(paths); start += driftBatchChunkSize {
		end := min(start+driftBatchChunkSize, len(paths))
		if err := probeChunkLastCommits(ctx, r, head, paths[start:end], dst); err != nil {
			return err
		}
	}
	return nil
}

func probeChunkLastCommits(ctx context.Context, r Repository, head string, chunk []string, dst map[string]string) error {
	if len(chunk) == 0 {
		return nil
	}
	args := make([]string, 0, 7+len(chunk))
	args = append(args, "--literal-pathspecs", "log", "-n", "1", "--format=%H", head, "--")
	args = append(args, chunk...)
	lastCommit, err := r.git(ctx, args...)
	if err != nil {
		return errors.New("не удалось проверить историю пути в Git")
	}
	if lastCommit == "" {
		for _, p := range chunk {
			dst[p] = ""
		}
		return nil
	}
	if len(chunk) == 1 {
		dst[chunk[0]] = lastCommit
		return nil
	}
	mid := len(chunk) / 2
	if err := probeChunkLastCommits(ctx, r, head, chunk[:mid], dst); err != nil {
		return err
	}
	return probeChunkLastCommits(ctx, r, head, chunk[mid:], dst)
}
