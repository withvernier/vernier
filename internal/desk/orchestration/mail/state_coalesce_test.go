package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func TestStateCoalesceOverlappingSnapshots(t *testing.T) {
	const followers = 4
	var snapshots [followers]StateSnapshot
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		source := &cachedTestSource{release: release}
		source.rev.Store(42)
		state := State{Source: source, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
		opts := StateOptions{Mode: StateModeSummary, ClosedLimit: -1}
		leaderCtx, cancelLeader := context.WithCancel(ctx)
		defer cancelLeader()

		leaderErr := make(chan error, 1)
		go func() {
			_, err := state.SnapshotWithOptions(leaderCtx, opts)
			leaderErr <- err
		}()
		synctest.Wait()
		if got := source.summaryCalls.Load(); got != 1 {
			t.Errorf("summary reads after starting the leader: got %d, want 1", got)
		}

		var wg sync.WaitGroup
		for i := range snapshots {
			wg.Go(func() {
				// These options normalize to the same projection as the leader.
				snapshot, err := state.SnapshotWithOptions(ctx, StateOptions{Mode: " Summary ", ClosedLimit: -5})
				if err != nil {
					t.Errorf("snapshot %d: %v", i, err)
				}
				snapshots[i] = snapshot
			})
		}
		synctest.Wait()
		if got := source.summaryCalls.Load(); got != 1 {
			t.Errorf("summary reads while snapshots overlap: got %d, want 1", got)
		}

		cancelLeader()
		synctest.Wait()
		select {
		case err := <-leaderErr:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled leader: got %v, want context.Canceled", err)
			}
		default:
			t.Error("canceled leader is still waiting for the shared read")
		}

		close(release)
		wg.Wait()
	})

	const want = `{"rev":42,"closed_limit":-1,"include_sources":false,"tasks":[],"letters":[],"sources":[]}`
	for i, snapshot := range snapshots {
		if got := string(snapshot.Data); got != want {
			t.Errorf("snapshot %d data: got %s, want %s", i, got, want)
		}
	}
}

func TestStateCoalesceSeparatesFlightKeys(t *testing.T) {
	for _, tt := range []struct {
		name        string
		rev         int64
		closedLimit int
		role        deskkit.PrincipalRole
	}{
		{name: "revision", rev: 43, role: deskkit.RoleOperator},
		{name: "options", rev: 42, closedLimit: 1, role: deskkit.RoleOperator},
		{name: "visibility", rev: 42, role: deskkit.RoleAgent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var readsWhileOverlapping int32
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				source := &cachedTestSource{release: release}
				source.rev.Store(42)
				state := State{Source: source, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
				ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
				var wg sync.WaitGroup
				wg.Go(func() {
					if _, err := state.SnapshotWithOptions(ctx, StateOptions{Mode: StateModeSummary}); err != nil {
						t.Errorf("first snapshot: %v", err)
					}
				})
				synctest.Wait()

				source.rev.Store(tt.rev)
				ctx2 := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: tt.role})
				wg.Go(func() {
					opts := StateOptions{Mode: StateModeSummary, ClosedLimit: tt.closedLimit}
					if _, err := state.SnapshotWithOptions(ctx2, opts); err != nil {
						t.Errorf("second snapshot: %v", err)
					}
				})
				synctest.Wait()
				readsWhileOverlapping = source.summaryCalls.Load()
				close(release)
				wg.Wait()
			})
			if readsWhileOverlapping != 2 {
				t.Errorf("summary reads while distinct keys overlap: got %d, want 2", readsWhileOverlapping)
			}
		})
	}
}

type enrichmentCacheTestSource struct {
	rev               atomic.Int64
	rawCalls          atomic.Int32
	integrationsCalls atomic.Int32

	mu             sync.Mutex
	policy         reviewpolicy.RiskPolicy
	checkoutBranch string
	merges         []gitcheck.Integration
}

func (s *enrichmentCacheTestSource) Revision(context.Context) (int64, error) {
	return s.rev.Load(), nil
}

func (s *enrichmentCacheTestSource) ReadRawState(context.Context) (json.RawMessage, error) {
	s.rawCalls.Add(1)
	return json.RawMessage(fmt.Sprintf(
		`{"rev":%d,"tasks":[`+
			`{"id":"t-1","number":100,"title":"Active","kind":"work","state":"results_due",`+
			`"superseded_by":"VRN-101","superseded_by_number":101,`+
			`"parts":[{"key":"R1","state":"missing","paths":["docs/readme.md"],`+
			`"inputs":[{"task_id":"t-2","task":"VRN-101","task_number":101,"title":"Target","part":"R1"}]}],`+
			`"history":[{"id":10,"plan":1,"spec":"BULKY_SPEC"}]},`+
			`{"id":"t-2","number":101,"title":"Closed","kind":"work","state":"closed","closed_status":"closed"}`+
			`],"letters":[],"sources":[{"id":"src-1"}]}`,
		s.rev.Load(),
	)), nil
}

func (s *enrichmentCacheTestSource) Metadata(context.Context) StateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StateSnapshot{CheckoutBranch: s.checkoutBranch}
}

func (s *enrichmentCacheTestSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	s.integrationsCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]gitcheck.Integration, len(s.merges))
	copy(out, s.merges)
	return out
}

func (s *enrichmentCacheTestSource) RiskPolicy() reviewpolicy.RiskPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy
}

type countingTestEnricher struct {
	priorityCalls     atomic.Int32
	mergeWarningCalls atomic.Int32

	mu          sync.Mutex
	liveWarning string
}

func (*countingTestEnricher) FilterAgent(raw json.RawMessage) (json.RawMessage, error) {
	return raw, nil
}

func (e *countingTestEnricher) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	e.priorityCalls.Add(1)
	return injectTaskFieldForTest(raw, "priority", `"P1"`)
}

func (e *countingTestEnricher) AnnotateMergeWarnings(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
	e.mergeWarningCalls.Add(1)
	e.mu.Lock()
	warn := e.liveWarning
	e.mu.Unlock()
	encoded, err := json.Marshal([]string{warn})
	if err != nil {
		return nil, err
	}
	return injectTaskFieldForTest(raw, "merge_check_warnings", string(encoded))
}

func injectTaskFieldForTest(raw json.RawMessage, field, valueJSON string) (json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw, nil
	}
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal(doc["tasks"], &tasks); err != nil {
		return raw, nil
	}
	for _, task := range tasks {
		task[field] = json.RawMessage(valueJSON)
	}
	encoded, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	doc["tasks"] = encoded
	return json.Marshal(doc)
}

func TestStateCacheReusesRevDeterministicEnrichmentAndKeepsLiveGit(t *testing.T) {
	src := &enrichmentCacheTestSource{
		policy:         reviewpolicy.DefaultRiskPolicy(),
		checkoutBranch: "main",
		merges:         []gitcheck.Integration{{Repo: "vernier", Target: "main"}},
	}
	src.rev.Store(10)
	enricher := &countingTestEnricher{liveWarning: "warn-1"}
	state := State{Source: src, Enricher: enricher, Cache: NewStateCache()}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	opts := StateOptions{Mode: StateModeSummary, ClosedLimit: 0, IncludeSources: false}

	snap1, err := state.SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if src.rawCalls.Load() != 1 || enricher.priorityCalls.Load() != 1 {
		t.Fatalf("after first snapshot: raw=%d priorities=%d, want 1/1", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}
	if snap1.TaskPrefix != "VRN" || snap1.Risks["task:t-1"].Tier != reviewpolicy.RiskLow {
		t.Fatalf("unexpected first snapshot prefix=%q risk=%+v", snap1.TaskPrefix, snap1.Risks["task:t-1"])
	}
	if !strings.Contains(string(snap1.Data), `"priority":"P1"`) || !strings.Contains(string(snap1.Data), `"warn-1"`) {
		t.Fatalf("missing priority or live merge warning in snap1: %s", snap1.Data)
	}
	if strings.Contains(string(snap1.Data), "BULKY_SPEC") || strings.Contains(string(snap1.Data), `"src-1"`) {
		t.Fatalf("expected summary projection applied before caching, got %s", snap1.Data)
	}

	// Mutate caller-owned snapshot data and risks to verify cache isolation.
	snap1.Data[0] = 'X'
	if len(snap1.Risks["task:t-1"].Reasons) > 0 {
		snap1.Risks["task:t-1"].Reasons[0] = "corrupted"
	}
	snap1.Risks["corrupted"] = reviewpolicy.RiskProfile{Tier: reviewpolicy.RiskHigh}

	// Update live Git metadata, merges, and merge warnings without bumping rev.
	src.mu.Lock()
	src.checkoutBranch = "feat/live"
	src.merges = []gitcheck.Integration{{Repo: "vernier", Target: "feat/live"}}
	src.mu.Unlock()
	enricher.mu.Lock()
	enricher.liveWarning = "warn-2"
	enricher.mu.Unlock()

	snap2, err := state.SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("cached snapshot: %v", err)
	}
	if src.rawCalls.Load() != 1 || enricher.priorityCalls.Load() != 1 {
		t.Fatalf("cache hit must not re-read DB or re-run AnnotatePriorities: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}
	if enricher.mergeWarningCalls.Load() != 2 || src.integrationsCalls.Load() != 2 {
		t.Fatalf("live hooks must run on every request: warnings=%d integrations=%d", enricher.mergeWarningCalls.Load(), src.integrationsCalls.Load())
	}
	if snap2.CheckoutBranch != "feat/live" || len(snap2.Merges) != 1 || snap2.Merges[0].Target != "feat/live" {
		t.Fatalf("live Git metadata/merges served stale: branch=%q merges=%+v", snap2.CheckoutBranch, snap2.Merges)
	}
	if snap2.Data[0] != '{' || !strings.Contains(string(snap2.Data), `"warn-2"`) || !strings.Contains(string(snap2.Data), `"priority":"P1"`) {
		t.Fatalf("unexpected cached payload with live warning: %s", snap2.Data)
	}
	if _, leaked := snap2.Risks["corrupted"]; leaked {
		t.Fatalf("cache risks map was mutated by caller")
	}
	if len(snap2.Risks["task:t-1"].Reasons) > 0 && snap2.Risks["task:t-1"].Reasons[0] == "corrupted" {
		t.Fatalf("cache risks slice was mutated by caller")
	}

	assertCacheInvalidatesOnPolicyAndRevChanges(t, ctx, state, src, enricher, opts)
}

func assertCacheInvalidatesOnPolicyAndRevChanges(
	t *testing.T,
	ctx context.Context,
	state State,
	src *enrichmentCacheTestSource,
	enricher *countingTestEnricher,
	opts StateOptions,
) {
	t.Helper()

	// Change taskPrefix at same rev -> cache miss + rewritten links, then hit on repeat.
	src.mu.Lock()
	src.policy.Project.TaskPrefix = "ACME"
	src.mu.Unlock()

	snapPrefix1, err := state.SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("prefix-change snapshot: %v", err)
	}
	if src.rawCalls.Load() != 2 || enricher.priorityCalls.Load() != 2 {
		t.Fatalf("taskPrefix change must miss cache: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}
	if snapPrefix1.TaskPrefix != "ACME" || !strings.Contains(string(snapPrefix1.Data), `"ACME-101"`) {
		t.Fatalf("expected rewritten ACME-101 links, got prefix=%q data=%s", snapPrefix1.TaskPrefix, snapPrefix1.Data)
	}
	if _, err := state.SnapshotWithOptions(ctx, opts); err != nil {
		t.Fatalf("prefix repeat snapshot: %v", err)
	}
	if src.rawCalls.Load() != 2 || enricher.priorityCalls.Load() != 2 {
		t.Fatalf("repeat with same ACME prefix must hit cache: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}

	// Change RiskPolicy rules at same rev & prefix -> cache miss + recomputed risk, then hit on repeat.
	src.mu.Lock()
	src.policy.Rules = append(src.policy.Rules, reviewpolicy.PolicyRule{
		Name:     "docs-high",
		Patterns: []string{"docs/**"},
		Tier:     reviewpolicy.RiskHigh,
		Level:    "A3",
		Reason:   "Docs require strict review",
	})
	src.mu.Unlock()

	snapRisk1, err := state.SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("risk-policy-change snapshot: %v", err)
	}
	if src.rawCalls.Load() != 3 || enricher.priorityCalls.Load() != 3 {
		t.Fatalf("RiskPolicy change must miss cache: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}
	if snapRisk1.Risks["task:t-1"].Tier != reviewpolicy.RiskHigh {
		t.Fatalf("expected RiskHigh after policy rule change, got %+v", snapRisk1.Risks["task:t-1"])
	}
	if _, err := state.SnapshotWithOptions(ctx, opts); err != nil {
		t.Fatalf("risk-policy repeat snapshot: %v", err)
	}
	if src.rawCalls.Load() != 3 || enricher.priorityCalls.Load() != 3 {
		t.Fatalf("repeat with same RiskPolicy must hit cache: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}

	// Bump rev with same policy & prefix -> cache miss.
	src.rev.Store(11)
	snapRev, err := state.SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("rev-bump snapshot: %v", err)
	}
	if src.rawCalls.Load() != 4 || enricher.priorityCalls.Load() != 4 {
		t.Fatalf("rev bump must miss cache: raw=%d priorities=%d", src.rawCalls.Load(), enricher.priorityCalls.Load())
	}
	if !strings.Contains(string(snapRev.Data), `"rev":11`) {
		t.Fatalf("expected rev=11 data, got %s", snapRev.Data)
	}
}

func TestStateCacheFlightKeySeparatesPrefixAndRiskPolicy(t *testing.T) {
	basePolicy := reviewpolicy.DefaultRiskPolicy()
	baseKey := stateCacheKey{
		rev:              42,
		canSeePrivate:    true,
		mode:             StateModeSummary,
		closedLimit:      0,
		taskPrefix:       "VRN",
		riskPolicyDigest: riskPolicyDigest(basePolicy),
	}

	prefixKey := baseKey
	prefixKey.taskPrefix = "ACME"
	if baseKey.flightKey() == prefixKey.flightKey() {
		t.Fatalf("flightKey must differ for distinct taskPrefix")
	}

	strictPolicy := basePolicy
	strictPolicy.Profile = reviewpolicy.StrictPolicyProfile
	strictKey := baseKey
	strictKey.riskPolicyDigest = riskPolicyDigest(strictPolicy)
	if baseKey.flightKey() == strictKey.flightKey() {
		t.Fatalf("flightKey must differ for distinct RiskPolicy profile")
	}

	tightPolicy := basePolicy
	tightPolicy.Thresholds.LowMaxFiles = 1
	tightKey := baseKey
	tightKey.riskPolicyDigest = riskPolicyDigest(tightPolicy)
	if baseKey.flightKey() == tightKey.flightKey() {
		t.Fatalf("flightKey must differ for distinct RiskPolicy thresholds")
	}

	invalidPolicy := reviewpolicy.FailClosedPolicy(errors.New("bad yaml"))
	invalidKey := baseKey
	invalidKey.riskPolicyDigest = riskPolicyDigest(invalidPolicy)
	if baseKey.flightKey() == invalidKey.flightKey() {
		t.Fatalf("flightKey must differ for invalid RiskPolicy")
	}
}

func TestApplyTaskPrefixDefaultFastPath(t *testing.T) {
	cleanRaw := json.RawMessage(`{"rev":1,"tasks":[{"id":"t-1","number":1,"superseded_by":null,"superseded_by_number":null,"parts":[{"key":"R1","inputs":[]}]},{"id":"t-2","number":2,"superseded_by":"VRN-101","superseded_by_number":null},{"id":"t-3","number":3,"superseded_by":"external-ref","superseded_by_number":null}],"letters":[],"sources":[]}`)
	if mayNeedDefaultPrefixRewrite(cleanRaw) {
		t.Fatalf("expected clean default-prefix payload to take zero-alloc fast path")
	}
	gotClean, err := applyTaskPrefixToStateData(cleanRaw, "")
	if err != nil {
		t.Fatalf("apply default prefix on clean payload: %v", err)
	}
	if !bytes.Equal(gotClean, cleanRaw) {
		t.Fatalf("expected clean payload returned unchanged")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		out, err := applyTaskPrefixToStateData(cleanRaw, "VRN")
		if err != nil || len(out) != len(cleanRaw) {
			t.Fatalf("unexpected fast-path result: err=%v len=%d", err, len(out))
		}
	}); allocs != 0 {
		t.Fatalf("expected 0 allocations on default-prefix fast path, got %.1f", allocs)
	}

	// Canonical paired fields with positive numbers remain unchanged without re-marshaling.
	pairedRaw := json.RawMessage(`{"rev":1,"tasks":[{"id":"t-1","number":1,"superseded_by":"VRN-101","superseded_by_number":101,"parts":[{"key":"R1","inputs":[{"task":"VRN-101","task_number":101}]}]}]}`)
	gotPaired, err := applyTaskPrefixToStateData(pairedRaw, "VRN")
	if err != nil {
		t.Fatalf("apply default prefix on canonical paired payload: %v", err)
	}
	if !bytes.Equal(gotPaired, pairedRaw) {
		t.Fatalf("expected canonical paired payload returned unchanged, got %s", gotPaired)
	}

	// Legacy lowercase or mismatched prefixes are still rewritten under default VRN prefix.
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "lowercase legacy superseded_by without number",
			raw:  `{"tasks":[{"id":"t-1","superseded_by":"vrn-101"}]}`,
			want: `"VRN-101"`,
		},
		{
			name: "mismatched prefix with superseded_by_number",
			raw:  `{"tasks":[{"id":"t-1","superseded_by":"APP-101","superseded_by_number":101}]}`,
			want: `"VRN-101"`,
		},
		{
			name: "lowercase legacy input task without task_number",
			raw:  `{"tasks":[{"id":"t-1","parts":[{"key":"R1","inputs":[{"task":"vrn-102"}]}]}]}`,
			want: `"VRN-102"`,
		},
		{
			name: "mismatched input task with task_number",
			raw:  `{"tasks":[{"id":"t-1","parts":[{"key":"R1","inputs":[{"task":"APP-102","task_number":102}]}]}]}`,
			want: `"VRN-102"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := applyTaskPrefixToStateData(json.RawMessage(tc.raw), "VRN")
			if err != nil {
				t.Fatalf("applyTaskPrefixToStateData: %v", err)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected %s in rewritten output, got %s", tc.want, out)
			}
		})
	}
}
