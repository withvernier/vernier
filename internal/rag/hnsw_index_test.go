package rag

import (
	"fmt"
	"math"
	"sync"
	"testing"
)

func TestHNSWVectorIndexNormalizedRanking(t *testing.T) {
	idx := NewMemoryVectorIndex()
	aligned := []float32{math.SmallestNonzeroFloat32, 0}
	idx.Upsert(
		VectorRecord{ChunkID: "aligned", DocURI: "doc1", SourceKey: "src", Authority: AuthorityNormative, SectionPath: "intro", Content: "text", Vector: aligned},
		VectorRecord{ChunkID: "angled", Vector: []float32{300, 400}},
		VectorRecord{ChunkID: "opposite", Vector: []float32{-100, 0}},
		VectorRecord{ChunkID: "other dimensions", Vector: []float32{1, 0, 0}},
	)
	if aligned[0] != math.SmallestNonzeroFloat32 {
		t.Fatal("Upsert changed the input vector")
	}
	aligned[0] = -1
	query := []float32{10, 0}
	hits := idx.Search(query, SearchFilter{}, 2)
	if len(hits) != 2 || hits[0] != (SearchHit{
		ChunkID: "aligned", DocURI: "doc1", SourceKey: "src", Authority: AuthorityNormative,
		SectionPath: "intro", Content: "text", Score: 1, VectorScore: 1, VectorRank: 1,
	}) || hits[1].ChunkID != "angled" || math.Abs(hits[1].Score-0.6) > 1e-6 ||
		hits[1].VectorScore != hits[1].Score || hits[1].VectorRank != 2 {
		t.Fatalf("unexpected normalized ranking: %+v", hits)
	}
	if query[0] != 10 {
		t.Fatal("Search changed the query")
	}
}

func TestHNSWVectorIndexSelectiveFilter(t *testing.T) {
	idx := NewHNSWVectorIndex()
	for i := range 96 {
		idx.Upsert(VectorRecord{
			ChunkID: fmt.Sprintf("near-%03d", i), SourceKey: "other",
			Authority: AuthorityFunctional, Vector: []float32{10, float32(i)},
		})
	}
	idx.Upsert(
		VectorRecord{ChunkID: "too high", SourceKey: "allowed", Authority: AuthorityNormative, Vector: []float32{1, 0}},
		VectorRecord{ChunkID: "too low", SourceKey: "allowed", Authority: AuthorityHistorical, Vector: []float32{1, 0}},
		VectorRecord{ChunkID: "unknown", SourceKey: "allowed", Vector: []float32{1, 0}},
		VectorRecord{ChunkID: "first", SourceKey: "allowed", Authority: AuthorityProduct, Vector: []float32{0, 1}},
		VectorRecord{ChunkID: "second", SourceKey: "allowed", Authority: AuthorityFunctional, Vector: []float32{-1, 0}},
	)
	filter := SearchFilter{SourceKeys: []string{"allowed", "absent"}, MinAuthority: AuthorityFunctional, MaxAuthority: AuthorityProduct}
	hits := idx.Search([]float32{1, 0}, filter, 2)
	if len(hits) != 2 || hits[0].ChunkID != "first" || hits[0].Score != 0 ||
		hits[1].ChunkID != "second" || hits[1].Score != -1 {
		t.Fatalf("selective filter did not fill topK: %+v", hits)
	}
	filter.SourceKeys = []string{"absent"}
	if hits := idx.Search([]float32{1, 0}, filter, 2); len(hits) != 0 {
		t.Fatalf("unmatched source returned hits: %+v", hits)
	}
}

func TestHNSWVectorIndexTiesAndInvalidInputs(t *testing.T) {
	idx := NewHNSWVectorIndex()
	for i := range 70 {
		idx.Upsert(VectorRecord{ChunkID: fmt.Sprintf("tie-%03d", i), Authority: AuthorityHistorical, Vector: []float32{2}})
	}
	idx.Upsert(
		VectorRecord{ChunkID: "normative", Authority: AuthorityNormative, Vector: []float32{1}},
		VectorRecord{ChunkID: "zero", Authority: AuthorityProduct, Vector: []float32{0}},
		VectorRecord{ChunkID: "normative", Vector: []float32{float32(math.NaN())}},
		VectorRecord{ChunkID: "infinite", Vector: []float32{float32(math.Inf(1))}},
		VectorRecord{ChunkID: "empty"},
		VectorRecord{Vector: []float32{1}},
	)
	if got := idx.Len(); got != 72 {
		t.Fatalf("Len() = %d, want 72", got)
	}
	for _, query := range [][]float32{{1}, {0}} {
		hits := idx.Search(query, SearchFilter{}, 2)
		if len(hits) != 2 || hits[0].ChunkID != "normative" {
			t.Fatalf("unexpected tie ordering with query %v: %+v", query, hits)
		}
		want := "tie-000"
		if query[0] == 0 {
			want = "zero"
		}
		if hits[1].ChunkID != want || hits[1].Score != float64(query[0]) {
			t.Fatalf("unexpected runner-up with query %v: %+v", query, hits)
		}
	}
	for _, query := range [][]float32{nil, {1, 2}, {float32(math.Inf(-1))}} {
		if hits := idx.Search(query, SearchFilter{}, 1); len(hits) != 0 {
			t.Fatalf("unexpected hits for query %v: %+v", query, hits)
		}
	}
	if hits := idx.Search([]float32{1}, SearchFilter{}, 0); len(hits) != 0 {
		t.Fatalf("zero topK returned hits: %+v", hits)
	}
}

func TestHNSWVectorIndexUpsertAndDelete(t *testing.T) {
	idx := NewHNSWVectorIndex()
	idx.Upsert(
		VectorRecord{ChunkID: "move", DocURI: "old", Vector: []float32{1, 0}},
		VectorRecord{ChunkID: "remove", DocURI: "old", Vector: []float32{1}},
	)
	idx.Upsert(
		VectorRecord{ChunkID: "move", DocURI: "new", Vector: []float32{-1, 0}},
		VectorRecord{ChunkID: "move", DocURI: "new", Vector: []float32{0, 1, 0}},
	)
	if hits := idx.Search([]float32{1, 0}, SearchFilter{}, 1); len(hits) != 0 {
		t.Fatalf("old dimension still contains the moved record: %+v", hits)
	}
	idx.DeleteByDoc("old")
	hits := idx.Search([]float32{0, 1, 0}, SearchFilter{}, 1)
	if idx.Len() != 1 || len(hits) != 1 || hits[0].ChunkID != "move" || hits[0].DocURI != "new" || hits[0].Score != 1 {
		t.Fatalf("replacement did not survive deletion of its previous document: %+v", hits)
	}
	idx.Upsert(VectorRecord{ChunkID: "same doc", DocURI: "new", Vector: []float32{1}})
	idx.DeleteByDoc("new")
	if idx.Len() != 0 {
		t.Fatalf("Len() after deleting a document spanning dimensions = %d", idx.Len())
	}
	idx.Upsert(VectorRecord{ChunkID: "move", Vector: []float32{0, 1, 0}})
	if hits := idx.Search([]float32{0, 1, 0}, SearchFilter{}, 1); len(hits) != 1 || hits[0].Score != 1 {
		t.Fatalf("could not search a reused dimension: %+v", hits)
	}
}

func TestHNSWVectorIndexConcurrentAccess(t *testing.T) {
	idx := NewHNSWVectorIndex()
	idx.Upsert(VectorRecord{ChunkID: "always", SourceKey: "stable", Vector: []float32{1, 0}})
	var workers sync.WaitGroup
	for i := range 4 {
		workers.Go(func() {
			id := fmt.Sprintf("writer-%d", i)
			for j := range 64 {
				idx.Upsert(VectorRecord{ChunkID: id, DocURI: id, Vector: []float32{1, float32(j)}})
				if j%4 == 0 {
					idx.DeleteByDoc(id)
				}
			}
			idx.DeleteByDoc(id)
		})
		workers.Go(func() {
			for range 64 {
				hits := idx.Search([]float32{1, 0}, SearchFilter{SourceKeys: []string{"stable"}}, 1)
				if len(hits) != 1 || hits[0].ChunkID != "always" || idx.Len() < 1 {
					t.Errorf("inconsistent results during concurrent writes: %+v", hits)
					return
				}
			}
		})
	}
	workers.Wait()
	if idx.Len() != 1 {
		t.Fatalf("Len() after concurrent writes = %d, want 1", idx.Len())
	}
}

func TestHnswIndexProjectIsolationAndAccessRevocation(t *testing.T) {
	idx := NewHNSWVectorIndex()
	records := make([]VectorRecord, 0, 80)
	for i := range 72 {
		records = append(records, VectorRecord{
			ChunkID:   fmt.Sprintf("noise-%03d", i),
			DocURI:    fmt.Sprintf("docs/noise-%03d.md", i),
			SourceKey: "other-project",
			Authority: AuthorityProduct,
			Vector:    []float32{0.2, float32(i + 1), 0.1},
		})
	}
	// Identical logical DocURI across two isolated projects.
	records = append(records,
		VectorRecord{
			ChunkID: "proj-a::docs/adr.md#0", DocURI: "docs/adr.md", SourceKey: "project-a",
			Authority: AuthorityNormative, Content: "project A doc", Vector: []float32{1, 0, 0},
		},
		VectorRecord{
			ChunkID: "proj-b::docs/adr.md#0", DocURI: "docs/adr.md", SourceKey: "project-b",
			Authority: AuthorityNormative, Content: "project B doc", Vector: []float32{1, 0, 0},
		},
	)
	idx.Upsert(records...)

	hitsA := idx.Search([]float32{1, 0, 0}, SearchFilter{SourceKeys: []string{"project-a"}}, 5)
	if len(hitsA) != 1 || hitsA[0].ChunkID != "proj-a::docs/adr.md#0" {
		t.Fatalf("project-a search leaked or missed: %+v", hitsA)
	}
	hitsB := idx.Search([]float32{1, 0, 0}, SearchFilter{SourceKeys: []string{"project-b"}}, 5)
	if len(hitsB) != 1 || hitsB[0].ChunkID != "proj-b::docs/adr.md#0" {
		t.Fatalf("project-b search leaked or missed: %+v", hitsB)
	}

	// Revoking access by removing the project from the allowed SourceKeys excludes its chunks.
	if hitsRevoked := idx.Search([]float32{1, 0, 0}, SearchFilter{SourceKeys: []string{"project-c"}}, 5); len(hitsRevoked) != 0 {
		t.Fatalf("revoked project returned hits: %+v", hitsRevoked)
	}

	// Deleting the document removes stale entries across projects sharing that DocURI.
	idx.DeleteByDoc("docs/adr.md")
	if hitsAfterDelete := idx.Search([]float32{1, 0, 0}, SearchFilter{SourceKeys: []string{"project-a", "project-b"}}, 5); len(hitsAfterDelete) != 0 {
		t.Fatalf("deleted document still returned hits: %+v", hitsAfterDelete)
	}

	// Rebuilding from stored records reproduces the same search results.
	rebuilt := NewHNSWVectorIndex()
	rebuilt.Upsert(records...)
	rebuiltHitsA := rebuilt.Search([]float32{1, 0, 0}, SearchFilter{SourceKeys: []string{"project-a"}}, 5)
	if len(rebuiltHitsA) != 1 || rebuiltHitsA[0].ChunkID != hitsA[0].ChunkID {
		t.Fatalf("rebuilt index diverged: got %+v, want %+v", rebuiltHitsA, hitsA)
	}
}
