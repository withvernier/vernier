package agentcli

import (
	"path/filepath"
	"slices"
	"strings"
)

const legacyAgyHookGroupKey = "ctx-next"

func isLegacyCtxHookCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	if trimmed == ctxHookCommand {
		return true
	}
	fields := strings.Fields(trimmed)
	for i, f := range fields {
		base := filepath.Base(f)
		if base == "ctx-agent" {
			return true
		}
		if base == "ctx" && i+1 < len(fields) && (fields[i+1] == "hook" || fields[i+1] == "agent") {
			return true
		}
	}
	return false
}

func canonicalVrnHookKey(cmd string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(cmd))
	start := -1
	for i, f := range fields {
		base := filepath.Base(f)
		if (base == "vrn" || base == "vrn-agent") && i+1 < len(fields) && fields[i+1] == "hook" {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	norm := make([]string, 0, len(fields)-start)
	norm = append(norm, "vrn", "hook")
	for _, tok := range fields[start+2:] {
		switch {
		case tok == "-harness":
			norm = append(norm, "--harness")
		case tok == "-event":
			norm = append(norm, "--event")
		case strings.HasPrefix(tok, "-harness="):
			norm = append(norm, "--harness", strings.TrimPrefix(tok, "-harness="))
		case strings.HasPrefix(tok, "--harness="):
			norm = append(norm, "--harness", strings.TrimPrefix(tok, "--harness="))
		case strings.HasPrefix(tok, "-event="):
			norm = append(norm, "--event", strings.TrimPrefix(tok, "-event="))
		case strings.HasPrefix(tok, "--event="):
			norm = append(norm, "--event", strings.TrimPrefix(tok, "--event="))
		default:
			norm = append(norm, tok)
		}
	}
	return strings.Join(norm, " "), true
}

func shouldDropHookCommand(cmd string, stripVrn bool, seenVrn map[string]bool) bool {
	if isLegacyCtxHookCommand(cmd) {
		return true
	}
	if stripVrn && hasCtxAgentCommand(cmd) {
		return true
	}
	if key, ok := canonicalVrnHookKey(cmd); ok {
		if seenVrn[key] {
			return true
		}
		seenVrn[key] = true
	}
	return false
}

func pruneAndDedupHookArray(arr []any, stripVrn bool) ([]any, bool) {
	if len(arr) == 0 {
		return arr, false
	}
	out := make([]any, 0, len(arr))
	seenVrn := map[string]bool{}
	changed := false

	for _, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		if cmdStr, ok := obj["command"].(string); ok {
			if shouldDropHookCommand(cmdStr, stripVrn, seenVrn) {
				changed = true
				continue
			}
		}
		if nested, ok := obj["hooks"].([]any); ok {
			kept := make([]any, 0, len(nested))
			subChanged := false
			for _, sub := range nested {
				subObj, ok := sub.(map[string]any)
				if ok {
					if cmdStr, ok := subObj["command"].(string); ok && shouldDropHookCommand(cmdStr, stripVrn, seenVrn) {
						subChanged = true
						continue
					}
				}
				kept = append(kept, sub)
			}
			if subChanged {
				changed = true
				if len(kept) == 0 {
					continue
				}
				obj["hooks"] = kept
			}
		}
		out = append(out, obj)
	}
	return out, changed
}

func findLegacyHooksInDoc(doc map[string]any) []string {
	var found []string
	if _, hasLegacyKey := doc[legacyAgyHookGroupKey]; hasLegacyKey {
		found = append(found, legacyAgyHookGroupKey)
	}
	for _, rawGroup := range doc {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			continue
		}
		for _, rawArr := range group {
			arr, ok := rawArr.([]any)
			if !ok {
				continue
			}
			for _, item := range arr {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if cmdStr, ok := obj["command"].(string); ok && isLegacyCtxHookCommand(cmdStr) {
					found = append(found, strings.TrimSpace(cmdStr))
				}
				if nested, ok := obj["hooks"].([]any); ok {
					for _, sub := range nested {
						subObj, ok := sub.(map[string]any)
						if !ok {
							continue
						}
						if cmdStr, ok := subObj["command"].(string); ok && isLegacyCtxHookCommand(cmdStr) {
							found = append(found, strings.TrimSpace(cmdStr))
						}
					}
				}
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	slices.Sort(found)
	return slices.Compact(found)
}
