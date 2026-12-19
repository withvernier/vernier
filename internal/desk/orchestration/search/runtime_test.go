package search

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/gitcheck"
)

func TestWarmupCoalescesByKeyAndStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var pending map[string]struct{}
	jobs := Warmup{Context: ctx, Mu: new(sync.Mutex), Workers: new(sync.WaitGroup), InFlight: &pending}
	var calls atomic.Int32
	release := make(chan struct{})
	work := func() { calls.Add(1); <-release }
	jobs.start("main", work)
	jobs.start("main", work)
	jobs.start("feature", work)
	cancel()
	jobs.start("after", work)
	close(release)
	jobs.Workers.Wait()
	if calls.Load() != 2 || len(pending) != 0 {
		t.Fatalf("calls=%d, pending=%v", calls.Load(), pending)
	}
}

func TestRuntimeReleasesRAG(t *testing.T) {
	var runtime Runtime
	if runtime.HasRAG() {
		t.Fatal("eager RAG initialization")
	}
	first := runtime.RAG(nil)
	if first == nil || runtime.RAG(nil) != first {
		t.Fatal("missing shared RAG instance")
	}
	runtime.Close()
	runtime.Close()
	if runtime.HasRAG() || runtime.RAG(nil) == first {
		t.Fatal("RAG instance reused after close")
	}
	runtime.Close()
}

func TestSearchRepoNeverFallsBackAcrossProjects(t *testing.T) {
	service := Service{Project: "other", Repos: map[string]gitcheck.Repository{"repo": {Key: "repo"}}}
	if _, ok := service.SearchRepo(); ok {
		t.Fatal("project mismatch should not select the only repository")
	}
	service.Project = ""
	if repo, ok := service.SearchRepo(); !ok || repo.Key != "repo" {
		t.Fatalf("single repo fallback: %+v, %v", repo, ok)
	}
}
