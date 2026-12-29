package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"go.abhg.dev/goldmark/frontmatter"
	"go.yaml.in/yaml/v3"

	"vernier/internal/openspec"
)

func analyzeBrownfield(ctx context.Context, repoRoot string, inGit bool) object {
	catalog, loadErr := openspec.Load(repoRoot)
	return analyzeBrownfieldWithCatalog(ctx, repoRoot, inGit, catalog, loadErr)
}

func analyzeBrownfieldWithCatalog(ctx context.Context, repoRoot string, inGit bool, catalog openspec.Catalog, loadErr error) object {
	hasOpenSpecDir := isDir(filepath.Join(repoRoot, "openspec"))
	hasConfigYAML := isRegularFile(filepath.Join(repoRoot, "openspec/config.yaml"))
	hasArchYAML := isRegularFile(filepath.Join(repoRoot, "openspec/architecture.yaml"))
	hasSpecsDir := isDir(filepath.Join(repoRoot, "openspec/specs"))
	hasADRDir := isDir(filepath.Join(repoRoot, "docs/adr"))

	specCount := countSpecs(filepath.Join(repoRoot, "openspec/specs"))
	adrCount := countADRs(filepath.Join(repoRoot, "docs/adr"))

	openspecValid := loadErr == nil
	if openspecValid {
		specCount = len(catalog.Specs)
		adrCount = len(catalog.ADRs)
	}

	commitCount := 0
	if inGit {
		commitCount = gitCommitCount(ctx, repoRoot)
	}

	codeDirs, languages := scanBrownfieldCode(repoRoot)
	agentConfigs := detectAgentConfigs(repoRoot)

	missing := []string{}
	if !hasOpenSpecDir {
		missing = append(missing, "openspec/")
	}
	if !hasConfigYAML {
		missing = append(missing, "openspec/config.yaml")
	}
	if !hasArchYAML {
		missing = append(missing, "openspec/architecture.yaml")
	}
	if !hasSpecsDir || specCount == 0 {
		missing = append(missing, "openspec/specs/")
	}
	if !hasADRDir || adrCount == 0 {
		missing = append(missing, "docs/adr/")
	}

	ready := openspecValid && hasConfigYAML && len(missing) == 0

	recommendations := []string{}
	if !ready {
		if !hasOpenSpecDir || !hasConfigYAML || !hasArchYAML {
			recommendations = append(recommendations, "Запустите vrn-agent init --dry-run для предпросмотра создания каркаса openspec/ и хуков без изменения файлов, затем выполните vrn-agent init (или vrn-agent init --local-only).")
		}
		if !hasArchYAML && len(codeDirs) > 0 {
			recommendations = append(recommendations, fmt.Sprintf("Опишите обнаруженные директории кода (%s) как компоненты C4 в openspec/architecture.yaml.", strings.Join(codeDirs, ", ")))
		}
		if !hasSpecsDir || specCount == 0 {
			recommendations = append(recommendations, "Зафиксируйте базовые контракты поведения в openspec/specs/<capability>/spec.md с требованиями SHALL/MUST и сценариями WHEN/THEN.")
		}
		if !hasADRDir || adrCount == 0 {
			recommendations = append(recommendations, "Задокументируйте ключевые существующие архитектурные решения в docs/adr/ADR-0001-*.md.")
		}
		if hasOpenSpecDir && !openspecValid {
			recommendations = append(recommendations, fmt.Sprintf("Устраните ошибку валидации OpenSpec (%s) и перепроверьте через vrn-agent spec validate.", loadErr.Error()))
		}
		if len(agentConfigs) > 0 {
			recommendations = append(recommendations, fmt.Sprintf("Обнаружены существующие конфигурации агентов (%s); vrn-agent init выполнит безопасное слияние без удаления пользовательских хуков.", strings.Join(agentConfigs, ", ")))
		}
	}

	res := object{
		"ready":                  ready,
		"has_git":                inGit,
		"commit_count":           commitCount,
		"has_openspec_dir":       hasOpenSpecDir,
		"has_config_yaml":        hasConfigYAML,
		"has_architecture_yaml":  hasArchYAML,
		"has_specs_dir":          hasSpecsDir,
		"spec_count":             specCount,
		"has_adr_dir":            hasADRDir,
		"adr_count":              adrCount,
		"openspec_valid":         openspecValid,
		"code_dirs":              codeDirs,
		"languages":              languages,
		"existing_agent_configs": agentConfigs,
		"missing_artifacts":      missing,
		"recommendations":        recommendations,
	}
	if loadErr != nil {
		res["openspec_error"] = loadErr.Error()
	}
	return res
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func countSpecs(specsDir string) int {
	entries, err := os.ReadDir(specsDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if isRegularFile(filepath.Join(specsDir, e.Name(), "spec.md")) {
			n++
		}
	}
	return n
}

func countADRs(adrDir string) int {
	entries, err := os.ReadDir(adrDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.EqualFold(e.Name(), "README.md") {
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			n++
		}
	}
	return n
}

func gitCommitCount(ctx context.Context, dir string) int {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-list", "--count", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0
	}
	return n
}

func detectAgentConfigs(repoRoot string) []string {
	found := []string{}
	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		if isRegularFile(filepath.Join(repoRoot, rel)) {
			found = append(found, rel)
		}
	}
	if len(found) == 0 {
		for _, dirRel := range []string{".agents", ".codex"} {
			if isDir(filepath.Join(repoRoot, dirRel)) {
				found = append(found, dirRel+"/")
			}
		}
	}
	return found
}

func scanBrownfieldCode(repoRoot string) ([]string, []string) {
	skipTopDirs := map[string]bool{
		".git":         true,
		".agents":      true,
		".codex":       true,
		"openspec":     true,
		"docs":         true,
		"node_modules": true,
		"vendor":       true,
		"bin":          true,
		"tmp":          true,
		"dist":         true,
		"build":        true,
		"output":       true,
	}
	extLang := map[string]string{
		".go":   "go",
		".ts":   "typescript",
		".tsx":  "typescript",
		".js":   "javascript",
		".jsx":  "javascript",
		".mjs":  "javascript",
		".py":   "python",
		".rs":   "rust",
		".java": "java",
		".kt":   "kotlin",
		".rb":   "ruby",
		".php":  "php",
		".cs":   "csharp",
		".cpp":  "cpp",
		".c":    "c",
		".sql":  "sql",
		".sh":   "shell",
	}
	markerLang := map[string]string{
		"go.mod":           "go",
		"package.json":     "javascript",
		"tsconfig.json":    "typescript",
		"pyproject.toml":   "python",
		"requirements.txt": "python",
		"Cargo.toml":       "rust",
		"pom.xml":          "java",
		"build.gradle":     "java",
	}

	langSet := map[string]bool{}
	codeDirSet := map[string]bool{}

	topEntries, err := os.ReadDir(repoRoot)
	if err != nil {
		return []string{}, []string{}
	}

	for _, entry := range topEntries {
		name := entry.Name()
		if !entry.IsDir() {
			if lang, ok := markerLang[name]; ok {
				langSet[lang] = true
			}
			if lang, ok := extLang[strings.ToLower(filepath.Ext(name))]; ok {
				langSet[lang] = true
			}
			continue
		}
		if strings.HasPrefix(name, ".") || skipTopDirs[name] {
			continue
		}

		topPath := filepath.Join(repoRoot, name)
		_ = filepath.WalkDir(topPath, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			rel, rerr := filepath.Rel(topPath, p)
			if rerr != nil {
				return nil
			}
			if d.IsDir() {
				if rel != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == "dist" || d.Name() == "build") {
					return filepath.SkipDir
				}
				if strings.Count(filepath.ToSlash(rel), "/") >= 3 {
					return filepath.SkipDir
				}
				return nil
			}
			if lang, ok := markerLang[d.Name()]; ok {
				langSet[lang] = true
				codeDirSet[name] = true
			}
			if lang, ok := extLang[strings.ToLower(filepath.Ext(d.Name()))]; ok {
				langSet[lang] = true
				codeDirSet[name] = true
			}
			return nil
		})
	}

	codeDirs := make([]string, 0, len(codeDirSet))
	for d := range codeDirSet {
		codeDirs = append(codeDirs, d)
	}
	slices.Sort(codeDirs)

	languages := make([]string, 0, len(langSet))
	for l := range langSet {
		languages = append(languages, l)
	}
	slices.Sort(languages)
	return codeDirs, languages
}

var gardenADRPrefix = regexp.MustCompile(`^(ADR-[0-9]{4})-[a-z0-9]+(-[a-z0-9]+)*\.md$`)

// CheckGarden performs a strictly read-only doc-gardening freshness audit over
// openspec/changes/, docs/adr/, and internal/* coverage in openspec/architecture.yaml.
func CheckGarden(repoRoot string) (object, bool) {
	unarchived := listUnarchivedChanges(repoRoot)
	proposedADRs, adrWarnings, adrRecommendations := inspectGardenADRs(repoRoot)
	recommendations := make([]GardenRecommendation, 0, len(unarchived)+len(adrRecommendations))
	root, err := os.OpenRoot(repoRoot)
	if err == nil {
		defer root.Close()
	}
	archiveCandidates := []string{}
	for _, change := range unarchived {
		rec := recommendChange(root, change)
		if rec.Status == "archive_candidate" {
			archiveCandidates = append(archiveCandidates, change)
		}
		recommendations = append(recommendations, rec)
	}
	recommendations = append(recommendations, adrRecommendations...)
	unmappedPkgs, archOK, archWarnings := listUnmappedInternalPackages(repoRoot)

	warnings := make([]string, 0, len(adrWarnings)+len(archWarnings)+4)
	warnings = append(warnings, adrWarnings...)
	warnings = append(warnings, archWarnings...)
	if len(unarchived) > 0 {
		warnings = append(warnings, fmt.Sprintf("в openspec/changes/ есть %d незаархивированных изменений; проверьте рекомендации по каждому изменению", len(unarchived)))
	}
	if len(archiveCandidates) > 0 {
		warnings = append(warnings, fmt.Sprintf("найдены завершённые изменения (archive_candidate), ожидающие архивации: %s", strings.Join(archiveCandidates, ", ")))
	}
	if len(proposedADRs) > 0 {
		warnings = append(warnings, fmt.Sprintf("найдены ADR в статусе proposed: %s", strings.Join(proposedADRs, ", ")))
	}
	if len(unmappedPkgs) > 0 {
		warnings = append(warnings, fmt.Sprintf("найдены пакеты internal/* вне openspec/architecture.yaml: %s", strings.Join(unmappedPkgs, ", ")))
	}

	ok := archOK && len(proposedADRs) == 0 && len(unmappedPkgs) == 0 && len(archiveCandidates) == 0
	return object{
		"ok":                       ok,
		"unarchived_changes":       unarchived,
		"unarchived_changes_count": len(unarchived),
		"archive_candidates":       archiveCandidates,
		"archive_candidates_count": len(archiveCandidates),
		"proposed_adrs":            proposedADRs,
		"proposed_adrs_count":      len(proposedADRs),
		"unmapped_packages":        unmappedPkgs,
		"unmapped_packages_count":  len(unmappedPkgs),
		"needs_archiving":          len(unarchived) > 0,
		"warnings":                 warnings,
		"recommendations":          recommendations,
	}, ok
}

func listUnarchivedChanges(repoRoot string) []string {
	entries, err := os.ReadDir(filepath.Join(repoRoot, "openspec", "changes"))
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "archive" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

func inspectGardenADRs(repoRoot string) ([]string, []string, []GardenRecommendation) {
	adrDir := filepath.Join(repoRoot, "docs", "adr")
	entries, err := os.ReadDir(adrDir)
	if err != nil {
		return []string{}, nil, nil
	}
	proposed := []string{}
	var warnings []string
	var recommendations []GardenRecommendation
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.EqualFold(e.Name(), "README.md") {
			continue
		}
		m := gardenADRPrefix.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		adrID := m[1]
		source := "docs/adr/" + e.Name()
		raw, rerr := os.ReadFile(filepath.Join(adrDir, e.Name()))
		if rerr != nil {
			warnings = append(warnings, fmt.Sprintf("не удалось прочитать %s: %v", e.Name(), rerr))
			recommendation := recommendADR(adrID, source, "")
			recommendation.Reason = "Файл ADR недоступен для чтения."
			recommendation.NextStep = "Проверьте доступность файла ADR."
			recommendations = append(recommendations, recommendation)
			continue
		}
		status, ok := parseADRFrontmatterStatus(string(raw))
		recommendations = append(recommendations, recommendADR(adrID, source, status))
		if !ok {
			warnings = append(warnings, fmt.Sprintf("не удалось разобрать YAML frontmatter статуса в %s", e.Name()))
			continue
		}
		if strings.EqualFold(status, "proposed") {
			proposed = append(proposed, adrID)
		}
	}
	slices.Sort(proposed)
	return proposed, warnings, recommendations
}

var gardenADRFrontmatterParser = goldmark.New(
	goldmark.WithExtensions(&frontmatter.Extender{
		Formats: []frontmatter.Format{{
			Name:  "YAML",
			Delim: '-',
			Unmarshal: func(raw []byte, dst any) error {
				*dst.(*[]byte) = raw
				return nil
			},
		}},
	}),
).Parser()

func parseADRFrontmatterStatus(body string) (string, bool) {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		return "", false
	}
	pc := parser.NewContext()
	gardenADRFrontmatterParser.Parse(text.NewReader([]byte(norm)), parser.WithContext(pc))
	data := frontmatter.Get(pc)
	var rawYAML []byte
	if data == nil || data.Decode(&rawYAML) != nil {
		return "", false
	}
	end := len("---\n") + len(rawYAML)
	if end > len(norm) || (norm[end:] != "---" && !strings.HasPrefix(norm[end:], "---\n")) {
		return "", false
	}
	var meta struct {
		Status string `yaml:"status"`
	}
	if err := yaml.Unmarshal(rawYAML, &meta); err != nil {
		return "", false
	}
	status := strings.TrimSpace(meta.Status)
	return status, status != ""
}

func listUnmappedInternalPackages(repoRoot string) ([]string, bool, []string) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, "internal"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, true, nil
		}
		return []string{}, false, []string{fmt.Sprintf("не удалось прочитать каталог internal/: %v", err)}
	}
	pkgs := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		pkgs = append(pkgs, "internal/"+e.Name())
	}
	slices.Sort(pkgs)
	if len(pkgs) == 0 {
		return []string{}, true, nil
	}

	raw, err := os.ReadFile(filepath.Join(repoRoot, "openspec", "architecture.yaml"))
	if err != nil {
		return pkgs, false, []string{fmt.Sprintf("не удалось прочитать openspec/architecture.yaml: %v", err)}
	}
	var arch openspec.Architecture
	if err := yaml.Unmarshal(raw, &arch); err != nil {
		return pkgs, false, []string{fmt.Sprintf("не удалось разобрать openspec/architecture.yaml: %v", err)}
	}

	codePrefixes := make([]string, 0, len(arch.Components)*2)
	for _, comp := range arch.Components {
		for _, p := range comp.Code {
			clean := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(p))), "/")
			if clean != "" && clean != "." {
				codePrefixes = append(codePrefixes, clean)
			}
		}
	}

	unmapped := []string{}
	for _, pkg := range pkgs {
		if !isPackageCovered(pkg, codePrefixes) {
			unmapped = append(unmapped, pkg)
		}
	}
	return unmapped, true, nil
}

func isPackageCovered(pkg string, codePrefixes []string) bool {
	for _, prefix := range codePrefixes {
		if prefix == pkg || strings.HasPrefix(pkg, prefix+"/") || strings.HasPrefix(prefix, pkg+"/") {
			return true
		}
	}
	return false
}
