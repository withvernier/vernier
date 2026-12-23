package contextpack

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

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

func TestChronicleL0UnicodeTokenBudget(t *testing.T) {
	paths := []string{"pkg/" + strings.Repeat("🌱", 10) + ".go"}
	inputs := make([]ChronicleL0Input, 0, 4)
	for i := int64(1); i <= 4; i++ {
		inputs = append(inputs, ChronicleL0Input{
			ID: i, Title: strings.Repeat("界", 38), Paths: paths, Component: "agent",
			Freshness: "fresh", Bytes: 1536,
		})
	}
	// Three entries with their full titles pass the byte cap alone.
	full := []ChronicleL0Entry{
		buildCompactChronicleEntry(inputs[0], 80, 3),
		buildCompactChronicleEntry(inputs[1], 80, 3),
		buildCompactChronicleEntry(inputs[2], 80, 3),
	}
	raw, err := json.Marshal(full)
	if err != nil || len(raw) > DefaultChronicleL0MaxBytes || len(raw) <= DefaultChronicleL0MaxTokens {
		t.Fatalf("fixture should exceed only the token budget, got %d bytes: %v", len(raw), err)
	}
	index := BuildChronicleL0Index(inputs, 3, 1024)
	assertChronicleL0Budget(t, index)
	if len(index) != 2 {
		t.Fatalf("expected two pointers within the token budget, got %+v", index)
	}
	for _, entry := range index {
		if !slices.Equal(entry.Paths, paths) || entry.Component != "agent" || !utf8.ValidString(entry.Title) {
			t.Fatalf("compaction lost scope or corrupted UTF-8: %+v", entry)
		}
	}
	inputs[0].Paths = []string{"pkg/" + strings.Repeat("🌱", DefaultChronicleL0MaxBytes) + ".go"}
	if got := BuildChronicleL0Index(inputs[:1], 3, 1024); len(got) != 0 {
		t.Fatalf("included a candidate whose path could not fit: %+v", got)
	}
}

func assertChronicleL0Budget(t *testing.T, index []ChronicleL0Entry) {
	t.Helper()
	raw, err := json.Marshal(index)
	if err != nil || len(index) > DefaultChronicleL0MaxItems || len(raw) > DefaultChronicleL0MaxBytes || len(raw) > DefaultChronicleL0MaxTokens {
		t.Fatalf("Chronicle budget exceeded with %d entries and %d JSON bytes: %v", len(index), len(raw), err)
	}
}

func TestRunTaskContextAttachesChronicleL0WithoutChangingStablePrefix(t *testing.T) {
	var phase atomic.Int32

	s := deskclient.State{Project: "local"}
	s.Data.Rev = 20
	s.Data.Tasks = []deskclient.Task{{
		ID: "t916", Number: 916, Title: "Chronicle L0 context integration", Kind: "work",
		State: "results_due", Plan: 1, Request: 9, Verdict: "approve",
		Parts: []deskclient.Part{{
			Key: "R1", Text: "Inject chronicle L0 in dynamic_tail", Paths: []string{"internal/agentcli/contextpack/"},
			Version: 1, State: "missing",
		}, {
			Key: "R2", Text: "Update another file", Paths: []string{"internal/agentcli/contextpack-other/"},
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
		switch r.URL.Path {
		case "/api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(testChronicleContextList(t, r, phase.Load()))
		case "/api/agent/coordinator/journal/88":
			_ = json.NewEncoder(w).Encode(testChronicleCandidate(88, "VRN-777", "fresh", chronicleTestPath))
		default:
			_ = json.NewEncoder(w).Encode(s)
		}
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

	readContext := func(part string) object {
		t.Helper()
		resp, err := RunTaskContext(t.Context(), c, deps, ContextOptions{Task: "VRN-916", Part: part, Tier: "l0"})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	respNoChron := readContext("R1")
	if _, exists := respNoChron["chronicle_l0"]; exists {
		t.Fatalf("did not expect chronicle_l0 when no entries exist")
	}

	phase.Store(1)
	for _, part := range []string{"", "R1"} {
		resp := readContext(part)
		chron, _ := resp["chronicle_l0"].([]ChronicleL0Entry)
		if len(chron) != 2 || chron[0].ID != 88 || chron[1].ID != 77 || chron[1].Task != "VRN-916" || chron[1].Freshness != "directly_stale" {
			t.Fatalf("part %q should include the retrospective and task pointers once each, got %+v", part, chron)
		}
		candidate := chron[0]
		if candidate.Task != "VRN-777" || candidate.Component != "agent" || candidate.Freshness != "fresh" || !slices.Equal(candidate.Paths, []string{chronicleTestPath}) {
			t.Fatalf("retrospective pointer lost its scope: %+v", candidate)
		}
		readID, ok := strings.CutPrefix(candidate.ReadCmd, "vrn agent journal show ")
		shown, err := RunJournalShow(t.Context(), c, 0, readID)
		if !ok || err != nil || stringField(shown, "id") != "88" || stringField(shown, "body_markdown") != "Recurring journal observation." {
			t.Fatalf("read pointer %q did not resolve: %+v, %v", candidate.ReadCmd, shown, err)
		}
	}
	if resp := readContext("R2"); resp["chronicle_l0"] != nil {
		t.Fatalf("unrelated part received Chronicle pointers: %+v", resp["chronicle_l0"])
	}
	if got := fetchChronicleL0ForContext(t.Context(), c, "VRN-916", nil); len(got) != 0 {
		t.Fatalf("empty focus received cross-task pointers: %+v", got)
	}

	respWithChron := readContext("R1")
	phase.Store(2)
	respChanged := readContext("R1")
	before := respWithChron["chronicle_l0"].([]ChronicleL0Entry)
	after, _ := respChanged["chronicle_l0"].([]ChronicleL0Entry)
	assertChronicleL0Budget(t, after)
	if len(after) == 0 || after[0].ID != 88 || after[0].Title == before[0].Title || !utf8.ValidString(after[0].Title) || !slices.Equal(after[0].Paths, before[0].Paths) {
		t.Fatalf("updated Unicode pointer missing or malformed: %+v", after)
	}
	base := respNoChron["prompt_cache"].(*PromptPrefixCacheMeta)
	for _, resp := range []object{respWithChron, respChanged} {
		meta := resp["prompt_cache"].(*PromptPrefixCacheMeta)
		if base.StablePrefixSHA != meta.StablePrefixSHA || base.DynamicItemsCount >= meta.DynamicItemsCount {
			t.Fatalf("Chronicle pointers must change only the dynamic tail: base=%+v updated=%+v", base, meta)
		}
	}
}

const chronicleTestPath = "internal/agentcli/contextpack/prefix_cache.go"

func testChronicleContextList(t *testing.T, r *http.Request, phase int32) chronicleJournalAPIResponse {
	t.Helper()
	q := r.URL.Query()
	if r.Method != http.MethodGet || q.Get("kind") != "chronicle_note" {
		t.Errorf("unexpected journal request %s %s", r.Method, r.URL)
	}
	var entries []chronicleJournalAPIEntry
	switch q.Get("q") {
	case "":
		if q.Get("task") != "VRN-916" {
			t.Errorf("per-task lookup changed: %s", r.URL)
		}
		if phase > 0 && strings.Contains(q.Get("paths"), "internal/agentcli/contextpack/") {
			entries = append(entries, testChronicleCandidate(77, "VRN-916", "directly_stale", chronicleTestPath),
				testChronicleCandidate(88, "VRN-916", "fresh", chronicleTestPath))
		}
	case "retrospective:candidates":
		if q.Has("task") || q.Get("paths") == "" {
			t.Errorf("retrospective query must be cross-task and path scoped: %s", r.URL)
		}
		if phase > 0 {
			fresh := testChronicleCandidate(88, "VRN-777", "fresh", chronicleTestPath)
			if phase == 2 {
				fresh.Title = strings.Repeat("界🌱<", 300)
			}
			entries = append(entries, fresh, fresh,
				testChronicleCandidate(89, "VRN-777", "directly_stale", chronicleTestPath),
				testChronicleCandidate(90, "VRN-777", "expired", chronicleTestPath),
				testChronicleCandidate(91, "VRN-777", "", chronicleTestPath),
				testChronicleCandidate(92, "VRN-777", "fresh", "internal/agentcli/contextpack-other.go"))
		}
	default:
		t.Errorf("unknown journal listing query: %s", r.URL)
	}
	return chronicleJournalAPIResponse{Entries: entries}
}

func testChronicleCandidate(id int64, task, freshness, path string) chronicleJournalAPIEntry {
	return chronicleJournalAPIEntry{
		ID: id, Kind: "chronicle_note", Title: "Recurring observation", BodyMarkdown: "Recurring journal observation.",
		FactsJSON: map[string]any{
			"task_key": task, "freshness": freshness, "paths": []string{path},
			"component": "agent", "epistemic_class": "agent_hypothesis",
		},
	}
}
