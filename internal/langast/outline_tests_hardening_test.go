package langast

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHasTestTSRegistration(t *testing.T) {
	t.Parallel()
	src := []byte(`import { describe, test, it } from "vitest";
describe . skip("disabled", () => {
    describe("nested", () => { test.only("hidden", () => {}); });
    it("also hidden", () => {});
});
describe.skip("skipped suite", () => { test("inside", () => {}); });
describe.concurrent.skip("parallel suite", () => { it("nested parallel", () => {}); });
describe("active", () => {
    test(/* ticket */ // name follows
        'commented', () => {});
    it('no body' /* comment */);
    test.concurrent("parallel", async () => {});
    it.concurrent.only("focused", async () => {});
    test.concurrent.skip("skipped", async () => {});
    test . only("spaced", () => {});
    it /* why */ . only("member", () => {});
    helper.test.only("unrelated", () => {});
});`)
	for name, want := range map[string]bool{
		"inside": false, "nested parallel": false,
		"hidden": false, "also hidden": false, "commented": true, "no body": false,
		"parallel": true, "focused": true, "skipped": false,
		"spaced": true, "member": true, "unrelated": false,
	} {
		got, err := HasTest("api.spec.ts", src, name)
		if err != nil || got != want {
			t.Errorf("HasTest(%q) = %v, %v, want %v", name, got, err, want)
		}
	}
}

func TestHasTestJSEscapedTitles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		literal, name string
		want          bool
	}{
		{`'caf\u00e9'`, "café", true},
		{`'caf\u00e9'`, `caf\u00e9`, false},
		{`"go \uD83D\uDE80"`, "go 🚀", true},
		{"`go \\u{1F680}`", "go 🚀", true},
		{`'it\'s \\u0061'`, `it's \u0061`, true},
		{`'\xE9'`, "é", true},
		{"`item ${n}`", "item ${n}", false},
		{"`item \\${n}`", "item ${n}", true},
	} {
		src := []byte("it(" + tc.literal + ", () => {});")
		got, err := HasTest("api.test.js", src, tc.name)
		if err != nil || got != tc.want {
			t.Errorf("HasTest(%s, %q) = %v, %v, want %v", tc.literal, tc.name, got, err, tc.want)
		}
	}
}

func TestHasTestTSLocalFunctions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{`test("case", f); function test(label, fn) { fn(); }`, false},
		{`export function test() {} test("case", f);`, false},
		{`const test = (label, fn) => fn(); test("case", f);`, false},
		{`const test = (/* helper */ function local() {}); test("case", f);`, false},
		{`function helper(test: Register) { test.only("case", f); }`, false},
		{`function helper({it}) { it("case", f); }`, false},
		{`const register = test => test("case", f);`, false},
		{`function helper() { function test() {} test("case", f); }`, false},
		{`function helper() { function test() {} } test("case", f);`, true},
		{`function test() {} it("case", f);`, true},
		{`import {test} from "vitest"; test("case", f);`, true},
		{`const {test} = require("node:test"); test("case", f);`, true},
	} {
		got, err := HasTest("api.spec.ts", []byte(tc.src), "case")
		if err != nil || got != tc.want {
			t.Errorf("HasTest(%q) = %v, %v, want %v", tc.src, got, err, tc.want)
		}
	}
}

func TestHasTestGoTestingImportOrder(t *testing.T) {
	t.Parallel()
	for _, imports := range []string{
		`a "testing"; b "testing"`, `b "testing"; a "testing"`,
		`. "testing"; b "testing"`, `b "testing"; . "testing"`,
		`_ "testing"; b "testing"`,
	} {
		src := []byte("package p\nimport (" + imports + `)
func TestNamed(t *b.T) {}
func TestDot(t *T) {}
func TestMissing(t *other.T) {}
`)
		for name, want := range map[string]bool{
			"TestNamed": true, "TestDot": strings.Contains(imports, ". "), "TestMissing": false,
		} {
			got, err := HasTest("p_test.go", src, name)
			if err != nil || got != want {
				t.Errorf("HasTest(%q, %q) = %v, %v, want %v", imports, name, got, err, want)
			}
		}
	}
}

func TestGoParenthesizedReceiverSymbols(t *testing.T) {
	t.Parallel()
	src := []byte(`package p
type Box[K, V any] struct{}
func (b (*Box[K, V])) Open() {}
func (b *(Box[K, V])) Close() {}
func (b (Box[K, V])) Read() {}
`)
	out := hardeningOutline(t, "box.go", src)
	if len(out.Symbols) != 1 || len(out.Symbols[0].Children) != 3 {
		t.Fatalf("want three methods under Box, got %+v", out.Symbols)
	}
	for i, name := range []string{"Box.Open", "Box.Close", "Box.Read"} {
		method := out.Symbols[0].Children[i]
		if method.Qualified != name || method.Kind != "method" {
			t.Errorf("want method %s, got %+v", name, method)
		}
		if ok, err := HasSymbol("box.go", src, name); err != nil || !ok {
			t.Errorf("HasSymbol(%q) = %v, %v", name, ok, err)
		}
	}
}

func hardeningOutline(t *testing.T, path string, src []byte) FileOutline {
	t.Helper()
	out, err := OutlineFile(path, src)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOutlineGoPhysicalPositions(t *testing.T) {
	t.Parallel()
	src := []byte("package p\nimport `fmt`\n//line generated.go:9000\n" + `type T struct{}
func First() {}; func Second(x struct{ N int }) int { return x.N }
func (t T) Third(
    n int,
) {}
`)
	out := hardeningOutline(t, "source.go", src)
	if !slices.Equal(out.Imports, []string{"fmt"}) {
		t.Errorf("raw import = %q", out.Imports)
	}
	if len(out.Symbols) != 3 || len(out.Symbols[0].Children) != 1 {
		t.Fatalf("unexpected outline %+v", out.Symbols)
	}
	typ, first, second := out.Symbols[0], out.Symbols[1], out.Symbols[2]
	method := typ.Children[0]
	if typ.StartLine != 4 || typ.EndLine != 4 || first.StartLine != 5 || second.EndLine != 5 ||
		method.StartLine != 6 || method.EndLine != 8 {
		t.Errorf("expected physical line numbers, got %s", FormatOutlineText(out))
	}
	if first.Signature != "func First()" || second.Signature != "func Second(x struct{ N int }) int" ||
		method.Signature != "func (t T) Third( n int, )" {
		t.Errorf("incorrect declaration headers in %s", FormatOutlineText(out))
	}
}

func TestOutlineGoSameLineFunctions(t *testing.T) {
	t.Parallel()
	out := hardeningOutline(t, "f.go", []byte("package p\nfunc One() {}; func Two() {}"))
	if len(out.Symbols) != 2 || out.Symbols[1].Signature != "func Two()" {
		t.Fatalf("second function has the wrong signature in %+v", out.Symbols)
	}
}

func TestOutlineUTF8SignatureLimit(t *testing.T) {
	t.Parallel()
	src := []byte("package p\nfunc " + strings.Repeat("界", 50) + "() {}")
	out := hardeningOutline(t, "long.go", src)
	sig := out.Symbols[0].Signature
	if !utf8.ValidString(sig) || len(sig) > 120 || !strings.HasSuffix(sig, "...") || !strings.HasPrefix(sig, "func 界") {
		t.Errorf("invalid truncated signature %q", sig)
	}
}

func TestOutlineTSMethodVisibility(t *testing.T) {
	t.Parallel()
	src := []byte(`export class Service {
    private static hidden() {}
    #secret() {}
    public visible() {}
    private() {}
}
class Local { run() {} }
class Published { private secret() {} run() {} }
export { Published as Public };
`)
	out := hardeningOutline(t, "service.ts", src)
	got := map[string]bool{}
	for _, sym := range out.Symbols {
		got[sym.Name] = sym.Exported
		for _, method := range sym.Children {
			got[method.Qualified] = method.Exported
		}
	}
	for name, want := range map[string]bool{
		"Service": true, "Service.hidden": false, "Service.#secret": false, "Service.visible": true,
		"Service.private": true, "Local.run": false, "Published": true,
		"Published.secret": false, "Published.run": true,
	} {
		if exported, ok := got[name]; !ok || exported != want {
			t.Errorf("want %s exported=%v, got %v", name, want, got)
		}
	}
}

func TestOutlineTSSeparateExportsAndDeclarators(t *testing.T) {
	t.Parallel()
	src := []byte(`export { first };
let first = 1,
    second = 2;
var counter = 0;
const stable = 3;
function run() {}
export { second as alias, run };
export { stable } from "./other";
export default counter;
const alias = 4;
`)
	out := hardeningOutline(t, "api.ts", src)
	want := []struct {
		name, kind string
		line       int
		exported   bool
	}{
		{"first", "let", 2, true}, {"second", "let", 3, true}, {"counter", "var", 4, true},
		{"stable", "const", 5, false}, {"run", "func", 6, true},
		{"alias", "const", 10, false},
	}
	if len(out.Symbols) != len(want) {
		t.Fatalf("unexpected declarations %+v", out.Symbols)
	}
	for i, w := range want {
		s := out.Symbols[i]
		if s.Name != w.name || s.Kind != w.kind || s.StartLine != w.line || s.EndLine != w.line ||
			s.Exported != w.exported || !strings.Contains(s.Signature, s.Name) {
			t.Errorf("symbol %d = %+v, want %+v", i, s, w)
		}
	}
}

func TestTSDestructuredBindings(t *testing.T) {
	t.Parallel()
	src := []byte(`export const {id, label: title, data: {value = fallback},
    [key]: renamed, ...rest} = source;
export let [one,, two = other, ...tail] = values;`)
	for _, path := range []string{"api.ts", "api.js"} {
		out := hardeningOutline(t, path, src)
		want := []string{"id", "title", "value", "renamed", "rest", "one", "two", "tail"}
		var got []string
		for _, s := range out.Symbols {
			got = append(got, s.Name)
			kind := "const"
			if s.StartLine == 3 {
				kind = "let"
			}
			if s.Kind != kind || !s.Exported || !strings.Contains(s.Signature, s.Name) || s.Name == "renamed" && s.StartLine != 2 {
				t.Errorf("unexpected binding in %s: %+v", path, s)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s bindings = %q, want %q", path, got, want)
		}
		for _, name := range append(want, "label", "data", "key", "fallback", "source", "other") {
			ok, err := HasSymbol(path, src, name)
			if err != nil || ok != slices.Contains(want, name) {
				t.Errorf("HasSymbol(%s, %q) = %v, %v", path, name, ok, err)
			}
		}
	}
}

func TestOutlineTSDestructuredParameters(t *testing.T) {
	t.Parallel()
	src := []byte(`export function render({name}: {name: string}) { return name; }
export const draw = ({name}: Props) => { return name; };
export class View { show({name}: Props) { return name; } }`)
	out := hardeningOutline(t, "view.tsx", src)
	if len(out.Symbols) != 3 || len(out.Symbols[2].Children) != 1 {
		t.Fatalf("unexpected declarations %+v", out.Symbols)
	}
	for _, s := range []SymbolOutline{out.Symbols[0], out.Symbols[1], out.Symbols[2].Children[0]} {
		if !strings.Contains(s.Signature, "{name}") || !strings.Contains(s.Signature, ")") || strings.Contains(s.Signature, "return") {
			t.Errorf("incomplete parameter list or leaked body in %q", s.Signature)
		}
	}
}
