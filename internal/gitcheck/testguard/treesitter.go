package testguard

import (
	"crypto/sha256"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

// FileLang identifies the AST analyzer for a test file path.
type FileLang = testLang

const (
	LangNone   = langNone
	LangGo     = langGo
	LangTS     = langTS
	LangTSX    = langTSX
	LangJS     = langJS
	LangPython = langPython
	LangJava   = langJava
	LangSwift  = langSwift
)

// ClassifyTestFile determines the supported AST analyzer for a repository-relative test file path.
func ClassifyTestFile(filePath string) FileLang {
	return classifyTestFile(filePath)
}

type testLang int

const (
	langNone testLang = iota
	langGo
	langTS
	langTSX
	langJS
	langPython
	langJava
	langSwift
)

// classifyTestFile determines the supported AST analyzer for a repository-relative test file path.
func classifyTestFile(filePath string) testLang {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	if norm == "" {
		return langNone
	}
	base := strings.ToLower(path.Base(norm))
	switch {
	case strings.HasSuffix(base, "_test.go"):
		return langGo
	case strings.HasSuffix(base, ".test.ts"), strings.HasSuffix(base, ".spec.ts"):
		return langTS
	case strings.HasSuffix(base, ".test.tsx"), strings.HasSuffix(base, ".spec.tsx"):
		return langTSX
	case strings.HasSuffix(base, ".test.js"), strings.HasSuffix(base, ".spec.js"),
		strings.HasSuffix(base, ".test.jsx"), strings.HasSuffix(base, ".spec.jsx"),
		strings.HasSuffix(base, ".test.mjs"), strings.HasSuffix(base, ".spec.mjs"),
		strings.HasSuffix(base, ".test.cjs"), strings.HasSuffix(base, ".spec.cjs"):
		return langJS
	case strings.HasSuffix(base, ".py") && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")):
		return langPython
	case langast.DetectByPath(norm) == langast.LangJava && langast.IsTestPath(norm):
		return langJava
	case langast.DetectByPath(norm) == langast.LangSwift && langast.IsTestPath(norm):
		return langSwift
	default:
		return langNone
	}
}

func treeSitterLanguage(kind testLang) (*gotreesitter.Language, error) {
	switch kind {
	case langTS:
		return langast.Grammar(langast.LangTS)
	case langTSX:
		return langast.Grammar(langast.LangTSX)
	case langJS:
		return langast.Grammar(langast.LangJS)
	case langPython:
		return langast.Grammar(langast.LangPython)
	case langJava:
		return langast.Grammar(langast.LangJava)
	case langSwift:
		return langast.Grammar(langast.LangSwift)
	default:
		return nil, fmt.Errorf("неподдерживаемый язык AST-анализа: %d", kind)
	}
}

func parseTreeSitter(kind testLang, filename string, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	lang, err := treeSitterLanguage(kind)
	if err != nil {
		return nil, nil, err
	}
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		return nil, nil, fmt.Errorf("не удалось разобрать тестовый файл %q: %w", filename, err)
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("пустое AST-дерево для тестового файла %q", filename)
	}
	root := tree.RootNode()
	if root.HasError() || root.HasErrorOrMissing() {
		tree.Release()
		return nil, nil, fmt.Errorf("синтаксическая ошибка в тестовом файле %q", filename)
	}
	return tree, lang, nil
}

func nodeLine(n *gotreesitter.Node) int {
	if n == nil {
		return 0
	}
	return int(n.StartPoint().Row) + 1
}

func registerTestSummary(result map[string]testFuncSummary, nameCounts map[string]int, baseName string, line int, assertions int, skipLines []int, bodyHash string) {
	nameCounts[baseName]++
	key := baseName
	if nameCounts[baseName] > 1 {
		key = fmt.Sprintf("%s #%d", baseName, nameCounts[baseName])
	}
	slices.Sort(skipLines)
	result[key] = testFuncSummary{
		name:       key,
		line:       line,
		assertions: assertions,
		skipLines:  skipLines,
		bodyHash:   bodyHash,
	}
}

func hashTreeSitterBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if body == nil || lang == nil {
		return ""
	}
	h := sha256.New()
	count := 0

	var walk func(node *gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil {
			return
		}
		nt := node.Type(lang)
		if nt == "comment" || nt == "line_comment" || nt == "block_comment" || nt == "multiline_comment" || nt == "hash_bang_line" {
			return
		}
		if node.ChildCount() == 0 {
			raw := node.Text(src)
			var norm string
			switch nt {
			case "string_fragment", "string_content", "template_chars":
				norm = raw
			case "jsx_text":
				norm = strings.Join(strings.Fields(raw), " ")
				if norm == "" {
					return
				}
			default:
				norm = strings.TrimSpace(raw)
				if norm == "" || norm == ";" {
					return
				}
			}
			count++
			_, _ = h.Write([]byte(nt))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(norm))
			_, _ = h.Write([]byte{0x1f})
			return
		}
		for i := range node.ChildCount() {
			walk(node.Child(i))
		}
	}

	walk(body)
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func fieldText(node *gotreesitter.Node, field string, lang *gotreesitter.Language, src []byte) string {
	if node != nil {
		if child := node.ChildByFieldName(field, lang); child != nil {
			return strings.TrimSpace(child.Text(src))
		}
	}
	return ""
}

func firstNamedChildText(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	if node == nil {
		return ""
	}
	for i := range node.NamedChildCount() {
		if child := node.NamedChild(i); child != nil && slices.Contains(types, child.Type(lang)) {
			return strings.TrimSpace(child.Text(src))
		}
	}
	return ""
}

func findNamedChild(node *gotreesitter.Node, lang *gotreesitter.Language, want string) *gotreesitter.Node {
	if node == nil {
		return nil
	}
	for i := range node.NamedChildCount() {
		if child := node.NamedChild(i); child != nil && child.Type(lang) == want {
			return child
		}
	}
	return nil
}

func qualifyTestSymbol(prefix, name string) string {
	name = strings.TrimSpace(name)
	if prefix == "" {
		return name
	}
	if name == "" {
		return prefix
	}
	return prefix + "." + name
}
