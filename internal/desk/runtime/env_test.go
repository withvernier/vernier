package runtime

import (
	"slices"
	"testing"
)

func TestRunnerEnvLimitsInheritanceAndUsesDeskAddress(t *testing.T) {
	for _, key := range []string{"PATH", "HOME", "USER", "TMPDIR", "TERM", "LANG", "LC_ALL"} {
		t.Setenv(key, "")
	}
	t.Setenv("HOME", "/test/home")
	t.Setenv("LANG", "en_US.UTF-8")
	t.Setenv("CUSTOM_SECRET", "must-not-be-inherited")
	t.Setenv("VRN_PORT", "1000")
	t.Setenv("VRN_TASK", "old-task")
	for _, tc := range []struct{ host, wantPort string }{
		{"127.0.0.1:1234", "1234"},
		{" [::1]:2345 ", "2345"},
		{":3456", "3456"},
		{"", "4567"},
		{"localhost", "4567"},
		{"localhost:", "4567"},
	} {
		got := RunnerEnv("VRN-17", "R3", 123, "test-holder", tc.host, "4567")
		want := []string{"HOME=/test/home", "LANG=en_US.UTF-8", "VRN_AGENT_MODE=1", "VRN_TASK=VRN-17", "VRN_PART=R3", "VRN_RUN=123", "VRN_HOLDER=test-holder", "VRN_PORT=" + tc.wantPort}
		if !slices.Equal(got, want) {
			t.Fatalf("unexpected runner environment for host %q", tc.host)
		}
	}
}
