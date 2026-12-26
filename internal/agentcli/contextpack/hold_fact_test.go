package contextpack

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func TestClassifyHoldReleaseFactDynamicTail(t *testing.T) {
	sec, rank, stable := ClassifyMaterialSection(object{
		"kind":       HoldFactKind,
		"origin":     HoldFactOrigin,
		"actor_kind": HoldFactActorKind,
		"tree_sha":   "1111111111111111111111111111111111111111",
	})
	if sec != "dynamic_tail" || rank != 5 || stable {
		t.Fatalf("ClassifyMaterialSection(hold_release_fact) = (%q, %d, %v), want (dynamic_tail, 5, false)", sec, rank, stable)
	}
}

func TestBuildHoldReleaseFactsAndFormatLine(t *testing.T) {
	tk := deskclient.Task{
		ID: "task-1223", Number: 1223,
		Runs: []deskclient.Binding{
			{
				ID:                    2262,
				Part:                  "R2",
				HoldActive:            false,
				HoldLastReleasedBy:    "alice",
				HoldLastReleasedAt:    "2026-12-26T12:00:00Z",
				HoldLastReleasedTree:  "abcdef1234567890abcdef1234567890abcdef12",
				HoldLastChangedFiles:  []string{"b.go", "a.go", "a.go", " "},
				HoldLastOrigin:        "human_direct",
				HoldLastActorKind:     "operator",
				HoldLastA0Invalidated: true,
			},
			{
				ID:                   2263,
				Part:                 "R3",
				HoldActive:           true,
				HoldLastReleasedTree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			},
			{
				ID:         2264,
				Part:       "R1",
				HoldActive: false,
			},
		},
	}

	facts := BuildHoldReleaseFacts(tk, &deskclient.Part{Key: "R2"})
	if len(facts) != 1 {
		t.Fatalf("BuildHoldReleaseFacts(focus=R2) len = %d, want 1: %+v", len(facts), facts)
	}
	f := facts[0]
	if f["kind"] != HoldFactKind || f["section"] != HoldFactSection || f["origin"] != "human_direct" || f["actor_kind"] != "operator" {
		t.Fatalf("unexpected hold fact metadata: %+v", f)
	}
	files, _ := f["files"].([]string)
	if !slices.Equal(files, []string{"a.go", "b.go"}) {
		t.Fatalf("expected sorted deduped files [a.go b.go], got %v", files)
	}
	line, _ := f["line"].(string)
	for _, want := range []string{"human_direct", "operator", "run 2262 (R2)", "tree=abcdef123456", "files=[a.go, b.go]", "a0_invalidated=true"} {
		if !strings.Contains(line, want) {
			t.Fatalf("fact line %q missing %q", line, want)
		}
	}

	// Unfocused part R1 has no released hold fact.
	if none := BuildHoldReleaseFacts(tk, &deskclient.Part{Key: "R1"}); len(none) != 0 {
		t.Fatalf("expected 0 facts for R1, got %+v", none)
	}
}

func TestHoldReleaseFactPreservesStablePrefixSHA_INV002(t *testing.T) {
	baseMaterials := func() object {
		return object{
			"items": []object{
				{"kind": "architecture", "id": "desk", "title": "Desk Server", "summary": "HTTP and command engine"},
				{"kind": "adr", "id": "ADR-0062", "path": "docs/adr/ADR-0062.md", "title": "Structural Run Lease", "sha256": "aaa"},
				{"kind": "spec", "id": "work-review", "path": "openspec/specs/work-review/spec.md", "title": "Work Review", "sha256": "bbb"},
				{"kind": "code_outline", "path": "internal/desk/transaction/hold.go", "symbol": "holdRelease"},
			},
			"usage_specs": []object{
				{"id": "sqlc", "path": "builtin:usage_specs/sqlc.md", "dependency": "sqlc", "title": "sqlc"},
			},
		}
	}
	baseWork := object{
		"plan": object{
			"change":  "structural-run-lease",
			"summary": "Implement hold_enter and hold_release",
			"snapshot": []object{
				{"path": "openspec/architecture.yaml", "sha256": "arch-1"},
				{"path": "docs/adr/ADR-0063.md", "sha256": "adr-63"},
			},
		},
		"parts": []object{
			{"key": "R2", "version": 6, "criterion": "Server hold transactions", "paths": []string{"internal/desk/transaction/hold.go"}},
		},
	}

	beforeMats := baseMaterials()
	OrderContextMaterials(beforeMats)
	beforePacket := ContextPacket{
		Work:      baseWork,
		Letters:   []object{{"id": 1493, "title": "Notice", "body": "Info"}},
		Git:       object{"head": "1b5338de5980cfb197a4405fab6214efc21949a4"},
		Materials: beforeMats,
	}
	beforeMeta := ComputePromptPrefixMeta(beforePacket)
	beforeSnap := CaptureStablePrefix(beforePacket)

	tk := deskclient.Task{
		ID: "task-1223", Number: 1223,
		Runs: []deskclient.Binding{{
			ID:                    2262,
			Part:                  "R2",
			HoldActive:            false,
			HoldLastReleasedBy:    "operator-1",
			HoldLastReleasedAt:    "2026-12-26T12:34:56Z",
			HoldLastReleasedTree:  "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
			HoldLastChangedFiles:  []string{"internal/desk/transaction/hold.go", "internal/desk/http.go"},
			HoldLastOrigin:        "human_direct",
			HoldLastActorKind:     "operator",
			HoldLastA0Invalidated: true,
		}},
	}
	facts := BuildHoldReleaseFacts(tk, &deskclient.Part{Key: "R2"})
	afterMats := AppendHoldReleaseFacts(baseMaterials(), facts)
	OrderContextMaterials(afterMats)

	// Verify hold_release_fact sits strictly after all stable items in materials["items"].
	orderedItems := extractObjects(afterMats["items"])
	if len(orderedItems) != 5 {
		t.Fatalf("ordered items len = %d, want 5", len(orderedItems))
	}
	for i := 0; i < 4; i++ {
		if _, _, stable := ClassifyMaterialSection(orderedItems[i]); !stable {
			t.Fatalf("item[%d] expected stable, got %+v", i, orderedItems[i])
		}
	}
	if normalizedKind(orderedItems[4]) != HoldFactKind {
		t.Fatalf("last item expected %q in dynamic_tail, got %+v", HoldFactKind, orderedItems[4])
	}

	afterPacket := ContextPacket{
		Work:      baseWork,
		Letters:   beforePacket.Letters,
		Git:       beforePacket.Git,
		Materials: afterMats,
	}
	afterMeta := ComputePromptPrefixMeta(afterPacket)
	afterSnap := CaptureStablePrefix(afterPacket)

	// INV-002: StablePrefixSHA, stable item count, and stable byte size MUST be strictly invariant.
	if afterMeta.StablePrefixSHA != beforeMeta.StablePrefixSHA {
		t.Fatalf("INV-002 violation: StablePrefixSHA mutated after inserting hold fact: before=%s after=%s", beforeMeta.StablePrefixSHA, afterMeta.StablePrefixSHA)
	}
	if afterMeta.StableItemsCount != beforeMeta.StableItemsCount || afterMeta.StableBytes != beforeMeta.StableBytes {
		t.Fatalf("INV-002 violation: stable counts changed: before=(%d,%d) after=(%d,%d)", beforeMeta.StableItemsCount, beforeMeta.StableBytes, afterMeta.StableItemsCount, afterMeta.StableBytes)
	}
	if inv := CompareStablePrefixes(beforeSnap, afterSnap); inv != nil {
		t.Fatalf("CompareStablePrefixes reported unexpected invalidation: %+v", inv)
	}
	if afterMeta.DynamicItemsCount != beforeMeta.DynamicItemsCount+1 || afterMeta.DynamicBytes <= beforeMeta.DynamicBytes {
		t.Fatalf("expected hold fact accounted in dynamic_tail: before=(%d,%d) after=(%d,%d)", beforeMeta.DynamicItemsCount, beforeMeta.DynamicBytes, afterMeta.DynamicItemsCount, afterMeta.DynamicBytes)
	}

	// Verify applyContextPacket exposes hold_facts and preserves prompt_cache.stable_prefix_sha.
	step := object{"task": "VRN-1223", "next": "prepare_result"}
	applyContextPacket(step, "context-v1/VRN-1223/task-1223", ContextOptions{}, 12227, false, baseWork, beforePacket.Letters, beforePacket.Git, FileSnapshot{}, AppendHoldReleaseFacts(baseMaterials(), facts))
	pc, ok := step["prompt_cache"].(*PromptPrefixCacheMeta)
	if !ok || pc == nil || pc.StablePrefixSHA != beforeMeta.StablePrefixSHA {
		t.Fatalf("applyContextPacket prompt_cache StablePrefixSHA mismatch: got %+v, want %s", pc, beforeMeta.StablePrefixSHA)
	}
	surfaced := extractObjects(step["hold_facts"])
	if len(surfaced) != 1 || surfaced[0]["origin"] != "human_direct" {
		t.Fatalf("expected step[hold_facts] with human_direct fact, got %+v", step["hold_facts"])
	}
}
