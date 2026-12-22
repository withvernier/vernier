package coordination

import (
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type prefixStubBranchResolver struct {
	policy reviewpolicy.RiskPolicy
}

func (s prefixStubBranchResolver) ActiveBranch() string { return "main" }
func (s prefixStubBranchResolver) ActiveRepo() (gitcheck.Repository, bool) {
	return gitcheck.Repository{}, false
}
func (s prefixStubBranchResolver) RepoForBranch(string, string) (gitcheck.Repository, bool) {
	return gitcheck.Repository{}, false
}
func (s prefixStubBranchResolver) LoadActivePolicy() reviewpolicy.RiskPolicy { return s.policy }

func TestResolveUnblockMergeTargetTaskPrefix(t *testing.T) {
	const (
		rawStateNoPrefix  = `{"rev":15,"tasks":[{"number":101,"id":"internal-id","parts":[{"key":"R1","state":"accepted","request":55,"commits":{"repo":"abcdef123456"}}]}]}`
		rawStateAppPrefix = `{"rev":15,"task_prefix":"APP","tasks":[{"number":101,"id":"internal-id","parts":[{"key":"R1","state":"accepted","request":55,"commits":{"repo":"abcdef123456"}}]}]}`
		wantRev           = int64(15)
		wantSHA           = "abcdef123456"
		wantSource        = "feat/app-101-r1"
	)
	plans := []gitcheck.Integration{
		{Source: wantSource, Target: "main", SHA: wantSHA, CanMerge: true},
	}

	cases := []struct {
		name      string
		rawState  string
		prefix    string
		card      dbgen.CoordinatorActionCard
		req       coordinator.UnblockConflictPayload
		wantFound bool
	}{
		{"APP matches APP-101", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "APP-101", Part: "R1", ReviewRequestID: 55}, true},
		{"APP matches lowercase app-101", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "app-101", Part: "R1", ReviewRequestID: 55}, true},
		{"APP matches internal task ID", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "internal-id", Part: "R1", ReviewRequestID: 55}, true},
		{"APP matches numeric 101", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "101", Part: "R1", ReviewRequestID: 55}, true},
		{"APP falls back to card task_key", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{TaskKey: "APP-101", PartKey: "R1"}, coordinator.UnblockConflictPayload{ReviewRequestID: 55}, true},
		{"APP rejects foreign OTHER-101", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "OTHER-101", Part: "R1", ReviewRequestID: 55}, false},
		{"APP rejects VRN-101", rawStateNoPrefix, "APP", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "VRN-101", Part: "R1", ReviewRequestID: 55}, false},
		{"VRN matches VRN-101", rawStateNoPrefix, "VRN", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "VRN-101", Part: "R1", ReviewRequestID: 55}, true},
		{"VRN rejects APP-101", rawStateNoPrefix, "VRN", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "APP-101", Part: "R1", ReviewRequestID: 55}, false},
		{"empty prefix defaults to VRN", rawStateNoPrefix, "", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "VRN-101", Part: "R1", ReviewRequestID: 55}, true},
		{"empty prefix uses snapshot task_prefix", rawStateAppPrefix, "", dbgen.CoordinatorActionCard{}, coordinator.UnblockConflictPayload{TaskKey: "APP-101", Part: "R1", ReviewRequestID: 55}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rev, sha, err := resolveUnblockMergeTarget([]byte(tc.rawState), "repo", tc.prefix, tc.card, tc.req)
			if err != nil {
				t.Fatalf("resolveUnblockMergeTarget() unexpected error: %v", err)
			}
			if rev != wantRev {
				t.Fatalf("rev = %d, want %d", rev, wantRev)
			}
			if !tc.wantFound {
				if sha != "" {
					t.Fatalf("expected empty sha for rejected key %q, got %q", tc.req.TaskKey, sha)
				}
				return
			}
			if sha != wantSHA {
				t.Fatalf("sha = %q, want %q", sha, wantSHA)
			}
			matched, err := selectIntegrationPlan(plans, sha, tc.req.Source)
			if err != nil {
				t.Fatalf("selectIntegrationPlan() unexpected error: %v", err)
			}
			if matched.Source != wantSource || matched.SHA != wantSHA {
				t.Fatalf("matched = (%q, %q), want (%q, %q)", matched.Source, matched.SHA, wantSource, wantSHA)
			}
		})
	}
}

func TestChiefEngineTaskPrefixFallback(t *testing.T) {
	cases := []struct {
		name   string
		engine *ChiefEngine
		want   string
	}{
		{name: "nil engine", engine: nil, want: "VRN"},
		{name: "nil app", engine: &ChiefEngine{}, want: "VRN"},
		{name: "nil branch resolver", engine: &ChiefEngine{app: &Services{}}, want: "VRN"},
		{
			name: "custom APP policy",
			engine: &ChiefEngine{app: &Services{Workspace: Workspace{
				BranchResolver: prefixStubBranchResolver{policy: reviewpolicy.RiskPolicy{
					Project: reviewpolicy.ProjectConfig{TaskPrefix: "app"},
				}},
			}}},
			want: "APP",
		},
		{
			name: "default VRN policy",
			engine: &ChiefEngine{app: &Services{Workspace: Workspace{
				BranchResolver: prefixStubBranchResolver{policy: reviewpolicy.RiskPolicy{
					Project: reviewpolicy.DefaultProjectConfig(),
				}},
			}}},
			want: "VRN",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.engine.taskPrefix(); got != tc.want {
				t.Fatalf("taskPrefix() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseTaskNumberRefAndResolveChiefTaskIDWithPrefixValidation(t *testing.T) {
	cases := []struct {
		prefix string
		ref    string
		wantN  int64
		wantOK bool
	}{
		{prefix: "APP", ref: "APP-101", wantN: 101, wantOK: true},
		{prefix: "APP", ref: "app-101", wantN: 101, wantOK: true},
		{prefix: "APP", ref: "101", wantN: 101, wantOK: true},
		{prefix: "APP", ref: "OTHER-101", wantOK: false},
		{prefix: "APP", ref: "VRN-101", wantOK: false},
		{prefix: "APP", ref: "APP-0", wantOK: false},
		{prefix: "APP", ref: "0101", wantOK: false},
		{prefix: "VRN", ref: "VRN-101", wantN: 101, wantOK: true},
		{prefix: "VRN", ref: "APP-101", wantOK: false},
	}
	for _, tc := range cases {
		got, ok := parseTaskNumberRef(tc.prefix, tc.ref)
		if ok != tc.wantOK || got != tc.wantN {
			t.Errorf("parseTaskNumberRef(%q, %q) = (%d, %v), want (%d, %v)", tc.prefix, tc.ref, got, ok, tc.wantN, tc.wantOK)
		}
	}

	const sampleUUID = "11111111-2222-3333-4444-555555555555"
	if id, err := ResolveChiefTaskIDWithPrefix(t.Context(), nil, sampleUUID, "APP"); err != nil || id != sampleUUID {
		t.Fatalf("UUID passthrough = (%q, %v), want (%q, nil)", id, err, sampleUUID)
	}
	if id, err := ResolveChiefTaskIDWithPrefix(t.Context(), nil, "", "APP"); err != nil || id != "" {
		t.Fatalf("empty passthrough = (%q, %v), want (\"\", nil)", id, err)
	}
	for _, bad := range []string{"OTHER-101", "VRN-101", "APP-abc", "APP-0"} {
		if _, err := ResolveChiefTaskIDWithPrefix(t.Context(), nil, bad, "APP"); err == nil {
			t.Errorf("ResolveChiefTaskIDWithPrefix(%q, APP) = nil error, want validation error", bad)
		}
	}
}
