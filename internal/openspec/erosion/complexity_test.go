package erosion

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func parseGoFuncByName(t *testing.T, src, name string) *ast.FuncDecl {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "sample.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse Go fixture: %v", err)
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name != nil && fn.Name.Name == name {
			return fn
		}
	}
	t.Fatalf("Go function %q not found", name)
	return nil
}

func collectTSFuncComplexities(t *testing.T, lang, src string) map[string]int {
	t.Helper()
	data := []byte(src)
	tree, grammar, errDetail := parseErosionAST(lang, data)
	if errDetail != "" {
		t.Fatalf("parse %s fixture: %s", lang, errDetail)
	}
	defer tree.Release()

	scores := make(map[string]int)
	collectTSFunctions(tree.RootNode(), grammar, data, "", func(symbol string, fnNode *gotreesitter.Node) {
		scores[symbol] = treeSitterFuncCognitiveComplexity(fnNode, grammar, data, lang)
	})
	return scores
}

const goCognitiveComplexityFixture = `package sample

func simple(x int) int {
	return x*2 + 1
}

func nestedIfFor(xs []int, flag bool) int {
	total := 0
	if flag { // +1 (nesting=0)
		for i := 0; i < len(xs); i++ { // +2 (1 + nesting=1)
			for _, v := range xs { // +3 (1 + nesting=2)
				if v > 0 { // +4 (1 + nesting=3)
					total += v
				}
			}
		}
	}
	return total
}

func elseIfChain(x int) int {
	if x < 0 { // +1 (nesting=0)
		return -1
	} else if x == 0 { // +1 (no nesting penalty)
		if x == 0 { // +2 (1 + nesting=1, not 2)
			return 0
		}
	} else { // +1 (no nesting penalty)
		return 1
	}
	return 2
}

func logicalChains(a, b, c, d bool) bool {
	if a && b && c { // if:+1, &&:+1
		return true
	}
	if a && b || c { // if:+1, &&:+1, ||:+1
		return true
	}
	if a && b || c && d { // if:+1, &&:+1, ||:+1, &&:+1
		return true
	}
	if a && !(b && c) { // if:+1, &&:+1, inner &&:+1
		return true
	}
	return false
}

func switchAndSelect(x any, ch chan int) int {
	switch v := x.(type) { // +1 (nesting=0)
	case int:
		switch v { // +2 (1 + nesting=1)
		case 1, 2:
			return v
		default:
			select { // +3 (1 + nesting=2)
			case ch <- v:
				return 1
			default:
				return 0
			}
		}
	default:
		return -1
	}
}

func jumpsAndLabels(xs []int) int {
	sum := 0
outer:
	for _, x := range xs { // +1 (nesting=0)
		if x < 0 { // +2 (1 + nesting=1)
			break outer // +1 (labeled break, no nesting penalty)
		}
		if x == 0 { // +2 (1 + nesting=1)
			continue outer // +1 (labeled continue, no nesting penalty)
		}
		if x == 99 { // +2 (1 + nesting=1)
			break // +0 (unlabeled)
		}
		if x == 42 { // +2 (1 + nesting=1)
			goto done // +1 (goto, no nesting penalty)
		}
		sum += x
	}
done:
	return sum
}

func factorial(n int) int {
	if n <= 1 { // +1
		return 1
	}
	return n * factorial(n-1) // +1 (direct recursion)
}

type node struct{}

func (n *node) walk(depth int) int {
	if depth <= 0 { // +1
		return 0
	}
	return n.walk(depth - 1) // +1 (direct method recursion)
}

func closureNesting(xs []int) int {
	sum := 0
	apply := func(v int) { // +0 structural, nesting=1
		if v > 0 { // +2 (1 + nesting=1)
			sum += v
		}
	}
	for _, x := range xs { // +1 (nesting=0)
		apply(x)
	}
	return sum
}
`

func TestGoCognitiveComplexity(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{name: "simple", want: 0},
		{name: "nestedIfFor", want: 10},
		{name: "elseIfChain", want: 5},
		{name: "logicalChains", want: 12},
		{name: "switchAndSelect", want: 6},
		{name: "jumpsAndLabels", want: 12},
		{name: "factorial", want: 2},
		{name: "walk", want: 2},
		{name: "closureNesting", want: 3},
	}

	for _, tc := range cases {
		fn := parseGoFuncByName(t, goCognitiveComplexityFixture, tc.name)
		got := goFuncCognitiveComplexity(fn)
		if got != tc.want {
			t.Errorf("goFuncCognitiveComplexity(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestTypeScriptAndTSXCognitiveComplexity(t *testing.T) {
	tsSrc := `
export function flatTS(x: number): number {
  return x + 1;
}

export function elseIfTS(x: number): number {
  if (x < 0) { // +1
    return -1;
  } else if (x === 0) { // +1
    if (x === 0) { // +2 (nesting=1)
      return 0;
    }
    return 0;
  } else { // +1
    return 1;
  }
}

export function loopCatchTernary(items: number[], flag: boolean): number {
  let sum = 0;
  for (const item of items) { // +1 (nesting=0)
    try {
      sum += item > 0 ? item : 0; // ternary: +2 (1 + nesting=1)
    } catch { // catch: +2 (1 + nesting=1)
      sum = flag ? -1 : 0; // ternary: +3 (1 + nesting=2)
    }
  }
  return sum;
}

export function logicalTS(a: boolean, b: boolean, c: boolean): boolean {
  if (a && b && c) { // if:+1, &&:+1
    return true;
  }
  return a && b || c; // &&:+1, ||:+1
}

export function recurseTS(n: number): number {
  if (n <= 1) { // +1
    return 1;
  }
  return n * recurseTS(n - 1); // +1
}

export function closureTS(items: number[]): number {
  const fn = (x: number): number => { // +0, nesting=1
    if (x > 0) { // +2 (1 + nesting=1)
      return x;
    }
    return 0;
  };
  return fn(items.length);
}

export const arrowRecurse = (n: number): number => {
  if (n <= 1) { // +1
    return 1;
  }
  return n * arrowRecurse(n - 1); // +1
};

export function labeledBreakTS(matrix: number[][]): number {
  let found = -1;
  outer: for (const row of matrix) { // +1 (nesting=0)
    for (const v of row) { // +2 (1 + nesting=1)
      if (v === 0) { // +3 (1 + nesting=2)
        break outer; // +1 (labeled break, no nesting penalty)
      }
      found = v;
    }
  }
  return found;
}
`
	tsScores := collectTSFuncComplexities(t, "ts", tsSrc)
	tsWant := map[string]int{
		"flatTS":           0,
		"elseIfTS":         5,
		"loopCatchTernary": 8,
		"logicalTS":        4,
		"recurseTS":        2,
		"closureTS":        2,
		"arrowRecurse":     2,
		"labeledBreakTS":   7,
	}
	for name, want := range tsWant {
		if got := tsScores[name]; got != want {
			t.Errorf("TS %s cognitive complexity = %d, want %d (all=%+v)", name, got, want, tsScores)
		}
	}

	tsxSrc := `
export function StatusBadge(props: { ok: boolean; warn: boolean; active: boolean }) {
  if (!props.active) { // +1
    return null;
  }
  return <div>{props.ok && !props.warn || props.active ? <span>ok</span> : <span>no</span>}</div>;
  // &&:+1, ||:+1, ternary:+1
}
`
	tsxScores := collectTSFuncComplexities(t, "tsx", tsxSrc)
	if got := tsxScores["StatusBadge"]; got != 4 {
		t.Errorf("TSX StatusBadge cognitive complexity = %d, want 4 (all=%+v)", got, tsxScores)
	}
}

func TestCognitiveComplexityTelemetryNonBlockingByDefault(t *testing.T) {
	fsys := fstest.MapFS{
		"pkg/complex.go": {Data: []byte(`package pkg

func busy(xs []int, flag bool) int {
	sum := 0
	if flag { // +1
		for _, x := range xs { // +2
			if x > 0 && x < 10 || x == 99 { // +3 (if) +1 (&&) +1 (||) = +5
				sum += x
			}
		}
	}
	return sum
}
`)},
		"web/app.tsx": {Data: []byte(`export function Panel(props: { show: boolean; a: boolean; b: boolean }) {
  if (!props.show) {
    return null;
  }
  return <div>{props.a && props.b ? <span>yes</span> : <span>no</span>}</div>;
}
`)},
	}

	// Default budget has MaxCognitiveComplexity == 0: telemetry populated, OK == true, 0 violations.
	rep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS(default): %v", err)
	}
	if !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("expected OK=true and 0 violations with default MaxCognitiveComplexity=0, got ok=%v violations=%+v", rep.OK, rep.Violations)
	}
	if rep.Metrics.MaxCognitiveComplexity != 8 {
		t.Fatalf("Metrics.MaxCognitiveComplexity = %d, want 8", rep.Metrics.MaxCognitiveComplexity)
	}
	if rep.Breakdown.Main.MaxCognitiveComplexity != 8 {
		t.Fatalf("Breakdown.Main.MaxCognitiveComplexity = %d, want 8", rep.Breakdown.Main.MaxCognitiveComplexity)
	}

	// Enabling MaxCognitiveComplexity == 5 flags busy (8) but not Panel (3).
	strictBudget := DefaultErosionBudget()
	strictBudget.MaxCognitiveComplexity = 5
	strictRep, err := CheckErosionFS(fsys, strictBudget)
	if err != nil {
		t.Fatalf("CheckErosionFS(strict): %v", err)
	}
	if strictRep.OK || len(strictRep.Violations) != 1 {
		t.Fatalf("expected 1 violation with MaxCognitiveComplexity=5, got ok=%v violations=%+v", strictRep.OK, strictRep.Violations)
	}
	v := strictRep.Violations[0]
	if v.File != "pkg/complex.go" || v.Symbol != "busy" || v.Metric != metricFuncCognitiveComplexity || v.Actual != 8 || v.Limit != 5 {
		t.Fatalf("unexpected violation: %+v", v)
	}
	if v.Remediation == nil || v.Remediation.RuleID != "arch.func-too-complex" {
		t.Fatalf("unexpected remediation: %+v", v.Remediation)
	}
}

func TestCognitiveComplexityRatchet(t *testing.T) {
	baseCode := []byte(`package pkg

func legacyComplex(xs []int, flag bool) int {
	sum := 0
	if flag { // +1
		for _, x := range xs { // +2
			if x > 0 { // +3 -> total 6
				sum += x
			}
		}
	}
	return sum
}
`)
	grownCode := []byte(`package pkg

func legacyComplex(xs []int, flag bool) int {
	sum := 0
	if flag { // +1
		for _, x := range xs { // +2
			if x > 0 && x < 10 { // +3 +1 -> total 7
				sum += x
			}
		}
	}
	return sum
}
`)
	withNewComplex := []byte(`package pkg

func legacyComplex(xs []int, flag bool) int {
	sum := 0
	if flag {
		for _, x := range xs {
			if x > 0 {
				sum += x
			}
		}
	}
	return sum
}

func brandNewComplex(xs []int, ok bool) int {
	total := 0
	if ok { // +1
		for _, x := range xs { // +2
			if x > 0 { // +3 -> total 6
				total += x
			}
		}
	}
	return total
}
`)

	budget := DefaultErosionBudget()
	budget.MaxCognitiveComplexity = 5

	// 1. Existing complex function unchanged -> BaselineViolations, OK == true.
	baseFS := fstest.MapFS{"pkg/a.go": {Data: baseCode}}
	sameHeadFS := fstest.MapFS{"pkg/a.go": {Data: baseCode}}
	sameRep, err := CompareErosionFS(baseFS, sameHeadFS, budget)
	if err != nil {
		t.Fatalf("CompareErosionFS(unchanged): %v", err)
	}
	if !sameRep.OK || len(sameRep.Violations) != 0 {
		t.Fatalf("expected OK=true for unchanged baseline complexity, got ok=%v violations=%+v", sameRep.OK, sameRep.Violations)
	}
	if len(sameRep.BaselineViolations) != 1 || sameRep.BaselineViolations[0].Metric != metricFuncCognitiveComplexity || sameRep.BaselineViolations[0].Status != "unchanged" {
		t.Fatalf("expected 1 unchanged baseline violation, got %+v", sameRep.BaselineViolations)
	}

	// 2. Existing complex function grows from 6 to 7 -> blocks (OK == false, status == "grown").
	grownRep, err := CompareErosionFS(baseFS, fstest.MapFS{"pkg/a.go": {Data: grownCode}}, budget)
	if err != nil {
		t.Fatalf("CompareErosionFS(grown): %v", err)
	}
	if grownRep.OK || len(grownRep.Violations) != 1 {
		t.Fatalf("expected grown complexity to block, got ok=%v violations=%+v", grownRep.OK, grownRep.Violations)
	}
	gv := grownRep.Violations[0]
	if gv.Metric != metricFuncCognitiveComplexity || gv.Status != "grown" || gv.Actual != 7 || gv.BaseActual == nil || *gv.BaseActual != 6 {
		t.Fatalf("unexpected grown violation: %+v", gv)
	}
	if gv.Remediation == nil || gv.Remediation.RuleID != "arch.func-too-complex" {
		t.Fatalf("unexpected remediation on grown violation: %+v", gv.Remediation)
	}

	// 3. New complex function added while legacy stays unchanged -> legacy in baseline, new blocks.
	newRep, err := CompareErosionFS(baseFS, fstest.MapFS{"pkg/a.go": {Data: withNewComplex}}, budget)
	if err != nil {
		t.Fatalf("CompareErosionFS(new): %v", err)
	}
	if newRep.OK || len(newRep.Violations) != 1 || len(newRep.BaselineViolations) != 1 {
		t.Fatalf("expected 1 new blocking and 1 baseline violation, got ok=%v violations=%+v baseline=%+v", newRep.OK, newRep.Violations, newRep.BaselineViolations)
	}
	nv := newRep.Violations[0]
	if nv.Symbol != "brandNewComplex" || nv.Metric != metricFuncCognitiveComplexity || nv.Status != "new" || nv.Actual != 6 {
		t.Fatalf("unexpected new violation: %+v", nv)
	}
}

func TestErosionPolicyMaxCognitiveComplexity(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".vernier"), 0700); err != nil {
		t.Fatal(err)
	}

	policyPath := filepath.Join(dir, ".vernier", "policy.yaml")
	if err := os.WriteFile(policyPath, []byte("version: 1\nprofile: standard\nerosion:\n  max_cognitive_complexity: 15\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := ProjectErosionBudget(dir)
	if err != nil {
		t.Fatalf("ProjectErosionBudget(valid): %v", err)
	}
	if b.MaxCognitiveComplexity != 15 {
		t.Fatalf("MaxCognitiveComplexity = %d, want 15", b.MaxCognitiveComplexity)
	}

	if err := os.WriteFile(policyPath, []byte("version: 1\nprofile: standard\nerosion:\n  max_cognitive_complexity: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectErosionBudget(dir); err == nil {
		t.Fatalf("expected error for max_cognitive_complexity: 0")
	}
}
