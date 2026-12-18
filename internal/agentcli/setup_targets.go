package agentcli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/skills"
)

func codexRulesManagedBlock(home string) []byte {
	var b strings.Builder
	b.WriteString(codexRulesBeginMarker + "\n")
	b.WriteString("# Managed by ctx: allow non-interactive vrn agent commands without confirmation\n")
	b.WriteString(`prefix_rule(pattern=["vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn", "agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localCtx := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q, \"agent\"], decision=\"allow\")\n", localCtx)
	}
	b.WriteString(`prefix_rule(pattern=["vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn-agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localAgent := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn-agent"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q], decision=\"allow\")\n", localAgent)
	}
	b.WriteString(codexRulesEndMarker + "\n")
	return []byte(b.String())
}

func skillAssetKind(rel string) string {
	switch {
	case rel == "SKILL.md":
		return "skill"
	case rel == "agents/openai.yaml":
		return "metadata"
	case strings.HasPrefix(rel, "references/"):
		return "reference"
	case strings.HasPrefix(rel, "recipes/"):
		return "recipe"
	default:
		return "asset"
	}
}

func includeAgySkillAsset(rel string) bool {
	if rel == "SKILL.md" {
		return true
	}
	if strings.HasPrefix(rel, "references/") && strings.HasSuffix(rel, ".md") {
		return true
	}
	return strings.HasPrefix(rel, "recipes/") && strings.HasSuffix(rel, ".md")
}

func loadSetupTargets(home string) ([]setupTarget, error) {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}

	relFiles, err := skills.ListSkillFiles()
	if err != nil {
		return nil, fmt.Errorf("не удалось перечислить встроенные файлы навыка: %w", err)
	}

	assets := make(map[string][]byte, len(relFiles))
	for _, rel := range relFiles {
		raw, rerr := skills.ReadFile("vernier/" + rel)
		if rerr != nil {
			return nil, fmt.Errorf("не удалось прочитать встроенный %s: %w", rel, rerr)
		}
		assets[rel] = raw
	}

	var defs []setupTarget

	// 1. AGY: SKILL.md, references/*.md, and recipes/*.md under .gemini/config/skills/vernier/
	for _, rel := range relFiles {
		if !includeAgySkillAsset(rel) {
			continue
		}
		defs = append(defs, setupTarget{
			Env:     "agy",
			Kind:    skillAssetKind(rel),
			RelPath: ".gemini/config/skills/vernier/" + rel,
			Content: assets[rel],
		})
	}

	// 2. Codex: all files (SKILL.md, agents/openai.yaml, references/*.md, recipes/*.md) under .codex/skills/vernier/
	for _, rel := range relFiles {
		defs = append(defs, setupTarget{
			Env:     "codex",
			Kind:    skillAssetKind(rel),
			RelPath: ".codex/skills/vernier/" + rel,
			Content: assets[rel],
		})
	}

	// 3. Codex managed prefix rules.
	defs = append(defs, setupTarget{
		Env:     "codex",
		Kind:    "rules",
		RelPath: ".codex/rules/vrn.rules",
		Content: codexRulesManagedBlock(home),
		IsRules: true,
	})

	for i := range defs {
		full, err := ensureSafePath(home, defs[i].RelPath)
		if err != nil {
			return nil, err
		}
		defs[i].FullPath = full
	}
	return defs, nil
}

func applySetupTarget(t setupTarget, lastInstalledSHA string, dryRun, force, showDiff bool) (setupFileReport, string, error) {
	expectedSHA := sha256Hex(t.Content)
	info, err := os.Lstat(t.FullPath)
	if errors.Is(err, os.ErrNotExist) {
		if !dryRun {
			if err := atomicWriteFile(t.FullPath, t.Content, 0o644); err != nil {
				return setupFileReport{}, "", err
			}
		}
		return setupFileReport{
			Env:            t.Env,
			Kind:           t.Kind,
			Path:           t.FullPath,
			Status:         "installed",
			ExpectedSHA256: expectedSHA,
		}, expectedSHA, nil
	}
	if err != nil {
		return setupFileReport{}, lastInstalledSHA, err
	}
	if !info.Mode().IsRegular() {
		return setupFileReport{}, lastInstalledSHA, fmt.Errorf("%s: путь занят не обычным файлом", t.FullPath)
	}

	existing, err := os.ReadFile(t.FullPath)
	if err != nil {
		return setupFileReport{}, lastInstalledSHA, err
	}

	var actualSHA string
	var upToDate bool
	nextContent := t.Content
	if t.IsRules {
		status, sha, merged := evaluateCodexRules(existing, t.Content)
		actualSHA = sha
		upToDate = status == "up_to_date"
		nextContent = merged
	} else {
		actualSHA = sha256Hex(existing)
		upToDate = actualSHA == expectedSHA
	}
	return reconcileSetupContent(t, existing, nextContent, actualSHA, expectedSHA, upToDate, lastInstalledSHA, dryRun, force, showDiff)
}

func reconcileSetupContent(
	t setupTarget,
	existing, nextContent []byte,
	actualSHA, expectedSHA string,
	upToDate bool,
	lastInstalledSHA string,
	dryRun, force, showDiff bool,
) (setupFileReport, string, error) {
	if upToDate {
		return setupFileReport{
			Env:            t.Env,
			Kind:           t.Kind,
			Path:           t.FullPath,
			Status:         "up_to_date",
			ExpectedSHA256: expectedSHA,
			ActualSHA256:   actualSHA,
		}, expectedSHA, nil
	}
	if !force && lastInstalledSHA != "" && actualSHA == lastInstalledSHA {
		if !dryRun {
			if err := atomicWriteFile(t.FullPath, nextContent, 0o644); err != nil {
				return setupFileReport{}, lastInstalledSHA, err
			}
		}
		return setupFileReport{
			Env:            t.Env,
			Kind:           t.Kind,
			Path:           t.FullPath,
			Status:         "upgraded",
			ExpectedSHA256: expectedSHA,
			ActualSHA256:   actualSHA,
		}, expectedSHA, nil
	}
	if !force {
		rep := setupFileReport{
			Env:            t.Env,
			Kind:           t.Kind,
			Path:           t.FullPath,
			Status:         "drifted",
			ExpectedSHA256: expectedSHA,
			ActualSHA256:   actualSHA,
			LocalConflict:  true,
			Hint:           "файл изменён локально; проверьте отличия (--diff) или перезапишите с --force",
		}
		if showDiff {
			rep.Diff = formatCompactDiff(string(existing), string(nextContent), t.RelPath)
		}
		return rep, lastInstalledSHA, nil
	}
	if !dryRun {
		if err := atomicWriteFile(t.FullPath, nextContent, 0o644); err != nil {
			return setupFileReport{}, lastInstalledSHA, err
		}
	}
	return setupFileReport{
		Env:            t.Env,
		Kind:           t.Kind,
		Path:           t.FullPath,
		Status:         "updated",
		ExpectedSHA256: expectedSHA,
		ActualSHA256:   actualSHA,
	}, expectedSHA, nil
}
