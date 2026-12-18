package agentcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	ctxHookCommand  = "vrn-agent brief"
	agyHookGroupKey = "vernier"
	agyToolMatcher  = "run_command|edit_file|write_file"
)

type lifecycleHookSpec struct {
	HookKey   string
	EventName string
	Matcher   string
	Timeout   int
}

var lifecycleHookSpecs = []lifecycleHookSpec{
	{HookKey: "SessionStart", EventName: "session_start", Matcher: "", Timeout: 15},
	{HookKey: "UserPromptSubmit", EventName: "before_turn", Matcher: "", Timeout: 15},
	{HookKey: "PreToolUse", EventName: "pre_tool", Matcher: "*", Timeout: 15},
	{HookKey: "PostToolUse", EventName: "post_tool", Matcher: "*", Timeout: 15},
	{HookKey: "Stop", EventName: "stop", Matcher: "", Timeout: 120},
}

var agyLifecycleHookSpecs = []lifecycleHookSpec{
	{HookKey: "SessionStart", EventName: "session_start", Matcher: "", Timeout: 15},
	{HookKey: "PreInvocation", EventName: "before_turn", Matcher: "", Timeout: 15},
	{HookKey: "PreToolUse", EventName: "pre_tool", Matcher: agyToolMatcher, Timeout: 15},
	{HookKey: "PostToolUse", EventName: "post_tool", Matcher: agyToolMatcher, Timeout: 15},
	{HookKey: "Stop", EventName: "stop", Matcher: "", Timeout: 120},
}

func harnessForHooksRel(rel string) string {
	if strings.HasPrefix(rel, ".codex/") {
		return "codex"
	}
	return "agy"
}

func lifecycleHookCommand(harness, eventName string) string {
	return fmt.Sprintf("vrn hook --harness %s --event %s", harness, eventName)
}

func defaultLifecycleHookEntry(harness string, spec lifecycleHookSpec) map[string]any {
	return map[string]any{
		"matcher": spec.Matcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": lifecycleHookCommand(harness, spec.EventName),
				"timeout": spec.Timeout,
			},
		},
	}
}

func defaultAgyLifecycleHookEntry(spec lifecycleHookSpec) map[string]any {
	cmdEntry := map[string]any{
		"type":    "command",
		"command": lifecycleHookCommand("agy", spec.EventName),
		"timeout": spec.Timeout,
	}
	if spec.Matcher == "" {
		return cmdEntry
	}
	return map[string]any{
		"matcher": spec.Matcher,
		"hooks":   []any{cmdEntry},
	}
}

func defaultLifecycleHooksDoc(harness string) map[string]any {
	if harness == "agy" {
		group := make(map[string]any, len(agyLifecycleHookSpecs))
		for _, spec := range agyLifecycleHookSpecs {
			group[spec.HookKey] = []any{defaultAgyLifecycleHookEntry(spec)}
		}
		return map[string]any{
			agyHookGroupKey: group,
		}
	}
	hooksMap := make(map[string]any, len(lifecycleHookSpecs))
	for _, spec := range lifecycleHookSpecs {
		hooksMap[spec.HookKey] = []any{defaultLifecycleHookEntry(harness, spec)}
	}
	return map[string]any{
		"hooks": hooksMap,
	}
}

func hookArrayHasCtxEvent(arr []any, harness, eventName string) bool {
	wantCmd := lifecycleHookCommand(harness, eventName)
	for _, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if cmdStr, ok := obj["command"].(string); ok && (strings.TrimSpace(cmdStr) == wantCmd || hasCtxHookEvent(cmdStr, eventName)) {
			return true
		}
		if nested, ok := obj["hooks"].([]any); ok {
			for _, sub := range nested {
				subObj, ok := sub.(map[string]any)
				if !ok {
					continue
				}
				if cmdStr, ok := subObj["command"].(string); ok && (strings.TrimSpace(cmdStr) == wantCmd || hasCtxHookEvent(cmdStr, eventName)) {
					return true
				}
			}
		}
	}
	return false
}

func hasCtxHookEvent(cmd, eventName string) bool {
	fields := strings.Fields(cmd)
	isCtxHook := false
	for i, f := range fields {
		base := filepath.Base(f)
		if base == "vrn" && i+1 < len(fields) && fields[i+1] == "hook" {
			isCtxHook = true
			break
		}
		if base == "vrn-agent" && i+1 < len(fields) && fields[i+1] == "hook" {
			isCtxHook = true
			break
		}
	}
	if !isCtxHook {
		return false
	}
	for i, f := range fields {
		if (f == "--event" || f == "-event") && i+1 < len(fields) && fields[i+1] == eventName {
			return true
		}
		if f == "--event="+eventName || f == "-event="+eventName {
			return true
		}
	}
	return false
}

func agyHookArrayHasValidEvent(arr []any, spec lifecycleHookSpec) bool {
	wantCmd := lifecycleHookCommand("agy", spec.EventName)
	for _, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if spec.Matcher == "" {
			if cmdStr, ok := obj["command"].(string); ok && (strings.TrimSpace(cmdStr) == wantCmd || hasCtxHookEvent(cmdStr, spec.EventName)) {
				return true
			}
			continue
		}
		if nested, ok := obj["hooks"].([]any); ok {
			for _, sub := range nested {
				subObj, ok := sub.(map[string]any)
				if !ok {
					continue
				}
				if cmdStr, ok := subObj["command"].(string); ok && (strings.TrimSpace(cmdStr) == wantCmd || hasCtxHookEvent(cmdStr, spec.EventName)) {
					return true
				}
			}
		}
	}
	return false
}

func isKnownLifecycleKey(specs []lifecycleHookSpec, key string) bool {
	for _, spec := range specs {
		if spec.HookKey == key {
			return true
		}
	}
	return false
}

func cleanHookGroupEvents(group map[string]any, specs []lifecycleHookSpec, stripVrn bool) bool {
	changed := false
	for evKey, rawArr := range group {
		arr, ok := rawArr.([]any)
		if !ok {
			continue
		}
		cleaned, pruned := pruneAndDedupHookArray(arr, stripVrn)
		if !pruned {
			continue
		}
		changed = true
		if len(cleaned) == 0 && !isKnownLifecycleKey(specs, evKey) {
			delete(group, evKey)
		} else {
			group[evKey] = cleaned
		}
	}
	return changed
}

func mergeAgyHooksDoc(rel string, doc map[string]any) (bool, error) {
	if _, _, err := inspectHooksDoc(doc); err != nil {
		return false, fmt.Errorf("%s: %w", rel, err)
	}
	if _, _, _, err := inspectAgyHooksDoc(doc); err != nil {
		return false, fmt.Errorf("%s: %w", rel, err)
	}

	changed := false

	// Remove legacy top-level "ctx-next" namespace completely.
	if _, exists := doc[legacyAgyHookGroupKey]; exists {
		delete(doc, legacyAgyHookGroupKey)
		changed = true
	}

	// Migrate legacy {"hooks": {...}} wrapper: strip legacy ctx/vrn hooks while keeping user hooks.
	if rawLegacy, exists := doc["hooks"]; exists && rawLegacy != nil {
		legacyMap, ok := rawLegacy.(map[string]any)
		if !ok {
			return false, fmt.Errorf("%s: поле hooks должно быть JSON-объектом", rel)
		}
		for evKey, rawArr := range legacyMap {
			arr, ok := rawArr.([]any)
			if !ok {
				return false, fmt.Errorf("%s: поле hooks.%s должно быть массивом", rel, evKey)
			}
			cleaned, pruned := pruneAndDedupHookArray(arr, true)
			if pruned {
				changed = true
				if len(cleaned) == 0 {
					delete(legacyMap, evKey)
				} else {
					legacyMap[evKey] = cleaned
				}
			}
		}
		if len(legacyMap) == 0 {
			delete(doc, "hooks")
			changed = true
		}
	}

	// Strip legacy ctx hook commands inside any other custom top-level groups while keeping user hooks.
	for topKey, rawVal := range doc {
		if topKey == agyHookGroupKey || topKey == "hooks" {
			continue
		}
		otherGroup, ok := rawVal.(map[string]any)
		if !ok {
			continue
		}
		if cleanHookGroupEvents(otherGroup, nil, false) {
			changed = true
		}
	}

	group, ok := doc[agyHookGroupKey].(map[string]any)
	if !ok || group == nil {
		group = map[string]any{}
		doc[agyHookGroupKey] = group
		changed = true
	}
	if cleanHookGroupEvents(group, agyLifecycleHookSpecs, false) {
		changed = true
	}

	for _, spec := range agyLifecycleHookSpecs {
		var arr []any
		if existing, exists := group[spec.HookKey]; exists && existing != nil {
			cast, ok := existing.([]any)
			if !ok {
				return false, fmt.Errorf("%s: поле %s.%s должно быть массивом", rel, agyHookGroupKey, spec.HookKey)
			}
			arr = cast
		}
		if agyHookArrayHasValidEvent(arr, spec) {
			continue
		}
		group[spec.HookKey] = append(arr, defaultAgyLifecycleHookEntry(spec))
		changed = true
	}

	return changed, nil
}

func mergeCodexHooksDoc(rel, harness string, doc map[string]any) (bool, error) {
	if _, _, err := inspectHooksDoc(doc); err != nil {
		return false, fmt.Errorf("%s: %w", rel, err)
	}
	changed := false
	if _, exists := doc[legacyAgyHookGroupKey]; exists {
		delete(doc, legacyAgyHookGroupKey)
		changed = true
	}

	hooksMap, ok := doc["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		hooksMap = map[string]any{}
		doc["hooks"] = hooksMap
		changed = true
	}
	if cleanHookGroupEvents(hooksMap, lifecycleHookSpecs, false) {
		changed = true
	}

	for _, spec := range lifecycleHookSpecs {
		var arr []any
		if existing, exists := hooksMap[spec.HookKey]; exists && existing != nil {
			cast, ok := existing.([]any)
			if !ok {
				return false, fmt.Errorf("%s: поле hooks.%s должно быть массивом", rel, spec.HookKey)
			}
			arr = cast
		}
		if hookArrayHasCtxEvent(arr, harness, spec.EventName) {
			continue
		}
		hooksMap[spec.HookKey] = append(arr, defaultLifecycleHookEntry(harness, spec))
		changed = true
	}
	return changed, nil
}

func planOrMergeHooksFile(root, rel string, dryRun bool) (initAction, error) {
	full, err := ensureSafePath(root, rel)
	if err != nil {
		return initAction{}, err
	}
	harness := harnessForHooksRel(rel)
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		raw, err := marshalPrettyJSON(defaultLifecycleHooksDoc(harness))
		if err != nil {
			return initAction{}, err
		}
		if !dryRun {
			if err := atomicWriteFile(full, raw, 0o644); err != nil {
				return initAction{}, err
			}
		}
		return initAction{Path: rel, Action: "create"}, nil
	}
	if err != nil {
		return initAction{}, err
	}
	if !info.Mode().IsRegular() {
		return initAction{Path: rel, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	}

	raw, err := os.ReadFile(full)
	if err != nil {
		return initAction{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return initAction{}, fmt.Errorf("%s: некорректный JSON, файл не изменён", rel)
	}

	var changed bool
	if harness == "agy" {
		changed, err = mergeAgyHooksDoc(rel, doc)
	} else {
		changed, err = mergeCodexHooksDoc(rel, harness, doc)
	}
	if err != nil {
		return initAction{}, err
	}
	if !changed {
		return initAction{Path: rel, Action: "unchanged"}, nil
	}

	merged, err := marshalPrettyJSON(doc)
	if err != nil {
		return initAction{}, err
	}
	if !dryRun {
		if err := atomicWriteFile(full, merged, 0o644); err != nil {
			return initAction{}, err
		}
	}
	return initAction{Path: rel, Action: "merge"}, nil
}

func inspectAgyHooksDoc(doc map[string]any) ([]string, []string, bool, error) {
	rawGroup, exists := doc[agyHookGroupKey]
	if !exists {
		return nil, nil, false, nil
	}
	group, ok := rawGroup.(map[string]any)
	if !ok {
		return nil, nil, false, fmt.Errorf("поле %s должно быть JSON-объектом", agyHookGroupKey)
	}
	var events []string
	var commands []string
	for event, val := range group {
		arr, ok := val.([]any)
		if !ok {
			return nil, nil, true, fmt.Errorf("поле %s.%s должно быть массивом", agyHookGroupKey, event)
		}
		foundInEvent := false
		for _, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cmdStr, ok := obj["command"].(string); ok && hasCtxAgentCommand(cmdStr) {
				commands = append(commands, cmdStr)
				foundInEvent = true
			}
			if nested, ok := obj["hooks"].([]any); ok {
				for _, sub := range nested {
					subObj, ok := sub.(map[string]any)
					if !ok {
						continue
					}
					if cmdStr, ok := subObj["command"].(string); ok && hasCtxAgentCommand(cmdStr) {
						commands = append(commands, cmdStr)
						foundInEvent = true
					}
				}
			}
		}
		if foundInEvent {
			events = append(events, event)
		}
	}
	slices.Sort(events)
	slices.Sort(commands)
	return events, commands, true, nil
}

func inspectHooksDoc(doc map[string]any) ([]string, []string, error) {
	rawHooks, exists := doc["hooks"]
	if !exists {
		return nil, nil, nil
	}
	hooksMap, ok := rawHooks.(map[string]any)
	if !ok {
		return nil, nil, errors.New("поле hooks должно быть JSON-объектом")
	}
	var events []string
	var commands []string
	for event, val := range hooksMap {
		arr, ok := val.([]any)
		if !ok {
			return nil, nil, fmt.Errorf("поле hooks.%s должно быть массивом", event)
		}
		foundInEvent := false
		for _, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cmdStr, ok := obj["command"].(string); ok && hasCtxAgentCommand(cmdStr) {
				commands = append(commands, cmdStr)
				foundInEvent = true
			}
			if nested, ok := obj["hooks"].([]any); ok {
				for _, sub := range nested {
					subObj, ok := sub.(map[string]any)
					if !ok {
						continue
					}
					if cmdStr, ok := subObj["command"].(string); ok && hasCtxAgentCommand(cmdStr) {
						commands = append(commands, cmdStr)
						foundInEvent = true
					}
				}
			}
		}
		if foundInEvent {
			events = append(events, event)
		}
	}
	slices.Sort(events)
	slices.Sort(commands)
	return events, commands, nil
}

func hasCtxAgentCommand(cmd string) bool {
	fields := strings.Fields(cmd)
	for i, f := range fields {
		base := filepath.Base(f)
		if base == "vrn-agent" {
			return true
		}
		if base == "vrn" && i+1 < len(fields) && (fields[i+1] == "agent" || fields[i+1] == "hook") {
			return true
		}
	}
	return false
}
