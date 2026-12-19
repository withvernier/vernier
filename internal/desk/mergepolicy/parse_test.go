package mergepolicy

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseChecks(t *testing.T) {
	got, err := Parse([]byte(`{
		"*": {"command":"  make check\n", "accept_verified_scenarios":true},
		"API contract": "  go test ./api  ",
		"derived_artifacts": []
	}`))
	want := map[string]Check{
		"*":            {Command: "make check", AcceptVerified: true},
		"API contract": {Command: "go test ./api"},
	}
	if err != nil || got.DerivedArtifacts == nil || len(got.DerivedArtifacts) != 0 {
		t.Fatalf("mixed checks = %+v, %v", got, err)
	}
	if diff := cmp.Diff(want, got.Checks); diff != "" {
		t.Fatalf("mixed checks (-want +got):\n%s", diff)
	}
	got, err = Parse([]byte(`{"*":"make check"}`))
	if err != nil || got.DerivedArtifacts != nil || got.Checks["*"] != (Check{Command: "make check"}) {
		t.Fatalf("plain wildcard must not opt in to verified scenarios: %+v, %v", got, err)
	}
}

func TestParseDerivedOnlyPreservesBuildOrder(t *testing.T) {
	got, err := Parse([]byte(`{"derived_artifacts":[
		{"triggers":["src/","config","src/"],"outputs":["tmp/","gen/","tmp/"],"command":"  generate  "},
		{"triggers":["gen/"],"outputs":["dist/"],"command":"bundle"}
	]}`))
	want := []DerivedArtifactRule{
		{Triggers: []string{"config", "src/"}, Outputs: []string{"gen/", "tmp/"}, Command: "generate"},
		{Triggers: []string{"gen/"}, Outputs: []string{"dist/"}, Command: "bundle"},
	}
	if err != nil || len(got.Checks) != 0 {
		t.Fatalf("derived-only policy = %+v, %v", got, err)
	}
	if diff := cmp.Diff(want, got.DerivedArtifacts); diff != "" {
		t.Fatalf("derived-only policy (-want +got):\n%s", diff)
	}
}

func TestParseRejectsInvalidPolicyAsAWhole(t *testing.T) {
	for _, raw := range []string{
		"", `null`, `[]`, `{}`, `{"*":"ok"} {}`, `{"derived_artifacts":[]}`, `{"*":"ok","derived_artifacts":null}`,
		`{"  ":"ok"}`, `{"*":"\t "}`, `{"*":"ok","unit":"bad\u0000command"}`,
		`{"unit":{"command":"test"}}`, `{"*":{"accept_verified_scenarios":true}}`,
		`{"*":{"command":"ok","accept_verified_scenarios":"true"}}`,
		`{"*":{"command":"ok","private_value":true}}`,
		`{"*":"ok","derived_artifacts":[{"triggers":["src/"],"outputs":["gen/"],"command":"build","private_value":1}]}`,
		`{"*":"ok","derived_artifacts":[{"triggers":["../src"],"outputs":["gen/"],"command":"build"}]}`,
		`{"derived_artifacts":[{"triggers":["src/"],"outputs":[".git/hooks"],"command":"build"}]}`,
	} {
		got, err := Parse([]byte(raw))
		if err == nil || got.Checks != nil || got.DerivedArtifacts != nil || strings.Contains(err.Error(), "private_value") {
			t.Errorf("Parse(%q) = %+v, %v, want zero policy and sanitized error", raw, got, err)
		}
	}
}

func TestParseVerifyOnly(t *testing.T) {
	for _, value := range []string{"true", "false", "null", `"true"`, "1"} {
		p, err := Parse([]byte(`{"derived_artifacts":[{"triggers":["src/"],"outputs":["dist/"],"command":"private_value","verify_only":` + value + `}]}`))
		if value == "true" || value == "false" {
			if err != nil || len(p.DerivedArtifacts) != 1 || bool(p.DerivedArtifacts[0].VerifyOnly) != (value == "true") {
				t.Fatalf("verify_only=%s: %v", value, err)
			}
		} else if err == nil || p.DerivedArtifacts != nil || strings.Contains(err.Error(), "private_value") {
			t.Fatalf("expected invalid verify_only=%s: %v", value, err)
		}
	}
}
