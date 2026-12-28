package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type testStateSource struct{}

func (testStateSource) ReadRawState(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`"private"`), nil
}
func (testStateSource) Metadata(context.Context) StateSnapshot { return StateSnapshot{} }
func (testStateSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (testStateSource) RiskPolicy() reviewpolicy.RiskPolicy { return reviewpolicy.RiskPolicy{} }

type testStateEnricher struct {
	priorities func(json.RawMessage) (json.RawMessage, error)
	warnings   func(json.RawMessage, map[string]gitcheck.Repository) (json.RawMessage, error)
}

func (testStateEnricher) FilterAgent(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`"shared"`), nil
}
func (e *testStateEnricher) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	return e.priorities(raw)
}
func (e *testStateEnricher) AnnotateMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error) {
	return e.warnings(raw, repos)
}

func TestSnapshotFiltersBeforeEnrichment(t *testing.T) {
	stopped := errors.New("stop after enrichment")
	enricher := &testStateEnricher{}
	state := State{
		Source:   testStateSource{},
		Enricher: enricher,
	}
	for _, test := range []struct {
		p    deskkit.Principal
		want string
	}{
		{deskkit.Principal{Role: deskkit.RoleAgent}, `"shared"`},
		{deskkit.Principal{}, `"shared"`},
		{deskkit.Principal{Role: deskkit.RoleOperator}, `"private"`},
	} {
		enricher.priorities = func(raw json.RawMessage) (json.RawMessage, error) {
			if string(raw) != test.want {
				t.Fatalf("priorities with role %q received %s", test.p.Role, raw)
			}
			return raw, nil
		}
		enricher.warnings = func(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
			if string(raw) != test.want {
				t.Fatalf("warnings with role %q received %s", test.p.Role, raw)
			}
			return nil, stopped
		}
		if _, err := state.Snapshot(deskkit.WithPrincipal(t.Context(), test.p)); !errors.Is(err, stopped) {
			t.Fatalf("snapshot: %v", err)
		}
	}
}

type cachedTestSource struct {
	rev          atomic.Int64
	rawCalls     atomic.Int32
	summaryCalls atomic.Int32

	mu             sync.Mutex
	checkoutBranch string
	merges         []gitcheck.Integration
	started        chan struct{}
	release        chan struct{}
}

func (s *cachedTestSource) Revision(context.Context) (int64, error) {
	return s.rev.Load(), nil
}

func (s *cachedTestSource) ReadRawState(context.Context) (json.RawMessage, error) {
	s.rawCalls.Add(1)
	return json.RawMessage(fmt.Sprintf(`{"rev":%d,"tasks":[],"letters":[],"sources":[]}`, s.rev.Load())), nil
}

func (s *cachedTestSource) ReadSummaryRawState(_ context.Context, opts StateOptions) (json.RawMessage, error) {
	s.summaryCalls.Add(1)
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	if s.release != nil {
		<-s.release
	}
	return json.RawMessage(fmt.Sprintf(
		`{"rev":%d,"closed_limit":%d,"include_sources":%t,"tasks":[],"letters":[],"sources":[]}`,
		s.rev.Load(), opts.ClosedLimit, opts.IncludeSources,
	)), nil
}

func (s *cachedTestSource) Metadata(context.Context) StateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StateSnapshot{CheckoutBranch: s.checkoutBranch}
}

func (s *cachedTestSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]gitcheck.Integration, len(s.merges))
	copy(out, s.merges)
	return out
}

func (s *cachedTestSource) RiskPolicy() reviewpolicy.RiskPolicy { return reviewpolicy.RiskPolicy{} }

type passThroughEnricher struct {
	filterCalls atomic.Int32
}

func (e *passThroughEnricher) FilterAgent(raw json.RawMessage) (json.RawMessage, error) {
	e.filterCalls.Add(1)
	return raw, nil
}
func (*passThroughEnricher) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	return raw, nil
}
func (*passThroughEnricher) AnnotateMergeWarnings(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
	return raw, nil
}

func TestStateCacheSingleflightAndRevInvalidation(t *testing.T) {
	src := &cachedTestSource{
		checkoutBranch: "main",
		merges:         []gitcheck.Integration{{Repo: "vernier", Target: "main"}},
		started:        make(chan struct{}, 1),
		release:        make(chan struct{}),
	}
	src.rev.Store(10)
	enricher := &passThroughEnricher{}
	state := State{Source: src, Enricher: enricher, Cache: NewStateCache()}
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	opts := StateOptions{Mode: StateModeSummary, ClosedLimit: 0, IncludeSources: false}

	const workers = 6
	results := make([]StateSnapshot, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = state.SnapshotWithOptions(opCtx, opts)
		}(i)
	}
	<-src.started
	time.Sleep(15 * time.Millisecond)
	close(src.release)
	wg.Wait()

	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if string(results[i].Data) != string(results[0].Data) {
			t.Fatalf("worker %d data mismatch: got %s want %s", i, results[i].Data, results[0].Data)
		}
	}
	if got := src.summaryCalls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced DB summary read, got %d", got)
	}
	if got := src.rawCalls.Load(); got != 0 {
		t.Fatalf("expected 0 full DB reads in summary mode, got %d", got)
	}

	// Mutating a returned snapshot must not corrupt cached bytes or unblocks map.
	results[0].Data[0] = 'X'
	results[0].Unblocks["corrupted"] = DecisionUnblocks{Count: 99}

	// Local Git branch/merge changes without bumping rev must never be stale.
	src.mu.Lock()
	src.checkoutBranch = "feat/local"
	src.merges = []gitcheck.Integration{{Repo: "vernier", Target: "feat/local"}}
	src.mu.Unlock()

	cachedSnap, err := state.SnapshotWithOptions(opCtx, opts)
	if err != nil {
		t.Fatalf("cached snapshot: %v", err)
	}
	if got := src.summaryCalls.Load(); got != 1 {
		t.Fatalf("expected cache hit without DB read, got %d calls", got)
	}
	if cachedSnap.Data[0] != '{' {
		t.Fatalf("cache was mutated by caller: %s", cachedSnap.Data)
	}
	if _, leaked := cachedSnap.Unblocks["corrupted"]; leaked {
		t.Fatalf("cache unblocks map was mutated by caller")
	}
	if cachedSnap.CheckoutBranch != "feat/local" || len(cachedSnap.Merges) != 1 || cachedSnap.Merges[0].Target != "feat/local" {
		t.Fatalf("git metadata/merges served stale: branch=%q merges=%+v", cachedSnap.CheckoutBranch, cachedSnap.Merges)
	}

	// Agent principal uses separate cache key and invokes FilterAgent once.
	agentCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	if _, err := state.SnapshotWithOptions(agentCtx, opts); err != nil {
		t.Fatalf("agent snapshot: %v", err)
	}
	if _, err := state.SnapshotWithOptions(agentCtx, opts); err != nil {
		t.Fatalf("agent cached snapshot: %v", err)
	}
	if got := src.summaryCalls.Load(); got != 2 || enricher.filterCalls.Load() != 1 {
		t.Fatalf("expected 1 agent DB read + 1 filter call, got summary=%d filter=%d", src.summaryCalls.Load(), enricher.filterCalls.Load())
	}

	// Advancing rev must invalidate cached entries and reload from DB.
	src.rev.Store(11)
	nextSnap, err := state.SnapshotWithOptions(opCtx, opts)
	if err != nil {
		t.Fatalf("rev=11 snapshot: %v", err)
	}
	if got := src.summaryCalls.Load(); got != 3 {
		t.Fatalf("expected cache miss on rev bump, got %d calls", got)
	}
	if string(nextSnap.Data) == string(cachedSnap.Data) {
		t.Fatalf("expected fresh rev=11 payload, got stale %s", nextSnap.Data)
	}
}

func TestStateCacheBoundedEvictionAndCancelIsolation(t *testing.T) {
	src := &cachedTestSource{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	src.rev.Store(20)
	cache := NewStateCacheWithLimit(2)
	state := State{Source: src, Enricher: &passThroughEnricher{}, Cache: cache}
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})

	// Cancelation of one caller joining singleflight must not poison sibling caller.
	cancelCtx, cancel := context.WithCancel(opCtx)
	errA := make(chan error, 1)
	errB := make(chan error, 1)
	opts0 := StateOptions{Mode: StateModeSummary, ClosedLimit: 0, IncludeSources: false}
	go func() {
		_, err := state.SnapshotWithOptions(cancelCtx, opts0)
		errA <- err
	}()
	<-src.started
	go func() {
		_, err := state.SnapshotWithOptions(opCtx, opts0)
		errB <- err
	}()
	time.Sleep(15 * time.Millisecond)
	cancel()
	if err := <-errA; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller expected context.Canceled, got %v", err)
	}
	close(src.release)
	if err := <-errB; err != nil {
		t.Fatalf("sibling caller poisoned by canceled leader: %v", err)
	}

	// Bounded LRU capacity=2 must evict oldest key at same rev.
	src.started = nil
	src.release = nil
	opts1 := StateOptions{Mode: StateModeSummary, ClosedLimit: 1, IncludeSources: false}
	opts2 := StateOptions{Mode: StateModeSummary, ClosedLimit: 2, IncludeSources: false}
	if _, err := state.SnapshotWithOptions(opCtx, opts1); err != nil {
		t.Fatal(err)
	}
	if _, err := state.SnapshotWithOptions(opCtx, opts2); err != nil {
		t.Fatal(err)
	}
	cache.mu.Lock()
	size := len(cache.entries)
	cache.mu.Unlock()
	if size != 2 {
		t.Fatalf("expected cache bounded to 2 entries, got %d", size)
	}
	beforeCalls := src.summaryCalls.Load()
	if _, err := state.SnapshotWithOptions(opCtx, opts0); err != nil {
		t.Fatal(err)
	}
	if src.summaryCalls.Load() != beforeCalls+1 {
		t.Fatalf("expected evicted key opts0 to reload from DB")
	}
}

type taskPrefixStateSource struct {
	policy reviewpolicy.RiskPolicy
}

func (taskPrefixStateSource) ReadRawState(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"rev":1,"tasks":[],"letters":[],"sources":[]}`), nil
}
func (taskPrefixStateSource) Metadata(context.Context) StateSnapshot { return StateSnapshot{} }
func (taskPrefixStateSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (s taskPrefixStateSource) RiskPolicy() reviewpolicy.RiskPolicy { return s.policy }

func TestSnapshotIncludesEffectiveTaskPrefix(t *testing.T) {
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})

	defaultSnap, err := (State{
		Source:   taskPrefixStateSource{},
		Enricher: &passThroughEnricher{},
	}).Snapshot(opCtx)
	if err != nil {
		t.Fatalf("default snapshot: %v", err)
	}
	if defaultSnap.TaskPrefix != "VRN" {
		t.Fatalf("expected default effective task_prefix VRN, got %q", defaultSnap.TaskPrefix)
	}

	customSnap, err := (State{
		Source: taskPrefixStateSource{
			policy: reviewpolicy.RiskPolicy{
				Project: reviewpolicy.ProjectConfig{TaskPrefix: " acme "},
			},
		},
		Enricher: &passThroughEnricher{},
	}).Snapshot(opCtx)
	if err != nil {
		t.Fatalf("custom snapshot: %v", err)
	}
	if customSnap.TaskPrefix != "ACME" {
		t.Fatalf("expected normalized effective task_prefix ACME, got %q", customSnap.TaskPrefix)
	}
	encoded, err := json.Marshal(customSnap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil || raw["task_prefix"] != "ACME" {
		t.Fatalf("expected JSON task_prefix=ACME, got %v (err=%v)", raw["task_prefix"], err)
	}
}

type countingIntegrationsSource struct {
	cachedTestSource
	intCalls atomic.Int32
}

func (s *countingIntegrationsSource) Integrations(ctx context.Context, raw json.RawMessage) []gitcheck.Integration {
	s.intCalls.Add(1)
	return s.cachedTestSource.Integrations(ctx, raw)
}

func TestStateCacheIntegrationsHitAndInvalidation(t *testing.T) {
	src := &countingIntegrationsSource{
		cachedTestSource: cachedTestSource{
			checkoutBranch: "main",
			merges:         []gitcheck.Integration{{Repo: "vernier", Target: "main", Tasks: []string{"VRN-1"}}},
		},
	}
	src.rev.Store(100)
	state := State{Source: src, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})

	first, err := state.Snapshot(opCtx)
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	// Mutating returned merges must not poison the cached entry.
	first.Merges[0].Tasks[0] = "MUTATED"

	second, err := state.Snapshot(opCtx)
	if err != nil {
		t.Fatalf("second snapshot: %v", err)
	}
	if got := src.intCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Integrations() call across identical rev+branch snapshots, got %d", got)
	}
	if second.Merges[0].Tasks[0] != "VRN-1" {
		t.Fatalf("cached merges corrupted by caller mutation: %+v", second.Merges)
	}

	// Branch switch invalidates Integrations cache immediately without rev bump.
	src.mu.Lock()
	src.checkoutBranch = "feat/next"
	src.merges = []gitcheck.Integration{{Repo: "vernier", Target: "feat/next", Tasks: []string{"VRN-2"}}}
	src.mu.Unlock()

	third, err := state.Snapshot(opCtx)
	if err != nil {
		t.Fatalf("third snapshot: %v", err)
	}
	if got := src.intCalls.Load(); got != 2 {
		t.Fatalf("expected cache miss on checkoutBranch switch, got %d calls", got)
	}
	if third.Merges[0].Target != "feat/next" {
		t.Fatalf("expected fresh merges for feat/next, got %+v", third.Merges)
	}
}
