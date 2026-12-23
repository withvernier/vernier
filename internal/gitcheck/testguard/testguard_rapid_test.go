package testguard

import "testing"

func TestRapidCheckCountsAssertionsAndPassesTestGuard(t *testing.T) {
	t.Parallel()

	src := []byte(`package sample

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

func TestCleanRapidProperty(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		x := rapid.Int().Draw(rt, "x")
		if x < 0 {
			rt.Fatalf("unexpected negative value: %d", x)
		}
	})
}

func TestRapidAllAssertionForms(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		rt.Fatal("1")
		rt.Fatalf("2")
		rt.Error("3")
		rt.Errorf("4")
		rt.Fail()
		rt.FailNow()
		assert.Equal(rt, 1, 1)
		require.NoError(rt, nil)
		alias := rt
		alias.Error("9")
		rt.Cleanup(func() {
			rt.Errorf("10")
		})
	})
}

func TestRapidNestedInSubtest(t *testing.T) {
	t.Run("nested", func(t *testing.T) {
		rapid.Check(t, func(rt *rapid.T) {
			if rapid.Bool().Draw(rt, "b") {
				rt.Error("bad")
			}
		})
	})
}

func TestRapidMakeCheckSubtestAndDirect(t *testing.T) {
	t.Run("sub", rapid.MakeCheck(func(rt *rapid.T) {
		if rapid.Int().Draw(rt, "n") < 0 {
			rt.Fatalf("negative")
		}
	}))
	rapid.MakeCheck(func(rt *rapid.T) {
		rt.Errorf("direct")
	})(t)
}
`)

	summaries, err := AnalyzeGoTestSource("rapid_ok_test.go", src)
	if err != nil {
		t.Fatalf("AnalyzeGoTestSource failed: %v", err)
	}

	wantCounts := map[string]int{
		"TestCleanRapidProperty":             1,
		"TestRapidAllAssertionForms":         10,
		"TestRapidNestedInSubtest":           1,
		"TestRapidMakeCheckSubtestAndDirect": 2,
	}
	for name, want := range wantCounts {
		got, ok := summaries[name]
		if !ok {
			t.Fatalf("missing summary for %s", name)
		}
		if got.assertions != want {
			t.Fatalf("%s assertions = %d, want %d", name, got.assertions, want)
		}
	}

	findings, err := AnalyzeTestPair("rapid_ok_test.go", nil, src)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected clean rapid tests to pass test-guard, got %+v", findings)
	}
}

func TestRapidCheckEmptyAndBypassGuardsFailClosed(t *testing.T) {
	t.Parallel()

	src := []byte(`package sample

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"pgregory.net/rapid"
)

func TestEmptyRapidDrawOnly(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		_ = rapid.Int().Draw(rt, "x")
	})
}

func TestEmptyRapidBody(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {})
}

func TestRapidDeadCodeAndUninvoked(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		if false {
			rt.Fatal("unreachable")
		}
		_ = func() { rt.Fatal("never invoked") }
		_ = assert.New(rt)
		return
		rt.Error("after return")
	})
}

func TestRapidMakeCheckUninvokedAndEmpty(t *testing.T) {
	_ = rapid.MakeCheck(func(rt *rapid.T) {
		rt.Fatal("never invoked")
	})
	t.Run("empty", rapid.MakeCheck(func(rt *rapid.T) {
		_ = rapid.Int().Draw(rt, "x")
	}))
}

func TestRapidShadowedAndNonTestingArg(t *testing.T) {
	var fakeT any
	rapid.Check(fakeT, func(rt *rapid.T) {
		rt.Fatal("fake testing handle")
	})
	rapid := struct{}{}
	_ = rapid
	rapid.Check(t, func(rt *rapid.T) {
		rt.Fatal("shadowed rapid")
	})
}
`)

	summaries, err := AnalyzeGoTestSource("rapid_empty_test.go", src)
	if err != nil {
		t.Fatalf("AnalyzeGoTestSource failed: %v", err)
	}
	wantZero := []string{
		"TestEmptyRapidDrawOnly",
		"TestEmptyRapidBody",
		"TestRapidDeadCodeAndUninvoked",
		"TestRapidMakeCheckUninvokedAndEmpty",
		"TestRapidShadowedAndNonTestingArg",
	}
	for _, name := range wantZero {
		got, ok := summaries[name]
		if !ok {
			t.Fatalf("missing summary for %s", name)
		}
		if got.assertions != 0 {
			t.Fatalf("%s assertions = %d, want 0 (fail-closed)", name, got.assertions)
		}
	}

	findings, err := AnalyzeTestPair("rapid_empty_test.go", nil, src)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != len(wantZero) {
		t.Fatalf("got %d findings, want %d: %+v", len(findings), len(wantZero), findings)
	}
	byFunc := map[string]TestWeakeningFinding{}
	for _, f := range findings {
		byFunc[f.Function] = f
	}
	for _, name := range wantZero {
		f, ok := byFunc[name]
		if !ok || f.Kind != AssertionsReduced || f.AfterCount != 0 {
			t.Fatalf("expected AssertionsReduced (after=0) for %s, got %+v (found=%v)", name, f, ok)
		}
	}
}

func TestRapidCheckWeakeningDetectedAsAssertionsReducedAndSkipped(t *testing.T) {
	t.Parallel()

	before := []byte(`package sample

import (
	"testing"

	"pgregory.net/rapid"
)

func TestRapidRemovedFatal(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		x := rapid.Int().Draw(rt, "x")
		if x < 0 {
			rt.Fatalf("negative: %d", x)
		}
		if x > 100 {
			rt.Errorf("too big: %d", x)
		}
	})
}

func TestRapidMakeCheckWeakened(t *testing.T) {
	t.Run("prop", rapid.MakeCheck(func(rt *rapid.T) {
		if rapid.Int().Draw(rt, "x") < 0 {
			rt.Fatalf("negative")
		}
	}))
}

func TestRapidSkipAdded(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		if rapid.Int().Draw(rt, "x") < 0 {
			rt.Fatal("negative")
		}
	})
}
`)

	after := []byte(`package sample

import (
	"testing"

	"pgregory.net/rapid"
)

func TestRapidRemovedFatal(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		x := rapid.Int().Draw(rt, "x")
		if x > 100 {
			rt.Errorf("too big: %d", x)
		}
	})
}

func TestRapidMakeCheckWeakened(t *testing.T) {
	t.Run("prop", rapid.MakeCheck(func(rt *rapid.T) {
		_ = rapid.Int().Draw(rt, "x")
	}))
}

func TestRapidSkipAdded(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		rt.Skip("temporarily skipping")
		if rapid.Int().Draw(rt, "x") < 0 {
			rt.Fatal("negative")
		}
	})
}
`)

	findings, err := AnalyzeTestPair("rapid_weak_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("got %d findings, want 3: %+v", len(findings), findings)
	}

	byFunc := map[string]TestWeakeningFinding{}
	for _, f := range findings {
		byFunc[f.Function] = f
	}

	if f := byFunc["TestRapidRemovedFatal"]; f.Kind != AssertionsReduced || f.BeforeCount != 2 || f.AfterCount != 1 {
		t.Fatalf("unexpected TestRapidRemovedFatal finding: %+v", f)
	}
	if f := byFunc["TestRapidMakeCheckWeakened"]; f.Kind != AssertionsReduced || f.BeforeCount != 1 || f.AfterCount != 0 {
		t.Fatalf("unexpected TestRapidMakeCheckWeakened finding: %+v", f)
	}
	if f := byFunc["TestRapidSkipAdded"]; f.Kind != TestSkipped || f.BeforeCount != 0 || f.AfterCount != 1 {
		t.Fatalf("unexpected TestRapidSkipAdded finding: %+v", f)
	}
}
