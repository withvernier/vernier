package contextpack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func TestChallengeR3B1SharedSourcePartLabels(t *testing.T) {
	makeTask := func(parts []deskclient.Part) deskclient.Task {
		return deskclient.Task{
			ID: "t101", Number: 101, Title: "Shared source", Kind: "work",
			State: "needs_plan", Plan: 1, Parts: parts,
		}
	}
	st := deskclient.State{Project: "local"}
	st.Data.Sources = []deskclient.Source{
		{ID: 7, Title: "Shared spec note", Revision: "1", Body: "Shared source body"},
		{ID: 8, Title: "Second note", Revision: "1", Body: "Second source body"},
	}
	c := deskclient.Client{}

	cases := []struct {
		name      string
		parts     []deskclient.Part
		focusIdx  int
		wantParts []string
	}{
		{
			name: "shared_source_r1_r2",
			parts: []deskclient.Part{
				{Key: "R1", Source: 7, State: "missing", Text: "Part one"},
				{Key: "R2", Source: 7, State: "missing", Text: "Part two"},
			},
			focusIdx:  -1,
			wantParts: []string{"R1", "R2"},
		},
		{
			name: "shared_source_swapped_r2_r1",
			parts: []deskclient.Part{
				{Key: "R2", Source: 7, State: "missing", Text: "Part two"},
				{Key: "R1", Source: 7, State: "missing", Text: "Part one"},
			},
			focusIdx:  -1,
			wantParts: []string{"R2", "R1"},
		},
		{
			name: "shared_source_focus_r1",
			parts: []deskclient.Part{
				{Key: "R1", Source: 7, State: "missing", Text: "Part one"},
				{Key: "R2", Source: 7, State: "missing", Text: "Part two"},
			},
			focusIdx:  0,
			wantParts: []string{"R1"},
		},
		{
			name: "distinct_sources_r1_r2",
			parts: []deskclient.Part{
				{Key: "R1", Source: 7, State: "missing", Text: "Part one"},
				{Key: "R2", Source: 8, State: "missing", Text: "Part two"},
			},
			focusIdx:  -1,
			wantParts: []string{"R1", "R2"},
		},
	}

	for _, tc := range cases {
		tk := makeTask(tc.parts)
		var focus *deskclient.Part
		if tc.focusIdx >= 0 {
			p := tk.Parts[tc.focusIdx]
			focus = &p
		}
		for _, tier := range []string{openspec.TierAuto, openspec.TierL0} {
			mat := ContextMaterialsWithOptions(c, context.Background(), st, tk, object{"next": "plan"}, object{}, nil, "", "", focus, nil, MaterialsOptions{Tier: tier})
			items, _ := mat["items"].([]object)
			var gotParts []string
			for _, item := range items {
				if item["kind"] != "source" {
					continue
				}
				partName, _ := item["part"].(string)
				gotParts = append(gotParts, partName)
				if tier != openspec.TierL0 {
					reason, _ := item["reason"].(string)
					if !strings.Contains(reason, partName) {
						t.Fatalf("%s tier=%s source row part=%q disagrees with reason=%q (row=%+v)", tc.name, tier, partName, reason, item)
					}
				}
			}
			if len(gotParts) != len(tc.wantParts) {
				t.Fatalf("%s tier=%s got source parts=%v, want %v (items=%+v)", tc.name, tier, gotParts, tc.wantParts, items)
			}
			for i, want := range tc.wantParts {
				if gotParts[i] != want {
					t.Fatalf("%s tier=%s source[%d] part=%q, want %q (all=%v)", tc.name, tier, i, gotParts[i], want, gotParts)
				}
			}
		}
	}
}

func TestChallengeR3B2NonVRNTaskKeys(t *testing.T) {
	deps := ContextDeps{
		ProjectNext: func(st deskclient.State, tk deskclient.Task, _ deskclient.Object) (deskclient.Object, error) {
			return deskclient.Object{"task": tk.Key(), "rev": st.Data.Rev, "next": "start"}, nil
		},
		Show: func(_ deskclient.State, _ deskclient.Task) deskclient.Object {
			return deskclient.Object{"children": []deskclient.Object{}}
		},
	}

	// Pre-validation must treat APP-1, APP-101, and VRN-1 identically (reaching tier validation),
	// while rejecting malformed task keys with UsageText.
	for _, validKey := range []string{"APP-1", "APP-101", "VRN-1", "RINT-168"} {
		_, err := RunTaskContext(context.Background(), deskclient.Client{}, deps, ContextOptions{Task: validKey, Tier: "bogus"})
		if err == nil || err.Error() == deskclient.UsageText || !strings.Contains(err.Error(), "tier") {
			t.Fatalf("expected tier error for valid key %q, got %v", validKey, err)
		}
	}
	for _, badKey := range []string{"BAD", "VRN-", "VRN-0", "app-1", "123-1", "A-1", "APP-1x"} {
		_, err := RunTaskContext(context.Background(), deskclient.Client{}, deps, ContextOptions{Task: badKey, Tier: "bogus"})
		if err == nil || err.Error() != deskclient.UsageText {
			t.Fatalf("expected UsageText for invalid key %q, got %v", badKey, err)
		}
	}

	// End-to-end resolution in an APP project: choices proposes APP-1 and APP-101,
	// RunTaskContext resolves APP-1 and APP-101, and rejects VRN-1 as not found in this project.
	appState := deskclient.State{Project: "app-repo", TaskPrefix: "APP"}
	appState.Data.Rev = 12
	appState.Data.Tasks = []deskclient.Task{
		{ID: "t1", Number: 1, TaskPrefix: "APP", Title: "App task 1", Kind: "work", State: "needs_plan", Plan: 1},
		{ID: "t101", Number: 101, TaskPrefix: "APP", Title: "App task 101", Kind: "work", State: "needs_plan", Plan: 1},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/coordinator/journal" {
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}, "total": 0})
			return
		}
		_ = json.NewEncoder(w).Encode(appState)
	}))
	defer srv.Close()

	c := deskclient.Client{Origin: srv.URL, HTTP: srv.Client()}

	selectResp, err := RunTaskContext(context.Background(), c, deps, ContextOptions{})
	if err != nil {
		t.Fatalf("RunTaskContext choices failed: %v", err)
	}
	choices, _ := selectResp["choices"].([]object)
	if len(choices) != 2 || choices[0]["task"] != "APP-1" || choices[1]["task"] != "APP-101" {
		t.Fatalf("unexpected choices for APP project: %+v", choices)
	}

	for _, key := range []string{"APP-1", "APP-101"} {
		resp, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: key})
		if err != nil {
			t.Fatalf("RunTaskContext(%q) failed: %v", key, err)
		}
		if resp["task"] != key {
			t.Fatalf("RunTaskContext(%q) returned task=%v", key, resp["task"])
		}
	}

	if _, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: "VRN-1"}); err == nil || err.Error() == deskclient.UsageText {
		t.Fatalf("expected project lookup error for VRN-1 in APP project, got %v", err)
	}

	// Verify VRN project still resolves VRN-1 and rejects APP-1.
	vrnState := deskclient.State{Project: "vrn-repo", TaskPrefix: "VRN"}
	vrnState.Data.Rev = 5
	vrnState.Data.Tasks = []deskclient.Task{
		{ID: "v1", Number: 1, Title: "VRN task 1", Kind: "work", State: "needs_plan", Plan: 1},
	}
	vrnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/coordinator/journal" {
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}, "total": 0})
			return
		}
		_ = json.NewEncoder(w).Encode(vrnState)
	}))
	defer vrnSrv.Close()
	vrnClient := deskclient.Client{Origin: vrnSrv.URL, HTTP: vrnSrv.Client()}

	vrnResp, err := RunTaskContext(context.Background(), vrnClient, deps, ContextOptions{Task: "VRN-1"})
	if err != nil || vrnResp["task"] != "VRN-1" {
		t.Fatalf("expected VRN-1 to resolve in VRN project, got resp=%+v err=%v", vrnResp, err)
	}
	if _, err := RunTaskContext(context.Background(), vrnClient, deps, ContextOptions{Task: "APP-1"}); err == nil || err.Error() == deskclient.UsageText {
		t.Fatalf("expected project lookup error for APP-1 in VRN project, got %v", err)
	}
}

func TestChallengeR3B3UsageSpecsL2Budget(t *testing.T) {
	makeLib := func(body string) openspec.Library {
		return openspec.Library{
			Architecture: openspec.Architecture{
				Components: []openspec.Component{
					{ID: "probe", Name: "Probe", Code: []string{"pkg/probe"}},
				},
			},
			UsageSpecs: []openspec.UsageSpecDocument{
				{
					UsageSpec: openspec.UsageSpec{
						ID:         "probe-dep",
						Dependency: "example.com/probe",
						Title:      "Probe Usage",
						Path:       "openspec/usage/probe-dep.md",
						Components: []string{"probe"},
						Summary:    "Probe dependency usage notes",
						Source:     "repo",
					},
					Body: body,
				},
			},
		}
	}

	largeBody := "# Probe Usage\n\n" + strings.Repeat("x", 20000)
	lib := makeLib(largeBody)
	focus := &deskclient.Part{Key: "R1", Text: "Touch probe", Paths: []string{"pkg/probe/x.go"}, Version: 1, State: "missing"}
	tk := deskclient.Task{ID: "t303", Number: 303, Kind: "work", State: "results_due", Plan: 1, Parts: []deskclient.Part{*focus}}
	c := deskclient.Client{}

	// Auto vs L2 at default budget (16384) and tight budget (1024).
	for _, budget := range []int{openspec.DefaultMaterialBudgetBytes, 1024} {
		matAuto := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, tk, object{"next": "start"}, object{}, &lib, "git:abc", "", focus, nil, MaterialsOptions{
			Tier:        openspec.TierAuto,
			BudgetBytes: budget,
		})
		if used, _ := matAuto["used_bytes"].(int); used > budget {
			t.Fatalf("auto budget=%d exceeded: used_bytes=%d", budget, used)
		}

		matL2 := ContextMaterialsWithOptions(c, context.Background(), deskclient.State{}, tk, object{"next": "start"}, object{}, &lib, "git:abc", "", focus, nil, MaterialsOptions{
			Tier:        openspec.TierL2,
			BudgetBytes: budget,
		})
		usedL2, _ := matL2["used_bytes"].(int)
		if usedL2 > budget {
			t.Fatalf("l2 budget=%d exceeded: used_bytes=%d", budget, usedL2)
		}
		specs, _ := matL2["usage_specs"].([]object)
		if len(specs) != 1 {
			t.Fatalf("expected 1 truncated usage_spec for budget=%d, got %+v", budget, specs)
		}
		if specs[0]["tier"] != openspec.TierL2 || specs[0]["truncated"] != true {
			t.Fatalf("expected truncated l2 usage_spec for budget=%d, got %+v", budget, specs[0])
		}
		if bodyStr, _ := specs[0]["body"].(string); len(bodyStr) == 0 || len(bodyStr) > budget {
			t.Fatalf("invalid truncated usage_spec body length=%d for budget=%d", len(bodyStr), budget)
		}
	}

	// Exact boundary check: remaining == len(body) fits in full; remaining == len(body)-1 truncates (when >= 128) or skips (when < 128).
	docBody := strings.Repeat("a", 500)
	boundaryLib := makeLib(docBody)

	outExact := object{}
	usedExact := attachUsageSpecs(outExact, &boundaryLib, []string{"probe"}, "git:abc", openspec.TierL2, 1000+len(docBody), 1000)
	if usedExact != 1000+len(docBody) {
		t.Fatalf("exact boundary usedBytes=%d, want %d", usedExact, 1000+len(docBody))
	}
	exactRows, _ := outExact["usage_specs"].([]object)
	if len(exactRows) != 1 || exactRows[0]["body"] != docBody || exactRows[0]["truncated"] == true {
		t.Fatalf("exact boundary must preserve full body without truncation: %+v", exactRows)
	}

	outShort := object{}
	shortBudget := 1000 + len(docBody) - 1
	usedShort := attachUsageSpecs(outShort, &boundaryLib, []string{"probe"}, "git:abc", openspec.TierL2, shortBudget, 1000)
	if usedShort > shortBudget {
		t.Fatalf("one-byte-short boundary exceeded budget: used=%d > budget=%d", usedShort, shortBudget)
	}
	shortRows, _ := outShort["usage_specs"].([]object)
	if len(shortRows) != 1 || shortRows[0]["truncated"] != true {
		t.Fatalf("one-byte-short boundary must truncate with marker: %+v", shortRows)
	}

	// Remaining smaller than minimum truncated body (128 bytes): must skip without exceeding budget.
	tinyBody := strings.Repeat("b", 80)
	tinyLib := makeLib(tinyBody)
	outTiny := object{}
	tinyBudget := 100 + len(tinyBody) - 1
	usedTiny := attachUsageSpecs(outTiny, &tinyLib, []string{"probe"}, "git:abc", openspec.TierL2, tinyBudget, 100)
	if usedTiny > tinyBudget {
		t.Fatalf("tiny remaining exceeded budget: used=%d > budget=%d", usedTiny, tinyBudget)
	}
	if _, exists := outTiny["usage_specs"]; exists {
		t.Fatalf("expected unplaceable usage_spec to be skipped, got %+v", outTiny["usage_specs"])
	}
}

func TestChallengeR3B4SinceChronicleDelta(t *testing.T) {
	scope := "local/context-v1/VRN-916/t916"
	work := object{"parts": []object{{"key": "R1", "version": 1, "criterion": "Chronicle delta test"}}}
	makeMaterials := func(title string) object {
		return object{
			"stage": "implementation",
			"items": []object{},
			"chronicle_l0": BuildChronicleL0Index([]ChronicleL0Input{
				{ID: 77, Task: "VRN-916", Part: "R1", Title: title, Paths: []string{"internal/agentcli/contextpack/context.go"}, Freshness: "fresh", EpistemicClass: "agent_hypothesis", Bytes: 400},
			}, DefaultChronicleL0MaxItems, DefaultChronicleL0MaxBytes),
		}
	}

	// 1. Initial full packet includes chronicle_l0 and next.
	step1 := object{"task": "VRN-916", "rev": int64(10), "next": "start"}
	applyContextPacket(step1, scope, ContextOptions{}, 10, false, work, nil, object{}, FileSnapshot{}, makeMaterials("Note A"))
	if step1["mode"] != "full" || step1["next"] != "start" {
		t.Fatalf("turn 1 unexpected mode/next: %+v", step1)
	}
	ch1, ok := step1["chronicle_l0"].([]ChronicleL0Entry)
	if !ok || len(ch1) != 1 || ch1[0].Title != "Note A" {
		t.Fatalf("turn 1 expected chronicle_l0 with Note A, got %#v", step1["chronicle_l0"])
	}
	cursor1, _ := step1["cursor"].(string)
	if cursor1 == "" {
		t.Fatal("turn 1 missing cursor")
	}

	// 2. Unchanged delta with --since must omit materials AND top-level chronicle_l0 while preserving next.
	step2 := object{"task": "VRN-916", "rev": int64(10), "next": "start"}
	applyContextPacket(step2, scope, ContextOptions{Since: cursor1}, 10, false, work, nil, object{}, FileSnapshot{}, makeMaterials("Note A"))
	if step2["mode"] != "delta" || step2["next"] != "start" {
		t.Fatalf("turn 2 unexpected mode/next: %+v", step2)
	}
	if _, hasMat := step2["materials"]; hasMat {
		t.Fatalf("turn 2 expected materials to be omitted in unchanged delta, got %+v", step2["materials"])
	}
	if _, hasChron := step2["chronicle_l0"]; hasChron {
		t.Fatalf("turn 2 expected unchanged chronicle_l0 to be omitted in delta, got %#v", step2["chronicle_l0"])
	}
	cursor2, _ := step2["cursor"].(string)

	// 3. Updated chronicle A -> B must include updated materials and top-level chronicle_l0 with Note B.
	step3 := object{"task": "VRN-916", "rev": int64(11), "next": "start"}
	applyContextPacket(step3, scope, ContextOptions{Since: cursor2}, 11, false, work, nil, object{}, FileSnapshot{}, makeMaterials("Note B"))
	if step3["mode"] != "delta" || step3["next"] != "start" {
		t.Fatalf("turn 3 unexpected mode/next: %+v", step3)
	}
	if _, hasMat := step3["materials"]; !hasMat {
		t.Fatalf("turn 3 expected materials to be present after chronicle update")
	}
	ch3, ok := step3["chronicle_l0"].([]ChronicleL0Entry)
	if !ok || len(ch3) != 1 || ch3[0].Title != "Note B" {
		t.Fatalf("turn 3 expected updated chronicle_l0 Note B, got %#v", step3["chronicle_l0"])
	}
}

func TestChallengeR3B5SourceL0SizeEstimate(t *testing.T) {
	c := deskclient.Client{}
	tk := deskclient.Task{
		ID: "t505", Number: 505, Title: "L0 source size", Kind: "work",
		State: "needs_plan", Plan: 1,
		Parts: []deskclient.Part{
			{Key: "R1", Source: 7, Paths: []string{"pkg/helix/a.go"}, State: "missing", Text: "Use source"},
		},
	}

	for _, tc := range []struct {
		name       string
		bodyBytes  int
		wantTokens int
	}{
		{"small_100B", 100, 25},
		{"large_8000B", 8000, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secretBody := "SECRET_BODY_" + strings.Repeat("z", tc.bodyBytes-len("SECRET_BODY_"))
			st := deskclient.State{Project: "local"}
			st.Data.Sources = []deskclient.Source{
				{ID: 7, Title: "A", Revision: "1", Body: secretBody},
			}
			lib := openspec.Library{
				Architecture: openspec.Architecture{
					Components: []openspec.Component{
						{ID: "helix", Name: "Helix", Code: []string{"pkg/helix"}, Capabilities: []string{"helix"}},
					},
				},
				Specs: []openspec.SpecDocument{
					{Spec: openspec.Spec{Name: "helix", Path: "openspec/specs/helix/spec.md"}, Body: secretBody},
				},
			}

			matL0 := ContextMaterialsWithOptions(c, context.Background(), st, tk, object{"next": "plan"}, object{}, &lib, "git:abc", "", nil, nil, MaterialsOptions{
				Tier: openspec.TierL0,
			})
			rawL0, _ := json.Marshal(matL0)
			if strings.Contains(string(rawL0), "SECRET_BODY_") {
				t.Fatal("source body must not be included in L0 index")
			}

			// Auto mode must also never leak source body into context.
			matAuto := ContextMaterialsWithOptions(c, context.Background(), st, tk, object{"next": "plan"}, object{}, &lib, "git:abc", "", nil, nil, MaterialsOptions{
				Tier: openspec.TierAuto,
			})
			rawAuto, _ := json.Marshal(matAuto)
			for _, item := range matAuto["items"].([]object) {
				if item["kind"] == "source" {
					itemJSON, _ := json.Marshal(item)
					if strings.Contains(string(itemJSON), "SECRET_BODY_") {
						t.Fatalf("source body leaked into auto mode source item: %s (all=%s)", string(itemJSON), string(rawAuto))
					}
				}
			}

			items, _ := matL0["items"].([]object)
			var sawSource, sawSpec bool
			for _, item := range items {
				switch item["kind"] {
				case "source":
					sawSource = true
					if item["bytes"] != tc.bodyBytes || item["tokens_est"] != tc.wantTokens {
						t.Fatalf("source L0 size = (%v bytes, %v tokens_est), want (%d, %d); row=%+v",
							item["bytes"], item["tokens_est"], tc.bodyBytes, tc.wantTokens, item)
					}
				case "spec":
					sawSpec = true
					if item["bytes"] != tc.bodyBytes || item["tokens_est"] != tc.wantTokens {
						t.Fatalf("spec L0 size = (%v bytes, %v tokens_est), want (%d, %d); row=%+v",
							item["bytes"], item["tokens_est"], tc.bodyBytes, tc.wantTokens, item)
					}
				}
			}
			if !sawSource || !sawSpec {
				t.Fatalf("expected both source and spec in L0 items, got %+v", items)
			}
		})
	}

	// Missing body (empty body or unavailable source) must report 0 bytes / 0 tokens_est,
	// not the length of the synthetic annotation.
	for _, tc := range []struct {
		name    string
		sources []deskclient.Source
	}{
		{"empty_body", []deskclient.Source{{ID: 7, Title: "A", Revision: "1", Body: ""}}},
		{"unavailable_source", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := deskclient.State{Project: "local"}
			st.Data.Sources = tc.sources
			matL0 := ContextMaterialsWithOptions(c, context.Background(), st, tk, object{"next": "plan"}, object{}, nil, "", "", nil, nil, MaterialsOptions{
				Tier: openspec.TierL0,
			})
			items, _ := matL0["items"].([]object)
			if len(items) != 1 || items[0]["kind"] != "source" {
				t.Fatalf("expected single source item, got %+v", items)
			}
			if items[0]["bytes"] != 0 || items[0]["tokens_est"] != 0 {
				t.Fatalf("source without body must report (0 bytes, 0 tokens_est), got (%v, %v); row=%+v",
					items[0]["bytes"], items[0]["tokens_est"], items[0])
			}
		})
	}
}
