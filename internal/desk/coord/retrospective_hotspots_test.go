package coord

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/openspec"
)

func TestRetrospectiveHotspotsRankIndependentIncidents(t *testing.T) {
	arch := retrospectiveTestArchitecture(t)
	const (
		scopePath     = "internal/desk/coord/dispatch.go"
		assertionPath = "internal/desk/coord/autonomy.go"
	)
	scope := HotspotSignature{Kind: HotspotWriteScope}
	assertion := HotspotSignature{
		Kind: HotspotTestAssertion, Package: "vernier/internal/desk/coord", Test: "TestBudget",
	}
	gitID := strings.Repeat("a", 40)
	episode := coordinator.EpisodeTrace{
		TurningPoints: []coordinator.TurningPoint{
			{ID: "tp-1", Kind: coordinator.TPHookDeny, Code: "write_scope_denied", Paths: []string{scopePath}, Repeat: 9},
			{ID: "tp-2", Kind: coordinator.TPHookDeny, Code: "write_scope_denied", Paths: []string{scopePath}},
		},
	}
	evidence := append(RetrospectiveEpisodeEvidence(30, episode), RetrospectiveEpisodeEvidence(40, episode)...)
	evidence = append(evidence,
		retrospectiveFinding(31, HotspotCheck, "1", "./internal/desk/coord//dispatch.go", scope),
		retrospectiveFinding(32, HotspotFriction, "2", `internal\desk\coord\dispatch.go`, scope),
		retrospectiveFinding(30, HotspotReview, "3", scopePath, scope),
		retrospectiveFinding(32, HotspotGit, gitID, scopePath, scope),
		retrospectiveFinding(33, HotspotGit, strings.ToUpper(gitID), scopePath, scope),
		retrospectiveFinding(33, HotspotReview, "4", scopePath, scope),
		retrospectiveFinding(50, HotspotCheck, "5", scopePath, scope),
		retrospectiveFinding(50, HotspotCheck, "5", scopePath, scope),
		retrospectiveFinding(60, HotspotCheck, "6", assertionPath, assertion),
		retrospectiveFinding(61, HotspotCheck, "7", assertionPath, assertion),
	)
	retries := []HotspotRetry{{31, 30}, {32, 31}, {31, 30}}
	got := DetectRetrospectiveHotspots(arch, evidence, retries)
	if len(got) != 2 || got[0].Path != scopePath || got[0].IncidentCount != 3 ||
		got[1].Path != assertionPath || got[1].IncidentCount != 2 {
		t.Fatalf("unexpected ranking or incident counts %+v", got)
	}
	first := got[0].Evidence[0]
	if first.RunID != 30 || len(first.References) != 5 {
		t.Fatalf("expected one reference per source in the coalesced incident, got %+v", first)
	}
	if got[0].Key == got[1].Key || got[0].Key == "" || got[1].Key == "" {
		t.Fatalf("expected distinct stable keys for both proposals, got %+v", got)
	}
	rng := rand.New(rand.NewSource(1059))
	for range 30 {
		rng.Shuffle(len(evidence), func(i, j int) { evidence[i], evidence[j] = evidence[j], evidence[i] })
		rng.Shuffle(len(retries), func(i, j int) { retries[i], retries[j] = retries[j], retries[i] })
		if shuffled := DetectRetrospectiveHotspots(arch, evidence, retries); !reflect.DeepEqual(got, shuffled) {
			t.Fatalf("shuffling changed rank, keys, or references\nwant %+v\ngot  %+v", got, shuffled)
		}
	}
	onlyOneIncident := slices.DeleteFunc(slices.Clone(evidence), func(fact HotspotEvidence) bool {
		return fact.Ref.RunID >= 40
	})
	if single := DetectRetrospectiveHotspots(arch, onlyOneIncident, retries); len(single) != 0 {
		t.Fatalf("one incident with retries and mixed sources produced %+v", single)
	}
}

func TestRetrospectiveHotspotsIgnoresUnrelatedAndUnattributedFindings(t *testing.T) {
	arch := retrospectiveTestArchitecture(t)
	const name = "internal/desk/coord/autonomy.go"
	signature := HotspotSignature{Kind: HotspotTestAssertion, Package: "vernier/internal/desk/coord", Test: "TestBudget"}
	otherTest := signature
	otherTest.Test = "TestWave"
	otherPackage := signature
	otherPackage.Package = "vernier/internal/desk/transaction"
	otherKind := signature
	otherKind.Kind = HotspotTestTimeout
	evidence := []HotspotEvidence{
		retrospectiveFinding(1, HotspotCheck, "1", name, signature),
		retrospectiveFinding(2, HotspotCheck, "2", name, otherTest),
		retrospectiveFinding(3, HotspotCheck, "3", name, otherKind),
		retrospectiveFinding(4, HotspotCheck, "4", name, otherPackage),
		retrospectiveFinding(5, HotspotCheck, "5", "internal/desk/coord/tuning.go", signature),
		retrospectiveFinding(0, HotspotReview, "6", name, signature),
		retrospectiveFinding(6, HotspotReview, "review prose", name, signature),
		retrospectiveFinding(7, HotspotCheck, "7", "/"+name, signature),
		retrospectiveFinding(8, HotspotCheck, "8", "dir/../"+name, signature),
		retrospectiveFinding(9, HotspotCheck, "9", strings.ToUpper(name), signature),
	}
	for i := int64(10); i < 12; i++ {
		evidence = append(evidence, retrospectiveFinding(i, HotspotCheck, fmt.Sprint(i), "unknown.go", signature))
	}
	if got := DetectRetrospectiveHotspots(arch, evidence, nil); len(got) != 0 {
		t.Fatalf("unrelated or unattributed findings produced %+v", got)
	}
}

func TestRetrospectiveHotspotsScopeAndBoundedProposals(t *testing.T) {
	arch := retrospectiveTestArchitecture(t)
	const narrative = "authored narrative must stay private"
	const (
		testPath      = "internal/desk/coord/autonomy.go"
		protectedPath = "internal/desk/mergepolicy/holdout_test.go"
		c4Path        = "internal/desk/orchestration/coordination/coordinator_episode.go"
	)
	digest := coordinator.ExtractTestFailureDigest(
		"--- FAIL: TestBudget (0.00s)\n    autonomy_test.go:12: "+narrative+"\nFAIL\tvernier/internal/desk/coord\t0.001s", nil)
	trace := coordinator.EpisodeTrace{
		TurningPoints: []coordinator.TurningPoint{
			{ID: "tp-1", Kind: coordinator.TPTestFail, Failure: digest, Summary: narrative},
		},
		TestArcs: []coordinator.TestFailArc{
			{FailTP: "tp-1", Failure: digest, EditsBefore: []string{testPath}, Attempts: 2},
			{FailTP: "tp-2", Failure: digest, EditsBefore: []string{testPath, protectedPath}, Attempts: 1},
			{FailTP: "tp-3", Failure: digest, EditsBefore: []string{protectedPath}, Attempts: 2},
		},
		FinalDiffFiles: []string{protectedPath, c4Path},
	}
	signature := HotspotSignature{Kind: HotspotTestAssertion, Package: "vernier/internal/desk/coord", Test: "TestBudget"}
	evidence := RetrospectiveEpisodeEvidence(1, trace)
	if len(evidence) != 1 || evidence[0].Path != testPath || evidence[0].Signature != signature {
		t.Fatalf("expected one unambiguous episode finding from the recorded failure, got %+v", evidence)
	}
	protected := HotspotSignature{Kind: HotspotProtectedEdit}
	boundary := HotspotSignature{Kind: HotspotC4Boundary}
	for run := int64(2); run < 9; run++ {
		id := fmt.Sprint(run)
		evidence = append(evidence,
			retrospectiveFinding(run, HotspotCheck, id, testPath, signature),
			retrospectiveFinding(run, HotspotReview, id, c4Path, boundary),
			retrospectiveFinding(run, HotspotFriction, id, protectedPath, protected),
		)
	}
	for i := range MaxRetrospectiveHotspots + 3 {
		name := fmt.Sprintf("internal/desk/coord/z%02d.go", i)
		evidence = append(evidence,
			retrospectiveFinding(10, HotspotEpisode, "tp-1", name, protected),
			retrospectiveFinding(11, HotspotEpisode, "tp-1", name, protected),
		)
	}

	got := DetectRetrospectiveHotspots(arch, evidence, nil)
	if len(got) != MaxRetrospectiveHotspots {
		t.Fatalf("got %d proposals, want %d", len(got), MaxRetrospectiveHotspots)
	}
	want := []struct {
		path, component string
		followUp        HotspotFollowUp
		verification    string
		count           int
	}{
		{testPath, "coord", HotspotProposeHoldout, "expected behavior", 8},
		{c4Path, "desk-orchestration", HotspotProposeInvariant, "C4 reflexion", 7},
		{protectedPath, "merge", HotspotProposeProtectedPaths, "blocks the merge", 7},
	}
	for i, w := range want {
		p := got[i]
		if p.Path != w.path || p.Component != w.component || p.FollowUp != w.followUp ||
			!strings.Contains(p.Verification, w.verification) || p.IncidentCount != w.count ||
			len(p.Evidence) != maxHotspotIncidentRefs {
			t.Errorf("proposal %d did not match expected owner, follow-up, and evidence bound: %+v", i, p)
		}
	}
	for i, p := range got[len(want):] {
		if p.Path != fmt.Sprintf("internal/desk/coord/z%02d.go", i) || p.IncidentCount != 2 {
			t.Errorf("unexpected tie break or episode-local reference collision: %+v", p)
		}
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), narrative) || strings.Contains(string(raw), "error_anchor") ||
		strings.Contains(string(raw), "summary") {
		t.Fatalf("serialized proposal carries source narrative: %s", raw)
	}
}

func TestRetrospectiveHotspotsSkipsAmbiguousC4Owners(t *testing.T) {
	arch := openspec.Architecture{Components: []openspec.Component{
		{ID: "parent", Code: []string{"pkg"}},
		{ID: "team-a", Code: []string{"pkg/shared"}},
		{ID: "team-b", Code: []string{"pkg/shared"}},
	}}
	signature := HotspotSignature{Kind: HotspotBlindEdit}
	evidence := []HotspotEvidence{
		retrospectiveFinding(1, HotspotEpisode, "tp-1", "pkg/shared/file.go", signature),
		retrospectiveFinding(2, HotspotEpisode, "tp-1", "pkg/shared/file.go", signature),
	}
	if got := DetectRetrospectiveHotspots(arch, evidence, nil); len(got) != 0 {
		t.Fatalf("ambiguous path ownership produced %+v", got)
	}
}

func retrospectiveTestArchitecture(t *testing.T) openspec.Architecture {
	t.Helper()
	arch, err := openspec.LoadArchitecture("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return arch
}

func retrospectiveFinding(run int64, source HotspotSource, id, path string, signature HotspotSignature) HotspotEvidence {
	return HotspotEvidence{
		Path: path, Signature: signature,
		Ref: HotspotEvidenceRef{Source: source, RunID: run, ID: id},
	}
}
