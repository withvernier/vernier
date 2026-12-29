package mergepolicy

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.yaml.in/yaml/v3"
)

func TestParseHoldoutAndCanaryChecks(t *testing.T) {
	got, err := Parse([]byte(`{
		"*": {
			"command": "go test ./...",
			"accept_verified_scenarios": true,
			"protected_paths": ["./tests/frozen/", "tests/frozen/"]
		},
		"holdout-auth": {
			"command": "go test ./internal/auth -run TestHoldout",
			"holdout": true,
			"protected_paths": ["internal/auth/holdout_test.go", "tests\\holdout\\"]
		},
		"canary-api": {
			"command": "go test ./internal/api -run TestCanary",
			"paths": ["internal/api/"],
			"canary": true,
			"protected_paths": ["internal/api/canary_*.go"]
		}
	}`))
	if err != nil {
		t.Fatalf("Parse holdout/canary policy failed: %v", err)
	}

	want := map[string]Check{
		"*": {
			Command:        "go test ./...",
			AcceptVerified: true,
			ProtectedPaths: []string{"tests/frozen/"},
		},
		"holdout-auth": {
			Command:        "go test ./internal/auth -run TestHoldout",
			Holdout:        true,
			ProtectedPaths: []string{"internal/auth/holdout_test.go", "tests/holdout/"},
		},
		"canary-api": {
			Command:        "go test ./internal/api -run TestCanary",
			Paths:          []string{"internal/api/"},
			Canary:         true,
			ProtectedPaths: []string{"internal/api/canary_*.go"},
		},
	}
	if diff := cmp.Diff(want, got.Checks); diff != "" {
		t.Fatalf("parsed holdout/canary checks (-want +got):\n%s", diff)
	}
}

func TestCheckYAMLRoundTripWithHoldoutFields(t *testing.T) {
	rawYAML := strings.Join([]string{
		"command: go test ./holdout/...",
		"paths:",
		"  - internal/billing/",
		"holdout: true",
		"canary: false",
		"protected_paths:",
		"  - tests/holdout/",
		"  - internal/billing/holdout_test.go",
	}, "\n")

	var decoded Check
	if err := yaml.Unmarshal([]byte(rawYAML), &decoded); err != nil {
		t.Fatalf("yaml.Unmarshal failed: %v", err)
	}
	want := Check{
		Command:        "go test ./holdout/...",
		Paths:          []string{"internal/billing/"},
		Holdout:        true,
		Canary:         false,
		ProtectedPaths: []string{"tests/holdout/", "internal/billing/holdout_test.go"},
	}
	if diff := cmp.Diff(want, decoded); diff != "" {
		t.Fatalf("decoded YAML Check (-want +got):\n%s", diff)
	}

	plainBytes, err := yaml.Marshal(Check{Command: "make check"})
	if err != nil {
		t.Fatalf("yaml.Marshal failed: %v", err)
	}
	plain := string(plainBytes)
	for _, omitted := range []string{"holdout", "canary", "protected_paths"} {
		if strings.Contains(plain, omitted) {
			t.Fatalf("expected %q to be omitted by default, got:\n%s", omitted, plain)
		}
	}
}

func TestParseRejectsInvalidHoldoutConfig(t *testing.T) {
	for _, raw := range []string{
		`{"unit":{"command":"go test","holdout":false,"canary":false}}`,
		`{"unit":{"command":"go test","holdout":"true"}}`,
		`{"unit":{"command":"go test","canary":1}}`,
		`{"unit":{"command":"go test","holdout":true,"protected_paths":[]}}`,
		`{"unit":{"command":"go test","holdout":true,"protected_paths":null}}`,
		`{"unit":{"command":"go test","holdout":true,"protected_paths":["../private_value"]}}`,
		`{"unit":{"command":"go test","canary":true,"protected_paths":["/abs/private_value"]}}`,
		`{"unit":{"command":"go test","holdout":true,"protected_paths":["bad/[glob"]}}`,
		`{"*":{"command":"go test","protected_paths":[]}}`,
	} {
		got, err := Parse([]byte(raw))
		if err == nil || got.Checks != nil || strings.Contains(err.Error(), "private_value") {
			t.Errorf("Parse(%q) = %+v, %v; want error without leaking private_value", raw, got, err)
		}
	}
}

func TestIsAlwaysRunCheckAndMatchesPaths(t *testing.T) {
	regular := Check{Command: "bun test", Paths: []string{"web/"}}
	holdout := Check{Command: "go test ./holdout/...", Paths: []string{"internal/"}, Holdout: true}
	canary := Check{Command: "go test ./canary/...", Paths: []string{"api/"}, Canary: true}
	both := Check{Command: "go test ./critical/...", Paths: []string{"core/"}, Holdout: true, Canary: true}

	if IsAlwaysRunCheck(regular) {
		t.Fatal("regular check must not be always-run")
	}
	for _, c := range []Check{holdout, canary, both} {
		if !IsAlwaysRunCheck(c) {
			t.Fatalf("expected always-run check for %+v", c)
		}
		if !c.MatchesPaths([]string{"docs/unrelated.md"}) {
			t.Fatalf("holdout/canary check %+v must ignore paths filter", c)
		}
	}
}

func TestSelectChecksWithHoldouts(t *testing.T) {
	checks := []Check{
		{Command: "web-unit", Paths: []string{"web/"}},
		{Command: "holdout-security", Paths: []string{"internal/auth/"}, Holdout: true, ProtectedPaths: []string{"tests/holdout/"}},
		{Command: "docs-lint", Paths: []string{"docs/"}},
		{Command: "canary-billing", Paths: []string{"docs/"}, Canary: true, ProtectedPaths: []string{"tests/canary/"}},
		{Command: "global-lint"},
	}

	selected, holdoutCount := SelectChecksWithHoldouts(checks, []string{"docs/guide.md"})
	if holdoutCount != 2 {
		t.Fatalf("holdoutCount = %d, want 2", holdoutCount)
	}
	wantCommands := []string{"holdout-security", "docs-lint", "canary-billing", "global-lint"}
	gotCommands := make([]string, len(selected))
	for i, c := range selected {
		gotCommands[i] = c.Command
	}
	if diff := cmp.Diff(wantCommands, gotCommands); diff != "" {
		t.Fatalf("selected checks order/deduplication mismatch (-want +got):\n%s", diff)
	}

	emptySel, emptyCount := SelectChecksWithHoldouts(nil, []string{"docs/guide.md"})
	if len(emptySel) != 0 || emptyCount != 0 {
		t.Fatalf("empty checks must return empty selection: %+v, %d", emptySel, emptyCount)
	}
}

func TestValidateHoldoutIntegrity(t *testing.T) {
	checks := []Check{
		{
			Command:        "regular-check",
			Paths:          []string{"internal/"},
			ProtectedPaths: []string{"internal/regular_test.go"},
		},
		{
			Command:        "go test ./holdout/auth",
			Holdout:        true,
			ProtectedPaths: []string{"tests/holdout/", "internal/auth/frozen_*.go"},
		},
		{
			Command:        "go test ./canary/api",
			Canary:         true,
			ProtectedPaths: []string{"tests/canary/**/*.go"},
		},
	}

	if v := ValidateHoldoutIntegrity(checks, nil); len(v) != 0 {
		t.Fatalf("empty diffPaths must yield 0 violations, got %+v", v)
	}
	if v := ValidateHoldoutIntegrity(checks, []string{"internal/service/handler.go", "internal/regular_test.go"}); len(v) != 0 {
		t.Fatalf("clean diff must yield 0 violations, got %+v", v)
	}

	diffPaths := []string{
		"internal/auth/handler.go",
		"./tests\\holdout\\auth_suite_test.go",
		"tests/holdout/auth_suite_test.go",
		"internal/auth/frozen_policy_test.go",
		"tests/canary/v1/regression_test.go",
	}
	violations := ValidateHoldoutIntegrity(checks, diffPaths)
	if len(violations) != 3 {
		t.Fatalf("got %d violations, want 3: %+v", len(violations), violations)
	}

	want := []HoldoutViolation{
		{
			CheckName:    "go test ./holdout/auth",
			Kind:         HoldoutKindHoldout,
			ViolatedPath: "tests/holdout/auth_suite_test.go",
			Pattern:      "tests/holdout/",
		},
		{
			CheckName:    "go test ./holdout/auth",
			Kind:         HoldoutKindHoldout,
			ViolatedPath: "internal/auth/frozen_policy_test.go",
			Pattern:      "internal/auth/frozen_*.go",
		},
		{
			CheckName:    "go test ./canary/api",
			Kind:         HoldoutKindCanary,
			ViolatedPath: "tests/canary/v1/regression_test.go",
			Pattern:      "tests/canary/**/*.go",
		},
	}
	for i := range want {
		got := violations[i]
		if got.CheckName != want[i].CheckName || got.Kind != want[i].Kind || got.ViolatedPath != want[i].ViolatedPath || got.Pattern != want[i].Pattern || got.Message == "" {
			t.Fatalf("violation[%d] = %+v, want %+v with non-empty Message", i, got, want[i])
		}
	}

	named := map[string]Check{
		"canary-api":   checks[2],
		"holdout-auth": checks[1],
	}
	namedViolations := ValidateNamedHoldoutIntegrity(named, []string{"tests/canary/v1/regression_test.go", "tests/holdout/a_test.go"})
	if len(namedViolations) != 2 {
		t.Fatalf("got %d named violations, want 2: %+v", len(namedViolations), namedViolations)
	}
	if namedViolations[0].CheckName != "canary-api" || namedViolations[0].Kind != HoldoutKindCanary {
		t.Fatalf("unexpected namedViolations[0]: %+v", namedViolations[0])
	}
	if namedViolations[1].CheckName != "holdout-auth" || namedViolations[1].Kind != HoldoutKindHoldout {
		t.Fatalf("unexpected namedViolations[1]: %+v", namedViolations[1])
	}
}

func TestProtectedPathsCaseFoldingUnicodeNFCAndDirectoryMatching(t *testing.T) {
	checks := map[string]Check{
		"holdout-dir-no-slash": {
			Command:        "go test ./tests/holdout",
			Holdout:        true,
			ProtectedPaths: []string{"tests/holdout", "tests/caf\u00e9/frozen_test.go"},
		},
		"canary-glob": {
			Command:        "go test ./tests/canary",
			Canary:         true,
			ProtectedPaths: []string{"tests/canary/*.go", "tests/deep/**/*.go"},
		},
	}

	// Case-folding, Unicode NFD vs NFC, and bare directory without trailing '/' must match.
	diffViolations := ValidateNamedHoldoutIntegrity(checks, []string{
		"TESTS/Holdout/auth_test.go",
		"tests/cafe\u0301/FROZEN_TEST.go",
		"tests/holdout_other/ok_test.go",
	})
	if len(diffViolations) != 2 {
		t.Fatalf("got %d diff violations, want 2: %+v", len(diffViolations), diffViolations)
	}

	// Plan paths with trailing '/' must catch protected files/globs nested underneath,
	// while narrower non-overlapping subdirectories must not false-positive.
	planViolations := ValidateNamedHoldoutPlanPaths(checks, []string{
		"tests/canary/sub/",
		"tests/deep/v1/",
		"tests/holdout/",
		"tests/holdout_other/",
	})
	if len(planViolations) != 2 {
		t.Fatalf("got %d plan violations, want 2: %+v", len(planViolations), planViolations)
	}
	if planViolations[0].CheckName != "canary-glob" || planViolations[0].ViolatedPath != "tests/deep/v1/" {
		t.Fatalf("unexpected planViolations[0]: %+v", planViolations[0])
	}
	if planViolations[1].CheckName != "holdout-dir-no-slash" || planViolations[1].ViolatedPath != "tests/holdout/" {
		t.Fatalf("unexpected planViolations[1]: %+v", planViolations[1])
	}
}
