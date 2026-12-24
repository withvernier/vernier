package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	defaultStateCacheMaxEntries = 16
	stateCacheLoadTimeout       = 30 * time.Second
)

type stateCacheKey struct {
	rev              int64
	canSeePrivate    bool
	mode             string
	closedLimit      int
	includeSources   bool
	omitLetterBodies bool
}

func (k stateCacheKey) flightKey() string {
	visibility := "shared"
	if k.canSeePrivate {
		visibility = "private"
	}
	src := "nosrc"
	if k.includeSources {
		src = "src"
	}
	bodies := "bodies"
	if k.omitLetterBodies {
		bodies = "nobodies"
	}
	return fmt.Sprintf("%d:%s:%s:%d:%s:%s", k.rev, visibility, k.mode, k.closedLimit, src, bodies)
}

type cachedStatePayload struct {
	raw            json.RawMessage
	fromSummarySQL bool
	unblocks       map[string]DecisionUnblocks
	lastUsed       uint64
}

// StateCache is a bounded rev-keyed singleflight cache for DB-derived state payloads.
// Git metadata and integrations remain live so local branch switches never serve stale merges.
type StateCache struct {
	mu         sync.Mutex
	maxEntries int
	maxRev     int64
	clock      uint64
	entries    map[stateCacheKey]*cachedStatePayload
	group      singleflight.Group
}

// NewStateCache constructs a bounded state cache with default capacity.
func NewStateCache() *StateCache {
	return NewStateCacheWithLimit(defaultStateCacheMaxEntries)
}

// NewStateCacheWithLimit constructs a bounded state cache holding at most maxEntries keys.
func NewStateCacheWithLimit(maxEntries int) *StateCache {
	if maxEntries <= 0 {
		maxEntries = defaultStateCacheMaxEntries
	}
	return &StateCache{
		maxEntries: maxEntries,
		entries:    make(map[stateCacheKey]*cachedStatePayload, maxEntries),
	}
}

func (c *StateCache) get(key stateCacheKey) (cachedStatePayload, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return cachedStatePayload{}, false
	}
	c.clock++
	entry.lastUsed = c.clock
	return cloneCachedStatePayload(*entry), true
}

func (c *StateCache) put(key stateCacheKey, val cachedStatePayload) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key.rev > c.maxRev {
		c.maxRev = key.rev
		for k := range c.entries {
			if k.rev < c.maxRev {
				delete(c.entries, k)
			}
		}
	} else if key.rev < c.maxRev {
		return
	}
	c.clock++
	stored := cloneCachedStatePayload(val)
	stored.lastUsed = c.clock
	c.entries[key] = &stored
	for len(c.entries) > c.maxEntries {
		var oldestKey stateCacheKey
		var oldestClock uint64
		first := true
		for k, v := range c.entries {
			if first || v.lastUsed < oldestClock {
				oldestKey = k
				oldestClock = v.lastUsed
				first = false
			}
		}
		delete(c.entries, oldestKey)
	}
}

func cloneCachedStatePayload(in cachedStatePayload) cachedStatePayload {
	return cachedStatePayload{
		raw:            json.RawMessage(bytes.Clone(in.raw)),
		fromSummarySQL: in.fromSummarySQL,
		unblocks:       cloneUnblocksMap(in.unblocks),
		lastUsed:       in.lastUsed,
	}
}

func cloneUnblocksMap(in map[string]DecisionUnblocks) map[string]DecisionUnblocks {
	if in == nil {
		return nil
	}
	out := make(map[string]DecisionUnblocks, len(in))
	for k, v := range in {
		cloned := DecisionUnblocks{
			Count:           v.Count,
			DependsOnOption: v.DependsOnOption,
			Tasks:           slices.Clone(v.Tasks),
		}
		if len(v.ByOption) > 0 {
			cloned.ByOption = make([]OptionUnblocks, len(v.ByOption))
			for i, opt := range v.ByOption {
				cloned.ByOption[i] = OptionUnblocks{
					Option: opt.Option,
					Count:  opt.Count,
					Tasks:  slices.Clone(opt.Tasks),
				}
			}
		}
		out[k] = cloned
	}
	return out
}

// loadCoalescedDBState shares a revision's DB payload among concurrent requests
// with the same projection and visibility. Each caller can stop waiting independently.
func (s State) loadCoalescedDBState(ctx context.Context, opts StateOptions, canSeePrivate bool) (cachedStatePayload, error) {
	if s.Cache == nil {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	revSource, ok := s.Source.(RevisionedStateSource)
	if !ok {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	rev, err := revSource.Revision(ctx)
	if err != nil {
		return cachedStatePayload{}, err
	}
	if rev <= 0 {
		return s.readAndFilterState(ctx, opts, canSeePrivate)
	}
	key := stateCacheKey{
		rev:              rev,
		canSeePrivate:    canSeePrivate,
		mode:             opts.Mode,
		closedLimit:      opts.ClosedLimit,
		includeSources:   opts.IncludeSources,
		omitLetterBodies: opts.OmitLetterBodies,
	}
	if hit, found := s.Cache.get(key); found {
		return hit, nil
	}
	if err := ctx.Err(); err != nil {
		return cachedStatePayload{}, err
	}
	ch := s.Cache.group.DoChan(key.flightKey(), func() (any, error) {
		if hit, found := s.Cache.get(key); found {
			return hit, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateCacheLoadTimeout)
		defer cancel()
		loaded, loadErr := s.readAndFilterState(loadCtx, opts, canSeePrivate)
		if loadErr != nil {
			return nil, loadErr
		}
		s.Cache.put(key, loaded)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		return cachedStatePayload{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return cachedStatePayload{}, res.Err
		}
		return cloneCachedStatePayload(res.Val.(cachedStatePayload)), nil
	}
}
