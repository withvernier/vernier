package desk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/renameio/v2"

	"vernier/skills"
)

const (
	onboardingCodexRulesBegin = "# BEGIN vrn-agent managed rules"
	onboardingCodexRulesEnd   = "# END vrn-agent managed rules"
	onboardingSetupManifest   = ".vernier/setup-state.json"
)

type onboardingSkillTarget struct {
	env      string
	kind     string
	relPath  string
	fullPath string
	content  []byte
	isRules  bool
}

type onboardingSetupManifestDoc struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

func syncOnboardingSkillFiles(homeDir string, force bool) ([]OnboardingWrittenFile, int, int, error) {
	targets, err := buildOnboardingSkillTargets(homeDir)
	if err != nil {
		return nil, 0, 0, err
	}
	manifestPath, err := ensureSafeOnboardingPath(homeDir, onboardingSetupManifest)
	if err != nil {
		return nil, 0, 0, err
	}
	prevManifest, err := loadOnboardingSetupManifest(manifestPath)
	if err != nil {
		return nil, 0, 0, err
	}
	nextManifest := make(map[string]string, len(targets))
	writtenFiles := make([]OnboardingWrittenFile, 0, len(targets))
	writtenCount := 0
	driftedCount := 0

	for _, t := range targets {
		rep, recSHA, applyErr := applyOnboardingSkillTarget(t, prevManifest[t.relPath], force)
		if applyErr != nil {
			return nil, 0, 0, applyErr
		}
		if recSHA != "" {
			nextManifest[t.relPath] = recSHA
		}
		switch rep.Status {
		case "installed", "upgraded", "updated":
			writtenCount++
		case "drifted":
			driftedCount++
		}
		writtenFiles = append(writtenFiles, rep)
	}
	if err := saveOnboardingSetupManifest(manifestPath, nextManifest); err != nil {
		return nil, 0, 0, err
	}
	return writtenFiles, writtenCount, driftedCount, nil
}

func buildOnboardingSkillTargets(home string) ([]onboardingSkillTarget, error) {
	relFiles, err := skills.ListSkillFiles()
	if err != nil {
		return nil, err
	}
	assets := make(map[string][]byte, len(relFiles))
	for _, rel := range relFiles {
		raw, rerr := skills.ReadFile("vernier/" + rel)
		if rerr != nil {
			return nil, rerr
		}
		assets[rel] = raw
	}

	var targets []onboardingSkillTarget
	for _, rel := range relFiles {
		if onboardingIncludeMarkdownAsset(rel) {
			targets = append(targets, onboardingSkillTarget{
				env: "agy", kind: onboardingSkillKind(rel),
				relPath: ".gemini/config/skills/vernier/" + rel, content: assets[rel],
			})
			targets = append(targets, onboardingSkillTarget{
				env: "claude", kind: onboardingSkillKind(rel),
				relPath: ".claude/skills/vernier/" + rel, content: assets[rel],
			})
		}
		targets = append(targets, onboardingSkillTarget{
			env: "codex", kind: onboardingSkillKind(rel),
			relPath: ".codex/skills/vernier/" + rel, content: assets[rel],
		})
	}
	targets = append(targets, onboardingSkillTarget{
		env: "codex", kind: "rules",
		relPath: ".codex/rules/vrn.rules", content: onboardingCodexRulesBlock(home), isRules: true,
	})
	for i := range targets {
		full, serr := ensureSafeOnboardingPath(home, targets[i].relPath)
		if serr != nil {
			return nil, serr
		}
		targets[i].fullPath = full
	}
	return targets, nil
}

func inspectOnboardingSkills(home string, detectedTools map[string]bool) (OnboardingSkillsStatus, error) {
	sha, _ := skills.SkillSHA256()
	out := OnboardingSkillsStatus{
		Status:         "missing",
		EmbeddedSHA256: sha,
		Tools:          make([]OnboardingSkillToolStatus, 0, 3),
	}
	if strings.TrimSpace(home) == "" {
		return out, nil
	}
	targets, err := buildOnboardingSkillTargets(home)
	if err != nil {
		return out, err
	}
	paths := map[string]string{
		"codex":  filepath.Join(home, ".codex", "skills", "vernier"),
		"claude": filepath.Join(home, ".claude", "skills", "vernier"),
		"agy":    filepath.Join(home, ".gemini", "config", "skills", "vernier"),
	}
	byTool := make(map[string]*OnboardingSkillToolStatus, 3)
	for _, name := range []string{"codex", "claude", "agy"} {
		byTool[name] = &OnboardingSkillToolStatus{
			Tool: name, Status: "missing", ToolDetected: detectedTools[name], Path: paths[name],
		}
	}
	for _, t := range targets {
		inspectOnboardingSkillTarget(byTool[t.env], t)
	}

	coreInstalled := true
	anyDrifted := false
	for _, name := range []string{"codex", "claude", "agy"} {
		item := byTool[name]
		finalizeOnboardingToolStatus(item)
		out.Tools = append(out.Tools, *item)
		required := name == "codex" || name == "agy" || item.ToolDetected || item.Installed
		if required && !item.Installed {
			coreInstalled = false
		}
		if required && item.Drifted {
			anyDrifted = true
		}
	}
	out.SkillsInstalled = coreInstalled
	out.SkillsDrifted = anyDrifted
	switch {
	case !coreInstalled:
		out.Status = "missing"
	case anyDrifted:
		out.Status = "drifted"
	default:
		out.Status = "fresh"
	}
	return out, nil
}

func inspectOnboardingSkillTarget(info *OnboardingSkillToolStatus, t onboardingSkillTarget) {
	if info == nil {
		return
	}
	info.FilesTotal++
	st, err := os.Lstat(t.fullPath)
	if errors.Is(err, os.ErrNotExist) {
		info.FilesMissing++
		if t.isRules {
			v := false
			info.RulesOK = &v
		}
		return
	}
	if err != nil || !st.Mode().IsRegular() {
		info.FilesDrifted++
		if t.isRules {
			v := false
			info.RulesOK = &v
		}
		return
	}
	raw, err := os.ReadFile(t.fullPath)
	if err != nil {
		info.FilesDrifted++
		return
	}
	if t.isRules {
		status, _, _ := evaluateOnboardingCodexRules(raw, t.content)
		ok := status == "up_to_date"
		info.RulesOK = &ok
		if ok {
			info.FilesFresh++
		} else {
			info.FilesDrifted++
		}
		return
	}
	if onboardingSHA256(raw) == onboardingSHA256(t.content) {
		info.FilesFresh++
	} else {
		info.FilesDrifted++
	}
}

func finalizeOnboardingToolStatus(info *OnboardingSkillToolStatus) {
	if info.FilesTotal == 0 {
		info.Status = "missing"
		return
	}
	if info.FilesFresh == info.FilesTotal && info.FilesDrifted == 0 && info.FilesMissing == 0 {
		info.Installed = true
		info.Drifted = false
		info.Status = "fresh"
		return
	}
	if info.FilesMissing == info.FilesTotal {
		info.Installed = false
		info.Drifted = false
		info.Status = "missing"
		return
	}
	info.Installed = info.FilesFresh > 0 || info.FilesDrifted > 0
	info.Drifted = true
	info.Status = "drifted"
}

func applyOnboardingSkillTarget(t onboardingSkillTarget, lastSHA string, force bool) (OnboardingWrittenFile, string, error) {
	expectedSHA := onboardingSHA256(t.content)
	info, err := os.Lstat(t.fullPath)
	if errors.Is(err, os.ErrNotExist) {
		if err := atomicWriteOnboardingFile(t.fullPath, t.content, 0o644); err != nil {
			return OnboardingWrittenFile{}, "", err
		}
		return OnboardingWrittenFile{Env: t.env, Kind: t.kind, Path: t.fullPath, Status: "installed"}, expectedSHA, nil
	}
	if err != nil {
		return OnboardingWrittenFile{}, lastSHA, err
	}
	if !info.Mode().IsRegular() {
		return OnboardingWrittenFile{}, lastSHA, problem(fmt.Sprintf("%s: путь занят не обычным файлом", t.fullPath))
	}
	existing, err := os.ReadFile(t.fullPath)
	if err != nil {
		return OnboardingWrittenFile{}, lastSHA, err
	}
	actualSHA := onboardingSHA256(existing)
	nextContent := t.content
	upToDate := actualSHA == expectedSHA
	if t.isRules {
		status, sha, merged := evaluateOnboardingCodexRules(existing, t.content)
		actualSHA = sha
		upToDate = status == "up_to_date"
		nextContent = merged
	}
	if upToDate {
		return OnboardingWrittenFile{Env: t.env, Kind: t.kind, Path: t.fullPath, Status: "up_to_date"}, expectedSHA, nil
	}
	if !force && lastSHA != "" && actualSHA == lastSHA {
		if err := atomicWriteOnboardingFile(t.fullPath, nextContent, 0o644); err != nil {
			return OnboardingWrittenFile{}, lastSHA, err
		}
		return OnboardingWrittenFile{Env: t.env, Kind: t.kind, Path: t.fullPath, Status: "upgraded"}, expectedSHA, nil
	}
	if !force {
		return OnboardingWrittenFile{
			Env: t.env, Kind: t.kind, Path: t.fullPath, Status: "drifted", LocalConflict: true,
			Hint: "Файл изменён локально; передайте force=true для перезаписи встроенной версией.",
		}, lastSHA, nil
	}
	if err := atomicWriteOnboardingFile(t.fullPath, nextContent, 0o644); err != nil {
		return OnboardingWrittenFile{}, lastSHA, err
	}
	return OnboardingWrittenFile{Env: t.env, Kind: t.kind, Path: t.fullPath, Status: "updated"}, expectedSHA, nil
}

func onboardingIncludeMarkdownAsset(rel string) bool {
	return rel == "SKILL.md" ||
		(strings.HasPrefix(rel, "references/") && strings.HasSuffix(rel, ".md")) ||
		(strings.HasPrefix(rel, "recipes/") && strings.HasSuffix(rel, ".md"))
}

func onboardingSkillKind(rel string) string {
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

func onboardingCodexRulesBlock(home string) []byte {
	var b strings.Builder
	b.WriteString(onboardingCodexRulesBegin + "\n")
	b.WriteString("# Managed by ctx: allow non-interactive vrn agent commands without confirmation\n")
	b.WriteString(`prefix_rule(pattern=["vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn", "agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localVrn := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q, \"agent\"], decision=\"allow\")\n", localVrn)
	}
	b.WriteString(`prefix_rule(pattern=["vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn-agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localAgent := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn-agent"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q], decision=\"allow\")\n", localAgent)
	}
	b.WriteString(onboardingCodexRulesEnd + "\n")
	return []byte(b.String())
}

func evaluateOnboardingCodexRules(existing, managedBlock []byte) (string, string, []byte) {
	expectedSHA := onboardingSHA256(managedBlock)
	text := string(existing)
	beginIdx := strings.Index(text, onboardingCodexRulesBegin)
	endIdx := strings.Index(text, onboardingCodexRulesEnd)
	if beginIdx >= 0 && endIdx > beginIdx {
		endLineEnd := endIdx + len(onboardingCodexRulesEnd)
		if endLineEnd < len(text) && text[endLineEnd] == '\r' {
			endLineEnd++
		}
		if endLineEnd < len(text) && text[endLineEnd] == '\n' {
			endLineEnd++
		}
		cur := []byte(text[beginIdx:endLineEnd])
		actualSHA := onboardingSHA256(cur)
		if actualSHA == expectedSHA {
			return "up_to_date", actualSHA, existing
		}
		var out bytes.Buffer
		out.WriteString(text[:beginIdx])
		out.Write(managedBlock)
		out.WriteString(text[endLineEnd:])
		return "drifted", actualSHA, out.Bytes()
	}
	actualSHA := onboardingSHA256(existing)
	if actualSHA == expectedSHA {
		return "up_to_date", actualSHA, existing
	}
	var preserved []string
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "prefix_rule(") && !strings.Contains(trimmed, "vrn-agent") && !strings.Contains(trimmed, `"vrn", "agent"`) {
			preserved = append(preserved, line)
		}
	}
	var out bytes.Buffer
	out.Write(managedBlock)
	if len(preserved) > 0 {
		out.WriteByte('\n')
		for _, line := range preserved {
			out.WriteString(line + "\n")
		}
	}
	return "drifted", actualSHA, out.Bytes()
}

func loadOnboardingSetupManifest(path string) (map[string]string, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: путь manifest занят не обычным файлом", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc onboardingSetupManifestDoc
	if err := json.Unmarshal(bytes.TrimSpace(raw), &doc); err == nil && doc.Files != nil {
		return doc.Files, nil
	}
	return map[string]string{}, nil
}

func saveOnboardingSetupManifest(path string, files map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(onboardingSetupManifestDoc{Version: 1, Files: files}, "", "  ")
	if err != nil {
		return err
	}
	return renameio.WriteFile(path, append(raw, '\n'), 0o600)
}
