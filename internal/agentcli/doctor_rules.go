package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/codexrules"
)

const legacyHooksError = "обнаружены устаревшие записи хуков (ctx-next / ctx hook); выполните vrn init --git-hooks"
const legacyHooksRemediationHint = "выполните vrn init --git-hooks для очистки устаревших записей хуков"

func checkHooks(repoRoot string) (object, bool) {
	agyCheck, agyOK := inspectHookFile(repoRoot, ".agents/hooks.json")
	codexCheck, codexOK := inspectHookFile(repoRoot, ".codex/hooks.json")
	gitHooksCheck := inspectGitHooks(repoRoot)
	gitHooksOK, _ := gitHooksCheck["ok"].(bool)
	ok := agyOK && codexOK && gitHooksOK
	res := object{
		"ok": ok,
		"files": object{
			"agy":   agyCheck,
			"codex": codexCheck,
		},
		"git_hooks": gitHooksCheck,
	}
	var legacyAll []string
	for _, item := range []object{agyCheck, codexCheck} {
		if found, has := item["legacy_hooks"].([]string); has {
			legacyAll = append(legacyAll, found...)
		}
	}
	if len(legacyAll) > 0 {
		slices.Sort(legacyAll)
		res["legacy_hooks"] = slices.Compact(legacyAll)
		res["hint"] = legacyHooksRemediationHint
	}
	if !ok {
		if len(legacyAll) > 0 {
			res["error"] = legacyHooksError
		} else if !gitHooksOK && agyOK && codexOK {
			res["error"] = "git-хуки Vernier (pre-commit / pre-push) не установлены; выполните vrn init --git-hooks"
		} else {
			res["error"] = "хуки ctx не настроены полностью или содержат ошибки; выполните vrn init --git-hooks"
		}
	}
	return res, ok
}

func inspectHookFile(repoRoot, rel string) (object, bool) {
	full, err := ensureSafePath(repoRoot, rel)
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return object{"path": rel, "ok": false, "status": "missing", "error": "файл не найден"}, false
	}
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	if !info.Mode().IsRegular() {
		return object{"path": rel, "ok": false, "status": "error", "error": "ожидался обычный файл"}, false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return object{"path": rel, "ok": false, "status": "invalid_json", "error": "некорректный JSON"}, false
	}

	return hookLifecycleReport(rel, doc)
}

func hookLifecycleReport(rel string, doc map[string]any) (object, bool) {
	native := harnessForHooksRel(rel) == "agy"
	group, specs := "hooks", lifecycleHookSpecs
	incomplete := "настроены не все 5 событий жизненного цикла хуков; выполните vrn init"
	if native {
		group, specs = agyHookGroupKey, agyLifecycleHookSpecs
		incomplete = "настроены не все 5 событий нативного жизненного цикла Antigravity (включая PreInvocation и PreToolUse); выполните vrn init"
	}

	events, cmds, present, err := inspectHookGroup(doc, group)
	if err != nil {
		return object{"path": rel, "ok": false, "status": "invalid_schema", "error": err.Error()}, false
	}
	rep := object{"path": rel, "ok": false}
	legacy := findLegacyHooksInDoc(doc)
	if len(legacy) > 0 {
		rep["legacy_hooks"], rep["hint"] = legacy, legacyHooksRemediationHint
	}
	// Only a missing native group can be diagnosed as the old hooks schema.
	if native && !present {
		_, oldCmds, err := inspectHooksDoc(doc)
		if err != nil {
			return object{"path": rel, "ok": false, "status": "invalid_schema", "error": err.Error()}, false
		}
		if len(oldCmds) > 0 {
			rep["status"], rep["error"] = "legacy_schema", "устаревшая схема .agents/hooks.json (hooks вместо vernier с PreInvocation и PreToolUse); выполните vrn init"
			return rep, false
		}
	}
	if len(cmds) == 0 {
		switch {
		case native && present:
			rep["status"], rep["error"] = "missing_vrn_hook", "нет записи хука vrn в секции vernier"
		case len(legacy) > 0:
			rep["status"], rep["error"] = "legacy_hooks", legacyHooksError
		case native:
			rep["status"], rep["error"] = "missing_vrn_hook", "нет нативной секции vernier в .agents/hooks.json; выполните vrn init"
		default:
			rep["status"], rep["error"] = "missing_ctx_hook", "нет записи хука ctx"
		}
		return rep, false
	}

	rep["events"], rep["commands"] = events, cmds
	if native {
		rep["schema"] = "agy_native"
	}
	var missing []string
	for _, spec := range specs {
		if !slices.Contains(events, spec.HookKey) {
			missing = append(missing, spec.HookKey)
		}
	}
	if len(missing) > 0 {
		rep["status"], rep["error"] = "incomplete_lifecycle", incomplete
		rep["missing_events"] = missing
		return rep, false
	}
	rep["full_lifecycle"] = true
	if len(legacy) > 0 {
		rep["status"], rep["error"] = "legacy_hooks", legacyHooksError
		return rep, false
	}
	rep["ok"], rep["status"] = true, "ok"
	return rep, true
}

func inspectGitHooks(repoRoot string) object {
	hooksDir, err := resolveGitHooksDir(context.Background(), repoRoot)
	if err != nil {
		hooksDir = filepath.Join(repoRoot, ".git", "hooks")
	}
	preCommitObj, preCommitOK := inspectSingleGitHook(hooksDir, "pre-commit", "pre_commit")
	prePushObj, prePushOK := inspectSingleGitHook(hooksDir, "pre-push", "pre_push")

	ok := preCommitOK && prePushOK
	status := "ok"
	if !preCommitOK && !prePushOK {
		status = "missing"
	} else if !ok {
		status = "incomplete"
	}
	res := object{
		"ok":         ok,
		"status":     status,
		"pre_commit": preCommitObj,
		"pre_push":   prePushObj,
	}
	if !ok {
		res["hint"] = "выполните vrn init --git-hooks для установки защиты main"
	}
	return res
}

func inspectSingleGitHook(hooksDir, hookName, event string) (object, bool) {
	rel := ".git/hooks/" + hookName
	full, err := ensureSafePath(hooksDir, hookName)
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return object{"path": rel, "ok": false, "status": "missing"}, false
	}
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	if !info.Mode().IsRegular() {
		return object{"path": rel, "ok": false, "status": "error", "error": "ожидался обычный файл"}, false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return object{"path": rel, "ok": false, "status": "error", "error": err.Error()}, false
	}
	text := string(raw)
	hasManaged := strings.Contains(text, gitHookBeginMarker) && strings.Contains(text, "--harness git") && strings.Contains(text, event)
	if !hasManaged {
		return object{"path": rel, "ok": false, "status": "missing_ctx_hook"}, false
	}
	if info.Mode()&0o111 == 0 {
		return object{"path": rel, "ok": false, "status": "not_executable"}, false
	}
	return object{"path": rel, "ok": true, "status": "ok"}, true
}

func checkCodexRulesAndSkills(home string) (object, bool) {
	if strings.TrimSpace(home) == "" {
		return object{"ok": false, "error": "не удалось определить домашний каталог"}, false
	}
	targets, err := loadSetupTargets(home)
	if err != nil {
		return object{"ok": false, "error": err.Error()}, false
	}

	var rulesObj object
	rulesOK := false
	skillsList := make([]object, 0, len(targets))
	skillsOK := true

	for _, t := range targets {
		expectedSHA := sha256Hex(t.Content)
		if t.IsRules {
			rulesObj, rulesOK = inspectCodexRulesTarget(t, expectedSHA)
			continue
		}
		item, itemOK := inspectCodexSkillTarget(t, expectedSHA)
		if !itemOK {
			skillsOK = false
		}
		skillsList = append(skillsList, item)
	}

	ok := rulesOK && skillsOK
	res := object{
		"ok":     ok,
		"rules":  rulesObj,
		"skills": skillsList,
	}
	if !ok {
		res["error"] = "правила Codex или навыки agy/codex отсутствуют либо разошлись со встроенным эталоном"
	}
	return res, ok
}

func inspectCodexRulesTarget(t setupTarget, expectedSHA string) (object, bool) {
	info, statErr := os.Lstat(t.FullPath)
	if errors.Is(statErr, os.ErrNotExist) {
		return object{
			"path":             t.FullPath,
			"ok":               false,
			"status":           "missing",
			"allows_ctx_agent": false,
			"expected_sha256":  expectedSHA,
			"error":            "файл правил Codex не найден; выполните vrn-agent setup",
		}, false
	}
	if statErr != nil || !info.Mode().IsRegular() {
		return object{
			"path":             t.FullPath,
			"ok":               false,
			"status":           "error",
			"allows_ctx_agent": false,
			"expected_sha256":  expectedSHA,
			"error":            "недоступный или небезопасный файл правил Codex",
		}, false
	}
	raw, readErr := os.ReadFile(t.FullPath)
	if readErr != nil {
		return object{
			"path":             t.FullPath,
			"ok":               false,
			"status":           "error",
			"allows_ctx_agent": false,
			"expected_sha256":  expectedSHA,
			"error":            readErr.Error(),
		}, false
	}
	allows := codexRulesAllowsCtxAgent(raw)
	allowsBare := codexRulesAllowsBareCtx(raw)
	evalStatus, actualSHA, _ := codexrules.Evaluate(raw, t.Content)
	status := "ok"
	if allowsBare {
		status = "allows_bare_ctx"
	} else if !allows {
		status = "missing_ctx_rule"
	} else if evalStatus == "drifted" {
		status = "drifted"
	}
	rulesOK := allows && !allowsBare && evalStatus == "up_to_date"
	rulesObj := object{
		"path":             t.FullPath,
		"ok":               rulesOK,
		"status":           status,
		"allows_ctx_agent": allows,
		"allows_bare_ctx":  allowsBare,
		"expected_sha256":  expectedSHA,
		"actual_sha256":    actualSHA,
	}
	if allowsBare {
		rulesObj["error"] = `vrn.rules разрешает голый "vrn" без "agent"; оставьте allow только для "vrn agent"`
	}
	return rulesObj, rulesOK
}

func inspectCodexSkillTarget(t setupTarget, expectedSHA string) (object, bool) {
	info, statErr := os.Lstat(t.FullPath)
	if errors.Is(statErr, os.ErrNotExist) {
		return object{
			"env":             t.Env,
			"kind":            t.Kind,
			"path":            t.FullPath,
			"ok":              false,
			"status":          "missing",
			"expected_sha256": expectedSHA,
		}, false
	}
	if statErr != nil || !info.Mode().IsRegular() {
		return object{
			"env":             t.Env,
			"kind":            t.Kind,
			"path":            t.FullPath,
			"ok":              false,
			"status":          "error",
			"expected_sha256": expectedSHA,
		}, false
	}
	raw, readErr := os.ReadFile(t.FullPath)
	if readErr != nil {
		return object{
			"env":             t.Env,
			"kind":            t.Kind,
			"path":            t.FullPath,
			"ok":              false,
			"status":          "error",
			"expected_sha256": expectedSHA,
		}, false
	}
	actualSHA := sha256Hex(raw)
	matched := actualSHA == expectedSHA
	status := "ok"
	if !matched {
		status = "drifted"
	}
	return object{
		"env":             t.Env,
		"kind":            t.Kind,
		"path":            t.FullPath,
		"ok":              matched,
		"status":          status,
		"expected_sha256": expectedSHA,
		"actual_sha256":   actualSHA,
	}, matched
}

// findDriftedSkillPaths checks installed SKILL.md files under home against the embedded reference
// and returns sorted paths whose status is "drifted". Missing files are ignored.
func findDriftedSkillPaths(home string) []string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	targets, err := loadSetupTargets(home)
	if err != nil {
		return nil
	}
	var drifted []string
	for _, t := range targets {
		if t.IsRules || t.Kind != "skill" {
			continue
		}
		item, ok := inspectCodexSkillTarget(t, sha256Hex(t.Content))
		if ok {
			continue
		}
		if status, _ := item["status"].(string); status == "drifted" {
			if p, _ := item["path"].(string); p != "" {
				drifted = append(drifted, p)
			}
		}
	}
	if len(drifted) == 0 {
		return nil
	}
	slices.Sort(drifted)
	return slices.Compact(drifted)
}
