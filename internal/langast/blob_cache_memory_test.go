package langast

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestBlobCacheByteAccountingAndReset(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCache(16)
	if got := cache.MaxBytes(); got != DefaultBlobCacheMaxBytes {
		t.Fatalf("default MaxBytes() = %d, want %d", got, DefaultBlobCacheMaxBytes)
	}

	kOutline := NewBlobCacheKey(LangGo, "pkg/service.go", []byte("outline-v1"))
	outline := FileOutline{
		Path:        "pkg/service.go",
		Language:    LangGo,
		Package:     "service",
		Lines:       40,
		Imports:     []string{"context", "fmt"},
		Annotations: []string{"@Service"},
		Symbols: []SymbolOutline{
			{
				Name:      "OrderService",
				Qualified: "service.OrderService",
				Kind:      "struct",
				Exported:  true,
				Signature: "type OrderService struct",
				Children: []SymbolOutline{
					{Name: "Create", Qualified: "OrderService.Create", Kind: "method", Exported: true},
				},
			},
		},
	}
	wantOutlineBytes := estimateOutlineBytes(kOutline, outline)
	if wantOutlineBytes <= 0 {
		t.Fatalf("estimateOutlineBytes = %d, want > 0", wantOutlineBytes)
	}
	cache.Put(kOutline, outline)

	kIdent := NewBlobCacheKey(LangGo, "idents", []byte("idents-v1"))
	tokens := []identToken{
		{name: "OrderService", line: 1, col: 1},
		{name: "Create", line: 2, col: 5},
		{name: "Alpha", line: 3, col: 9},
	}
	wantIdentBytes := estimateIdentsBytes(kIdent, tokens)
	if wantIdentBytes <= 0 {
		t.Fatalf("estimateIdentsBytes = %d, want > 0", wantIdentBytes)
	}
	cache.putIdents(kIdent, tokens)

	if _, ok := cache.getIdents(kIdent); !ok {
		t.Fatalf("expected ident cache hit")
	}
	if _, ok := cache.getIdents(NewBlobCacheKey(LangGo, "idents", []byte("missing"))); ok {
		t.Fatalf("expected ident cache miss")
	}

	st := cache.Stats()
	if st.OutlineBytes != wantOutlineBytes {
		t.Fatalf("OutlineBytes = %d, want %d", st.OutlineBytes, wantOutlineBytes)
	}
	if st.IdentBytes != wantIdentBytes {
		t.Fatalf("IdentBytes = %d, want %d", st.IdentBytes, wantIdentBytes)
	}
	if st.TotalBytes != wantOutlineBytes+wantIdentBytes {
		t.Fatalf("TotalBytes = %d, want %d", st.TotalBytes, wantOutlineBytes+wantIdentBytes)
	}
	if st.IdentEntries != 1 || st.IdentHits != 1 || st.IdentMisses != 1 {
		t.Fatalf("unexpected ident counters in Stats(): %+v", st)
	}

	// In-place update (shrinking) must update byte totals without drift.
	smallerTokens := tokens[:1]
	wantSmallerBytes := estimateIdentsBytes(kIdent, smallerTokens)
	cache.putIdents(kIdent, smallerTokens)
	stAfterUpdate := cache.Stats()
	if stAfterUpdate.IdentBytes != wantSmallerBytes {
		t.Fatalf("after shrinking update: IdentBytes = %d, want %d", stAfterUpdate.IdentBytes, wantSmallerBytes)
	}
	if stAfterUpdate.TotalBytes != wantOutlineBytes+wantSmallerBytes {
		t.Fatalf("after shrinking update: TotalBytes = %d, want %d", stAfterUpdate.TotalBytes, wantOutlineBytes+wantSmallerBytes)
	}

	cache.Reset()
	if got := cache.Stats(); got != (BlobCacheStats{}) {
		t.Fatalf("after Reset: Stats() = %+v, want zero", got)
	}
	if cache.MaxBytes() != DefaultBlobCacheMaxBytes || cache.MaxEntries() != 16 {
		t.Fatalf("Reset must preserve limits: maxBytes=%d maxEntries=%d", cache.MaxBytes(), cache.MaxEntries())
	}
}

func TestBlobCacheOversizedEntryAndBudgetResizing(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCacheWithLimits(64, 4096)
	if cache.MaxBytes() != 4096 {
		t.Fatalf("MaxBytes() = %d, want 4096", cache.MaxBytes())
	}

	// Single entry larger than MaxBytes must not be cached.
	bigTokens := make([]identToken, 200)
	for i := range bigTokens {
		bigTokens[i] = identToken{name: "IdentifierName", line: i + 1, col: 1}
	}
	kBig := NewBlobCacheKey(LangGo, "idents", []byte("big"))
	cache.putIdents(kBig, bigTokens)
	if _, ok := cache.getIdents(kBig); ok {
		t.Fatalf("oversized ident entry must not be cached")
	}
	if st := cache.Stats(); st.TotalBytes != 0 || st.IdentEntries != 0 {
		t.Fatalf("expected empty cache after oversized put, got %+v", st)
	}

	// Updating an existing key to an oversized value must evict the stale entry.
	smallTokens := []identToken{{name: "Small", line: 1, col: 1}}
	cache.putIdents(kBig, smallTokens)
	if _, ok := cache.getIdents(kBig); !ok {
		t.Fatalf("expected small entry to be cached")
	}
	cache.putIdents(kBig, bigTokens)
	if _, ok := cache.getIdents(kBig); ok {
		t.Fatalf("stale entry must be removed when updated with oversized payload")
	}
	if st := cache.Stats(); st.TotalBytes != 0 || st.IdentEntries != 0 {
		t.Fatalf("expected zero bytes after removing oversized update, got %+v", st)
	}

	// A newly inserted entry that fits within MaxBytes must displace the other cache instead of itself.
	kOutline := NewBlobCacheKey(LangGo, "pkg/a.go", []byte("outline"))
	outline := FileOutline{
		Path:    "pkg/a.go",
		Imports: []string{strings.Repeat("a", 1200)},
		Symbols: []SymbolOutline{{Name: "A", Signature: strings.Repeat("b", 1200)}},
	}
	outlineBytes := estimateOutlineBytes(kOutline, outline)
	identTokens := make([]identToken, 60)
	for i := range identTokens {
		identTokens[i] = identToken{name: "PayloadIdent", line: i + 1, col: 1}
	}
	identBytes := estimateIdentsBytes(kBig, identTokens)
	budget := max(outlineBytes, identBytes) + 64
	if outlineBytes+identBytes <= budget {
		t.Fatalf("test setup error: expected combined size %d > budget %d", outlineBytes+identBytes, budget)
	}

	cache.SetMaxBytes(budget)
	cache.Put(kOutline, outline)
	cache.putIdents(kBig, identTokens)
	if _, ok := cache.getIdents(kBig); !ok {
		t.Fatalf("newly inserted ident entry that fits within budget was unexpectedly evicted")
	}
	if st := cache.Stats(); st.TotalBytes > cache.MaxBytes() || st.Entries != 0 {
		t.Fatalf("expected older outline to be evicted to satisfy budget: stats=%+v maxBytes=%d", st, cache.MaxBytes())
	}

	// Shrinking MaxBytes immediately evicts existing entries.
	cache.SetMaxBytes(128)
	if st := cache.Stats(); st.TotalBytes > 128 || st.IdentEntries != 0 {
		t.Fatalf("SetMaxBytes(128) failed to evict over-budget entries: %+v", st)
	}

	// Non-positive SetMaxBytes restores DefaultBlobCacheMaxBytes.
	cache.SetMaxBytes(0)
	if cache.MaxBytes() != DefaultBlobCacheMaxBytes {
		t.Fatalf("SetMaxBytes(0) -> MaxBytes() = %d, want %d", cache.MaxBytes(), DefaultBlobCacheMaxBytes)
	}
}

func TestBlobCacheDenseFilesByteBudgetAndHeapBounded(t *testing.T) {
	cache := NewBlobOutlineCache(0)
	prev := SetDefaultBlobCache(cache)
	defer SetDefaultBlobCache(prev)

	root := writeSyntheticGoFiles(t, 64, "Add(Alpha,Beta,Delta)\n", 3072)

	readHeap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}

	baseHeap := readHeap()
	rm1, err := BuildRepoMap(root, RepoMapOptions{Budget: 512})
	if err != nil || rm1.TotalFiles != 64 {
		t.Fatalf("first BuildRepoMap failed: err=%v files=%d", err, rm1.TotalFiles)
	}
	st1 := cache.Stats()
	if st1.TotalBytes > cache.MaxBytes() {
		t.Fatalf("pass 1 TotalBytes=%d exceeded MaxBytes=%d", st1.TotalBytes, cache.MaxBytes())
	}
	if st1.TotalBytes != st1.OutlineBytes+st1.IdentBytes {
		t.Fatalf("TotalBytes=%d != OutlineBytes(%d)+IdentBytes(%d)", st1.TotalBytes, st1.OutlineBytes, st1.IdentBytes)
	}
	if st1.IdentEvictions == 0 || st1.IdentEntries >= 64 {
		t.Fatalf("expected byte-budget evictions for dense idents, got stats=%+v", st1)
	}
	if st1.Entries != 64 {
		t.Fatalf("expected lightweight outlines to stay cached (Entries=%d, want 64)", st1.Entries)
	}

	rm2, err := BuildRepoMap(root, RepoMapOptions{Budget: 512})
	if err != nil || rm2.TotalFiles != 64 {
		t.Fatalf("second BuildRepoMap failed: err=%v files=%d", err, rm2.TotalFiles)
	}
	st2 := cache.Stats()
	if st2.TotalBytes > cache.MaxBytes() {
		t.Fatalf("pass 2 TotalBytes=%d exceeded MaxBytes=%d", st2.TotalBytes, cache.MaxBytes())
	}
	if deltaHits, deltaMisses := st2.Hits-st1.Hits, st2.Misses-st1.Misses; deltaHits != 64 || deltaMisses != 0 {
		t.Fatalf("expected 100%% outline hit rate on pass 2: deltaHits=%d deltaMisses=%d", deltaHits, deltaMisses)
	}

	afterHeap := readHeap()
	heapDelta := afterHeap - baseHeap
	// Unbounded 64-file dense probe retained ~30.48 MB; with 16 MiB byte budget delta stays well below 24 MB.
	const maxAllowedHeapDelta int64 = 24 * 1000 * 1000
	if heapDelta > maxAllowedHeapDelta {
		t.Fatalf("retained HeapAlloc delta = %d bytes (%.2f MB), want <= %d bytes (stats=%+v)",
			heapDelta, float64(heapDelta)/1e6, maxAllowedHeapDelta, st2)
	}

	cache.Reset()
	if got := cache.Stats(); got != (BlobCacheStats{}) {
		t.Fatalf("after Reset: Stats() = %+v, want zero", got)
	}
}

func TestBlobCacheNormalFilesKeepFullHitRate(t *testing.T) {
	cache := NewBlobOutlineCache(0)
	prev := SetDefaultBlobCache(cache)
	defer SetDefaultBlobCache(prev)

	root := writeSyntheticGoFiles(t, 64, "// "+strings.Repeat("x", 18)+"\n", 512)

	rm1, err := BuildRepoMap(root, RepoMapOptions{Budget: 512})
	if err != nil || rm1.TotalFiles != 64 {
		t.Fatalf("first BuildRepoMap failed: err=%v files=%d", err, rm1.TotalFiles)
	}
	st1 := cache.Stats()

	rm2, err := BuildRepoMap(root, RepoMapOptions{Budget: 512})
	if err != nil || rm2.TotalFiles != 64 {
		t.Fatalf("second BuildRepoMap failed: err=%v files=%d", err, rm2.TotalFiles)
	}
	st2 := cache.Stats()

	if st2.Hits-st1.Hits != 64 || st2.Misses != st1.Misses {
		t.Fatalf("expected 100%% outline hit rate on normal files: st1=%+v st2=%+v", st1, st2)
	}
	if st2.IdentHits-st1.IdentHits != 64 || st2.IdentMisses != st1.IdentMisses {
		t.Fatalf("expected 100%% ident hit rate on normal files: st1=%+v st2=%+v", st1, st2)
	}
	if st2.Evictions != 0 || st2.IdentEvictions != 0 {
		t.Fatalf("expected zero evictions on normal files: %+v", st2)
	}
	if st2.TotalBytes <= 0 || st2.TotalBytes > cache.MaxBytes() {
		t.Fatalf("unexpected TotalBytes=%d (max=%d)", st2.TotalBytes, cache.MaxBytes())
	}
}

func TestBlobCacheByteBudgetConcurrentSafety(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCacheWithLimits(64, 32*1024)
	tokens := make([]identToken, 120)
	for i := range tokens {
		tokens[i] = identToken{name: fmt.Sprintf("Sym%d", i%17), line: i + 1, col: 1}
	}

	var wg sync.WaitGroup
	for g := range 12 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := range 60 {
				id := (worker*5 + step) % 24
				k := NewBlobCacheKey(LangGo, fmt.Sprintf("pkg/f%d.go", id), fmt.Appendf(nil, "v-%d", id))
				cache.Put(k, FileOutline{
					Path:    k.Scope,
					Package: "pkg",
					Symbols: []SymbolOutline{{Name: fmt.Sprintf("Fn%d", id)}},
				})
				_, _ = cache.Get(k)
				cache.putIdents(k, tokens)
				_, _ = cache.getIdents(k)
				if step%15 == 0 {
					limit := int64(24*1024 + (step%3)*8*1024)
					cache.SetMaxBytes(limit)
				}
				st := cache.Stats()
				if st.OutlineBytes < 0 || st.IdentBytes < 0 || st.TotalBytes != st.OutlineBytes+st.IdentBytes {
					t.Errorf("invalid byte stats under concurrency: %+v", st)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	st := cache.Stats()
	if st.TotalBytes > cache.MaxBytes() {
		t.Fatalf("final TotalBytes=%d exceeded MaxBytes=%d", st.TotalBytes, cache.MaxBytes())
	}
}

func writeSyntheticGoFiles(t *testing.T, count int, repeatedLine string, repeats int) string {
	t.Helper()
	root := t.TempDir()
	body := strings.Repeat(repeatedLine, repeats)
	for i := range count {
		src := fmt.Sprintf("package app\nfunc Worker%d() {\n%s}\n", i, body)
		path := filepath.Join(root, fmt.Sprintf("work%d.go", i))
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return root
}
