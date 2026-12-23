package langast

import (
	"slices"
	"strings"
	"testing"
)

func refsInFixture(t *testing.T, path, src, symbol string) RefsReport {
	t.Helper()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{path: src})
	report, err := FindRefs(root, symbol, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestFindRefsSameLineRecursion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, prefix, line string
	}{
		{"loop.go", "package p\n", "func Loop() { Loop() }"},
		{"loop.ts", "", "export function Loop() { Loop() }"},
		{"loop.py", "", "def Loop(): Loop()"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got := refsInFixture(t, tc.path, tc.prefix+tc.line+"\n", "Loop")
			if got.Total != 2 || len(got.Definitions) != 1 || len(got.References) != 1 {
				t.Fatalf("want one declaration and one recursive call, got %+v", got)
			}
			def, call := got.Definitions[0], got.References[0]
			if def.Line != call.Line || def.Column != strings.Index(tc.line, "Loop")+1 ||
				call.Column != strings.LastIndex(tc.line, "Loop")+1 || call.Kind != "reference" {
				t.Fatalf("wrong declaration or call position: %+v", got)
			}
		})
	}
}

func TestFindRefsGoSelectorAfterLongComment(t *testing.T) {
	t.Parallel()
	line := "func use(l Lake) { /* " + strings.Repeat("padding ", 60) + "*/ l.Open() }"
	src := "package p\ntype Lake struct{}\nfunc (Lake) Open() {}\n" + line + "\n"
	got := refsInFixture(t, "lake.go", src, "Lake.Open")
	if len(got.Definitions) != 1 || len(got.References) != 1 || got.References[0].Line != 4 ||
		got.References[0].Column != strings.Index(line, "Open")+1 || !strings.Contains(got.References[0].Snippet, "Open") {
		t.Fatalf("missing call beyond the snippet length: %+v", got)
	}
}

func TestFindRefsDecoratedClassName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, src string
		refs      int
	}{
		{"lake.py", "@register(Lake)\nclass Lake:\n    pass\n", 1},
		{"Lake.java", "@Named(\"Lake\")\npublic class Lake {}\n", 0},
		{"lake.ts", "@LakeDecorator()\nclass Lake {}\n", 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got := refsInFixture(t, tc.path, tc.src, "Lake")
			if len(got.Definitions) != 1 || got.Definitions[0].Line != 2 ||
				len(got.References) != tc.refs || tc.refs > 0 && got.References[0].Line != 1 {
				t.Fatalf("expected the class name on line 2, got %+v", got)
			}
		})
	}
}

func TestFindRefsMultilineImportSpans(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, src string
		line      int
	}{
		{"main.ts", "import {\n  Lake\n} from './water'; Lake();\n", 2},
		{"main.py", "from water import (\n    Lake,\n)\nLake()\n", 2},
		{"main.rs", "use water::{\n    Lake,\n};\nfn main() { Lake(); }\n", 2},
		{"main.go", "package p\nimport (\n  Lake \"water\"\n)\nfunc use() { Lake.Open() }\n", 3},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got := refsInFixture(t, tc.path, tc.src, "Lake")
			if len(got.References) != 2 || got.References[0].Line != tc.line ||
				got.References[0].Kind != "import" || got.References[1].Kind != "reference" {
				t.Fatalf("want an import followed by an ordinary use, got %+v", got)
			}
		})
	}
}

func TestFindRefsGoExactReceiver(t *testing.T) {
	t.Parallel()
	src := `package water
type Lake struct{}
type River struct{}
func (l *Lake) Open() { l.Open() }
func (r River) Open() {}
func use(l *Lake, r River) {
	r.Open(); l.Open(); r.Open()
	River.Open(r) // Lake.Open
	lake := &Lake{}
	lake.Open()
	(*Lake).Open(l)
	Lake := River{}
	Lake.Open()
}
`
	got := refsInFixture(t, "water.go", src, "Lake.Open")
	if len(got.Definitions) != 1 || got.Definitions[0].Line != 4 || got.Total != 5 {
		t.Fatalf("want only Lake.Open and its four calls, got %+v", got)
	}
	for i, line := range []int{4, 7, 10, 11} {
		if got.References[i].Line != line {
			t.Fatalf("reference %d should be on line %d, got %+v", i, line, got.References)
		}
	}
	if got.References[1].Column != strings.Index("\tr.Open(); l.Open()", "l.Open")+3 {
		t.Fatalf("matched a different receiver on the same line: %+v", got.References[1])
	}
}

func TestFindRefsQualifiedSelectorSeparators(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, src, symbol string
		line              int
	}{
		{"water.go", "package p\nfunc use() { Lake. /* note */ Open(); River.Open() }\n", "Lake.Open", 2},
		{"newline.go", "package p\nfunc use() { Lake. // note\n  Open(); River.Open(); park.Lake.Open() }\n", "Lake.Open", 3},
		{"water.ts", "import { Open } from './river';\nLake.\n  Open(); River.Open(); BigLake.Open(); Park.Lake.Open(); Open();\n", "Lake.Open", 3},
		{"nested.ts", "Park.Lake. /* comment */ Open(); City.Lake.Open();\n", "Park.Lake.Open", 1},
		{"nested.go", "package p\nfunc use() { park.Lake.Open(); city.Lake.Open() }\n", "park.Lake.Open", 2},
		{"water.py", "Lake. Open(); River.Open()\n", "Lake.Open", 1},
		{"water.rs", "fn run() { Lake:: Open(); River::Open(); }\n", "Lake::Open", 1},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got := refsInFixture(t, tc.path, tc.src, tc.symbol)
			wantCol := strings.Index(strings.Split(tc.src, "\n")[tc.line-1], "Open") + 1
			if got.Total != 1 || len(got.References) != 1 || got.References[0].Line != tc.line ||
				got.References[0].Column != wantCol || got.References[0].Kind != "reference" {
				t.Fatalf("want only the separated selector at %d:%d, got %+v", tc.line, wantCol, got)
			}
		})
	}
}

func TestFindRefsSameLineMethods(t *testing.T) {
	t.Parallel()
	src := "class River { static Open() {} } class Lake { static Open() {} } Lake.Open()"
	got := refsInFixture(t, "water.ts", src, "Lake.Open")
	if got.Total != 2 || len(got.Definitions) != 1 || len(got.References) != 1 ||
		got.Definitions[0].Column != strings.LastIndex(src, "static Open")+len("static ")+1 ||
		got.References[0].Column != strings.LastIndex(src, "Open")+1 {
		t.Fatalf("want the second declaration and its call: %+v", got)
	}
}

func TestFindRefsGoFunctionAndMethodOnSameLine(t *testing.T) {
	t.Parallel()
	line := "func Open() {}; func (Lake) Open() { Open() }"
	src := "package p\ntype Lake struct{}\n" + line + "\n"
	got := refsInFixture(t, "lake.go", src, "Lake.Open")
	if got.Total != 1 || len(got.Definitions) != 1 ||
		got.Definitions[0].Column != strings.Index(line, "(Lake) Open")+len("(Lake) ")+1 {
		t.Fatalf("want only the method declaration, got %+v", got)
	}
	bare := refsInFixture(t, "lake.go", src, "Open")
	if len(bare.Definitions) != 2 || len(bare.References) != 1 ||
		bare.Definitions[0].Column != strings.Index(line, "Open")+1 || bare.Definitions[1] != got.Definitions[0] ||
		bare.References[0].Column != strings.LastIndex(line, "Open")+1 {
		t.Fatalf("want both declarations in source order and the call, got %+v", bare)
	}
}

func TestRepoMapExactByteBudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{"a.go": "package p\n", "b.go": "package p\n"})
	build := func(budget int) RepoMap {
		t.Helper()
		got, err := BuildRepoMap(root, RepoMapOptions{
			Budget: budget, ComponentResolver: func(string) string { return "café" },
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.UsedBytes != len(got.Text) || got.UsedBytes > budget || got.Truncated != got.Coverage.OutputTruncated ||
			got.Coverage.IndexedFiles != 2 || got.IncludedFiles != len(got.Files) {
			t.Fatalf("inconsistent budget or coverage for %d bytes: %+v", budget, got)
		}
		return got
	}
	full := build(1024)
	first, _, _ := strings.Cut(full.Text, "\n")
	if exact := build(len(full.Text)); exact.Truncated || exact.Text != full.Text || exact.IncludedFiles != 2 {
		t.Errorf("exact budget should include both files: %+v", exact)
	}
	for _, budget := range []int{len(first), len(full.Text) - 1} {
		if got := build(budget); !got.Truncated || got.Text != first || !slices.Equal(got.ByComponent["café"], []string{"a.go"}) {
			t.Errorf("expected exactly the first file for %d bytes: %+v", budget, got)
		}
	}
	if tiny := build(len(first) - 1); !tiny.Truncated || tiny.UsedBytes != 0 || tiny.IncludedFiles != 0 || len(tiny.ByComponent) != 0 {
		t.Fatalf("partial entry escaped the budget: %+v", tiny)
	}
}

func TestInventoryGeneratedMarkersOnlyInHeader(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixtureFiles(t, root, map[string]string{
		"manual.go": "package p\nfunc Manual() {}\n// Code generated by example. DO NOT EDIT.\n",
		"tool.go":   strings.Repeat("// copyright holder\n", 180) + "\n// Code generated by tool. DO NOT EDIT.\npackage p\n",
	})
	got, err := BuildRepoMap(root, RepoMapOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ExcludedGenerated != 1 || got.Coverage.IndexedFiles != 1 ||
		len(got.Files) != 1 || got.Files[0].Path != "manual.go" {
		t.Fatalf("wrong generated-file exclusion: %+v", got)
	}
}

func TestGeneratedHeaderCommentBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{"def manual():\n    pass\n# @generated\n", false},
		{"/* license */ const s = '@generated'", false},
		{"/* license */\nexport function f() {}\n// @generated", false},
		{"\uFEFF#!/usr/bin/env python\n\n# @generated\n", true},
		{"/*\n" + strings.Repeat("license text\n", 300) + "@generated\n*/\n", true},
		{"/* license */ /* @generated */\n", true},
	} {
		if got := HasGeneratedHeader([]byte(tc.src)); got != tc.want {
			t.Errorf("HasGeneratedHeader(%.40q) = %t, want %t", tc.src, got, tc.want)
		}
	}
}
