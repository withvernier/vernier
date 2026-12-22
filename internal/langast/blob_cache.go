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
	"unsafe"
)

const (
	// DefaultBlobCacheMaxEntries is the default bounded capacity of BlobOutlineCache.
	DefaultBlobCacheMaxEntries = 4096
	// DefaultBlobCacheMaxBytes is the default bounded estimated memory budget (16 MiB)
	// shared across cached outlines and identifier token lists.
	DefaultBlobCacheMaxBytes int64 = 16 << 20

	lruListElementBytes = int64(unsafe.Sizeof(list.Element{}))
	lruMapEntryOverhead = int64(unsafe.Sizeof(BlobCacheKey{})) + 32
	stringHeaderBytes   = int64(unsafe.Sizeof(""))
)

// BlobCacheKey uniquely identifies a cached AST artifact by language, normalized path or mode, and Git blob OID.
type BlobCacheKey struct {
	Language Language
	Scope    string
	BlobOID  string
}

// BlobCacheStats reports telemetry counters and estimated memory usage for BlobOutlineCache.
type BlobCacheStats struct {
	Hits           int64 `json:"hits"`
	Misses         int64 `json:"misses"`
	Evictions      int64 `json:"evictions"`
	Entries        int   `json:"entries"`
	OutlineBytes   int64 `json:"outline_bytes"`
	IdentBytes     int64 `json:"ident_bytes"`
	TotalBytes     int64 `json:"total_bytes"`
	IdentEntries   int   `json:"ident_entries"`
	IdentHits      int64 `json:"ident_hits"`
	IdentMisses    int64 `json:"ident_misses"`
	IdentEvictions int64 `json:"ident_evictions"`
}

type blobLRUEntry[V any] struct {
	key   BlobCacheKey
	value V
	bytes int64
}

type blobLRU[V any] struct {
	maxEntries int
	entries    map[BlobCacheKey]*list.Element
	order      *list.List
	totalBytes int64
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

func (l *blobLRU[V]) put(key BlobCacheKey, value V, sizeBytes int64) {
	if elem, ok := l.entries[key]; ok {
		entry := elem.Value.(*blobLRUEntry[V])
		l.totalBytes += sizeBytes - entry.bytes
		entry.value = value
		entry.bytes = sizeBytes
		l.order.MoveToFront(elem)
		return
	}
	elem := l.order.PushFront(&blobLRUEntry[V]{key: key, value: value, bytes: sizeBytes})
	l.entries[key] = elem
	l.totalBytes += sizeBytes
	for l.order.Len() > l.maxEntries {
		if !l.evictOldest() {
			break
		}
	}
}

func (l *blobLRU[V]) remove(key BlobCacheKey) bool {
	elem, ok := l.entries[key]
	if !ok {
		return false
	}
	entry := elem.Value.(*blobLRUEntry[V])
	l.order.Remove(elem)
	delete(l.entries, key)
	l.totalBytes -= entry.bytes
	if l.totalBytes < 0 {
		l.totalBytes = 0
	}
	return true
}

func (l *blobLRU[V]) evictOldest() bool {
	back := l.order.Back()
	if back == nil {
		return false
	}
	entry := back.Value.(*blobLRUEntry[V])
	l.order.Remove(back)
	delete(l.entries, entry.key)
	l.totalBytes -= entry.bytes
	if l.totalBytes < 0 {
		l.totalBytes = 0
	}
	l.evictions++
	return true
}

func (l *blobLRU[V]) reset() {
	l.entries = make(map[BlobCacheKey]*list.Element)
	l.order.Init()
	l.totalBytes = 0
	l.hits = 0
	l.misses = 0
	l.evictions = 0
}

// BlobOutlineCache is a concurrency-safe bounded LRU cache for parsed AST outlines keyed by Git blob OID.
type BlobOutlineCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	outlines   blobLRU[FileOutline]
	idents     blobLRU[[]identToken]
}

var defaultBlobCache atomic.Pointer[BlobOutlineCache]

func init() {
	defaultBlobCache.Store(NewBlobOutlineCache(DefaultBlobCacheMaxEntries))
}

// NewBlobOutlineCache creates a bounded LRU cache. Non-positive maxEntries uses DefaultBlobCacheMaxEntries.
func NewBlobOutlineCache(maxEntries int) *BlobOutlineCache {
	return NewBlobOutlineCacheWithLimits(maxEntries, DefaultBlobCacheMaxBytes)
}

// NewBlobOutlineCacheWithLimits creates a bounded LRU cache with explicit entry and byte-budget limits.
// Non-positive limits fall back to DefaultBlobCacheMaxEntries and DefaultBlobCacheMaxBytes.
func NewBlobOutlineCacheWithLimits(maxEntries int, maxBytes int64) *BlobOutlineCache {
	if maxEntries <= 0 {
		maxEntries = DefaultBlobCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultBlobCacheMaxBytes
	}
	return &BlobOutlineCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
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

// MaxBytes returns the configured byte-budget limit shared across cached outlines and identifiers.
func (c *BlobOutlineCache) MaxBytes() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxBytes
}

// SetMaxBytes updates the shared byte budget and evicts LRU entries if current usage exceeds it.
// Non-positive values reset the budget to DefaultBlobCacheMaxBytes.
func (c *BlobOutlineCache) SetMaxBytes(maxBytes int64) {
	if c == nil {
		return
	}
	if maxBytes <= 0 {
		maxBytes = DefaultBlobCacheMaxBytes
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = maxBytes
	c.evictToBudgetLocked(false, false)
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

// Put stores a deep copy of outline under key and evicts least-recently-used entries beyond MaxEntries and MaxBytes.
func (c *BlobOutlineCache) Put(key BlobCacheKey, outline FileOutline) {
	if c == nil {
		return
	}
	cloned := cloneFileOutline(outline)
	sizeBytes := estimateOutlineBytes(key, cloned)
	c.mu.Lock()
	defer c.mu.Unlock()
	if sizeBytes > c.maxBytes {
		c.outlines.remove(key)
		return
	}
	c.outlines.put(key, cloned, sizeBytes)
	c.evictToBudgetLocked(true, false)
}

// Stats returns a snapshot of cache hit, miss, eviction, entry, and estimated byte-usage telemetry.
func (c *BlobOutlineCache) Stats() BlobCacheStats {
	if c == nil {
		return BlobCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return BlobCacheStats{
		Hits:           c.outlines.hits,
		Misses:         c.outlines.misses,
		Evictions:      c.outlines.evictions,
		Entries:        len(c.outlines.entries),
		OutlineBytes:   c.outlines.totalBytes,
		IdentBytes:     c.idents.totalBytes,
		TotalBytes:     c.outlines.totalBytes + c.idents.totalBytes,
		IdentEntries:   len(c.idents.entries),
		IdentHits:      c.idents.hits,
		IdentMisses:    c.idents.misses,
		IdentEvictions: c.idents.evictions,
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
	sizeBytes := estimateIdentsBytes(key, cloned)
	c.mu.Lock()
	defer c.mu.Unlock()
	if sizeBytes > c.maxBytes {
		c.idents.remove(key)
		return
	}
	c.idents.put(key, cloned, sizeBytes)
	c.evictToBudgetLocked(false, true)
}

func (c *BlobOutlineCache) identStats() BlobCacheStats {
	if c == nil {
		return BlobCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return BlobCacheStats{
		Hits:           c.idents.hits,
		Misses:         c.idents.misses,
		Evictions:      c.idents.evictions,
		Entries:        len(c.idents.entries),
		IdentBytes:     c.idents.totalBytes,
		TotalBytes:     c.idents.totalBytes,
		IdentEntries:   len(c.idents.entries),
		IdentHits:      c.idents.hits,
		IdentMisses:    c.idents.misses,
		IdentEvictions: c.idents.evictions,
	}
}

func (c *BlobOutlineCache) evictToBudgetLocked(protectOutlines, protectIdents bool) {
	for c.outlines.totalBytes+c.idents.totalBytes > c.maxBytes {
		canEvictOutlines := c.outlines.order.Len() > 0 && (!protectOutlines || c.outlines.order.Len() > 1)
		canEvictIdents := c.idents.order.Len() > 0 && (!protectIdents || c.idents.order.Len() > 1)
		switch {
		case canEvictOutlines && canEvictIdents:
			if c.idents.totalBytes >= c.outlines.totalBytes {
				c.idents.evictOldest()
			} else {
				c.outlines.evictOldest()
			}
		case canEvictIdents:
			c.idents.evictOldest()
		case canEvictOutlines:
			c.outlines.evictOldest()
		default:
			return
		}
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

func estimateOutlineBytes(key BlobCacheKey, out FileOutline) int64 {
	total := estimateEntryOverhead(key, int64(unsafe.Sizeof(blobLRUEntry[FileOutline]{})))
	total += estimateStringDataBytes(out.Path)
	total += estimateStringDataBytes(string(out.Language))
	total += estimateStringDataBytes(out.Package)
	total += estimateStringSliceBytes(out.Imports)
	total += estimateStringSliceBytes(out.Annotations)
	total += estimateSymbolSliceBytes(out.Symbols)
	return total
}

func estimateIdentsBytes(key BlobCacheKey, tokens []identToken) int64 {
	total := estimateEntryOverhead(key, int64(unsafe.Sizeof(blobLRUEntry[[]identToken]{})))
	total += int64(len(tokens)) * int64(unsafe.Sizeof(identToken{}))
	for i := range tokens {
		total += estimateStringDataBytes(tokens[i].name)
	}
	return total
}

func estimateEntryOverhead(key BlobCacheKey, nodeBytes int64) int64 {
	return nodeBytes + lruListElementBytes + lruMapEntryOverhead +
		estimateStringDataBytes(string(key.Language)) +
		estimateStringDataBytes(key.Scope) +
		estimateStringDataBytes(key.BlobOID)
}

func estimateStringDataBytes(s string) int64 {
	n := int64(len(s))
	if n == 0 {
		return 0
	}
	return (n + 7) &^ 7
}

func estimateStringSliceBytes(items []string) int64 {
	if len(items) == 0 {
		return 0
	}
	total := int64(len(items)) * stringHeaderBytes
	for _, s := range items {
		total += estimateStringDataBytes(s)
	}
	return total
}

func estimateSymbolSliceBytes(syms []SymbolOutline) int64 {
	if len(syms) == 0 {
		return 0
	}
	total := int64(len(syms)) * int64(unsafe.Sizeof(SymbolOutline{}))
	for i := range syms {
		s := &syms[i]
		total += estimateStringDataBytes(s.Name)
		total += estimateStringDataBytes(s.Qualified)
		total += estimateStringDataBytes(s.Kind)
		total += estimateStringDataBytes(s.Signature)
		total += estimateStringSliceBytes(s.Annotations)
		total += estimateSymbolSliceBytes(s.Children)
	}
	return total
}
