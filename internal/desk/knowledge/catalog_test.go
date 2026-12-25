package knowledge_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
)

func TestKnowledgeCacheSingleflightCancelAndRetry(t *testing.T) {
	var cache knowledge.Cache
	repo := gitcheck.Repository{Key: "project", Branch: "main"}

	// Pre-canceled context on cache miss must not invoke load.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	var preCanceledLoads atomic.Int64
	if _, err := cache.GetOrLoad(canceledCtx, repo, "miss-canceled", func(context.Context) (knowledge.KnowledgeResponse, error) {
		preCanceledLoads.Add(1)
		return knowledge.KnowledgeResponse{SHA: "should-not-run"}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for pre-canceled miss, got %v", err)
	}
	if preCanceledLoads.Load() != 0 {
		t.Fatalf("expected 0 load calls for pre-canceled miss, got %d", preCanceledLoads.Load())
	}

	// Canceling the initiating caller must not break a concurrent waiter on the same key.
	started := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int64
	loadFn := func(loadCtx context.Context) (knowledge.KnowledgeResponse, error) {
		if loads.Add(1) == 1 {
			close(started)
		}
		<-release
		if err := loadCtx.Err(); err != nil {
			return knowledge.KnowledgeResponse{}, err
		}
		return knowledge.KnowledgeResponse{SHA: "sha-singleflight", Branch: "main"}, nil
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(ctx1, repo, "k1", loadFn)
		err1Ch <- err
	}()
	<-started

	type result struct {
		resp knowledge.KnowledgeResponse
		err  error
	}
	res2Ch := make(chan result, 1)
	go func() {
		resp, err := cache.GetOrLoad(context.Background(), repo, "k1", loadFn)
		res2Ch <- result{resp: resp, err: err}
	}()

	// Cancel initiator while load is still blocked; wait for initiator to return Canceled.
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected initiator to get context.Canceled, got %v", err)
	}

	// Unblock shared load: waiter must still succeed with a single build.
	close(release)
	res2 := <-res2Ch
	if res2.err != nil || res2.resp.SHA != "sha-singleflight" {
		t.Fatalf("expected waiter to succeed after initiator cancel, got resp=%+v err=%v", res2.resp, res2.err)
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected 1 load call across initiator+waiter, got %d", got)
	}
	if got := cache.BuildCount(); got != 1 {
		t.Fatalf("expected buildCount == 1, got %d", got)
	}

	// Subsequent call hits cache without invoking load again.
	cached, err := cache.GetOrLoad(context.Background(), repo, "k1", func(context.Context) (knowledge.KnowledgeResponse, error) {
		t.Fatal("unexpected load on cache hit")
		return knowledge.KnowledgeResponse{}, nil
	})
	if err != nil || cached.SHA != "sha-singleflight" {
		t.Fatalf("unexpected cached response: resp=%+v err=%v", cached, err)
	}

	// Failed load must not be cached and next caller retries cleanly.
	boom := errors.New("temporary failure")
	if _, err := cache.GetOrLoad(context.Background(), repo, "k2", func(context.Context) (knowledge.KnowledgeResponse, error) {
		return knowledge.KnowledgeResponse{}, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	retried, err := cache.GetOrLoad(context.Background(), repo, "k2", func(context.Context) (knowledge.KnowledgeResponse, error) {
		return knowledge.KnowledgeResponse{SHA: "sha-retried"}, nil
	})
	if err != nil || retried.SHA != "sha-retried" {
		t.Fatalf("expected retry after error to succeed, got resp=%+v err=%v", retried, err)
	}
	if got := cache.BuildCount(); got != 2 {
		t.Fatalf("expected buildCount == 2 after k1 and k2, got %d", got)
	}
}

func TestCacheReadUnavailableBranch(t *testing.T) {
	var cache knowledge.Cache
	repo := gitcheck.Repository{Key: "test", Path: t.TempDir(), Branch: "missing"}
	_, err := cache.Read(t.Context(), repo, nil)
	var appErr *deskkit.Error
	if !errors.As(err, &appErr) || appErr.HTTPStatus() != http.StatusServiceUnavailable || cache.BuildCount() != 0 {
		t.Fatalf("unavailable branch: got %v after %d loads", err, cache.BuildCount())
	}
}

func TestBuildSnapshotParallelCommitLoadAndRaceSafety(t *testing.T) {
	repo := indexRepo(t)
	sha := commitIndexDocs(t, repo, map[string]string{
		"go.mod":           "module example.com/demo\n\ngo 1.24\n",
		"pkg/core/core.go": "package core\n\nfunc Ping() string { return \"ok\" }\n",
		"openspec/architecture.yaml": strings.Join([]string{
			"system: {id: demo, name: Demo}",
			"people: [{id: user, name: User}]",
			"external: [{id: fs, name: Storage}]",
			"containers:",
			"  - {id: app, name: App}",
			"components:",
			"  - id: core",
			"    name: Core",
			"    container: app",
			"    code: [pkg/core]",
			"    capabilities: [core]",
			"relations:",
			"  - {from: user, to: app, label: Uses}",
			"  - {from: core, to: fs, label: Reads}",
			"traces:",
			"  - {component: core, file: pkg/core/core.go, symbol: Ping, test: pkg/core/core_test.go#TestPing}",
		}, "\n") + "\n",
		"openspec/specs/core/spec.md": strings.Join([]string{
			"# core Specification",
			"",
			"## Purpose",
			"",
			"Core behavior.",
			"",
			"## Requirements",
			"",
			"### Requirement: Ping",
			"",
			"Core SHALL respond with ok.",
			"",
			"#### Scenario: Ping succeeds",
			"",
			"- **WHEN** caller invokes Ping",
			"- **THEN** Ping returns ok",
			"- Test: `pkg/core/core_test.go#TestPing`",
		}, "\n") + "\n",
		"docs/adr/ADR-0001-core.md": strings.Join([]string{
			"---",
			"status: accepted",
			"affects_c4: [core]",
			"capabilities: [core]",
			"---",
			"# ADR-0001: Core",
			"",
			"## Context",
			"",
			"Use core package.",
		}, "\n") + "\n",
		"openspec/changes/clean-change/proposal.md":  "---\ntask: VRN-1227\n---\n# Clean\n",
		"openspec/changes/clean-change/tasks.md":     "- [ ] safe task\n",
		"openspec/changes/leaked-change/proposal.md": "---\ntask: VRN-1228\n---\n# Leaked\n",
		"openspec/changes/leaked-change/tasks.md":    "- [ ] contains SECRET_TOKEN\n",
	})

	secretCheck := func(_ context.Context, bodies ...string) error {
		for _, body := range bodies {
			if strings.Contains(body, "SECRET_TOKEN") {
				return errors.New("secret detected")
			}
		}
		return nil
	}

	const workers = 4
	results := make([]knowledge.KnowledgeResponse, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = knowledge.BuildSnapshot(t.Context(), repo, sha, secretCheck)
		}(i)
	}
	wg.Wait()

	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d BuildSnapshot: %v", i, errs[i])
		}
		got := results[i]
		if got.SHA != sha || got.Branch != repo.Branch {
			t.Fatalf("worker %d metadata: got sha=%q branch=%q", i, got.SHA, got.Branch)
		}
		if len(got.Specs) != 1 || got.Specs[0].UpdatedSHA == "" || got.Specs[0].UpdatedAt == "" {
			t.Fatalf("worker %d specs missing FileLastModified metadata: %+v", i, got.Specs)
		}
		if len(got.ADRs) != 1 || got.ADRs[0].UpdatedSHA == "" || got.ADRs[0].UpdatedAt == "" {
			t.Fatalf("worker %d ADRs missing FileLastModified metadata: %+v", i, got.ADRs)
		}
		if got.Reflexion == nil || got.ReflexionError != "" {
			t.Fatalf("worker %d reflexion failed: report=%+v err=%q", i, got.Reflexion, got.ReflexionError)
		}
		if len(got.Checklists) != 1 {
			t.Fatalf("worker %d expected 1 filtered checklist, got %+v", i, got.Checklists)
		}
		if _, ok := got.Checklists["clean-change"]; !ok {
			t.Fatalf("worker %d missing clean-change checklist in %+v", i, got.Checklists)
		}
	}
}
