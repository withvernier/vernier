package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/deskkit"
)

func newWavePlanTestRouter() http.Handler {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1.0.0"))
	RegisterWaveAPI(api, nil)
	return router
}

func postWavePlanRaw(router http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/waves/plan", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func postWavePlanJSON(t *testing.T, router http.Handler, payload WavePlanRequest) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal WavePlanRequest: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/waves/plan", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestPlanWaveDisjointParallelAndOrderIndependent(t *testing.T) {
	reqA := WavePlanRequest{
		TaskKey:          "VRN-873",
		Part:             "R1",
		ParentScope:      []string{"internal/desk/routes/", "internal/desk/runtime/"},
		SharedBoundaries: []string{"web/openapi.json (read-only)", "internal/desk/runtime/wave.go (read-only)"},
		Workers: []WaveWorkerSpec{
			{
				Holder:       "worker-b",
				Root:         "/wt/b",
				Branch:       "wave/b",
				AllowedPaths: []string{"internal/desk/routes/acl_test.go", "internal/desk/routes/acl_rules.go"},
			},
			{
				Holder:       "worker-a",
				Root:         "/wt/a",
				Branch:       "wave/a",
				AllowedPaths: []string{"./internal/desk/runtime/api_wave_plan.go", "internal/desk/runtime/api_wave.go", "internal/desk/runtime/api_wave.go"},
			},
			{
				Holder: "spoke-ro",
				Root:   "/wt/ro",
				Branch: "wave/ro",
				Role:   "quarantine_spoke",
			},
		},
	}
	reqB := WavePlanRequest{
		TaskKey:          " VRN-873 ",
		Part:             " R1 ",
		ParentScope:      []string{"./internal/desk/runtime/", "internal/desk/routes/", "internal/desk/runtime/"},
		SharedBoundaries: []string{"internal/desk/runtime/wave.go (read-only)", "web/openapi.json (read-only)"},
		Workers: []WaveWorkerSpec{
			reqA.Workers[2],
			{
				Holder:       " worker-a ",
				Root:         "/wt/a",
				Branch:       "wave/a",
				AllowedPaths: []string{"internal/desk/runtime/api_wave.go", "internal/desk/runtime/api_wave_plan.go"},
			},
			{
				Holder:       "worker-b",
				Root:         "/wt/b",
				Branch:       "wave/b",
				AllowedPaths: []string{"internal/desk/routes/acl_rules.go", "internal/desk/routes/acl_test.go"},
			},
		},
	}

	respA, err := PlanWave(reqA)
	if err != nil {
		t.Fatalf("PlanWave(reqA): %v", err)
	}
	respB, err := PlanWave(reqB)
	if err != nil {
		t.Fatalf("PlanWave(reqB): %v", err)
	}

	if respA.RecommendSequential {
		t.Fatalf("expected RecommendSequential=false for disjoint workers, got true (reason=%q)", respA.Reason)
	}
	if len(respA.Overlaps) != 0 {
		t.Fatalf("expected empty overlaps, got %+v", respA.Overlaps)
	}
	wantLayers := [][]string{{"spoke-ro", "worker-a", "worker-b"}}
	if !layersEqual(respA.SuggestedLayers, wantLayers) {
		t.Fatalf("SuggestedLayers = %v, want %v", respA.SuggestedLayers, wantLayers)
	}
	if respA.ConventionBlock == "" {
		t.Fatal("expected non-empty ConventionBlock")
	}
	if respA.ConventionBlock != respB.ConventionBlock {
		t.Fatalf("ConventionBlock must be order-independent:\n---A---\n%s\n---B---\n%s", respA.ConventionBlock, respB.ConventionBlock)
	}
	if !layersEqual(respA.SuggestedLayers, respB.SuggestedLayers) {
		t.Fatalf("SuggestedLayers must be order-independent: A=%v B=%v", respA.SuggestedLayers, respB.SuggestedLayers)
	}
	if len(respA.Workers) != 3 {
		t.Fatalf("Workers len = %d, want 3", len(respA.Workers))
	}
	if respA.Workers[1].Label != "worker-a" || !slices.Equal(respA.Workers[1].AllowedPaths, []string{"internal/desk/runtime/api_wave.go", "internal/desk/runtime/api_wave_plan.go"}) {
		t.Fatalf("unexpected normalized worker-a summary: %+v", respA.Workers[1])
	}
	if respA.Workers[0].Label != "spoke-ro" || respA.Workers[0].Role != "quarantine_spoke" || len(respA.Workers[0].AllowedPaths) != 0 {
		t.Fatalf("unexpected normalized spoke-ro summary: %+v", respA.Workers[0])
	}
}

func TestPlanWaveOverlapsProduceMultipleLayers(t *testing.T) {
	tests := []struct {
		name     string
		left     []string
		right    []string
		wantKind WaveOverlapKind
	}{
		{
			name:     "exact path overlap",
			left:     []string{"internal/a/foo.go"},
			right:    []string{"internal/a/foo.go"},
			wantKind: WaveOverlapExact,
		},
		{
			name:     "nested directory overlap",
			left:     []string{"internal/a/"},
			right:    []string{"internal/a/sub/bar.go"},
			wantKind: WaveOverlapNested,
		},
		{
			name:     "glob pattern overlap",
			left:     []string{"internal/a/*.go"},
			right:    []string{"internal/a/foo.go"},
			wantKind: WaveOverlapGlob,
		},
	}

	router := newWavePlanTestRouter()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := postWavePlanJSON(t, router, WavePlanRequest{
				TaskKey: "VRN-873",
				Part:    "R1",
				Workers: []WaveWorkerSpec{
					{Holder: "w1", AllowedPaths: tc.left},
					{Holder: "w2", AllowedPaths: tc.right},
					{Holder: "w3", AllowedPaths: []string{"internal/clean/other.go"}},
				},
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("POST /api/waves/plan status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var got WavePlanResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if !got.RecommendSequential {
				t.Fatalf("expected recommend_sequential=true, got %+v", got)
			}
			if len(got.Overlaps) == 0 || got.Overlaps[0].Kind != tc.wantKind {
				t.Fatalf("overlaps = %+v, want kind %q", got.Overlaps, tc.wantKind)
			}
			if len(got.SuggestedLayers) < 2 {
				t.Fatalf("expected >= 2 DAG layers, got %v", got.SuggestedLayers)
			}
			wantLayers := [][]string{{"w1", "w3"}, {"w2"}}
			if !layersEqual(got.SuggestedLayers, wantLayers) {
				t.Fatalf("suggested_layers = %v, want %v", got.SuggestedLayers, wantLayers)
			}
			if !strings.Contains(got.ConventionBlock, "## Wave Shared Convention Block") {
				t.Fatalf("convention_block missing header: %q", got.ConventionBlock)
			}
		})
	}
}

func TestPlanWaveDuplicateWorkerLabelsDisambiguatedDeterministically(t *testing.T) {
	reqA := WavePlanRequest{
		TaskKey: "VRN-873",
		Workers: []WaveWorkerSpec{
			{Holder: "alice", Root: "/wt/1", Branch: "wave/1", AllowedPaths: []string{"internal/shared/a.go"}},
			{Holder: "alice", Root: "/wt/2", Branch: "wave/2", AllowedPaths: []string{"internal/shared/a.go"}},
			{Holder: "alice#2", Root: "/wt/3", Branch: "wave/3", AllowedPaths: []string{"internal/shared/"}},
		},
	}
	reqB := WavePlanRequest{
		TaskKey: "VRN-873",
		Workers: []WaveWorkerSpec{reqA.Workers[2], reqA.Workers[0], reqA.Workers[1]},
	}

	respA, err := PlanWave(reqA)
	if err != nil {
		t.Fatalf("PlanWave(reqA): %v", err)
	}
	respB, err := PlanWave(reqB)
	if err != nil {
		t.Fatalf("PlanWave(reqB): %v", err)
	}

	seen := make(map[string]bool, len(respA.Workers))
	labelsA := make([]string, len(respA.Workers))
	labelsB := make([]string, len(respB.Workers))
	for i := range respA.Workers {
		labelsA[i] = respA.Workers[i].Label
		labelsB[i] = respB.Workers[i].Label
		seen[respA.Workers[i].Label] = true
	}
	if len(seen) != 3 {
		t.Fatalf("expected 3 unique disambiguated labels, got %v", labelsA)
	}
	if !slices.Equal(labelsA, labelsB) {
		t.Fatalf("disambiguated labels must be order-independent: A=%v B=%v", labelsA, labelsB)
	}
	if len(respA.SuggestedLayers) != 3 || !layersEqual(respA.SuggestedLayers, respB.SuggestedLayers) {
		t.Fatalf("expected 3 order-independent layers, got A=%v B=%v", respA.SuggestedLayers, respB.SuggestedLayers)
	}
	for _, lbl := range labelsA {
		if !strings.Contains(respA.ConventionBlock, "| "+lbl+" |") {
			t.Fatalf("convention block missing label %q:\n%s", lbl, respA.ConventionBlock)
		}
	}
}

func TestWavePlanHTTPValidationAndContract(t *testing.T) {
	router := newWavePlanTestRouter()

	t.Run("disjoint workers HTTP response serializes empty overlaps array", func(t *testing.T) {
		rec := postWavePlanJSON(t, router, WavePlanRequest{
			TaskKey: "VRN-873",
			Part:    "R1",
			Workers: []WaveWorkerSpec{
				{Holder: "w1", AllowedPaths: []string{"internal/a/one.go"}},
				{Holder: "w2", AllowedPaths: []string{"internal/b/two.go"}},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"overlaps":[]`) {
			t.Fatalf("expected empty JSON array for overlaps, got: %s", rec.Body.String())
		}
		var got WavePlanResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if got.RecommendSequential || len(got.Overlaps) != 0 {
			t.Fatalf("expected clean parallel response, got %+v", got)
		}
		if !layersEqual(got.SuggestedLayers, [][]string{{"w1", "w2"}}) {
			t.Fatalf("suggested_layers = %v, want [[w1 w2]]", got.SuggestedLayers)
		}
	})

	t.Run("empty workers returns 400 Bad Request", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"workers":[]}`} {
			rec := postWavePlanRaw(router, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body=%s: status = %d, want 400: %s", body, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("over 32 workers returns 400 Bad Request", func(t *testing.T) {
		workers := make([]WaveWorkerSpec, maxWavePlanWorkers+1)
		for i := range workers {
			workers[i] = WaveWorkerSpec{
				Holder:       fmt.Sprintf("w-%02d", i+1),
				AllowedPaths: []string{fmt.Sprintf("internal/pkg%02d/file.go", i+1)},
			}
		}
		rec := postWavePlanJSON(t, router, WavePlanRequest{Workers: workers})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid role and spoke with paths return 400 Bad Request", func(t *testing.T) {
		badRole := postWavePlanJSON(t, router, WavePlanRequest{
			Workers: []WaveWorkerSpec{{Holder: "w1", Role: "invalid_role", AllowedPaths: []string{"internal/a/x.go"}}},
		})
		if badRole.Code != http.StatusBadRequest {
			t.Fatalf("bad role status = %d, want 400: %s", badRole.Code, badRole.Body.String())
		}
		badSpoke := postWavePlanJSON(t, router, WavePlanRequest{
			Workers: []WaveWorkerSpec{{Holder: "s1", Role: "quarantine_spoke", AllowedPaths: []string{"internal/a/x.go"}}},
		})
		if badSpoke.Code != http.StatusBadRequest {
			t.Fatalf("spoke with paths status = %d, want 400: %s", badSpoke.Code, badSpoke.Body.String())
		}
	})

	t.Run("malformed JSON returns 422 and oversized body returns 413", func(t *testing.T) {
		malformed := postWavePlanRaw(router, `{"workers":[`)
		if malformed.Code != http.StatusUnprocessableEntity {
			t.Fatalf("malformed JSON status = %d, want 422: %s", malformed.Code, malformed.Body.String())
		}
		oversized := postWavePlanRaw(router, "{}"+strings.Repeat(" ", deskkit.MaxAPIBodyBytes))
		if oversized.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized status = %d, want 413: %s", oversized.Code, oversized.Body.String())
		}
	})
}
