package langast

import (
	"bytes"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

// FieldText returns the trimmed source text of node's named field child.
func FieldText(node *gotreesitter.Node, field string, lang *gotreesitter.Language, src []byte) string {
	if node == nil {
		return ""
	}
	child := node.ChildByFieldName(field, lang)
	if child == nil {
		return ""
	}
	return strings.TrimSpace(child.Text(src))
}

// FirstChildTextByTypes returns the trimmed source text of the first named child
// matching any of the given tree-sitter node types.
func FirstChildTextByTypes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	if node == nil {
		return ""
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		ct := child.Type(lang)
		for _, want := range types {
			if ct == want {
				return strings.TrimSpace(child.Text(src))
			}
		}
	}
	return ""
}

// IsMinifiedJS reports whether a JS/TS payload looks minified based on average or single line length.
func IsMinifiedJS(data []byte) bool {
	if len(data) < 4096 {
		return false
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) == 0 {
		return false
	}
	if len(data)/len(lines) > 300 {
		return true
	}
	for _, line := range lines {
		if len(line) > 4096 {
			return true
		}
	}
	return false
}
