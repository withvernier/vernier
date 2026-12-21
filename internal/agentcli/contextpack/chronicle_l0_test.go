package contextpack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func TestBuildChronicleL0IndexCapsRankingAndFiltering(t *testing.T) {
	entries := []ChronicleL0Input{
		{ID: 1, Task: "VRN-916", Part: "R1", Title: "Expired note", Paths: []string{"pkg/a.go"}, Freshness: "expired", EpistemicClass: "agent_hypothesis", Bytes: 400},
		{ID: 2, Task: "VRN-916", Part: "R1", Title: "Directly stale note", Paths: []string{"pkg/a.go"}, Freshness: "directly_stale", EpistemicClass: "agent_hypothesis", Bytes: 300},
		{ID: 3, Task: "VRN-916", Part: "R1", Title: "Indirectly stale note", Paths: []string{"pkg/b.go"}, Freshness: "indirectly_stale", EpistemicClass: "agent_hypothesis", Bytes: 500},
		{ID: 4, Task: "VRN-916", Part: "R1", Title: "Fresh note one", Paths: []string{"pkg/a.go"}, Freshness: "fresh", EpistemicClass: "agent_hypothesis", Bytes: 600},
		{ID: 5, Task: "VRN-916", Part: "R1", Title: "Fresh pinned note", Paths: []string{"pkg/a.go"}, Freshness: "fresh", EpistemicClass: "agent_hypothesis", Bytes: 800, Pinned: true},
	}

	index := BuildChronicleL0Index(entries, DefaultChronicleL0MaxItems, DefaultChronicleL0MaxBytes)
	if len(index) != 3 {
		t.Fatalf("expected max 3 items, got %d (%+v)", len(index), index)
	}
	raw, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > DefaultChronicleL0MaxBytes {
		t.Fatalf("chronicle_l0 JSON len=%d exceeds %d: %s", len(raw), DefaultChronicleL0MaxBytes, string(raw))
	}
	// Expired must be filtered out; order must be pinned fresh (#5), fresh (#4), indirectly_stale (#3).
	wantIDs := []int64{5, 4, 3}
	for i, wantID := range wantIDs {
		if index[i].ID != wantID {
			t.Fatalf("index[%d].ID = %d, want %d (full=%+v)", i, index[i].ID, wantID, index)
		}
		if index[i].ReadCmd != "vrn agent journal show "+stringField(object{"id": wantID}, "id") {
			t.Fatalf("unexpected read_cmd: %q", index[i].ReadCmd)
		}
		if index[i].TokensEst <= 0 {
			t.Fatalf("expected positive tokens_est for entry %+v", index[i])
		}
	}

	// Verify directly_stale entries are honestly tagged when included.
	onlyStale := BuildChronicleL0Index([]ChronicleL0Input{
		{ID: 10, Task: "VRN-916", Title: "Expired", Freshness: "expired", Bytes: 200},
		{ID: 11, Task: "VRN-916", Title: "Stale warning", Freshness: "directly_stale", Bytes: 200},
	}, 3, 1024)
	if len(onlyStale) != 1 || onlyStale[0].ID != 11 || onlyStale[0].Freshness != "directly_stale" {
		t.Fatalf("expected only honestly marked directly_stale entry, got %+v", onlyStale)
	}

	// Verify strict byte cap with oversized titles and many paths.
	huge := make([]ChronicleL0Input, 0, 5)
	for i := 1; i <= 5; i++ {
		huge = append(huge, ChronicleL0Input{
			ID:        int64(100 + i),
			Task:      "VRN-916",
			Part:      "R1",
			Title:     strings.Repeat("Very long chronicle title detail ", 10),
			Paths:     []string{"internal/desk/orchestration/coordination/coordinator_exit_interview.go", "internal/desk/coord/journal_chronicle.go", "internal/agentcli/contextpack/chronicle_l0.go", "internal/agentcli/contextpack/prefix_cache.go"},
			Freshness: "fresh",
			Bytes:     1536,
		})
	}
	capped := BuildChronicleL0Index(huge, 3, 1024)
	cappedRaw, _ := json.Marshal(capped)
	if len(capped) == 0 || len(capped) > 3 || len(cappedRaw) > 1024 {
		t.Fatalf("strict cap violated: len=%d bytes=%d", len(capped), len(cappedRaw))
	}
}

func TestChronicleL0DoesNotChangeStablePrefixSHA(t *testing.T) {
	sec, rank, stable := ClassifyMaterialSection(object{"kind": "chronicle_l0", "id": "1"})
	if sec != "dynamic_tail" || rank != 5 || stable {
		t.Fatalf("chronicle_l0 classification = (%q, %d, %v), want (dynamic_tail, 5, false)", sec, rank, stable)
	}

	basePacket := ContextPacket{
		Work: object{
			"parts": []object{
				{"key": "R1", "version": 1, "criterion": "Add chronicle L0 index", "paths": []string{"internal/agentcli/contextpack/"}},
			},
		},
		Materials: object{
			"items": sampleStablePrefixItems("git:aaa", "fresh", "2026-12-21T00:00:00Z", false),
		},
	}
	metaWithout := ComputePromptPrefixMeta(basePacket)

	withChronicle1 := ContextPacket{
		Work: basePacket.Work,
		Materials: object{
			"items": sampleStablePrefixItems("git:bbb", "stale", "2026-12-21T01:00:00Z", true),
			"chronicle_l0": BuildChronicleL0Index([]ChronicleL0Input{
				{ID: 42, Task: "VRN-916", Part: "R1", Title: "Pivot insight", Paths: []string{"internal/agentcli/contextpack/context.go"}, Freshness: "fresh", EpistemicClass: "agent_hypothesis", Bytes: 640},
			}, 3, 1024),
		},
	}
	metaWith1 := ComputePromptPrefixMeta(withChronicle1)

	withChronicle2 := ContextPacket{
		Work: basePacket.Work,
		Materials: object{
			"items": sampleStablePrefixItems("git:ccc", "fresh", "2026-12-21T02:00:00Z", false),
			"chronicle_l0": BuildChronicleL0Index([]ChronicleL0Input{
				{ID: 42, Task: "VRN-916", Part: "R1", Title: "Updated insight", Paths: []string{"internal/agentcli/contextpack/context.go"}, Freshness: "indirectly_stale", EpistemicClass: "agent_hypothesis", Bytes: 700},
				{ID: 43, Task: "VRN-916", Part: "R1", Title: "Second insight", Paths: []string{"internal/agentcli/contextpack/prefix_cache.go"}, Freshness: "fresh", EpistemicClass: "agent_hypothesis", Bytes: 512},
			}, 3, 1024),
		},
	}
	metaWith2 := ComputePromptPrefixMeta(withChronicle2)

	if metaWithout.StablePrefixSHA != metaWith1.StablePrefixSHA || metaWith1.StablePrefixSHA != metaWith2.StablePrefixSHA {
		t.Fatalf("StablePrefixSHA changed when chronicle_l0 changed:\nwithout=%s\nwith1  =%s\nwith2  =%s",
			metaWithout.StablePrefixSHA, metaWith1.StablePrefixSHA, metaWith2.StablePrefixSHA)
	}
	if metaWith1.DynamicItemsCount != metaWithout.DynamicItemsCount+1 || metaWith2.DynamicItemsCount != metaWithout.DynamicItemsCount+2 {
		t.Fatalf("chronicle_l0 must be counted in dynamic_tail: without=%d with1=%d with2=%d",
			metaWithout.DynamicItemsCount, metaWith1.DynamicItemsCount, metaWith2.DynamicItemsCount)
	}
}

func TestRunTaskContextAttachesChronicleL0WithoutChangingStablePrefix(t *testing.T) {
	var mu sync.Mutex
	includeChronicle := false

	s := deskclient.State{Project: "local"}
	s.Data.Rev = 20
	s.Data.Tasks = []deskclient.Task{{
		ID: "t916", Number: 916, Title: "Chronicle L0 context integration", Kind: "work",
		State: "results_due", Plan: 1, Request: 9, Verdict: "approve",
		Parts: []deskclient.Part{{
			Key: "R1", Text: "Inject chronicle L0 in dynamic_tail", Paths: []string{"internal/agentcli/contextpack/"},
			Version: 1, State: "missing",
		}},
		History: []deskclient.Review{{
			ID: 9, Plan: 1, Decision: "approve",
			OpenSpec: &openspec.Bundle{
				Change: "chronicle-l0",
				Files: []openspec.File{
					{Path: "docs/adr/ADR-0049-chronicle.md", Body: "---\nstatus: accepted\n---\n# ADR-0049\nStable decision.\n"},
				},
			},
		}},
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		withChron := includeChronicle
		mu.Unlock()
		if r.URL.Path == "/api/agent/coordinator/journal" {
			if !withChron {
				_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}, "total": 0})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"entries": []map[string]any{
					{
						"id": 77, "kind": "chronicle_note", "title": "Watch out for prefix_cache",
						"body_markdown": "Keep chronicle_l0 strictly in dynamic_tail rank 5.",
						"facts_json": map[string]any{
							"task_key": "VRN-916", "part_key": "R1",
							"paths":           []string{"internal/agentcli/contextpack/prefix_cache.go"},
							"freshness":       "fresh",
							"epistemic_class": "agent_hypothesis",
						},
					},
				},
				"total": 1,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	}))
	defer srv.Close()

	c := deskclient.Client{Origin: srv.URL, HTTP: srv.Client()}
	deps := ContextDeps{
		ProjectNext: func(st deskclient.State, tk deskclient.Task, _ deskclient.Object) (deskclient.Object, error) {
			return deskclient.Object{"task": tk.Key(), "rev": st.Data.Rev, "next": "start"}, nil
		},
		Show: func(_ deskclient.State, _ deskclient.Task) deskclient.Object {
			return deskclient.Object{"children": []deskclient.Object{}}
		},
	}

	respNoChron, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: "VRN-916"})
	if err != nil {
		t.Fatalf("RunTaskContext without chronicle failed: %v", err)
	}
	if _, exists := respNoChron["chronicle_l0"]; exists {
		t.Fatalf("did not expect chronicle_l0 when no entries exist")
	}

	mu.Lock()
	includeChronicle = true
	mu.Unlock()

	respWithChron, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: "VRN-916"})
	if err != nil {
		t.Fatalf("RunTaskContext with chronicle failed: %v", err)
	}
	chron, ok := respWithChron["chronicle_l0"].([]ChronicleL0Entry)
	if !ok || len(chron) != 1 || chron[0].ID != 77 || chron[0].ReadCmd != "vrn agent journal show 77" {
		t.Fatalf("unexpected chronicle_l0 in context output: %#v", respWithChron["chronicle_l0"])
	}

	meta1 := respNoChron["prompt_cache"].(*PromptPrefixCacheMeta)
	meta2 := respWithChron["prompt_cache"].(*PromptPrefixCacheMeta)
	if meta1.StablePrefixSHA != meta2.StablePrefixSHA {
		t.Fatalf("StablePrefixSHA changed when chronicle_l0 was attached: %s != %s", meta1.StablePrefixSHA, meta2.StablePrefixSHA)
	}
}
