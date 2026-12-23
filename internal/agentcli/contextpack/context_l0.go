package contextpack

import (
	"fmt"
	"maps"
	"strings"

	"vernier/internal/openspec"
)

func estimateTokens(rawBytes int) int {
	if rawBytes <= 0 {
		return 0
	}
	return (rawBytes + 3) / 4
}

func materialL0Ref(m openspec.Material) string {
	if m.Path != "" {
		return m.Path
	}
	if m.Open != "" {
		return m.Open
	}
	return m.ID
}

func materialL0RawBytes(m openspec.Material, meta deskMaterialMeta) int {
	if meta.hasBody {
		return meta.bodyBytes
	}
	if n := len(strings.TrimSpace(m.Body)); n > 0 {
		return n
	}
	if m.Kind == "source" {
		return 0
	}
	if n := len(strings.TrimSpace(m.Content)); n > 0 {
		return n
	}
	return len(strings.TrimSpace(m.Title))
}

func formatMaterialItems(tiered []openspec.Material, metaByKey map[string]deskMaterialMeta, tier string, usedBytes int) ([]object, int) {
	if tier == openspec.TierL0 {
		return buildL0MaterialItems(tiered, metaByKey)
	}
	items := make([]object, 0, len(tiered))
	for _, m := range tiered {
		row := MaterialObject(m)
		if meta, ok := metaByKey[materialMetaKey(m)]; ok && meta.extra != nil {
			maps.Copy(row, meta.extra)
		}
		items = append(items, row)
	}
	return items, usedBytes
}

func buildL0MaterialItems(tiered []openspec.Material, metaByKey map[string]deskMaterialMeta) ([]object, int) {
	items := make([]object, 0, len(tiered))
	usedBytes := 0
	for _, m := range tiered {
		meta := metaByKey[materialMetaKey(m)]
		rawBytes := materialL0RawBytes(m, meta)
		title := excerpt(m.Title, 120)
		row := object{
			"kind":       m.Kind,
			"tier":       openspec.TierL0,
			"title":      title,
			"bytes":      rawBytes,
			"tokens_est": estimateTokens(rawBytes),
		}
		if m.ID != "" {
			row["id"] = m.ID
		}
		if ref := materialL0Ref(m); ref != "" {
			row["ref"] = ref
		}
		if m.Freshness != "" {
			row["freshness"] = m.Freshness
		}
		if meta.extra != nil {
			if partVal, ok := meta.extra["part"]; ok {
				row["part"] = partVal
			}
			if avail, ok := meta.extra["available"]; ok {
				row["available"] = avail
			}
		}
		items = append(items, row)
		usedBytes += len(title) + len(m.ID) + len(m.Kind)
	}
	return items, usedBytes
}

func attachUsageSpecsForTier(out object, lib *openspec.Library, components []string, version, tier string, budget, usedBytes int) int {
	if tier != openspec.TierL0 {
		return attachUsageSpecs(out, lib, components, version, tier, budget, usedBytes)
	}
	if lib == nil || len(components) == 0 {
		return usedBytes
	}
	specs := lib.SelectUsageSpecs(components, version)
	if len(specs) == 0 {
		return usedBytes
	}
	rows := make([]object, 0, len(specs))
	for _, s := range specs {
		rawBytes := len(strings.TrimSpace(s.Body))
		if rawBytes == 0 {
			rawBytes = len(s.Summary) + len(s.Title)
		}
		title := excerpt(s.Title, 120)
		row := object{
			"id":         s.ID,
			"kind":       "usage_spec",
			"ref":        s.Path,
			"dependency": s.Dependency,
			"title":      title,
			"tier":       openspec.TierL0,
			"bytes":      rawBytes,
			"tokens_est": estimateTokens(rawBytes),
		}
		if s.DepVersion != "" {
			row["dependency_version"] = s.DepVersion
		}
		rows = append(rows, row)
		usedBytes += len(title) + len(s.ID) + len(s.Dependency)
	}
	out["usage_specs"] = rows
	return usedBytes
}

func formatContextEvidence(items []object, tier string) []object {
	if tier != openspec.TierL0 {
		return items
	}
	out := make([]object, 0, len(items))
	for _, item := range items {
		row := object{}
		for _, k := range []string{"kind", "part", "request", "status", "open", "git_status"} {
			if v, ok := item[k]; ok {
				row[k] = v
			}
		}
		if sha, ok := item["commit"].(string); ok && sha != "" {
			row["commit"] = ShortRef(sha)
		}
		out = append(out, row)
	}
	return out
}

func compactL0Letters(s state, t task, rows []object) []object {
	bodyBytes := make(map[int64]int)
	for _, l := range s.Data.Letters {
		if l.Task == t.ID && l.Private != nil && !*l.Private {
			bodyBytes[l.ID] = len(strings.TrimSpace(l.Body))
		}
	}
	out := make([]object, 0, len(rows))
	for _, row := range rows {
		id, _ := row["id"].(int64)
		rawBytes := bodyBytes[id]
		item := object{
			"id":         id,
			"status":     row["status"],
			"title":      excerpt(fmt.Sprint(row["title"]), 100),
			"bytes":      rawBytes,
			"tokens_est": estimateTokens(rawBytes),
		}
		if sender, ok := row["sender"].(string); ok && sender != "" {
			item["sender"] = sender
		}
		if parent, ok := row["parent"]; ok {
			item["parent"] = parent
		}
		if partVal, ok := row["part"]; ok {
			item["part"] = partVal
		}
		if answer, ok := row["answer"].(string); ok && answer != "" {
			item["answer"] = excerpt(answer, 80)
		}
		out = append(out, item)
	}
	return out
}
