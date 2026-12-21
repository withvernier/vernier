package langast

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// DefaultBlobCacheMaxEntries is the default bounded capacity of BlobOutlineCache.
const DefaultBlobCacheMaxEntries = 4096

// BlobCacheKey uniquely identifies a cached AST artifact by language, normalized path or mode, and Git blob OID.
type BlobCacheKey struct {
	Language Language
	Scope    string
	BlobOID  string
}

// BlobCacheStats reports telemetry counters for BlobOutlineCache.
type BlobCacheStats struct {
	Hits      int64 `json:"hits"`
	Misses    int64 `json:"misses"`
	Evictions int64 `json:"evictions"`
	Entries   int   `json:"entries"`
}

type blobLRUEntry[V any] struct {
	key   BlobCacheKey
	value V
}

type blobLRU[V any] struct {
	maxEntries int
	entries    map[BlobCacheKey]*list.Element
	order      *list.List
	hits       int64
	misses     int64
	evictions  int64
}

func newBlobLRU[V any](maxEntries int) blobLRU[V] {
	return blobLRU[V]{
		maxEntries: maxEntries,
		entries:    make(map[BlobCacheKey]*list.Element),
		order:      list.New(),
	}
}

func (l *blobLRU[V]) get(key BlobCacheKey) (V, bool) {
	elem, ok := l.entries[key]
	if !ok {
		l.misses++
		var zero V
		return zero, false
	}
	l.hits++
	l.order.MoveToFront(elem)
	return elem.Value.(*blobLRUEntry[V]).value, true
}

func (l *blobLRU[V]) put(key BlobCacheKey, value V) {
	if elem, ok := l.entries[key]; ok {
		elem.Value.(*blobLRUEntry[V]).value = value
		l.order.MoveToFront(elem)
		return
	}
	elem := l.order.PushFront(&blobLRUEntry[V]{key: key, value: value})
	l.entries[key] = elem
	for l.order.Len() > l.maxEntries {
		back := l.order.Back()
		if back == nil {
			break
		}
		l.order.Remove(back)
		delete(l.entries, back.Value.(*blobLRUEntry[V]).key)
		l.evictions++
	}
}

func (l *blobLRU[V]) reset() {
	clear(l.entries)
	l.order.Init()
	l.hits = 0
	l.misses = 0
	l.evictions = 0
}

// BlobOutlineCache is a concurrency-safe bounded LRU cache for parsed AST outlines keyed by Git blob OID.
type BlobOutlineCache struct {
	mu         sync.Mutex
	maxEntries int
	outlines   blobLRU[FileOutline]
	idents     blobLRU[[]identToken]
}

var defaultBlobCache atomic.Pointer[BlobOutlineCache]

func init() {
	defaultBlobCache.Store(NewBlobOutlineCache(DefaultBlobCacheMaxEntries))
}

// NewBlobOutlineCache creates a bounded LRU cache. Non-positive maxEntries uses DefaultBlobCacheMaxEntries.
func NewBlobOutlineCache(maxEntries int) *BlobOutlineCache {
	if maxEntries <= 0 {
		maxEntries = DefaultBlobCacheMaxEntries
	}
	return &BlobOutlineCache{
		maxEntries: maxEntries,
		outlines:   newBlobLRU[FileOutline](maxEntries),
		idents:     newBlobLRU[[]identToken](maxEntries),
	}
}

// DefaultBlobCache returns the process-wide default content-addressed outline cache.
func DefaultBlobCache() *BlobOutlineCache {
	if cache := defaultBlobCache.Load(); cache != nil {
		return cache
	}
	fresh := NewBlobOutlineCache(DefaultBlobCacheMaxEntries)
	if defaultBlobCache.CompareAndSwap(nil, fresh) {
		return fresh
	}
	return defaultBlobCache.Load()
}

// SetDefaultBlobCache replaces the default cache and returns the previous instance.
// Passing nil installs a fresh cache with DefaultBlobCacheMaxEntries capacity.
func SetDefaultBlobCache(cache *BlobOutlineCache) *BlobOutlineCache {
	if cache == nil {
		cache = NewBlobOutlineCache(DefaultBlobCacheMaxEntries)
	}
	return defaultBlobCache.Swap(cache)
}

// GitBlobOID computes the Git SHA-256 blob object ID ("blob <len>\x00" + content) as lowercase hex.
func GitBlobOID(content []byte) string {
	h := sha256.New()
	var hdr [32]byte
	prefix := append(hdr[:0], "blob "...)
	prefix = strconv.AppendInt(prefix, int64(len(content)), 10)
	prefix = append(prefix, 0)
	_, _ = h.Write(prefix)
	_, _ = h.Write(content)
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return hex.EncodeToString(sum[:])
}

// NewBlobCacheKey builds a content-addressed cache key for language, normalized path or mode, and source bytes.
func NewBlobCacheKey(lang Language, relPathOrMode string, content []byte) BlobCacheKey {
	return BlobCacheKey{
		Language: lang,
		Scope:    filepath.ToSlash(strings.TrimSpace(relPathOrMode)),
		BlobOID:  GitBlobOID(content),
	}
}

// MaxEntries returns the configured capacity limit of the cache.
func (c *BlobOutlineCache) MaxEntries() int {
	if c == nil {
		return 0
	}
	return c.maxEntries
}

// Get returns a deep copy of the cached FileOutline for key and updates LRU recency and hit/miss counters.
func (c *BlobOutlineCache) Get(key BlobCacheKey) (FileOutline, bool) {
	if c == nil {
		return FileOutline{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	val, ok := c.outlines.get(key)
	if !ok {
		return FileOutline{}, false
	}
	return cloneFileOutline(val), true
}

// Put stores a deep copy of outline under key and evicts least-recently-used entries beyond MaxEntries.
func (c *BlobOutlineCache) Put(key BlobCacheKey, outline FileOutline) {
	if c == nil {
		return
	}
	cloned := cloneFileOutline(outline)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outlines.put(key, cloned)
}

// Stats returns a snapshot of cache hit, miss, eviction, and current entry counts.
func (c *BlobOutlineCache) Stats() BlobCacheStats {
	if c == nil {
		return BlobCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return BlobCacheStats{
		Hits:      c.outlines.hits,
		Misses:    c.outlines.misses,
		Evictions: c.outlines.evictions,
		Entries:   len(c.outlines.entries),
	}
}

// Reset clears all cached entries and resets telemetry counters to zero.
func (c *BlobOutlineCache) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outlines.reset()
	c.idents.reset()
}

func (c *BlobOutlineCache) getIdents(key BlobCacheKey) ([]identToken, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	val, ok := c.idents.get(key)
	if !ok {
		return nil, false
	}
	return slices.Clone(val), true
}

func (c *BlobOutlineCache) putIdents(key BlobCacheKey, tokens []identToken) {
	if c == nil {
		return
	}
	cloned := slices.Clone(tokens)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.idents.put(key, cloned)
}

func (c *BlobOutlineCache) identStats() BlobCacheStats {
	if c == nil {
		return BlobCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return BlobCacheStats{
		Hits:      c.idents.hits,
		Misses:    c.idents.misses,
		Evictions: c.idents.evictions,
		Entries:   len(c.idents.entries),
	}
}

// OutlineFileWithCache parses src for filePath using cache when non-nil, or parses directly when cache is nil.
func OutlineFileWithCache(filePath string, src []byte, cache *BlobOutlineCache) (FileOutline, error) {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	lang := DetectByPath(norm)
	if lang == LangUnknown {
		return FileOutline{}, fmt.Errorf("неподдерживаемый исходный файл %q", filePath)
	}
	var key BlobCacheKey
	if cache != nil {
		key = NewBlobCacheKey(lang, norm, src)
		if cached, ok := cache.Get(key); ok {
			return cached, nil
		}
	}
	out, err := parseFileOutline(filePath, norm, lang, src)
	if err != nil {
		return FileOutline{}, err
	}
	if cache != nil {
		cache.Put(key, out)
	}
	return out, nil
}

func cloneFileOutline(in FileOutline) FileOutline {
	out := in
	out.Imports = slices.Clone(in.Imports)
	out.Annotations = slices.Clone(in.Annotations)
	out.Symbols = cloneSymbolOutlines(in.Symbols)
	return out
}

func cloneSymbolOutlines(in []SymbolOutline) []SymbolOutline {
	if in == nil {
		return nil
	}
	out := make([]SymbolOutline, len(in))
	for i, sym := range in {
		sym.Annotations = slices.Clone(sym.Annotations)
		sym.Children = cloneSymbolOutlines(sym.Children)
		out[i] = sym
	}
	return out
}
