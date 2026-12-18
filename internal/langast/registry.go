package langast

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// Language identifies a supported source language in the unified AST layer.
type Language string

const (
	LangUnknown Language = ""
	LangGo      Language = "go"
	LangTS      Language = "ts"
	LangTSX     Language = "tsx"
	LangJS      Language = "js"
	LangJSX     Language = "jsx"
	LangJava    Language = "java"
	LangKotlin  Language = "kotlin"
	LangSwift   Language = "swift"
	LangPython  Language = "python"
	LangRust    Language = "rust"
)

// Spec describes a registered language grammar and file extensions.
type Spec struct {
	ID          Language
	DisplayName string
	Extensions  []string
	loader      func() *gotreesitter.Language
	once        *sync.Once
	cached      *gotreesitter.Language
}

var (
	registry = []*Spec{
		{ID: LangGo, DisplayName: "Go", Extensions: []string{".go"}, loader: grammars.GoLanguage, once: &sync.Once{}},
		{ID: LangTS, DisplayName: "TypeScript", Extensions: []string{".ts", ".mts", ".cts"}, loader: grammars.TypescriptLanguage, once: &sync.Once{}},
		{ID: LangTSX, DisplayName: "TSX", Extensions: []string{".tsx"}, loader: grammars.TsxLanguage, once: &sync.Once{}},
		{ID: LangJS, DisplayName: "JavaScript", Extensions: []string{".js", ".mjs", ".cjs"}, loader: grammars.JavascriptLanguage, once: &sync.Once{}},
		{ID: LangJSX, DisplayName: "JSX", Extensions: []string{".jsx"}, loader: grammars.JavascriptLanguage, once: &sync.Once{}},
		{ID: LangJava, DisplayName: "Java", Extensions: []string{".java"}, loader: grammars.JavaLanguage, once: &sync.Once{}},
		{ID: LangKotlin, DisplayName: "Kotlin", Extensions: []string{".kt", ".kts"}, loader: grammars.KotlinLanguage, once: &sync.Once{}},
		{ID: LangSwift, DisplayName: "Swift", Extensions: []string{".swift"}, loader: grammars.SwiftLanguage, once: &sync.Once{}},
		{ID: LangPython, DisplayName: "Python", Extensions: []string{".py"}, loader: grammars.PythonLanguage, once: &sync.Once{}},
		{ID: LangRust, DisplayName: "Rust", Extensions: []string{".rs"}, loader: grammars.RustLanguage, once: &sync.Once{}},
	}

	extIndex  = buildExtIndex()
	specIndex = buildSpecIndex()
)

func buildExtIndex() map[string]*Spec {
	idx := make(map[string]*Spec, 20)
	for _, spec := range registry {
		for _, ext := range spec.Extensions {
			idx[ext] = spec
		}
	}
	return idx
}

func buildSpecIndex() map[Language]*Spec {
	idx := make(map[Language]*Spec, len(registry))
	for _, spec := range registry {
		idx[spec.ID] = spec
	}
	return idx
}

// DetectByPath resolves the registered language for a file path by extension.
func DetectByPath(filePath string) Language {
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(filePath)))
	if norm == "" || strings.HasSuffix(norm, ".d.ts") || strings.HasSuffix(norm, ".d.mts") || strings.HasSuffix(norm, ".d.cts") {
		return LangUnknown
	}
	ext := path.Ext(norm)
	if spec, ok := extIndex[ext]; ok {
		return spec.ID
	}
	return LangUnknown
}

// DisplayName returns a human-readable language label for diagnostics and remediation.
func DisplayName(lang Language) string {
	if spec, ok := specIndex[lang]; ok {
		return spec.DisplayName
	}
	return "source"
}

// SupportedExtensions returns a sorted list of all registered source file extensions.
func SupportedExtensions() []string {
	var out []string
	for ext := range extIndex {
		out = append(out, ext)
	}
	slices.Sort(out)
	return out
}

// IsSourcePath reports whether filePath has a supported source code extension.
func IsSourcePath(filePath string) bool {
	return DetectByPath(filePath) != LangUnknown
}

// IsBuildMarker reports whether filePath is a language/project manifest needed for static analysis.
func IsBuildMarker(filePath string) bool {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	if norm == "" {
		return false
	}
	base := path.Base(norm)
	switch base {
	case "go.mod", "tsconfig.json", "package.json", "pom.xml",
		"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
		"pyproject.toml", "Cargo.toml", "Package.swift":
		return true
	}
	return strings.HasPrefix(base, "tsconfig.") && strings.HasSuffix(base, ".json")
}

// IsExcludedDir reports whether a single path segment is a generated/build/vendor directory.
func IsExcludedDir(segment string) bool {
	switch segment {
	case ".git", ".worktrees", "node_modules", "vendor", "dist",
		"target", "build", ".gradle", "out", "generated-sources",
		".venv", "__pycache__", ".build":
		return true
	default:
		return false
	}
}

// IsTestPath reports whether filePath follows a test-file naming or directory convention.
func IsTestPath(filePath string) bool {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	if norm == "" {
		return false
	}
	lang := DetectByPath(norm)
	if lang == LangUnknown {
		return false
	}
	base := path.Base(norm)
	lowerBase := strings.ToLower(base)
	switch lang {
	case LangGo:
		return strings.HasSuffix(lowerBase, "_test.go")
	case LangTS, LangTSX, LangJS, LangJSX:
		return hasAnySuffix(lowerBase, ".test.ts", ".spec.ts", ".test.tsx", ".spec.tsx",
			".test.js", ".spec.js", ".test.jsx", ".spec.jsx",
			".test.mjs", ".spec.mjs", ".test.cjs", ".spec.cjs")
	case LangJava:
		if hasAnySuffix(base, "Test.java", "Tests.java", "IT.java", "ArchTest.java") {
			return true
		}
		return hasPathFragment(norm, "src/test/", "src/integrationTest/")
	case LangKotlin:
		if hasAnySuffix(base, "Test.kt", "Tests.kt", "Spec.kt", "IT.kt") {
			return true
		}
		return hasPathFragment(norm, "src/test/", "src/integrationTest/")
	case LangSwift:
		return hasAnySuffix(base, "Tests.swift", "Test.swift") || hasPathFragment(norm, "Tests/")
	case LangPython:
		return strings.HasPrefix(lowerBase, "test_") || strings.HasSuffix(lowerBase, "_test.py")
	case LangRust:
		return strings.HasSuffix(lowerBase, "_test.rs") || hasPathFragment(norm, "tests/")
	default:
		return false
	}
}

// Grammar lazily loads and caches the immutable tree-sitter grammar for lang.
func Grammar(lang Language) (*gotreesitter.Language, error) {
	spec, ok := specIndex[lang]
	if !ok || spec.loader == nil {
		return nil, fmt.Errorf("неподдерживаемый язык AST-анализа: %q", lang)
	}
	spec.once.Do(func() {
		spec.cached = spec.loader()
	})
	if spec.cached == nil {
		return nil, fmt.Errorf("не удалось загрузить грамматику %s", spec.DisplayName)
	}
	return spec.cached, nil
}

// Parse parses src with a fresh tree-sitter parser for lang. Callers must call tree.Release().
func Parse(lang Language, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	grammar, err := Grammar(lang)
	if err != nil {
		return nil, nil, err
	}
	tree, err := gotreesitter.NewParser(grammar).Parse(src)
	if err != nil {
		return nil, nil, fmt.Errorf("ошибка разбора %s: %w", DisplayName(lang), err)
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("пустое AST-дерево %s", DisplayName(lang))
	}
	if tree.RootNode().HasError() || tree.RootNode().HasErrorOrMissing() {
		tree.Release()
		return nil, nil, fmt.Errorf("синтаксическая ошибка %s", DisplayName(lang))
	}
	return tree, grammar, nil
}

func hasAnySuffix(value string, suffixes ...string) bool {
	for _, s := range suffixes {
		if strings.HasSuffix(value, s) {
			return true
		}
	}
	return false
}

func hasPathFragment(norm string, fragments ...string) bool {
	for _, frag := range fragments {
		if strings.HasPrefix(norm, frag) || strings.Contains(norm, "/"+frag) {
			return true
		}
	}
	return false
}
