package langast

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestGitBlobOIDMatchesGitFormat(t *testing.T) {
	t.Parallel()

	samples := [][]byte{
		{},
		[]byte("hello\n"),
		[]byte("package demo\nfunc Run() int { return 42 }\n"),
	}
	for _, sample := range samples {
		wantRaw := append([]byte(fmt.Sprintf("blob %d\x00", len(sample))), sample...)
		sum := sha256.Sum256(wantRaw)
		want := hex.EncodeToString(sum[:])
		if got := GitBlobOID(sample); got != want {
			t.Fatalf("GitBlobOID(%q) = %s, want %s", sample, got, want)
		}
	}

	a := []byte("package demo\nfunc Run() int { return 1 }\n")
	b := []byte("package demo\nfunc Run() int { return 2 }\n")
	if GitBlobOID(a) == GitBlobOID(b) {
		t.Fatalf("expected distinct blob OIDs when 1 byte differs")
	}

	k1 := NewBlobCacheKey(LangGo, " internal/demo/app.go ", a)
	k2 := NewBlobCacheKey(LangGo, "internal/demo/app.go", a)
	if k1 != k2 {
		t.Fatalf("expected normalized keys to match: %+v vs %+v", k1, k2)
	}
	kLang := NewBlobCacheKey(LangJava, "internal/demo/app.go", a)
	if k1 == kLang {
		t.Fatalf("expected keys with different languages to differ")
	}
}

func TestBlobCacheOutlineHitMissAndByteIdenticalOutput(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCache(16)
	cases := []struct {
		path string
		src  string
	}{
		{
			path: "internal/billing/invoice.go",
			src:  "package billing\nimport \"context\"\ntype Invoice struct { ID string }\nfunc (i Invoice) Validate(ctx context.Context) bool { return i.ID != \"\" }\n",
		},
		{
			path: "service/src/main/java/ru/OrderController.java",
			src:  "package ru.demo;\nimport org.springframework.web.bind.annotation.RestController;\n@RestController\npublic class OrderController {\n    public record OrderDto(String id) {}\n    public OrderDto latest() { return new OrderDto(\"1\"); }\n}\n",
		},
		{
			path: "web/src/components/OrderCard.tsx",
			src:  "import React from \"react\";\nexport interface Props { title: string; }\nexport function OrderCard(p: Props) { return <div>{p.title}</div>; }\n",
		},
		{
			path: "scripts/worker.py",
			src:  "import os\nclass Worker:\n    def run(self):\n        return os.name\n",
		},
		{
			path: "crates/core/src/lib.rs",
			src:  "use std::fmt;\npub struct Engine;\nimpl Engine { pub fn start(&self) {} }\n",
		},
		{
			path: "service/src/main/java/ru/Broken.java",
			src:  "package ru.demo;\npublic class Broken { void ok() { int x = ; }\n",
		},
	}

	first := make([]FileOutline, len(cases))
	for i, tc := range cases {
		out, err := OutlineFileWithCache(tc.path, []byte(tc.src), cache)
		if err != nil {
			t.Fatalf("first OutlineFileWithCache(%s): %v", tc.path, err)
		}
		first[i] = out
	}
	s1 := cache.Stats()
	if s1.Misses != int64(len(cases)) || s1.Hits != 0 || s1.Entries != len(cases) {
		t.Fatalf("after first run: stats = %+v, want misses=%d hits=0 entries=%d", s1, len(cases), len(cases))
	}

	for i, tc := range cases {
		cached, err := OutlineFileWithCache(tc.path, []byte(tc.src), cache)
		if err != nil {
			t.Fatalf("second OutlineFileWithCache(%s): %v", tc.path, err)
		}
		uncached, err := OutlineFileWithCache(tc.path, []byte(tc.src), nil)
		if err != nil {
			t.Fatalf("uncached OutlineFileWithCache(%s): %v", tc.path, err)
		}
		if !reflect.DeepEqual(cached, uncached) || !reflect.DeepEqual(first[i], cached) {
			t.Fatalf("outline mismatch for %s:\ncached:   %+v\nuncached: %+v", tc.path, cached, uncached)
		}
		bCached, err := json.Marshal(cached)
		if err != nil {
			t.Fatalf("marshal cached: %v", err)
		}
		bUncached, err := json.Marshal(uncached)
		if err != nil {
			t.Fatalf("marshal uncached: %v", err)
		}
		if !bytes.Equal(bCached, bUncached) {
			t.Fatalf("JSON mismatch for %s:\ncached:   %s\nuncached: %s", tc.path, bCached, bUncached)
		}
		if FormatOutlineText(cached) != FormatOutlineText(uncached) {
			t.Fatalf("FormatOutlineText mismatch for %s", tc.path)
		}
	}
	s2 := cache.Stats()
	if s2.Hits != int64(len(cases)) || s2.Misses != s1.Misses {
		t.Fatalf("after second run: stats = %+v, want hits=%d misses=%d", s2, len(cases), s1.Misses)
	}

	if _, err := OutlineFileWithCache("README.md", []byte("# doc"), cache); err == nil {
		t.Fatalf("expected error for unsupported extension")
	}
	if _, err := OutlineFileWithCache("bad.go", []byte("package bad\nfunc ({"), cache); err == nil {
		t.Fatalf("expected parse error for invalid Go source")
	}
	if got := cache.Stats().Entries; got != len(cases) {
		t.Fatalf("failed parses must not be stored in cache: entries=%d want=%d", got, len(cases))
	}
}

func TestBlobCacheBuildRepoMapAndFindRefsReuse(t *testing.T) {
	cache := NewBlobOutlineCache(DefaultBlobCacheMaxEntries)
	prev := SetDefaultBlobCache(cache)
	defer SetDefaultBlobCache(prev)

	root := buildPolyglotFixtureRepo(t)
	opts := RepoMapOptions{
		Budget: 8192,
		ComponentResolver: func(rel string) string {
			if strings.HasPrefix(rel, "internal/") {
				return "go-core"
			}
			return "other"
		},
	}

	rm1, err := BuildRepoMap(root, opts)
	if err != nil {
		t.Fatalf("first BuildRepoMap: %v", err)
	}
	s1 := cache.Stats()
	id1 := cache.identStats()
	if s1.Misses != int64(rm1.TotalFiles) || s1.Hits != 0 || s1.Entries != rm1.TotalFiles {
		t.Fatalf("first BuildRepoMap cache stats = %+v, want misses=%d hits=0", s1, rm1.TotalFiles)
	}
	if id1.Misses != int64(rm1.TotalFiles) || id1.Hits != 0 {
		t.Fatalf("first BuildRepoMap ident stats = %+v, want misses=%d hits=0", id1, rm1.TotalFiles)
	}

	rm2, err := BuildRepoMap(root, opts)
	if err != nil {
		t.Fatalf("second BuildRepoMap: %v", err)
	}
	s2 := cache.Stats()
	id2 := cache.identStats()
	if deltaHits, deltaMisses := s2.Hits-s1.Hits, s2.Misses-s1.Misses; deltaHits != int64(rm1.TotalFiles) || deltaMisses != 0 {
		t.Fatalf("second BuildRepoMap outline delta hits=%d misses=%d, want hits=%d misses=0", deltaHits, deltaMisses, rm1.TotalFiles)
	}
	if deltaHits, deltaMisses := id2.Hits-id1.Hits, id2.Misses-id1.Misses; deltaHits != int64(rm1.TotalFiles) || deltaMisses != 0 {
		t.Fatalf("second BuildRepoMap ident delta hits=%d misses=%d, want hits=%d misses=0", deltaHits, deltaMisses, rm1.TotalFiles)
	}

	b1, err := json.Marshal(rm1)
	if err != nil {
		t.Fatalf("marshal rm1: %v", err)
	}
	b2, err := json.Marshal(rm2)
	if err != nil {
		t.Fatalf("marshal rm2: %v", err)
	}
	if !bytes.Equal(b1, b2) || rm1.Text != rm2.Text {
		t.Fatalf("BuildRepoMap cached output differs from cold output")
	}

	// Modify 1 byte in one source file and verify exactly 1 miss + (N-1) hits and updated output.
	targetFile := filepath.Join(root, "internal", "billing", "invoice.go")
	origBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	modified := bytes.Replace(origBytes, []byte("CalculateTotal"), []byte("CalculateTotbl"), 1)
	if err := os.WriteFile(targetFile, modified, 0o644); err != nil {
		t.Fatalf("write modified fixture: %v", err)
	}

	rm3, err := BuildRepoMap(root, opts)
	if err != nil {
		t.Fatalf("third BuildRepoMap: %v", err)
	}
	s3 := cache.Stats()
	if deltaHits, deltaMisses := s3.Hits-s2.Hits, s3.Misses-s2.Misses; deltaMisses != 1 || deltaHits != int64(rm3.TotalFiles-1) {
		t.Fatalf("after 1-byte edit: delta hits=%d misses=%d, want hits=%d misses=1", deltaHits, deltaMisses, rm3.TotalFiles-1)
	}
	if !strings.Contains(rm3.Text, "CalculateTotbl") {
		t.Fatalf("expected updated symbol CalculateTotbl in RepoMap text:\n%s", rm3.Text)
	}

	// Verify FindRefs also hits cache on second run with identical JSON output.
	cache.Reset()
	refs1, err := FindRefs(root, "ProfileCompiler", "", 50)
	if err != nil {
		t.Fatalf("first FindRefs: %v", err)
	}
	rs1 := cache.Stats()
	if rs1.Misses == 0 || rs1.Hits != 0 {
		t.Fatalf("first FindRefs stats = %+v, want misses>0 hits=0", rs1)
	}
	refs2, err := FindRefs(root, "ProfileCompiler", "", 50)
	if err != nil {
		t.Fatalf("second FindRefs: %v", err)
	}
	rs2 := cache.Stats()
	if rs2.Hits != rs1.Misses || rs2.Misses != rs1.Misses {
		t.Fatalf("second FindRefs stats = %+v, want hits=%d misses=%d", rs2, rs1.Misses, rs1.Misses)
	}
	rb1, _ := json.Marshal(refs1)
	rb2, _ := json.Marshal(refs2)
	if !bytes.Equal(rb1, rb2) {
		t.Fatalf("FindRefs cached output differs from cold output")
	}
}

func TestBlobCacheOneByteChangeInvalidatesEntry(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCache(16)
	src1 := []byte("package p\nfunc Foo() int { return 1 }\n")
	src2 := []byte("package p\nfunc Fob() int { return 1 }\n")

	out1, err := OutlineFileWithCache("pkg/a.go", src1, cache)
	if err != nil {
		t.Fatalf("outline src1: %v", err)
	}
	if len(out1.Symbols) != 1 || out1.Symbols[0].Name != "Foo" {
		t.Fatalf("unexpected out1 symbols: %+v", out1.Symbols)
	}
	if st := cache.Stats(); st.Misses != 1 || st.Hits != 0 {
		t.Fatalf("after first parse: stats = %+v", st)
	}

	if _, err := OutlineFileWithCache("pkg/a.go", src1, cache); err != nil {
		t.Fatalf("outline src1 repeat: %v", err)
	}
	if st := cache.Stats(); st.Misses != 1 || st.Hits != 1 {
		t.Fatalf("after repeat parse: stats = %+v", st)
	}

	out2, err := OutlineFileWithCache("pkg/a.go", src2, cache)
	if err != nil {
		t.Fatalf("outline src2: %v", err)
	}
	if len(out2.Symbols) != 1 || out2.Symbols[0].Name != "Fob" {
		t.Fatalf("unexpected out2 symbols: %+v", out2.Symbols)
	}
	if st := cache.Stats(); st.Misses != 2 || st.Hits != 1 || st.Entries != 2 {
		t.Fatalf("after 1-byte change: stats = %+v, want misses=2 hits=1 entries=2", st)
	}
}

func TestBlobCacheMutationIsolation(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCache(16)
	src := []byte(`package com.acme;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class OrderController {
    @GetMapping("/orders")
    public String list() { return "ok"; }
}
`)
	path := "service/src/main/java/com/acme/OrderController.java"
	baseline, err := OutlineFileWithCache(path, src, nil)
	if err != nil {
		t.Fatalf("uncached outline: %v", err)
	}

	first, err := OutlineFileWithCache(path, src, cache)
	if err != nil {
		t.Fatalf("first cached outline: %v", err)
	}
	// Mutate every slice and nested child on the returned value.
	first.Imports[0] = "MUTATED_IMPORT"
	first.Annotations[0] = "@MUTATED"
	first.Symbols[0].Name = "MutatedController"
	first.Symbols[0].Annotations[0] = "@MutatedClass"
	first.Symbols[0].Children[0].Name = "mutatedList"
	first.Symbols[0].Children[0].Annotations[0] = "@MutatedMethod"
	first.Symbols = append(first.Symbols, SymbolOutline{Name: "Injected"})

	second, err := OutlineFileWithCache(path, src, cache)
	if err != nil {
		t.Fatalf("second cached outline: %v", err)
	}
	if !reflect.DeepEqual(second, baseline) {
		t.Fatalf("cached entry corrupted by caller mutation:\ngot:  %+v\nwant: %+v", second, baseline)
	}

	// Verify Put also clones on write.
	key := NewBlobCacheKey(LangGo, "pkg/direct.go", []byte("package p"))
	input := FileOutline{
		Path:    "pkg/direct.go",
		Imports: []string{"fmt"},
		Symbols: []SymbolOutline{{Name: "Orig", Annotations: []string{"@A"}, Children: []SymbolOutline{{Name: "Child"}}}},
	}
	cache.Put(key, input)
	input.Imports[0] = "CORRUPT"
	input.Symbols[0].Name = "CORRUPT"
	input.Symbols[0].Annotations[0] = "@CORRUPT"
	input.Symbols[0].Children[0].Name = "CORRUPT"

	got, ok := cache.Get(key)
	if !ok {
		t.Fatalf("expected direct Put entry to be present")
	}
	if got.Imports[0] != "fmt" || got.Symbols[0].Name != "Orig" || got.Symbols[0].Annotations[0] != "@A" || got.Symbols[0].Children[0].Name != "Child" {
		t.Fatalf("Put failed to isolate caller mutation: %+v", got)
	}
}

func TestBlobCacheLRUEvictionAndReset(t *testing.T) {
	t.Parallel()

	if def := NewBlobOutlineCache(0); def.MaxEntries() != DefaultBlobCacheMaxEntries {
		t.Fatalf("default MaxEntries = %d, want %d", def.MaxEntries(), DefaultBlobCacheMaxEntries)
	}

	cache := NewBlobOutlineCache(3)
	mk := func(id string) (BlobCacheKey, FileOutline) {
		src := []byte("package p\nfunc F" + id + "() {}\n")
		return NewBlobCacheKey(LangGo, "pkg/"+id+".go", src), FileOutline{Path: "pkg/" + id + ".go", Symbols: []SymbolOutline{{Name: "F" + id}}}
	}
	k1, v1 := mk("1")
	k2, v2 := mk("2")
	k3, v3 := mk("3")
	k4, v4 := mk("4")

	cache.Put(k1, v1)
	cache.Put(k2, v2)
	cache.Put(k3, v3)
	if st := cache.Stats(); st.Entries != 3 || st.Evictions != 0 {
		t.Fatalf("after 3 puts: stats = %+v", st)
	}

	// Promote k1 to MRU; k2 becomes LRU.
	if _, ok := cache.Get(k1); !ok {
		t.Fatalf("expected k1 hit")
	}
	// Updating k3 in place must not evict anything and promotes k3 to MRU; k2 stays LRU.
	v3.Package = "updated"
	cache.Put(k3, v3)
	if st := cache.Stats(); st.Entries != 3 || st.Evictions != 0 {
		t.Fatalf("after in-place update: stats = %+v", st)
	}

	// Inserting k4 must evict k2.
	cache.Put(k4, v4)
	if st := cache.Stats(); st.Entries != 3 || st.Evictions != 1 {
		t.Fatalf("after eviction: stats = %+v, want entries=3 evictions=1", st)
	}
	if _, ok := cache.Get(k2); ok {
		t.Fatalf("expected LRU key k2 to be evicted")
	}
	for _, k := range []BlobCacheKey{k1, k3, k4} {
		if _, ok := cache.Get(k); !ok {
			t.Fatalf("expected key %s to remain cached", k.Scope)
		}
	}

	cache.Reset()
	if st := cache.Stats(); st != (BlobCacheStats{}) {
		t.Fatalf("after Reset: stats = %+v, want zero", st)
	}
	if _, ok := cache.Get(k4); ok {
		t.Fatalf("expected miss after Reset")
	}
}

func TestBlobCacheConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	cache := NewBlobOutlineCache(12)
	const variants = 28
	paths := make([]string, variants)
	srcs := make([][]byte, variants)
	wantNames := make([]string, variants)
	for i := range variants {
		name := fmt.Sprintf("Handler%d", i)
		paths[i] = fmt.Sprintf("pkg/handler_%d.go", i)
		srcs[i] = []byte(fmt.Sprintf("package pkg\nfunc %s() int { return %d }\n", name, i))
		wantNames[i] = name
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := range 16 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := range 80 {
				idx := (worker*7 + step) % variants
				out, err := OutlineFileWithCache(paths[idx], srcs[idx], cache)
				if err != nil {
					errCh <- fmt.Errorf("worker %d outline %d: %w", worker, idx, err)
					return
				}
				if len(out.Symbols) != 1 || out.Symbols[0].Name != wantNames[idx] {
					errCh <- fmt.Errorf("worker %d idx %d: got symbols %+v, want %s", worker, idx, out.Symbols, wantNames[idx])
					return
				}
				// Aggressively mutate returned slice to verify isolation under concurrency.
				out.Symbols[0].Name = "CORRUPTED"
				if step%10 == 0 {
					_ = cache.Stats()
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	st := cache.Stats()
	if st.Entries > cache.MaxEntries() {
		t.Fatalf("cache entries %d exceeded maxEntries %d", st.Entries, cache.MaxEntries())
	}
	if st.Hits == 0 || st.Misses == 0 || st.Evictions == 0 {
		t.Fatalf("expected concurrent hits, misses, and evictions, got %+v", st)
	}
}
