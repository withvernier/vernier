package langast

import (
	"bytes"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestFieldTextAndFirstChildTextByTypes(t *testing.T) {
	if got := FieldText(nil, "name", nil, nil); got != "" {
		t.Fatalf("FieldText(nil) = %q, want empty", got)
	}
	if got := FirstChildTextByTypes(nil, nil, nil, "identifier"); got != "" {
		t.Fatalf("FirstChildTextByTypes(nil) = %q, want empty", got)
	}
	src := []byte("package demo\nfunc Hello() {}\n")
	lang, err := Grammar(LangGo)
	if err != nil {
		t.Fatalf("missing Go grammar: %v", err)
	}
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse go: %v", err)
	}
	defer tree.Release()
	root := tree.RootNode()
	var fn *gotreesitter.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		ch := root.NamedChild(i)
		if ch != nil && ch.Type(lang) == "function_declaration" {
			fn = ch
			break
		}
	}
	if fn == nil {
		t.Fatal("function_declaration not found")
	}
	if got := FieldText(fn, "name", lang, src); got != "Hello" {
		t.Fatalf("FieldText(name) = %q, want Hello", got)
	}
	if got := FirstChildTextByTypes(fn, lang, src, "identifier"); got != "Hello" {
		t.Fatalf("FirstChildTextByTypes(identifier) = %q, want Hello", got)
	}
}

func TestIsMinifiedJS(t *testing.T) {
	if IsMinifiedJS([]byte("const x = 1;\n")) {
		t.Fatal("short file should not be minified")
	}
	normal := bytes.Repeat([]byte("export const value = 42;\n"), 300)
	if IsMinifiedJS(normal) {
		t.Fatal("normal multi-line file should not be minified")
	}
	singleLong := []byte("const a=" + strings.Repeat("1+", 2500) + "0;\n")
	if !IsMinifiedJS(singleLong) {
		t.Fatal("single >4096-byte line should be detected as minified")
	}
}
