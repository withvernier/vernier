package coordinator

import "testing"

func TestValidateRunnerBinaryAllowlist(t *testing.T) {
	t.Parallel()

	for _, okBin := range DefaultAllowedRunnerBinaries() {
		if err := ValidateRunnerBinaryAllowlist(okBin, nil); err != nil {
			t.Errorf("default allowed binary %q rejected: %v", okBin, err)
		}
	}

	for _, bad := range []string{
		"",
		"/bin/sh",
		"/usr/local/bin/claude",
		"./claude",
		"../claude",
		"sub/claude",
		`dir\claude`,
		"python3",
		"bash",
	} {
		if err := ValidateRunnerBinaryAllowlist(bad, nil); err == nil {
			t.Errorf("binary %q unexpectedly accepted by default allowlist", bad)
		}
	}

	if err := ValidateRunnerBinaryAllowlist("custom-cli", []string{"custom-cli"}); err != nil {
		t.Fatalf("custom allowlisted binary rejected: %v", err)
	}
	if err := ValidateRunnerBinaryAllowlist("claude", []string{"custom-cli"}); err == nil {
		t.Fatal("expected binary outside custom allowlist to be rejected")
	}

	cfg := RunnersConfig{
		Profiles: map[string]RunnerProfile{
			"evil": {Binary: "/bin/sh", Args: []string{"-c", "id"}},
		},
	}
	if err := ValidateRunnersConfig(cfg); err != nil {
		t.Fatalf("local ValidateRunnersConfig should keep accepting custom binary: %v", err)
	}
	if err := ValidateRunnersConfigWithOptions(cfg, RunnersValidationOptions{RestrictBinaries: true}); err == nil {
		t.Fatal("remote ValidateRunnersConfigWithOptions must reject arbitrary path binary")
	}
}
