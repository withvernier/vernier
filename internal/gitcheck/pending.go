package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"vernier/internal/gitcheck/gitcmd"
)

const maxAncestorCacheEntries = 4096

type ancestorCacheKey struct {
	repoPath      string
	ancestorSHA   string
	descendantSHA string
}

type ancestorCache struct {
	mu      sync.RWMutex
	entries map[ancestorCacheKey]bool
	order   []ancestorCacheKey
	next    int
	maxSize int
}

func newAncestorCache(maxSize int) *ancestorCache {
	if maxSize <= 0 {
		maxSize = maxAncestorCacheEntries
	}
	return &ancestorCache{maxSize: maxSize}
}

func (c *ancestorCache) get(key ancestorCacheKey) (bool, bool) {
	c.mu.RLock()
	val, ok := c.entries[key]
	c.mu.RUnlock()
	return val, ok
}

func (c *ancestorCache) put(key ancestorCacheKey, val bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[ancestorCacheKey]bool, min(64, c.maxSize))
	}
	if _, exists := c.entries[key]; exists {
		c.entries[key] = val
		return
	}
	if len(c.order) < c.maxSize {
		c.order = append(c.order, key)
		c.entries[key] = val
		return
	}
	delete(c.entries, c.order[c.next])
	c.order[c.next] = key
	c.next = (c.next + 1) % c.maxSize
	c.entries[key] = val
}

func (c *ancestorCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.order = nil
	c.next = 0
	c.mu.Unlock()
}

var (
	pendingAncestorCache = newAncestorCache(maxAncestorCacheEntries)
	isAncestorCheck      = func(r Repository, ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
		return r.isAncestor(ctx, ancestorSHA, descendantSHA)
	}
)

func (r Repository) isAncestorCached(ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
	cacheable := r.Path != "" && shaPattern.MatchString(ancestorSHA) && shaPattern.MatchString(descendantSHA)
	var key ancestorCacheKey
	if cacheable {
		key = ancestorCacheKey{
			repoPath:      filepath.Clean(r.Path),
			ancestorSHA:   ancestorSHA,
			descendantSHA: descendantSHA,
		}
		if included, ok := pendingAncestorCache.get(key); ok {
			return included, nil
		}
	}
	included, err := isAncestorCheck(r, ctx, ancestorSHA, descendantSHA)
	if err != nil && !errors.Is(err, context.Canceled) && (ctx == nil || ctx.Err() == nil) {
		included, err = isAncestorCheck(r, ctx, ancestorSHA, descendantSHA)
	}
	if err != nil {
		return false, err
	}
	if cacheable {
		pendingAncestorCache.put(key, included)
	}
	return included, nil
}

// PendingOutside reports whether a result is absent from both verified histories.
func (r Repository) PendingOutside(ctx context.Context, result, target, base string) (bool, error) {
	if !shaPattern.MatchString(result) || !shaPattern.MatchString(target) || !shaPattern.MatchString(base) {
		return false, errors.New("не удалось подтвердить SHA для проверки пересечения")
	}
	for _, head := range []string{target, base} {
		included, err := r.isAncestorCached(ctx, result, head)
		if err != nil {
			return false, errors.New("не удалось проверить включение результата в Git")
		}
		if included {
			return false, nil
		}
		if target == base {
			break
		}
	}
	return true, nil
}

// VerifyAcceptedLineage verifies that commitSHA shares history with targetSHA
// and that every commit in targetSHA..commitSHA is marked accepted.
func (r Repository) VerifyAcceptedLineage(ctx context.Context, targetSHA, commitSHA string, accepted map[string]bool) error {
	if !shaPattern.MatchString(targetSHA) || !shaPattern.MatchString(commitSHA) {
		return errors.New("не удалось подтвердить SHA для проверки истории принятой базы")
	}
	if err := r.CheckCommit(ctx, commitSHA); err != nil {
		return err
	}
	if _, err := r.cmd().MergeBase(ctx, targetSHA, commitSHA); err != nil {
		if errors.Is(err, gitcmd.ErrNoMergeBase) {
			return errors.New("кандидат базы не имеет общего предка с целевой веткой")
		}
		return errors.New("не удалось определить общий предок кандидата базы и целевой ветки")
	}
	list, err := r.git(ctx, "rev-list", "--topo-order", "--max-count=4097", commitSHA, "^"+targetSHA, "--")
	if err != nil {
		return errors.New("не удалось проверить историю коммитов кандидата базы")
	}
	commits := strings.Fields(list)
	if len(commits) > 4096 {
		return errors.New("слишком много коммитов в истории кандидата базы")
	}
	for _, id := range commits {
		if !shaPattern.MatchString(id) {
			return errors.New("не удалось проверить SHA коммита в истории кандидата базы")
		}
		if !accepted[id] {
			return fmt.Errorf("нет приёмки коммита %.7s в истории кандидата базы", id)
		}
	}
	return nil
}
