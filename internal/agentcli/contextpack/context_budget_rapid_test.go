package contextpack

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

var rapidDomainPathPool = []string{
	"internal/rag/chunker.go",
	"internal/openspec/tiers.go",
	"internal/research/arxiv.go",
	"web/src/components/ui/plan-draft-block.tsx",
	"internal/gitcheck/diff_patch.go",
	"web/src/components/ui/markdown.tsx",
	"internal/desk/auth/session.go",
	"internal/desk/routes/api.go",
	"internal/hook/policy.go",
	"internal/desk/backup.go",
	"internal/desk/pgops/restore.go",
	"internal/eval/testguard/guard.go",
	"internal/desk/knowledge/store.go",
	"web/src/features/sliding/deck.tsx",
	"web/src/features/inbox/thread.tsx",
	"internal/coordinator/chief.go",
	"internal/desk/stream/hub.go",
	"web/src/app/use-desk-controls.ts",
	"internal/schedule/planner.go",
	"internal/desk/merge/apply.go",
	"internal/eval/runner.go",
	"internal/desk/factsheet/build.go",
	"internal/langast/index.go",
	"internal/desk/observability/metrics.go",
	"internal/agentcli/contextpack/context.go",
	"README.md",
}

func drawMixedPaths(t *rapid.T, label string) []string {
	n := rapid.IntRange(0, 14).Draw(t, label+"_n")
	paths := make([]string, 0, n)
	for i := 0; i < n; i++ {
		switch rapid.IntRange(0, 3).Draw(t, label+"_kind") {
		case 0:
			paths = append(paths, rapid.SampledFrom(rapidDomainPathPool).Draw(t, label+"_known"))
		case 1:
			base := rapid.SampledFrom(rapidDomainPathPool).Draw(t, label+"_win")
			paths = append(paths, decoratePathVariant(t, base))
		case 2:
			paths = append(paths, rapid.StringN(0, 48, -1).Draw(t, label+"_utf8"))
		default:
			seg := rapid.StringN(1, 16, -1).Draw(t, label+"_seg")
			paths = append(paths, "\r\n  ./"+seg+"\\файл_🚀\\sub//\r\n")
		}
	}
	return paths
}

func decoratePathVariant(t *rapid.T, path string) string {
	v := path
	if rapid.Bool().Draw(t, "backslash") {
		v = strings.ReplaceAll(v, "/", "\\")
	}
	if rapid.Bool().Draw(t, "upper") {
		v = strings.ToUpper(v)
	}
	if rapid.Bool().Draw(t, "dotprefix") {
		v = "./" + v
	}
	if rapid.Bool().Draw(t, "doubleslash") {
		v = strings.ReplaceAll(v, "/", "//")
	}
	if rapid.Bool().Draw(t, "crlf_pad") {
		v = " \r\n\t" + v + "/ \r\n"
	}
	return v
}

func TestDomainInvariantHintsRapidOrderDedupAndUnicode(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		paths := drawMixedPaths(rt, "paths")
		hints := DomainInvariantHints(paths)

		if len(hints) > maxDomainInvariantClasses {
			rt.Fatalf("len(hints)=%d exceeded max=%d", len(hints), maxDomainInvariantClasses)
		}

		seenClass := make(map[string]struct{}, len(hints))
		for _, h := range hints {
			if _, dup := seenClass[h.Class]; dup {
				rt.Fatalf("duplicate checklist class %q in %+v", h.Class, hints)
			}
			seenClass[h.Class] = struct{}{}
			body := h.Body()
			if body == "" || !utf8.ValidString(body) {
				rt.Fatalf("invalid checklist body for class %q: %q", h.Class, body)
			}
		}

		perm := slices.Clone(paths)
		for i := len(perm) - 1; i > 0; i-- {
			j := rapid.IntRange(0, i).Draw(rt, "swap")
			perm[i], perm[j] = perm[j], perm[i]
		}
		if gotPerm := DomainInvariantHints(perm); !equalChecklists(hints, gotPerm) {
			rt.Fatalf("order dependence detected:\norig=%+v\nperm=%+v", hints, gotPerm)
		}

		exactDups := append(slices.Clone(paths), paths...)
		if gotExactDups := DomainInvariantHints(exactDups); !equalChecklists(hints, gotExactDups) {
			rt.Fatalf("exact duplication changed hints:\norig=%+v\ndups=%+v", hints, gotExactDups)
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	witness := DomainInvariantHints([]string{"\r\n  .\\Internal\\RAG\\файл_🚀.go \r\n", "internal/rag/файл_🚀.go"})
	if len(witness) != 1 || witness[0].Class != "parsers" {
		t.Fatalf("expected deduplicated parsers checklist for UTF-8/CRLF/Windows witness, got %+v", witness)
	}
}

func TestDomainInvariantHintsRapidNormalizationEquivalence(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		n := rapid.IntRange(1, 10).Draw(rt, "n")
		clean := make([]string, n)
		decorated := make([]string, 0, n*2)
		for i := 0; i < n; i++ {
			p := rapid.SampledFrom(rapidDomainPathPool).Draw(rt, "clean_path")
			clean[i] = p
			decorated = append(decorated, decoratePathVariant(rt, p))
			if rapid.Bool().Draw(rt, "dup_variant") {
				decorated = append(decorated, decoratePathVariant(rt, p))
			}
		}

		want := DomainInvariantHints(clean)
		got := DomainInvariantHints(decorated)
		if !equalChecklists(want, got) {
			rt.Fatalf("normalized/duplicated variants diverged:\nclean=%v\ndecorated=%v\nwant=%+v\ngot=%+v", clean, decorated, want, got)
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	if empty := DomainInvariantHints([]string{"", " \r\n\t ", "./", "\\", "//"}); len(empty) != 0 {
		t.Fatalf("expected no hints for empty/separator-only paths, got %+v", empty)
	}
}

func TestAttachDomainInvariantsRapidBudgetAndAccounting(t *testing.T) {
	tiers := []string{openspec.TierAuto, openspec.TierL0, openspec.TierL1, openspec.TierL2}
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		paths := drawMixedPaths(rt, "inv_paths")
		tier := rapid.SampledFrom(tiers).Draw(rt, "tier")
		budget := rapid.IntRange(0, 4096).Draw(rt, "budget")
		initialUsed := rapid.IntRange(0, max(budget, 512)).Draw(rt, "initial_used")
		if budget > 0 {
			initialUsed = rapid.IntRange(0, budget).Draw(rt, "initial_used_bounded")
		}
		seedCount := rapid.IntRange(0, 3).Draw(rt, "seed_count")
		seed := make([]object, seedCount)
		for i := range seed {
			seed[i] = object{"kind": "spec", "id": "seed", "title": "Seed"}
		}

		out := object{"items": seed, "used_bytes": initialUsed}
		items, used, added := attachDomainInvariants(out, seed, paths, tier, budget, initialUsed)

		if len(items) != seedCount+added || added < 0 || added > maxDomainInvariantClasses {
			rt.Fatalf("invalid attachment counts: len=%d seed=%d added=%d", len(items), seedCount, added)
		}
		if used < initialUsed || (budget > 0 && used > budget) {
			rt.Fatalf("budget violation: used=%d initial=%d budget=%d", used, initialUsed, budget)
		}
		if tier == openspec.TierL0 && added != 0 {
			rt.Fatalf("L0 must not attach invariants, got added=%d", added)
		}
		for i := 0; i < seedCount; i++ {
			if items[i]["kind"] != "spec" || items[i]["id"] != "seed" {
				rt.Fatalf("existing item at %d was modified or evicted: %+v", i, items[i])
			}
		}

		addedBytes := 0
		seenID := make(map[string]struct{}, added)
		for _, item := range items[seedCount:] {
			id, _ := item["id"].(string)
			if item["kind"] != "invariants" {
				rt.Fatalf("expected kind=invariants, got %+v", item)
			}
			if _, dup := seenID[id]; dup {
				rt.Fatalf("duplicate invariant id %q appended", id)
			}
			seenID[id] = struct{}{}
			content, _ := item["content"].(string)
			addedBytes += len(content)
		}
		if used-initialUsed != addedBytes {
			rt.Fatalf("byte accounting mismatch: used-initial=%d, sum(content)=%d", used-initialUsed, addedBytes)
		}
		if outUsed, _ := out["used_bytes"].(int); outUsed != used {
			rt.Fatalf("out[used_bytes]=%d != returned used=%d", outUsed, used)
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	out := object{"items": []object{}, "used_bytes": 100}
	_, used, added := attachDomainInvariants(out, nil, []string{"internal/rag/a.go"}, openspec.TierAuto, 100, 100)
	if added != 0 || used != 100 || out["used_bytes"] != 100 {
		t.Fatalf("zero-remaining budget must not attach invariants: added=%d used=%d out=%+v", added, used, out)
	}
}

func TestContextMaterialsRapidBudgetAndUsedBytesSync(t *testing.T) {
	tiers := []string{openspec.TierAuto, openspec.TierL1, openspec.TierL2, openspec.TierL0}
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		paths := drawMixedPaths(rt, "ctx_paths")
		tier := rapid.SampledFrom(tiers).Draw(rt, "tier")
		budget := rapid.IntRange(128, 8192).Draw(rt, "budget")
		specLen := rapid.IntRange(40, 2400).Draw(rt, "spec_len")
		critText := rapid.StringN(0, 400, -1).Draw(rt, "criterion")

		lib := openspec.Library{
			Architecture: openspec.Architecture{
				Components: []openspec.Component{
					{ID: "rag", Name: "RAG", Code: []string{"internal/rag"}, Capabilities: []string{"rag-spec"}},
					{ID: "auth", Name: "Auth", Code: []string{"internal/desk/auth"}, Capabilities: []string{"auth-spec"}},
				},
			},
			Specs: []openspec.SpecDocument{
				{Spec: openspec.Spec{Name: "rag-spec", Path: "openspec/specs/rag-spec/spec.md"}, Body: "# rag-spec\n\n" + strings.Repeat("абвг ", specLen/8+1)},
				{Spec: openspec.Spec{Name: "auth-spec", Path: "openspec/specs/auth-spec/spec.md"}, Body: "# auth-spec\n\n" + strings.Repeat("xyzw ", specLen/8+1)},
			},
		}
		focus := &deskclient.Part{Key: "R1", Text: critText, Paths: paths, Version: 1, State: "missing"}
		tk := deskclient.Task{ID: "t1019", Number: 1019, Kind: "work", State: "results_due", Plan: 1, Parts: []deskclient.Part{*focus}}

		mat := ContextMaterialsWithOptions(deskclient.Client{}, context.Background(), deskclient.State{}, tk, object{"next": "start"}, object{}, &lib, "git:head", "", focus, nil, MaterialsOptions{
			Tier:        tier,
			BudgetBytes: budget,
		})

		used, ok := mat["used_bytes"].(int)
		if !ok || used < 0 {
			rt.Fatalf("invalid used_bytes: %#v", mat["used_bytes"])
		}
		items, _ := mat["items"].([]object)
		total, _ := mat["total"].(int)
		omitted, _ := mat["omitted"].(int)
		if wantOmitted := max(0, total-len(items)); omitted != wantOmitted {
			rt.Fatalf("omitted=%d != max(0, total(%d)-len(items)(%d))", omitted, total, len(items))
		}
		if tier == openspec.TierL0 {
			if hasItemKind(items, "invariants") {
				rt.Fatalf("L0 context must not include invariants: %+v", items)
			}
			return
		}
		if used > budget {
			rt.Fatalf("tier=%s exceeded budget: used_bytes=%d > budget=%d", tier, used, budget)
		}

		seenInv := make(map[string]struct{})
		contentSum := 0
		for _, item := range items {
			if c, ok := item["content"].(string); ok {
				contentSum += len(c)
				if !utf8.ValidString(c) {
					rt.Fatalf("item content is not valid UTF-8: %+v", item)
				}
			}
			if item["kind"] == "invariants" {
				id, _ := item["id"].(string)
				if _, dup := seenInv[id]; dup {
					rt.Fatalf("duplicate invariant %q in ContextMaterialsWithOptions items", id)
				}
				seenInv[id] = struct{}{}
			}
		}
		if used != contentSum {
			rt.Fatalf("tier=%s out[used_bytes]=%d disagrees with sum(item content)=%d", tier, used, contentSum)
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	focus := &deskclient.Part{Key: "R1", Text: "Verify used_bytes", Paths: []string{"internal/rag/chunker.go"}, Version: 1, State: "missing"}
	tk := deskclient.Task{ID: "t1019", Number: 1019, Kind: "work", State: "results_due", Plan: 1, Parts: []deskclient.Part{*focus}}
	mat := ContextMaterialsWithOptions(deskclient.Client{}, context.Background(), deskclient.State{}, tk, object{"next": "start"}, object{}, nil, "", "", focus, nil, MaterialsOptions{
		Tier:        openspec.TierAuto,
		BudgetBytes: 4096,
	})
	used, _ := mat["used_bytes"].(int)
	wantInvBytes := len(DomainInvariantHints(focus.Paths)[0].Body())
	if used < wantInvBytes || used > 4096 {
		t.Fatalf("expected used_bytes to reflect attached invariants within budget: used=%d inv=%d", used, wantInvBytes)
	}
}

func TestAttachUsageSpecsL2RapidStrictBudget(t *testing.T) {
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		budget := rapid.IntRange(1, 4096).Draw(rt, "budget")
		initialUsed := rapid.IntRange(0, budget).Draw(rt, "initial_used")
		count := rapid.IntRange(0, 4).Draw(rt, "spec_count")

		docs := make([]openspec.UsageSpecDocument, 0, count)
		for i := 0; i < count; i++ {
			body := rapid.StringN(0, 1500, -1).Draw(rt, "body")
			docs = append(docs, openspec.UsageSpecDocument{
				UsageSpec: openspec.UsageSpec{
					ID:         "dep-" + string(rune('a'+i)),
					Dependency: "example.com/dep-" + string(rune('a'+i)),
					Title:      "Dep " + string(rune('A'+i)),
					Path:       "openspec/usage/dep.md",
					Components: []string{"core"},
					Summary:    "Summary",
					Source:     "repo",
				},
				Body: body,
			})
		}
		lib := openspec.Library{UsageSpecs: docs}
		out := object{}
		used := attachUsageSpecs(out, &lib, []string{"core"}, "git:head", openspec.TierL2, budget, initialUsed)
		if used < initialUsed || used > budget {
			rt.Fatalf("attachUsageSpecs(L2) used=%d out of [%d, %d]", used, initialUsed, budget)
		}
		if rows, ok := out["usage_specs"].([]object); ok {
			for _, row := range rows {
				if body, ok := row["body"].(string); ok && !utf8.ValidString(body) {
					rt.Fatalf("truncated usage_spec body broke UTF-8 boundary")
				}
			}
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	lib := openspec.Library{UsageSpecs: []openspec.UsageSpecDocument{
		{UsageSpec: openspec.UsageSpec{ID: "d1", Dependency: "example.com/d1", Title: "D1", Components: []string{"core"}}, Body: strings.Repeat("x", 300)},
	}}
	out := object{}
	if used := attachUsageSpecs(out, &lib, []string{"core"}, "git:head", openspec.TierL2, 50, 50); used != 50 {
		t.Fatalf("expected attachUsageSpecs(L2) with zero remaining budget to stay at 50, got %d", used)
	}
}

func TestBuildChronicleL0IndexRapidBudgetAndDeterminism(t *testing.T) {
	freshnessPool := []string{
		chronicleFreshnessFresh,
		chronicleFreshnessIndirectlyStale,
		chronicleFreshnessDirectlyStale,
		chronicleFreshnessExpired,
		" EXPIRED ",
		"unknown",
	}
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		maxItems := rapid.IntRange(1, 6).Draw(rt, "max_items")
		maxBytes := rapid.IntRange(256, 2048).Draw(rt, "max_bytes")
		n := rapid.IntRange(0, 12).Draw(rt, "entries_n")
		entries := make([]ChronicleL0Input, 0, n)
		for i := 0; i < n; i++ {
			id := int64(i + 1)
			if rapid.IntRange(0, 6).Draw(rt, "bad_id") == 0 {
				id = 0
			}
			entries = append(entries, ChronicleL0Input{
				ID:             id,
				Task:           "VRN-1019",
				Part:           "R2",
				Title:          rapid.StringN(0, 140, -1).Draw(rt, "title"),
				Paths:          drawMixedPaths(rt, "ch_paths"),
				Freshness:      rapid.SampledFrom(freshnessPool).Draw(rt, "freshness"),
				EpistemicClass: "agent_hypothesis",
				Bytes:          rapid.IntRange(-10, 8192).Draw(rt, "bytes"),
				Pinned:         rapid.Bool().Draw(rt, "pinned"),
			})
		}

		got := BuildChronicleL0Index(entries, maxItems, maxBytes)
		if len(got) > maxItems {
			rt.Fatalf("len(got)=%d > maxItems=%d", len(got), maxItems)
		}
		if len(got) > 0 {
			raw, err := json.Marshal(got)
			if err != nil {
				rt.Fatalf("json.Marshal failed: %v", err)
			}
			if len(raw) > maxBytes {
				rt.Fatalf("chronicle L0 JSON bytes=%d > maxBytes=%d", len(raw), maxBytes)
			}
		}
		for _, e := range got {
			if e.ID <= 0 || e.Freshness == chronicleFreshnessExpired || !utf8.ValidString(e.Title) {
				rt.Fatalf("invalid chronicle L0 entry: %+v", e)
			}
		}

		perm := slices.Clone(entries)
		for i := len(perm) - 1; i > 0; i-- {
			j := rapid.IntRange(0, i).Draw(rt, "perm_swap")
			perm[i], perm[j] = perm[j], perm[i]
		}
		gotPerm := BuildChronicleL0Index(perm, maxItems, maxBytes)
		if !slices.EqualFunc(got, gotPerm, func(a, b ChronicleL0Entry) bool {
			return a.ID == b.ID && a.Title == b.Title && a.Freshness == b.Freshness && slices.Equal(a.Paths, b.Paths)
		}) {
			rt.Fatalf("BuildChronicleL0Index order-dependent:\norig=%+v\nperm=%+v", got, gotPerm)
		}
	})
	if runs == 0 {
		t.Fatal("rapid.Check executed 0 iterations")
	}
	if expired := BuildChronicleL0Index([]ChronicleL0Input{{ID: 1, Title: "Old", Freshness: " EXPIRED "}}, 3, 1024); len(expired) != 0 {
		t.Fatalf("expected expired-only entries to yield empty index, got %+v", expired)
	}
}

func equalChecklists(a, b []DomainInvariantChecklist) bool {
	return slices.EqualFunc(a, b, func(x, y DomainInvariantChecklist) bool {
		return x.Class == y.Class && x.Title == y.Title && slices.Equal(x.Checks, y.Checks)
	})
}
