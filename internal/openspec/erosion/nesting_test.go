package erosion

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func nestingGoAndTSFixture() fstest.MapFS {
	return fstest.MapFS{
		"pkg/logic.go": {Data: []byte(`package pkg

func flat(x int) int {
	return x + 1
}

func elseIfChain(x int) int {
	if x < 0 {
		return -1
	} else if x == 0 {
		return 0
	} else if x == 1 {
		return 1
	} else {
		return 2
	}
}

func deepGo(xs []int, ch chan int) int {
	total := 0
	if len(xs) > 0 {
		for _, v := range xs {
			switch v {
			case 1:
				select {
				case ch <- v:
					total += v
				default:
				}
			}
		}
	}
	return total
}
`)},
		"web/src/calc.ts": {Data: []byte(`export function flatTS(x: number): number {
  return x * 2;
}

export function chainTS(x: number): number {
  if (x < 0) {
    return -1;
  } else if (x === 0) {
    return 0;
  } else if (x === 1) {
    return 1;
  } else {
    return 2;
  }
}

export function deepTS(items: number[]): number {
  let sum = 0;
  if (items.length > 0) {
    for (const item of items) {
      try {
        switch (item) {
          case 1:
            sum += 1;
            break;
          default:
            sum += item;
        }
      } catch {
        sum = 0;
      }
    }
  }
  return sum;
}
`)},
	}
}

func TestMaxNestingGoAndTypeScript(t *testing.T) {
	fsys := nestingGoAndTSFixture()

	// Default budget has MaxNesting == 0: reports metric without failing OK.
	defaultRep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS(default): %v", err)
	}
	if !defaultRep.OK || len(defaultRep.Violations) != 0 {
		t.Fatalf("expected OK=true with default MaxNesting=0, got ok=%v violations=%+v", defaultRep.OK, defaultRep.Violations)
	}
	if defaultRep.Metrics.MaxNesting != 4 {
		t.Fatalf("Metrics.MaxNesting = %d, want 4", defaultRep.Metrics.MaxNesting)
	}
	if defaultRep.Breakdown.Main.MaxNesting != 4 {
		t.Fatalf("Breakdown.Main.MaxNesting = %d, want 4", defaultRep.Breakdown.Main.MaxNesting)
	}

	// With MaxNesting == 3, both deepGo (depth 4) and deepTS (depth 4) must trigger func_nesting,
	// while flat and elseIfChain/chainTS (depth <= 1) must not.
	strictBudget := DefaultErosionBudget()
	strictBudget.MaxNesting = 3
	strictRep, err := CheckErosionFS(fsys, strictBudget)
	if err != nil {
		t.Fatalf("CheckErosionFS(strict): %v", err)
	}
	if strictRep.OK {
		t.Fatalf("expected OK=false when MaxNesting=3, got report=%+v", strictRep)
	}
	if len(strictRep.Violations) != 2 {
		t.Fatalf("got %d violations, want 2: %+v", len(strictRep.Violations), strictRep.Violations)
	}

	v0 := strictRep.Violations[0]
	if v0.File != "pkg/logic.go" || v0.Symbol != "deepGo" || v0.Metric != "func_nesting" || v0.Actual != 4 || v0.Limit != 3 || v0.Line != 19 {
		t.Fatalf("unexpected first violation: %+v", v0)
	}
	if v0.Remediation == nil || v0.Remediation.RuleID != "arch.func-too-nested" {
		t.Fatalf("unexpected remediation on first violation: %+v", v0.Remediation)
	}

	v1 := strictRep.Violations[1]
	if v1.File != "web/src/calc.ts" || v1.Symbol != "deepTS" || v1.Metric != "func_nesting" || v1.Actual != 4 || v1.Limit != 3 || v1.Line != 17 {
		t.Fatalf("unexpected second violation: %+v", v1)
	}
	if v1.Remediation == nil || v1.Remediation.RuleID != "arch.func-too-nested" {
		t.Fatalf("unexpected remediation on second violation: %+v", v1.Remediation)
	}
}

func TestMaxNestingElseIfNotCountedAsNested(t *testing.T) {
	fsys := fstest.MapFS{
		"pkg/chain.go": {Data: []byte(`package pkg

func classify(n int) string {
	if n == 1 {
		return "a"
	} else if n == 2 {
		return "b"
	} else if n == 3 {
		return "c"
	} else if n == 4 {
		return "d"
	}
	return "other"
}
`)},
		"web/chain.ts": {Data: []byte(`export function classify(n: number): string {
  if (n === 1) {
    return "a";
  } else if (n === 2) {
    return "b";
  } else if (n === 3) {
    return "c";
  } else if (n === 4) {
    return "d";
  }
  return "other";
}
`)},
		"py/chain.py": {Data: []byte(`def classify(n):
    if n == 1:
        return "a"
    elif n == 2:
        return "b"
    elif n == 3:
        return "c"
    else:
        return "other"
`)},
	}

	budget := DefaultErosionBudget()
	budget.MaxNesting = 1
	rep, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if !rep.OK || rep.Metrics.MaxNesting != 1 {
		t.Fatalf("else-if chain should have depth 1: ok=%v max_nesting=%d violations=%+v", rep.OK, rep.Metrics.MaxNesting, rep.Violations)
	}
}

func TestMaxNestingPolyglotControlFlow(t *testing.T) {
	fsys := fstest.MapFS{
		"py/mod.py": {Data: []byte(`def run(items):
    if items:
        for x in items:
            try:
                if x > 0:
                    return x
            except ValueError:
                return 0
    return -1
`)},
		"rs/lib.rs": {Data: []byte(`fn run(items: &[i32]) -> i32 {
    if !items.is_empty() {
        for x in items {
            match x {
                1 => return 1,
                _ => {}
            }
        }
    }
    0
}
`)},
		"java/App.java": {Data: []byte(`class App {
    int run(int[] items) {
        if (items.length > 0) {
            for (int x : items) {
                try {
                    if (x > 0) {
                        return x;
                    }
                } catch (RuntimeException e) {
                    return 0;
                }
            }
        }
        return -1;
    }
}
`)},
		"swift/App.swift": {Data: []byte(`func run(items: [Int]) -> Int {
    guard !items.isEmpty else { return 0 }
    if items.count > 1 {
        for x in items {
            switch x {
            case 1:
                return 1
            default:
                break
            }
        }
    }
    return 0
}
`)},
		"kt/App.kt": {Data: []byte(`fun run(items: List<Int>): Int {
    if (items.isNotEmpty()) {
        for (x in items) {
            when (x) {
                1 -> return 1
                else -> {}
            }
        }
    }
    return 0
}
`)},
	}

	budget := DefaultErosionBudget()
	budget.MaxNesting = 2
	rep, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if rep.Metrics.MaxNesting != 4 {
		t.Fatalf("Metrics.MaxNesting = %d, want 4 (violations=%+v)", rep.Metrics.MaxNesting, rep.Violations)
	}

	got := make(map[string]float64, len(rep.Violations))
	for _, v := range rep.Violations {
		if v.Metric != "func_nesting" {
			t.Fatalf("unexpected violation metric: %+v", v)
		}
		got[v.File] = v.Actual
	}
	want := map[string]float64{
		"java/App.java":   4,
		"kt/App.kt":       3,
		"py/mod.py":       4,
		"rs/lib.rs":       3,
		"swift/App.swift": 3,
	}
	for file, depth := range want {
		if got[file] != depth {
			t.Errorf("%s nesting = %.0f, want %.0f (all=%+v)", file, got[file], depth, got)
		}
	}
}

func TestErosionPolicyMaxNesting(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".vernier"), 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte("version: 1\nprofile: standard\nerosion:\n  max_nesting: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := ProjectErosionBudget(dir)
	if err != nil {
		t.Fatalf("ProjectErosionBudget(valid): %v", err)
	}
	if b.MaxNesting != 4 {
		t.Fatalf("MaxNesting = %d, want 4", b.MaxNesting)
	}

	if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte("version: 1\nprofile: standard\nerosion:\n  max_nesting: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectErosionBudget(dir); err == nil {
		t.Fatalf("expected error for max_nesting: 0")
	}
}
