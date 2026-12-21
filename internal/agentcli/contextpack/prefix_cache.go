package contextpack

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

var sectionRankMap = map[string]int{
	"architecture": 0, "adrs": 1, "specs": 2,
	"code_outline": 3, "task_state": 4, "dynamic_tail": 5,
}

// PromptPrefixCacheMeta summarizes the cacheable stable prefix versus the dynamic tail
// of an assembled context packet for prompt prefix caching.
type PromptPrefixCacheMeta struct {
	StablePrefixSHA   string   `json:"stable_prefix_sha,omitempty"`
	StableItemsCount  int      `json:"stable_items_count"`
	DynamicItemsCount int      `json:"dynamic_items_count"`
	StableBytes       int      `json:"stable_bytes"`
	DynamicBytes      int      `json:"dynamic_bytes"`
	StablePrefixRatio float64  `json:"stable_prefix_ratio"`
	SectionOrder      []string `json:"section_order,omitempty"`
}

type canonicalPrefixRecord struct {
	Section string              `json:"section"`
	Kind    string              `json:"kind"`
	ID      string              `json:"id,omitempty"`
	Path    string              `json:"path,omitempty"`
	Title   string              `json:"title,omitempty"`
	Digest  string              `json:"digest,omitempty"`
	Version string              `json:"version,omitempty"`
	Part    string              `json:"part,omitempty"`
	Content string              `json:"content,omitempty"`
	Summary string              `json:"summary,omitempty"`
	Attrs   map[string]string   `json:"attrs,omitempty"`
	Lists   map[string][]string `json:"lists,omitempty"`
}

// CanonicalSectionOrder returns the deterministic section layout for prompt prefix caching.
func CanonicalSectionOrder() []string {
	return []string{"architecture", "adrs", "specs", "code_outline", "task_state", "dynamic_tail"}
}

// ClassifyMaterialSection maps a material object to its canonical section, rank (0..5),
// and whether it belongs to the cacheable stable prefix.
func ClassifyMaterialSection(item object) (string, int, bool) {
	switch normalizedKind(item) {
	case "architecture", "c4", "component", "container", "system", "relation":
		return "architecture", 0, true
	case "adr", "adrs", "decision":
		return "adrs", 1, true
	case "spec", "specs", "usage_spec", "contract", "source", "openspec":
		return "specs", 2, true
	case "symbol", "outline", "code_outline", "trace", "test":
		return "code_outline", 3, true
	case "criterion", "task_state", "plan", "plan_snapshot", "task_part":
		return "task_state", 4, true
	case "chronicle_l0", "chronicle_note":
		return "dynamic_tail", 5, false
	default:
		return "dynamic_tail", 5, false
	}
}

// PartitionAndOrderMaterials splits items into stable prefix items and dynamic tail items,
// returning deterministic slices where every stable item strictly precedes every dynamic item.
func PartitionAndOrderMaterials(items []object) (stable, dynamic, ordered []object) {
	if len(items) == 0 {
		return nil, nil, []object{}
	}
	stable = make([]object, 0, len(items))
	dynamic = make([]object, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		if _, _, ok := ClassifyMaterialSection(item); ok {
			stable = append(stable, item)
		} else {
			dynamic = append(dynamic, item)
		}
	}
	slices.SortFunc(stable, compareMaterialItems)
	slices.SortFunc(dynamic, compareMaterialItems)
	ordered = append(slices.Clone(stable), dynamic...)
	return stable, dynamic, ordered
}

// OrderContextMaterials canonically orders material lists in place for prefix cache stability.
func OrderContextMaterials(materials object) {
	if materials == nil {
		return
	}
	if items := extractObjects(materials["items"]); len(items) > 0 {
		_, _, materials["items"] = PartitionAndOrderMaterials(items)
	}
	for key, sortKeys := range map[string][]string{
		"usage_specs": {"id", "path", "dependency", "title"},
		"evidence":    {"part", "request", "commit", "title"},
	} {
		if rows := extractObjects(materials[key]); len(rows) > 0 {
			slices.SortFunc(rows, func(a, b object) int { return compareObjectsByKeys(a, b, sortKeys...) })
			materials[key] = rows
		}
	}
}

// ComputePromptPrefixMeta computes the canonical SHA-256 of the stable prefix only,
// ignoring volatile metadata (rev, timestamps, freshness) and the dynamic tail.
func ComputePromptPrefixMeta(packet ContextPacket) *PromptPrefixCacheMeta {
	var stableRecords []canonicalPrefixRecord
	var dynamicCount, dynamicBytes int
	addDyn := func(v any) {
		dynamicCount++
		dynamicBytes += jsonByteLen(v)
	}

	if packet.Materials != nil {
		stableItems, dynamicItems, _ := PartitionAndOrderMaterials(extractObjects(packet.Materials["items"]))
		for _, item := range stableItems {
			stableRecords = append(stableRecords, canonicalMaterialRecord(item))
		}
		for _, item := range dynamicItems {
			addDyn(item)
		}
		for _, spec := range extractObjects(packet.Materials["usage_specs"]) {
			rec := canonicalMaterialRecord(spec)
			rec.Section, rec.Kind = "specs", "usage_spec"
			stableRecords = append(stableRecords, rec)
		}
		for _, ev := range extractObjects(packet.Materials["evidence"]) {
			addDyn(ev)
		}
		for _, ch := range extractAnySlice(packet.Materials["chronicle_l0"]) {
			addDyn(ch)
		}
	}
	workStable, workDynCount, workDynBytes := extractWorkPrefixAndDynamic(packet.Work)
	stableRecords = append(stableRecords, workStable...)
	dynamicCount, dynamicBytes = dynamicCount+workDynCount, dynamicBytes+workDynBytes
	for _, msg := range packet.Letters {
		if msg != nil {
			addDyn(msg)
		}
	}
	if len(packet.Git) > 0 {
		addDyn(packet.Git)
	}
	slices.SortFunc(stableRecords, comparePrefixRecords)
	stableBytes := 0
	for _, rec := range stableRecords {
		stableBytes += jsonByteLen(rec)
	}
	sectionOrder := CanonicalSectionOrder()
	payload, _ := json.Marshal(struct {
		Order   []string                `json:"section_order"`
		Records []canonicalPrefixRecord `json:"records"`
	}{Order: sectionOrder, Records: stableRecords})
	sum := sha256.Sum256(payload)
	var ratio float64
	if total := stableBytes + dynamicBytes; total > 0 {
		ratio = float64(stableBytes) / float64(total)
	}
	return &PromptPrefixCacheMeta{
		StablePrefixSHA:   hex.EncodeToString(sum[:]),
		StableItemsCount:  len(stableRecords),
		DynamicItemsCount: dynamicCount,
		StableBytes:       stableBytes,
		DynamicBytes:      dynamicBytes,
		StablePrefixRatio: ratio,
		SectionOrder:      sectionOrder,
	}
}

func extractWorkPrefixAndDynamic(work object) ([]canonicalPrefixRecord, int, int) {
	if len(work) == 0 {
		return nil, 0, 0
	}
	var stable []canonicalPrefixRecord
	var dynCount, dynBytes int
	addDyn := func(v any) {
		dynCount++
		dynBytes += jsonByteLen(v)
	}

	if plan, ok := asObject(work["plan"]); ok {
		stable = append(stable, canonicalPlanRecords(plan)...)
	}
	for _, pin := range extractObjects(work["sources"]) {
		id, title := cmp.Or(stringField(pin, "id"), stringField(pin, "source")), normalizeText(stringField(pin, "title"))
		rev, digest := stableVersion(stringField(pin, "revision")), cmp.Or(stringField(pin, "digest"), stringField(pin, "sha256"))
		if id != "" || title != "" || rev != "" || digest != "" {
			stable = append(stable, canonicalPrefixRecord{Section: "specs", Kind: "source", ID: id, Part: stringField(pin, "part"), Title: title, Version: rev, Digest: digest})
		}
	}
	topDiffComments := extractObjects(work["diff_comments"])
	for _, dc := range topDiffComments {
		addDyn(dc)
	}
	for _, p := range extractObjects(work["parts"]) {
		key, criterion, lists := stringField(p, "key"), normalizeText(stringField(p, "criterion")), extractStableLists(p, "paths", "required_checks")
		if key != "" || criterion != "" || len(lists) > 0 {
			stable = append(stable, canonicalPrefixRecord{Section: "task_state", Kind: "task_part", ID: key, Version: stringField(p, "version"), Content: criterion, Lists: lists})
		}
		if len(topDiffComments) == 0 {
			for _, dc := range extractObjects(p["diff_comments"]) {
				addDyn(dc)
			}
		}
	}
	for _, key := range []string{"drift", "git_status", "diff", "change", "recent"} {
		if v := work[key]; v != nil {
			addDyn(v)
		}
	}
	for _, h := range extractAnySlice(work["handoffs"]) {
		addDyn(h)
	}
	return stable, dynCount, dynBytes
}

func canonicalMaterialRecord(item object) canonicalPrefixRecord {
	section, _, _ := ClassifyMaterialSection(item)
	return canonicalPrefixRecord{
		Section: section,
		Kind:    normalizedKind(item),
		ID:      stringField(item, "id"),
		Path:    itemPath(item),
		Title:   normalizeText(stringField(item, "title")),
		Digest:  cmp.Or(stringField(item, "sha256"), stringField(item, "digest")),
		Version: stableVersion(cmp.Or(stringField(item, "version"), stringField(item, "revision"))),
		Part:    stringField(item, "part"),
		Content: normalizeText(cmp.Or(stringField(item, "content"), stringField(item, "body"))),
		Summary: normalizeText(stringField(item, "summary")),
		Attrs:   extractStringAttrs(item, "component", "container", "symbol", "dependency", "dependency_version", "status", "requirement", "scenario", "open"),
		Lists:   extractStableLists(item, "code", "capabilities", "relations", "requirements", "guidelines", "paths", "required_checks"),
	}
}

func canonicalPlanRecords(plan object) []canonicalPrefixRecord {
	if snapshot := extractObjects(plan["snapshot"]); len(snapshot) > 0 {
		out := make([]canonicalPrefixRecord, 0, len(snapshot))
		for _, doc := range snapshot {
			p, d := itemPath(doc), cmp.Or(stringField(doc, "sha256"), stringField(doc, "digest"))
			if p != "" || d != "" {
				out = append(out, canonicalPrefixRecord{Section: sectionForSnapshotPath(p), Kind: "plan_snapshot", Path: p, Digest: d})
			}
		}
		return out
	}
	if change, summary := stringField(plan, "change"), normalizeText(stringField(plan, "summary")); change != "" || summary != "" {
		return []canonicalPrefixRecord{{Section: "task_state", Kind: "plan", ID: change, Summary: summary}}
	}
	return nil
}

func sectionForSnapshotPath(p string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(p), "./")
	switch {
	case clean == "openspec/architecture.yaml":
		return "architecture"
	case strings.HasPrefix(clean, "docs/adr/"):
		return "adrs"
	case strings.Contains(clean, "/specs/"):
		return "specs"
	default:
		return "task_state"
	}
}

func compareMaterialItems(a, b object) int {
	_, rankA, _ := ClassifyMaterialSection(a)
	_, rankB, _ := ClassifyMaterialSection(b)
	return cmp.Or(
		cmp.Compare(rankA, rankB),
		cmp.Compare(normalizedKind(a), normalizedKind(b)),
		cmp.Compare(stringField(a, "id"), stringField(b, "id")),
		cmp.Compare(itemPath(a), itemPath(b)),
		cmp.Compare(stringField(a, "title"), stringField(b, "title")),
		cmp.Compare(canonicalJSON(a), canonicalJSON(b)),
	)
}

func compareObjectsByKeys(a, b object, keys ...string) int {
	for _, key := range keys {
		if c := cmp.Compare(stringField(a, key), stringField(b, key)); c != 0 {
			return c
		}
	}
	return cmp.Compare(canonicalJSON(a), canonicalJSON(b))
}

func comparePrefixRecords(a, b canonicalPrefixRecord) int {
	return cmp.Or(
		cmp.Compare(sectionRankMap[a.Section], sectionRankMap[b.Section]),
		cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Path, b.Path),
		cmp.Compare(a.Part, b.Part), cmp.Compare(a.Title, b.Title), cmp.Compare(a.Digest, b.Digest),
		cmp.Compare(a.Version, b.Version), cmp.Compare(a.Content, b.Content),
		cmp.Compare(canonicalJSON(a), canonicalJSON(b)),
	)
}

func extractStringAttrs(item object, keys ...string) map[string]string {
	var attrs map[string]string
	for _, key := range keys {
		if val := stringField(item, key); val != "" {
			if attrs == nil {
				attrs = map[string]string{}
			}
			attrs[key] = val
		}
	}
	return attrs
}

func extractStableLists(item object, keys ...string) map[string][]string {
	var lists map[string][]string
	for _, key := range keys {
		var out []string
		for _, elem := range extractAnySlice(item[key]) {
			if s, ok := elem.(string); ok && normalizeText(s) != "" {
				out = append(out, normalizeText(s))
			}
		}
		if len(out) > 0 {
			slices.Sort(out)
			if lists == nil {
				lists = map[string][]string{}
			}
			lists[key] = out
		}
	}
	return lists
}

func extractObjects(v any) []object {
	if rows, ok := v.([]object); ok {
		return slices.DeleteFunc(slices.Clone(rows), func(r object) bool { return r == nil })
	}
	var out []object
	for _, elem := range extractAnySlice(v) {
		if row, ok := asObject(elem); ok {
			out = append(out, row)
		}
	}
	return out
}

func extractAnySlice(v any) []any {
	if v == nil {
		return nil
	}
	if raw, ok := v.([]any); ok {
		return raw
	}
	var out []any
	if encoded, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(encoded, &out)
	}
	return out
}

func asObject(v any) (object, bool) {
	if row, ok := v.(object); ok {
		return row, row != nil
	}
	row, ok := v.(map[string]any)
	return object(row), ok && row != nil
}

func normalizedKind(item object) string { return strings.ToLower(stringField(item, "kind")) }
func itemPath(item object) string {
	return strings.TrimPrefix(cmp.Or(stringField(item, "path"), stringField(item, "ref")), "./")
}
func normalizeText(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
func jsonByteLen(v any) int         { return len(canonicalJSON(v)) }
func canonicalJSON(v any) string    { raw, _ := json.Marshal(v); return string(raw) }
func stableVersion(v string) string {
	if clean := strings.TrimSpace(v); !strings.HasPrefix(strings.ToLower(clean), "git:") {
		return clean
	}
	return ""
}

func stringField(item object, key string) string {
	switch s := item[key].(type) {
	case string:
		return strings.TrimSpace(s)
	case int, int64, float64:
		return strings.TrimSpace(fmt.Sprint(s))
	default:
		return ""
	}
}
