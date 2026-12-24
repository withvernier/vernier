package contextpack

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func TestPartitionAndOrderMaterialsStrictPrefixBeforeDynamic(t *testing.T) {
	inputA := []object{
		{"kind": "recent", "id": "rec-2", "title": "Recent turn"},
		{"kind": "mail", "id": "msg-10", "title": "Question"},
		{"kind": "symbol", "id": "pkg/b.go#Beta", "path": "pkg/b.go", "title": "Beta"},
		{"kind": "spec", "id": "z-spec", "path": "openspec/specs/z/spec.md", "title": "Z spec"},
		{"kind": "diff", "id": "diff-1", "title": "Branch diff"},
		{"kind": "adr", "id": "ADR-0002", "path": "docs/adr/ADR-0002.md", "title": "ADR 2"},
		{"kind": "architecture", "id": "arch-core", "path": "openspec/architecture.yaml", "title": "Core C4"},
		{"kind": "drift", "id": "drift-1", "title": "Plan drift"},
		{"kind": "spec", "id": "a-spec", "path": "openspec/specs/a/spec.md", "title": "A spec"},
		{"kind": "adr", "id": "ADR-0001", "path": "docs/adr/ADR-0001.md", "title": "ADR 1"},
		{"kind": "comment", "id": "cmt-5", "title": "Review comment"},
		{"kind": "symbol", "id": "pkg/a.go#Alpha", "path": "pkg/a.go", "title": "Alpha"},
		{"kind": "change", "id": "chg-1", "title": "Working tree change"},
		{"kind": "criterion", "id": "R1", "title": "Part R1 criterion"},
	}

	inputB := slices.Clone(inputA)
	slices.Reverse(inputB)

	stableA, dynamicA, orderedA := PartitionAndOrderMaterials(inputA)
	stableB, dynamicB, orderedB := PartitionAndOrderMaterials(inputB)

	if len(stableA) != 8 || len(dynamicA) != 6 || len(orderedA) != len(inputA) {
		t.Fatalf("unexpected partition sizes: stable=%d dynamic=%d ordered=%d", len(stableA), len(dynamicA), len(orderedA))
	}

	wantStableIDs := []string{
		"arch-core",
		"ADR-0001",
		"ADR-0002",
		"a-spec",
		"z-spec",
		"pkg/a.go#Alpha",
		"pkg/b.go#Beta",
		"R1",
	}
	gotStableIDs := make([]string, len(stableA))
	for i, item := range stableA {
		gotStableIDs[i] = item["id"].(string)
	}
	if !slices.Equal(gotStableIDs, wantStableIDs) {
		t.Fatalf("stable order mismatch:\ngot:  %v\nwant: %v", gotStableIDs, wantStableIDs)
	}

	// Verify strict boundary: no dynamic item appears before any stable item.
	seenDynamic := false
	for i, item := range orderedA {
		_, _, isStable := ClassifyMaterialSection(item)
		if !isStable {
			seenDynamic = true
		} else if seenDynamic {
			t.Fatalf("stable item %+v at index %d appeared after dynamic item", item, i)
		}
	}

	// Order must be completely independent of input slice permutation.
	if canonicalJSON(orderedA) != canonicalJSON(orderedB) ||
		canonicalJSON(stableA) != canonicalJSON(stableB) ||
		canonicalJSON(dynamicA) != canonicalJSON(dynamicB) {
		t.Fatalf("partitioning depended on input order:\nA=%s\nB=%s", canonicalJSON(orderedA), canonicalJSON(orderedB))
	}
}

func sampleStablePrefixItems(gitRef, freshness, updatedAt string, reversed bool) []object {
	reqs := []string{"Req B", "Req A"}
	if reversed {
		reqs = []string{"Req A", "Req B"}
	}
	items := []object{
		{
			"kind": "component", "id": "agent", "path": "openspec/architecture.yaml",
			"title": "Agent CLI", "version": gitRef, "freshness": freshness, "updated_at": updatedAt,
			"content": strings.Repeat("C4 component contract. ", 25),
		},
		{
			"kind": "adr", "id": "ADR-0010", "path": "docs/adr/ADR-0010-cache.md",
			"title": "ADR-0010: Prefix caching", "version": gitRef, "freshness": freshness, "updated_at": updatedAt,
			"content": strings.Repeat("Deterministic stable prefix decision. ", 30),
		},
		{
			"kind": "spec", "id": "context-pack", "path": "openspec/specs/context-pack/spec.md",
			"title": "Spec context-pack", "version": gitRef, "freshness": freshness, "updated_at": updatedAt,
			"requirements": reqs, "content": strings.Repeat("Stable OpenSpec requirement text. ", 30),
		},
	}
	if reversed {
		slices.Reverse(items)
	}
	return items
}

func TestComputePromptPrefixMetaInvariantToDynamicTailAndVolatileFields(t *testing.T) {
	turn1 := ContextPacket{
		Work: object{
			"rev":        10,
			"updated_at": "2026-12-20T10:00:00Z",
			"parts": []object{
				{"key": "R1", "version": 1, "state": "missing", "criterion": "Implement prefix cache", "paths": []string{"internal/agentcli/contextpack/"}},
			},
		},
		Git:       object{"head": "1111111", "git_status": "clean"},
		Materials: object{"items": sampleStablePrefixItems("git:111111111111", "fresh", "2026-12-20T10:00:00Z", false)},
	}

	turn2Items := append(sampleStablePrefixItems("git:999999999999", "stale", "2026-12-21T15:30:00Z", true), object{
		"kind": "comment", "id": "cmt-99", "title": "Inline review note", "content": "Fix edge case on line 42",
	})
	turn2 := ContextPacket{
		Work: object{
			"rev":        42,
			"updated_at": "2026-12-21T15:30:00Z",
			"parts": []object{
				{"key": "R1", "version": 1, "state": "returned", "reason": "Add test", "request": 7, "criterion": "Implement prefix cache", "paths": []string{"internal/agentcli/contextpack/"}},
			},
			"diff_comments": []object{
				{"id": 77, "file_path": "internal/agentcli/contextpack/prefix_cache.go", "line_number": 42, "body": "Check nil handling"},
			},
			"drift": object{"drifted": true, "affected_parts": []string{"R1"}},
		},
		Letters: []object{
			{"id": int64(501), "status": "answered", "text": "Dynamic reply in mail thread"},
		},
		Git: object{
			"head": "9999999", "git_status": "dirty",
			"changed_files": []string{"internal/agentcli/contextpack/prefix_cache.go"},
		},
		Materials: object{"items": turn2Items},
	}

	meta1 := ComputePromptPrefixMeta(turn1)
	meta2 := ComputePromptPrefixMeta(turn2)

	if len(meta1.StablePrefixSHA) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex digest, got %q", meta1.StablePrefixSHA)
	}
	if meta1.StablePrefixSHA != meta2.StablePrefixSHA {
		t.Fatalf("StablePrefixSHA drifted when only dynamic tail/volatile fields changed:\nturn1=%s\nturn2=%s", meta1.StablePrefixSHA, meta2.StablePrefixSHA)
	}
	if meta1.StableItemsCount != meta2.StableItemsCount || meta1.StableBytes != meta2.StableBytes {
		t.Fatalf("stable metrics drifted across turns: turn1=%+v turn2=%+v", meta1, meta2)
	}
	if meta2.DynamicItemsCount <= meta1.DynamicItemsCount || meta2.DynamicBytes <= meta1.DynamicBytes {
		t.Fatalf("expected dynamic tail growth on turn2: turn1=%+v turn2=%+v", meta1, meta2)
	}
	if meta1.StablePrefixRatio <= 0.6 {
		t.Fatalf("expected turn1 stable prefix ratio > 0.6 for cacheable prefix, got %.4f", meta1.StablePrefixRatio)
	}
	wantOrder := []string{"architecture", "adrs", "specs", "code_outline", "task_state", "dynamic_tail"}
	if !slices.Equal(meta1.SectionOrder, wantOrder) {
		t.Fatalf("unexpected section_order: got %v want %v", meta1.SectionOrder, wantOrder)
	}
}

func TestComputePromptPrefixMetaChangesWhenStableADRorSpecChanges(t *testing.T) {
	makePacket := func(adrBody, specBody string) ContextPacket {
		return ContextPacket{
			Materials: object{
				"items": []object{
					{"kind": "adr", "id": "ADR-0001", "path": "docs/adr/ADR-0001.md", "title": "ADR-0001", "content": adrBody},
					{"kind": "spec", "id": "mail", "path": "openspec/specs/mail/spec.md", "title": "Mail spec", "content": specBody},
				},
			},
		}
	}

	base := ComputePromptPrefixMeta(makePacket("Original ADR decision.", "Original spec requirement."))
	adrChanged := ComputePromptPrefixMeta(makePacket("Updated ADR decision v2.", "Original spec requirement."))
	specChanged := ComputePromptPrefixMeta(makePacket("Original ADR decision.", "Updated spec requirement v2."))

	if base.StablePrefixSHA == adrChanged.StablePrefixSHA {
		t.Fatalf("StablePrefixSHA did not change when ADR content changed: %s", base.StablePrefixSHA)
	}
	if base.StablePrefixSHA == specChanged.StablePrefixSHA {
		t.Fatalf("StablePrefixSHA did not change when spec content changed: %s", base.StablePrefixSHA)
	}
	if adrChanged.StablePrefixSHA == specChanged.StablePrefixSHA {
		t.Fatalf("distinct stable edits produced colliding SHA: %s", adrChanged.StablePrefixSHA)
	}
}

func TestComputePromptPrefixMetaCountsBytesAndRatioEdgeCases(t *testing.T) {
	t.Run("empty packet", func(t *testing.T) {
		meta := ComputePromptPrefixMeta(ContextPacket{})
		if meta.StableItemsCount != 0 || meta.DynamicItemsCount != 0 ||
			meta.StableBytes != 0 || meta.DynamicBytes != 0 || meta.StablePrefixRatio != 0 {
			t.Fatalf("unexpected empty packet meta: %+v", meta)
		}
		if len(meta.StablePrefixSHA) != 64 {
			t.Fatalf("expected deterministic empty SHA-256, got %q", meta.StablePrefixSHA)
		}
	})

	t.Run("only stable items yields ratio 1.0", func(t *testing.T) {
		meta := ComputePromptPrefixMeta(ContextPacket{
			Materials: object{
				"items": []object{
					{"kind": "architecture", "id": "arch", "content": "system overview"},
					{"kind": "adr", "id": "ADR-0001", "content": "decision text"},
				},
			},
		})
		if meta.StableItemsCount != 2 || meta.DynamicItemsCount != 0 {
			t.Fatalf("unexpected counts: %+v", meta)
		}
		if meta.StableBytes <= 0 || meta.DynamicBytes != 0 || meta.StablePrefixRatio != 1.0 {
			t.Fatalf("expected ratio 1.0 with positive StableBytes, got %+v", meta)
		}
	})

	t.Run("only dynamic items yields ratio 0.0", func(t *testing.T) {
		meta := ComputePromptPrefixMeta(ContextPacket{
			Materials: object{
				"items": []object{
					{"kind": "diff", "id": "d1", "content": "diff chunk"},
					{"kind": "drift", "id": "dr1", "content": "drift report"},
				},
			},
			Letters: []object{{"id": int64(1), "text": "hello"}},
		})
		if meta.StableItemsCount != 0 || meta.DynamicItemsCount != 3 {
			t.Fatalf("unexpected counts: %+v", meta)
		}
		if meta.StableBytes != 0 || meta.DynamicBytes <= 0 || meta.StablePrefixRatio != 0.0 {
			t.Fatalf("expected ratio 0.0 with positive DynamicBytes, got %+v", meta)
		}
	})

	t.Run("mixed ratio matches exact byte formula", func(t *testing.T) {
		meta := ComputePromptPrefixMeta(ContextPacket{
			Materials: object{
				"items": []object{
					{"kind": "spec", "id": "spec-1", "content": strings.Repeat("S", 300)},
					{"kind": "adr", "id": "ADR-1", "content": strings.Repeat("A", 300)},
					{"kind": "diff", "id": "diff-1", "content": strings.Repeat("D", 100)},
				},
			},
		})
		if meta.StableItemsCount != 2 || meta.DynamicItemsCount != 1 {
			t.Fatalf("unexpected counts: %+v", meta)
		}
		wantRatio := float64(meta.StableBytes) / float64(meta.StableBytes+meta.DynamicBytes)
		if math.Abs(meta.StablePrefixRatio-wantRatio) > 1e-12 {
			t.Fatalf("ratio mismatch: got %.12f want %.12f", meta.StablePrefixRatio, wantRatio)
		}
		if meta.StablePrefixRatio <= 0.6 {
			t.Fatalf("expected ratio > 0.6, got %.4f", meta.StablePrefixRatio)
		}
	})
}

func TestContextPacketPromptCacheOmitEmptyAndRunTaskContextIntegration(t *testing.T) {
	// Verify omitempty when PromptCache is nil.
	rawEmpty, err := json.Marshal(ContextPacket{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawEmpty), "prompt_cache") {
		t.Fatalf("nil PromptCache must be omitted from JSON: %s", rawEmpty)
	}

	// End-to-end RunTaskContext test across two turns where only rev, diff_comments, and letters change.
	var mu sync.Mutex
	s := deskclient.State{Project: "local"}
	s.Data.Rev = 10
	s.Data.Tasks = []deskclient.Task{{
		ID: "t813", Number: 813, Title: "Prefix cache integration", Kind: "work",
		State: "results_due", Plan: 1, Request: 5, Verdict: "approve",
		Parts: []deskclient.Part{{
			Key: "R1", Text: "Keep prompt prefix cacheable", Paths: []string{"internal/agentcli/contextpack/"},
			Version: 1, State: "missing",
		}},
		History: []deskclient.Review{{
			ID: 5, Plan: 1, Decision: "approve",
			OpenSpec: &openspec.Bundle{
				Change: "prefix-cache",
				Files: []openspec.File{
					{Path: "openspec/architecture.yaml", Body: "system: {id: vernier, name: Vernier}\ncomponents: []\n"},
					{Path: "docs/adr/ADR-0001-cache.md", Body: "---\nstatus: accepted\n---\n# ADR-0001: Cache\nStable body.\n"},
					{Path: "openspec/changes/prefix-cache/specs/context-pack/spec.md", Body: "## ADDED Requirements\n### Requirement: Stable Prefix\nSHALL keep prefix stable.\n"},
				},
			},
		}},
	}}
	s.Data.Letters = []deskclient.Letter{
		{ID: 1, Task: "t813", Private: new(false), Status: "accepted", Title: "Initial", Body: "Turn 1 body"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		snap := s
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(snap)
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

	resp1, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: "VRN-813"})
	if err != nil {
		t.Fatalf("RunTaskContext turn 1 failed: %v", err)
	}
	meta1, ok := resp1["prompt_cache"].(*PromptPrefixCacheMeta)
	if !ok || meta1 == nil {
		t.Fatalf("expected prompt_cache metadata on turn 1, got %T (%+v)", resp1["prompt_cache"], resp1["prompt_cache"])
	}

	// Mutate only dynamic tail: rev, diff_comments, part state/reason, and new mail letter.
	mu.Lock()
	s.Data.Rev = 11
	s.Data.Tasks[0].Parts[0].State = "returned"
	s.Data.Tasks[0].Parts[0].Reason = "Address inline comment"
	s.Data.Tasks[0].Parts[0].DiffComments = []deskclient.DiffComment{{
		ID: 9, FilePath: "internal/agentcli/contextpack/prefix_cache.go", LineNumber: 12,
		CommitSHA: "abcdef123456", Body: "Add edge case test", CreatedAt: "2026-12-21T04:00:00Z",
	}}
	s.Data.Letters = append(s.Data.Letters, deskclient.Letter{
		ID: 2, Task: "t813", Private: new(false), Status: "linked", Title: "Follow-up", Body: "Turn 2 comment",
	})
	mu.Unlock()

	resp2, err := RunTaskContext(context.Background(), c, deps, ContextOptions{Task: "VRN-813"})
	if err != nil {
		t.Fatalf("RunTaskContext turn 2 failed: %v", err)
	}
	meta2, ok := resp2["prompt_cache"].(*PromptPrefixCacheMeta)
	if !ok || meta2 == nil {
		t.Fatalf("expected prompt_cache metadata on turn 2, got %T (%+v)", resp2["prompt_cache"], resp2["prompt_cache"])
	}

	if meta1.StablePrefixSHA != meta2.StablePrefixSHA {
		t.Fatalf("RunTaskContext StablePrefixSHA changed across dynamic-only turn:\nturn1=%s\nturn2=%s", meta1.StablePrefixSHA, meta2.StablePrefixSHA)
	}
	if meta2.DynamicItemsCount <= meta1.DynamicItemsCount {
		t.Fatalf("expected more dynamic items on turn 2: turn1=%+v turn2=%+v", meta1, meta2)
	}
}

func TestPrefixCacheValidateStablePrefix(t *testing.T) {
	tests := []struct {
		name, body, marker string
	}{
		{"RFC3339", "Generated at 2026-12-24T11:23:45Z", "timestamp"},
		{"RFC3339 fractional offset", "Generated at 2026-12-24T11:23:45.123+03:00", "timestamp"},
		{"ISO local time", "Generated at 2026-12-24 11:23:45", "timestamp"},
		{"ISO basic timezone", "Generated at 2026-12-24T11:23:45+0300", "timestamp"},
		{"desk revision", "- Desk Rev: 10003", "revision"},
		{"serialized revision", `{"rev":10003}`, "revision"},
		{"random revision", "revision=29e68a90-c405-4943-92a1-64175aa233e9", "revision"},
		{"git revision", "Turn head git:fedcba9", "revision"},
		{"stable L0", "ADR-0039 · VRN-1061 · plan v1.2.3 · accepted 2026-12-24 · sha256:fedcba9", ""},
		{"stable convention block", "## Wave Shared Convention Block\n- Task: VRN-1061\n- Workers: 2", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ValidateStablePrefix(CanonicalSectionOrder(), tt.body)
			if tt.marker == "" {
				if got != nil {
					t.Fatalf("unexpected violation: %+v", got)
				}
				return
			}
			want := PrefixInvalidation{Reason: "dynamic_token_leak", Marker: tt.marker}
			if got == nil || *got != want {
				t.Fatalf("violation = %+v, want %+v", got, want)
			}
		})
	}
	for _, order := range [][]string{
		{"adrs", "architecture", "specs", "code_outline", "task_state", "dynamic_tail"},
		{"architecture", "adrs", "specs", "code_outline", "task_state"},
		{"architecture", "adrs", "specs", "code_outline", "task_state", "dynamic_tail", "dynamic_tail"},
		nil,
	} {
		if got := ValidateStablePrefix(order, "stable text"); got == nil || got.Reason != "reordered_sections" {
			t.Errorf("section order %v: got %+v, want reordered_sections", order, got)
		}
	}
}

func TestPrefixCacheCompareStablePrefixes(t *testing.T) {
	packet := func(items ...object) ContextPacket {
		return ContextPacket{Materials: object{"items": items}}
	}
	adr := object{"kind": "adr", "id": "ADR-0001", "path": "docs/adr/ADR-0001.md", "body": "Original decision"}
	spec := object{"kind": "spec", "id": "context-pack", "title": "Scope"}
	architecture := object{"kind": "component", "id": "agent"}
	base := CaptureStablePrefix(packet(adr, spec))
	reordered := CaptureStablePrefix(packet(adr, spec))
	reordered.SectionOrder[0], reordered.SectionOrder[1] = reordered.SectionOrder[1], reordered.SectionOrder[0]
	reorderedRecords := CaptureStablePrefix(packet(adr, spec))
	slices.Reverse(reorderedRecords.Records)
	inserted := CaptureStablePrefix(packet(object{"kind": "adr", "id": "ADR-0000"}, adr, spec))

	tests := []struct {
		name  string
		after StablePrefixSnapshot
		want  PrefixInvalidation
	}{
		{"section added", CaptureStablePrefix(packet(architecture, adr, spec)), PrefixInvalidation{Reason: "changed_section", Section: "architecture"}},
		{"section removed", CaptureStablePrefix(packet(adr)), PrefixInvalidation{Reason: "changed_section", Section: "specs"}},
		{"metadata reordered", reordered, PrefixInvalidation{Reason: "reordered_sections", Section: "adrs"}},
		{"records reordered", reorderedRecords, PrefixInvalidation{Reason: "reordered_sections", Section: "adrs"}},
		{
			"item edited",
			CaptureStablePrefix(packet(object{"kind": "adr", "id": "ADR-0001", "path": "docs/adr/ADR-0001.md", "body": "New decision"}, spec)),
			PrefixInvalidation{Reason: "changed_item", Section: "adrs", Kind: "adr", ID: "ADR-0001", Path: "docs/adr/ADR-0001.md"},
		},
		{
			"item inserted before existing record",
			inserted,
			PrefixInvalidation{Reason: "changed_item", Section: "adrs", Kind: "adr", ID: "ADR-0000"},
		},
		{
			"leaked timestamp in stable list",
			CaptureStablePrefix(packet(adr, object{"kind": "spec", "id": "context-pack", "requirements": []string{"Generated 2026-12-24T11:23:45Z"}})),
			PrefixInvalidation{Reason: "dynamic_token_leak", Section: "specs", Kind: "spec", ID: "context-pack", Marker: "timestamp"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if base.SHA() == tt.after.SHA() {
				t.Fatal("expected a changed StablePrefixSHA")
			}
			if got := CompareStablePrefixes(base, tt.after); got == nil || *got != tt.want {
				t.Fatalf("comparison = %+v, want %+v", got, tt.want)
			}
		})
	}
	if got := CompareStablePrefixes(inserted, base); got == nil || got.Reason != "changed_item" || got.ID != "ADR-0000" {
		t.Fatalf("item removal = %+v, want changed_item for ADR-0000", got)
	}
}

func TestPrefixCacheSnapshotDynamicChanges(t *testing.T) {
	packet := func(rev, content string) ContextPacket {
		return ContextPacket{
			Materials: object{"items": []object{
				{"kind": "spec", "id": "prefix", "body": content, "version": "git:" + rev, "updated_at": "2026-12-24T11:23:45Z"},
				{"kind": "comment", "body": "rev=" + rev},
			}},
			Work: object{"rev": rev},
			Git:  object{"head": rev},
		}
	}
	const clean = "Keep the prefix stable."
	first, second := packet("1234567", clean), packet("7654321", clean)
	before, after := CaptureStablePrefix(first), CaptureStablePrefix(second)
	if before.SHA() != ComputePromptPrefixMeta(first).StablePrefixSHA || before.SHA() != after.SHA() {
		t.Fatal("snapshot SHA must match metadata and ignore dynamic-only changes")
	}
	if got := CompareStablePrefixes(before, after); got != nil {
		t.Fatalf("dynamic-only changes produced a reset: %+v", got)
	}
	const emptySHA = "92f9e1ba0b0979b5e653010faee797d8f7341ae8f1e54e7b2f6ce95c08467f4a"
	if got := CaptureStablePrefix(ContextPacket{}).SHA(); got != emptySHA {
		t.Fatalf("empty snapshot SHA = %s, want %s", got, emptySHA)
	}

	leak := CaptureStablePrefix(packet("1234567", "Desk revision: 10003. "+clean))
	changedLeak := CaptureStablePrefix(packet("7654321", "Desk revision: 10004. "+clean))
	changedText := CaptureStablePrefix(packet("7654321", "Desk revision: 10003. Revised wording."))
	for _, pair := range [][2]StablePrefixSnapshot{{before, leak}, {leak, changedLeak}, {leak, before}} {
		got := CompareStablePrefixes(pair[0], pair[1])
		if got == nil || got.Reason != "dynamic_token_leak" || got.Marker != "revision" || got.ID != "prefix" {
			t.Errorf("revision change = %+v, want dynamic_token_leak in prefix", got)
		}
	}
	if got := CompareStablePrefixes(leak, changedText); got == nil || got.Reason != "changed_item" {
		t.Fatalf("content edit with the same revision marker = %+v, want changed_item", got)
	}
}
