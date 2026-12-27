package coord

import (
	"errors"
	"slices"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestFastDispatchRouteSmallLowRisk(t *testing.T) {
	t.Parallel()

	lookOK := func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	envDefault := func(string) (string, bool) { return "", false }

	cfg := coordinator.RunnersConfig{
		Profiles: map[string]coordinator.RunnerProfile{
			"agy-medium":   {Binary: "agy", Args: []string{"--model", "medium"}},
			"agy-fast":     {Binary: "agy", Args: []string{"--model", "fast"}},
			"claude":       {Binary: "claude", Args: []string{"--model", "sonnet"}},
			"claude-haiku": {Binary: "claude", Args: []string{"--model", "haiku"}},
		},
	}

	cases := []struct {
		name      string
		currentID string
		paths     []string
		wantID    string
		wantBin   string
	}{
		{
			name:      "single UI file routes agy-medium to agy-fast",
			currentID: "agy-medium",
			paths:     []string{"web/src/components/Badge.tsx"},
			wantID:    "agy-fast",
			wantBin:   "agy",
		},
		{
			name:      "two Go and test files route agy-medium to agy-fast",
			currentID: "agy-medium",
			paths:     []string{"internal/desk/coord/dispatch.go", "internal/desk/coord/dispatch_test.go"},
			wantID:    "agy-fast",
			wantBin:   "agy",
		},
		{
			name:      "three UI Go and doc files route agy-medium to agy-fast",
			currentID: "agy-medium",
			paths:     []string{"web/src/App.tsx", "internal/desk/coord/state.go", "docs/coordinator.md"},
			wantID:    "agy-fast",
			wantBin:   "agy",
		},
		{
			name:      "claude family routes small low-risk part to claude-haiku",
			currentID: "claude",
			paths:     []string{"internal/desk/coord/tuning.go", "internal/desk/coord/tuning_test.go"},
			wantID:    "claude-haiku",
			wantBin:   "claude",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			part := schedule.Part{Task: "VRN-1300", Part: "R3", Repo: "vernier", Paths: tc.paths}
			if !IsSmallLowRiskDispatchPart(part) {
				t.Fatalf("IsSmallLowRiskDispatchPart(%v) = false, want true", tc.paths)
			}
			curProf := cfg.Profiles[tc.currentID]
			gotID, gotProf, gotOK := SelectFastDispatchProfile(cfg, tc.currentID, curProf, true, part, lookOK, envDefault)
			if !gotOK || gotID != tc.wantID || gotProf.Binary != tc.wantBin {
				t.Fatalf("SelectFastDispatchProfile(%q) = (%q, %+v, %v), want (%q, bin=%q, true)",
					tc.currentID, gotID, gotProf, gotOK, tc.wantID, tc.wantBin)
			}
		})
	}
}

func TestFastDispatchRouteSkipsComplexAndRiskyParts(t *testing.T) {
	t.Parallel()

	lookOK := func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	envDefault := func(string) (string, bool) { return "", false }
	cfg := coordinator.RunnersConfig{
		Profiles: map[string]coordinator.RunnerProfile{
			"agy-medium": {Binary: "agy", Args: []string{"--model", "medium"}},
			"agy-fast":   {Binary: "agy", Args: []string{"--model", "fast"}},
		},
	}
	mediumProf := cfg.Profiles["agy-medium"]

	riskyCases := []struct {
		name string
		part schedule.Part
	}{
		{"empty paths", schedule.Part{Task: "VRN-1", Part: "R1"}},
		{"more than three files", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"a.go", "b.go", "c.go", "d.go"}}},
		{"directory prefix ending with slash", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/desk/coord/"}}},
		{"go.mod root", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"go.mod"}}},
		{"go.sum nested", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"tools/go.sum"}}},
		{"sqlc.yaml", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/desk/sqlc.yaml"}}},
		{"sql file case insensitive", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/desk/Queries.SQL"}}},
		{"migrations directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/desk/migrations/042_add_idx.go"}}},
		{"schema directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/desk/schema/tables.go"}}},
		{"security directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/security/guard.go"}}},
		{"auth directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/auth/token.go"}}},
		{"hooks directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/hooks/pretool.go"}}},
		{"hooks.json", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{".agents/hooks.json"}}},
		{"transaction directory", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"internal/transaction/lock.go"}}},
		{"policy.yaml", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{".vernier/policy.yaml"}}},
		{"architecture.yaml", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{".vernier/architecture.yaml"}}},
		{"Makefile", schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"Makefile"}}},
		{"plan dispatch", schedule.Part{Task: "VRN-1", Part: coordinator.PlanDispatchPartKey, Paths: []string{"internal/desk/coord/state.go"}}},
	}

	for _, tc := range riskyCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if IsSmallLowRiskDispatchPart(tc.part) {
				t.Fatalf("IsSmallLowRiskDispatchPart(%+v) = true, want false", tc.part)
			}
			gotID, gotProf, gotOK := SelectFastDispatchProfile(cfg, "agy-medium", mediumProf, true, tc.part, lookOK, envDefault)
			if !gotOK || gotID != "agy-medium" || gotProf.Binary != "agy" {
				t.Fatalf("SelectFastDispatchProfile = (%q, %+v, %v), want agy-medium preserved", gotID, gotProf, gotOK)
			}
		})
	}

	safePart := schedule.Part{Task: "VRN-1", Part: "R1", Paths: []string{"web/src/Badge.tsx"}}
	for _, disabledVal := range []string{"0", "false", "FALSE", "off", " off "} {
		t.Run("env disabled "+disabledVal, func(t *testing.T) {
			t.Parallel()
			lookupEnv := func(key string) (string, bool) {
				if key == FastRouteEnvKey {
					return disabledVal, true
				}
				return "", false
			}
			gotID, _, gotOK := SelectFastDispatchProfile(cfg, "agy-medium", mediumProf, true, safePart, lookOK, lookupEnv)
			if !gotOK || gotID != "agy-medium" {
				t.Fatalf("SelectFastDispatchProfile with %s=%q = (%q, %v), want agy-medium", FastRouteEnvKey, disabledVal, gotID, gotOK)
			}
		})
	}

	t.Run("preserves current when fast binary unavailable", func(t *testing.T) {
		t.Parallel()
		cfgMissingFast := coordinator.RunnersConfig{
			Profiles: map[string]coordinator.RunnerProfile{
				"agy-medium": {Binary: "agy"},
				"agy-fast":   {Binary: "agy-missing"},
			},
		}
		lookPartial := func(bin string) (string, error) {
			if bin == "agy" {
				return "/usr/local/bin/agy", nil
			}
			return "", errors.New("not found")
		}
		gotID, _, gotOK := SelectFastDispatchProfile(cfgMissingFast, "agy-medium", cfgMissingFast.Profiles["agy-medium"], true, safePart, lookPartial, envDefault)
		if !gotOK || gotID != "agy-medium" {
			t.Fatalf("SelectFastDispatchProfile missing fast bin = (%q, %v), want agy-medium", gotID, gotOK)
		}
	})

	t.Run("preserves missing current profile", func(t *testing.T) {
		t.Parallel()
		gotID, _, gotOK := SelectFastDispatchProfile(cfg, "", coordinator.RunnerProfile{}, false, safePart, lookOK, envDefault)
		if gotOK || gotID != "" {
			t.Fatalf("SelectFastDispatchProfile without current = (%q, %v), want empty/false", gotID, gotOK)
		}
	})
}

func TestBuildPendingDispatchParamsNilPathsIsJSONArray(t *testing.T) {
	t.Parallel()

	d := Dispatcher{}
	task := schedule.Task{Branch: "main"}

	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{name: "nil paths", paths: nil},
		{name: "empty slice paths", paths: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			part := schedule.Part{Task: "VRN-1300", Part: "R3", Repo: "vernier", Paths: tc.paths}
			params := d.buildPendingDispatchParams(task, part, "agy-fast", "refresh", 42)
			if string(params.Paths) != "[]" {
				t.Fatalf("buildPendingDispatchParams(%s).Paths = %q, want \"[]\"", tc.name, string(params.Paths))
			}
		})
	}
}

func TestDispatcherSyncCompatibleFastRoute(t *testing.T) {
	t.Setenv(FastRouteEnvKey, "")

	newDispatcher := func(db *dispatchReliabilityDB, launches *[]string) Dispatcher {
		return Dispatcher{
			Runtime: &fastRouteTestRuntime{},
			Runners: coordinator.RunnersConfig{
				DefaultProfile: "agy-medium",
				Profiles: map[string]coordinator.RunnerProfile{
					"agy-medium": {Binary: "agy", Args: []string{"--model", "medium"}},
					"agy-fast":   {Binary: "agy", Args: []string{"--model", "fast"}},
				},
			},
			Supervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, profile coordinator.RunnerProfile) {
				db.statuses[row.ID] = coordinator.DispatchRunning
				*launches = append(*launches, row.ProfileID+":"+profile.Binary)
			}},
		}
	}

	t.Run("routes small low-risk part and keeps risky part on default", func(t *testing.T) {
		db := &dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}}
		var launches []string
		d := newDispatcher(db, &launches)
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: "agy-medium"}
		parts := []schedule.Part{
			{Task: "first", Part: "R1", Repo: "repo", Paths: []string{"web/src/Button.tsx"}},
			{Task: "second", Part: "R1", Repo: "repo", Paths: []string{"internal/security/guard.go"}},
		}
		changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
		if !changed || err != nil {
			t.Fatalf("SyncCompatible changed = %v, err = %v", changed, err)
		}
		if !slices.Equal(db.upserts, []string{"agy-fast", "agy-medium"}) {
			t.Fatalf("upserts = %v, want [agy-fast agy-medium]", db.upserts)
		}
		if !slices.Equal(launches, []string{"agy-fast:agy", "agy-medium:agy"}) {
			t.Fatalf("launches = %v, want [agy-fast:agy agy-medium:agy]", launches)
		}
	})

	t.Run("env disables fast routing in SyncCompatible", func(t *testing.T) {
		t.Setenv(FastRouteEnvKey, "0")
		db := &dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}}
		var launches []string
		d := newDispatcher(db, &launches)
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1, DefaultProfile: "agy-medium"}
		parts := []schedule.Part{
			{Task: "first", Part: "R1", Repo: "repo", Paths: []string{"web/src/Button.tsx"}},
		}
		changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
		if !changed || err != nil {
			t.Fatalf("SyncCompatible changed = %v, err = %v", changed, err)
		}
		if !slices.Equal(db.upserts, []string{"agy-medium"}) || !slices.Equal(launches, []string{"agy-medium:agy"}) {
			t.Fatalf("upserts = %v, launches = %v, want agy-medium", db.upserts, launches)
		}
	})

	t.Run("reliability recommendation takes precedence over fast route", func(t *testing.T) {
		runtime := &dispatchReliabilityRuntime{t: t, skill: "current", history: supportedDispatchHistory}
		db := &dispatchReliabilityDB{dispatchTimeoutDB: dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}}
		var launches []string
		d := Dispatcher{
			Runtime: runtime,
			Runners: coordinator.RunnersConfig{
				Profiles: map[string]coordinator.RunnerProfile{
					"learned":    {Binary: "learned-cli"},
					"codex-mini": {Binary: "codex"},
				},
			},
			Supervisor: reliabilitySupervisor{start: func(row coordinator.Dispatch, profile coordinator.RunnerProfile) {
				db.statuses[row.ID] = coordinator.DispatchRunning
				launches = append(launches, row.ProfileID+":"+profile.Binary)
			}},
		}
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2}
		parts := []schedule.Part{
			reliabilityWorker("first"),
			{Task: "second", Part: "R1", Repo: "repo", Title: "docs: explain routing", Paths: []string{"docs/routing.md"}},
		}
		changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
		if !changed || err != nil {
			t.Fatalf("SyncCompatible changed = %v, err = %v", changed, err)
		}
		if !slices.Equal(db.upserts, []string{"learned", "codex-mini"}) {
			t.Fatalf("upserts = %v, want [learned codex-mini]", db.upserts)
		}
		if !slices.Equal(launches, []string{"learned:learned-cli", "codex-mini:codex"}) {
			t.Fatalf("launches = %v, want [learned:learned-cli codex-mini:codex]", launches)
		}
	})
}

type fastRouteTestRuntime struct {
	dispatchTimeoutRuntime
}

func (*fastRouteTestRuntime) ProjectKey() string { return "repo" }

func (*fastRouteTestRuntime) LookPath(binary string) (string, error) {
	return "/usr/local/bin/" + binary, nil
}
