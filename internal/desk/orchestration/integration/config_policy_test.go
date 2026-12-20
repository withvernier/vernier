package integration_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
)

func TestConfigPolicyErosion(t *testing.T) {
	p, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nerosion: {max_file_lines: 400, max_func_lines: 90}\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, opts, err := p.Erosion.Resolve()
	if err != nil || b.MaxFuncLines != 90 || opts.ErosionWarnLines != 400 || opts.ErosionLimitLines != 400 {
		t.Fatal(b, opts, err)
	}
	if _, err := reviewpolicy.ParsePolicyYAML([]byte("version: 1\nerosion: {max_file_lines: 700}")); err == nil {
		t.Fatal("relaxed policy")
	}
}

func TestConfigPolicyMergeSuite(t *testing.T) {
	build := func(raw string) merge.Suite {
		t.Helper()
		t.Setenv("VRN_MERGE_CHECKS", raw)
		s, err := integrationSuite(t.Context(), gitcheck.Repository{}, gitcheck.Integration{TargetHead: strings.Repeat("a", 40)}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	original := build(`{"*":"true"}`)
	custom := build(`{"*":"true","$limits":{"checks_sec":302}}`)
	if original.Deadline() != eval.DefaultTimeout || custom.Deadline() != 302*time.Second || custom.ID == original.ID {
		t.Fatal(original, custom)
	}
	if err := merge.RunDerivedWithTimeout(t.Context(), t.TempDir(), "sleep 5", 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "таймаут") {
		t.Fatal(err)
	}
}
