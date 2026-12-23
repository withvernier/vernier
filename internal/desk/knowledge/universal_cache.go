package knowledge

import (
	"cmp"
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
	"weak"

	"golang.org/x/sync/singleflight"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

type universalDocsKey struct {
	repoKey  string
	repoPath string
	sha      string
	scope    string
}

type universalCodeKey struct {
	repoKey  string
	repoPath string
	sha      string
}

type universalCachedDoc struct {
	hit          UniversalSearchHit
	body         string
	bodyLower    string
	activeChange bool
}

type universalCachedC4 struct {
	hit       UniversalSearchHit
	meta      string
	metaLower string
	snippet   string
}

type universalDocsEntry struct {
	key      universalDocsKey
	docs     map[string]string
	items    []universalCachedDoc
	c4       []universalCachedC4
	bm25Once sync.Once
	bm25     *rag.BM25Index
}

func (e *universalDocsEntry) bm25Index() *rag.BM25Index {
	if e == nil {
		return nil
	}
	e.bm25Once.Do(func() {
		bm25Files := make(map[string]string, len(e.items))
		for _, item := range e.items {
			rel := item.hit.Path
			if IsLocalSearchDocument(rel) && strings.IndexByte(item.body, 0) < 0 {
				bm25Files[rel] = item.body
			}
		}
		if len(bm25Files) > 0 {
			if idx := rag.NewBM25IndexFromFiles(bm25Files, e.key.scope, e.key.sha); idx.Len() > 0 {
				e.bm25 = idx
			}
		}
	})
	return e.bm25
}

type universalCodeFile struct {
	rel    string
	base   string
	isTest bool
}

type universalDBEntry struct {
	rev      int64
	snap     universalStateSnapshot
	hasSnap  bool
	zones    []dbgen.ZoneListAllRow
	hasZones bool
}

type universalDBSlot struct {
	entry universalDBEntry
	valid bool
}

// universalCache stores parsed repository documents, C4 components, tracked code
// paths, and DB snapshots keyed by immutable Git SHA, Desk DB revision, and private visibility.
type universalCache struct {
	docsMu    sync.RWMutex
	docsEntry *universalDocsEntry
	docsGroup singleflight.Group

	codeMu    sync.RWMutex
	codeKey   universalCodeKey
	codeFiles []universalCodeFile
	hasCode   bool
	codeGroup singleflight.Group

	dbMu    sync.RWMutex
	dbSlots [2]universalDBSlot // 0 = shared (no private), 1 = private (admin/maintainer)
	dbGroup singleflight.Group
}

func newUniversalCache() *universalCache {
	return &universalCache{}
}

// universalCacheByCache binds one universalCache to each persistent *Cache
// instance so per-request SearchService wrappers share warm caches without
// retaining reclaimed Cache values.
var universalCacheByCache sync.Map // map[weak.Pointer[Cache]]*universalCache

func universalCacheFor(c *Cache) *universalCache {
	if c == nil {
		return nil
	}
	key := weak.Make(c)
	if existing, ok := universalCacheByCache.Load(key); ok {
		runtime.KeepAlive(c)
		return existing.(*universalCache)
	}
	created := newUniversalCache()
	actual, loaded := universalCacheByCache.LoadOrStore(key, created)
	if !loaded {
		runtime.AddCleanup(c, func(k weak.Pointer[Cache]) {
			universalCacheByCache.Delete(k)
		}, key)
	}
	runtime.KeepAlive(c)
	return actual.(*universalCache)
}

func (c *universalCache) getDocs(ctx context.Context, key universalDocsKey, load func(context.Context) (map[string]string, error)) (*universalDocsEntry, error) {
	c.docsMu.RLock()
	if c.docsEntry != nil && c.docsEntry.key == key {
		entry := c.docsEntry
		c.docsMu.RUnlock()
		return entry, nil
	}
	c.docsMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sfKey := key.repoKey + "\x00" + key.repoPath + "\x00" + key.sha + "\x00" + key.scope
	ch := c.docsGroup.DoChan(sfKey, func() (any, error) {
		c.docsMu.RLock()
		if c.docsEntry != nil && c.docsEntry.key == key {
			entry := c.docsEntry
			c.docsMu.RUnlock()
			return entry, nil
		}
		c.docsMu.RUnlock()

		rawDocs, err := load(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		entry := buildUniversalDocsEntry(key, rawDocs)
		c.docsMu.Lock()
		c.docsEntry = entry
		c.docsMu.Unlock()
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		entry, _ := res.Val.(*universalDocsEntry)
		return entry, res.Err
	}
}

func (c *universalCache) getCodeFiles(ctx context.Context, key universalCodeKey, load func(context.Context) ([]universalCodeFile, error)) ([]universalCodeFile, error) {
	c.codeMu.RLock()
	if c.hasCode && c.codeKey == key {
		files := c.codeFiles
		c.codeMu.RUnlock()
		return files, nil
	}
	c.codeMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sfKey := key.repoKey + "\x00" + key.repoPath + "\x00" + key.sha
	ch := c.codeGroup.DoChan(sfKey, func() (any, error) {
		c.codeMu.RLock()
		if c.hasCode && c.codeKey == key {
			files := c.codeFiles
			c.codeMu.RUnlock()
			return files, nil
		}
		c.codeMu.RUnlock()

		files, err := load(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		c.codeMu.Lock()
		c.codeKey = key
		c.codeFiles = files
		c.hasCode = true
		c.codeMu.Unlock()
		return files, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		files, _ := res.Val.([]universalCodeFile)
		return files, res.Err
	}
}

func dbVisibilitySlot(canSeePrivate bool) int {
	if canSeePrivate {
		return 1
	}
	return 0
}

func (c *universalCache) getDBSnapshot(ctx context.Context, rev int64, load func(context.Context) (universalDBEntry, error)) (universalDBEntry, error) {
	return c.getDBSnapshotForVisibility(ctx, rev, deskkit.PrincipalFromContext(ctx).CanReviewOrMerge(), load)
}

func (c *universalCache) getDBSnapshotForVisibility(ctx context.Context, rev int64, canSeePrivate bool, load func(context.Context) (universalDBEntry, error)) (universalDBEntry, error) {
	if rev <= 0 {
		return load(ctx)
	}
	slot := dbVisibilitySlot(canSeePrivate)
	c.dbMu.RLock()
	if c.dbSlots[slot].valid && c.dbSlots[slot].entry.rev == rev {
		entry := c.dbSlots[slot].entry
		c.dbMu.RUnlock()
		return entry, nil
	}
	c.dbMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return universalDBEntry{}, err
	}
	sfKey := strconv.FormatInt(rev, 10) + ":shared"
	if canSeePrivate {
		sfKey = strconv.FormatInt(rev, 10) + ":private"
	}
	ch := c.dbGroup.DoChan(sfKey, func() (any, error) {
		c.dbMu.RLock()
		if c.dbSlots[slot].valid && c.dbSlots[slot].entry.rev == rev {
			entry := c.dbSlots[slot].entry
			c.dbMu.RUnlock()
			return entry, nil
		}
		c.dbMu.RUnlock()

		entry, err := load(context.WithoutCancel(ctx))
		if err != nil {
			return entry, err
		}
		entry.rev = rev
		c.dbMu.Lock()
		c.dbSlots[slot] = universalDBSlot{entry: entry, valid: true}
		c.dbMu.Unlock()
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return universalDBEntry{}, ctx.Err()
	case res := <-ch:
		entry, _ := res.Val.(universalDBEntry)
		return entry, res.Err
	}
}

func buildUniversalDocsEntry(key universalDocsKey, rawDocs map[string]string) *universalDocsEntry {
	entry := &universalDocsEntry{
		key:   key,
		docs:  rawDocs,
		items: make([]universalCachedDoc, 0, len(rawDocs)),
	}
	for rel, body := range rawDocs {
		if IsUniversalNoisePath(rel) || len(body) > MaxLocalSearchDocBytes || !utf8.ValidString(body) {
			continue
		}
		if rel == "openspec/architecture.yaml" {
			entry.c4 = parseUniversalC4(body)
		}
		entry.items = append(entry.items, buildUniversalCachedDoc(rel, body))
	}
	slices.SortFunc(entry.items, func(a, b universalCachedDoc) int {
		return cmp.Compare(a.hit.Path, b.hit.Path)
	})
	return entry
}
