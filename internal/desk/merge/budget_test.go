package merge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/mergepolicy"
)

func TestMergeBudgetDefaultAndOperationBudget(t *testing.T) {
	if DefaultMergeBudget != 300*time.Second {
		t.Fatalf("DefaultMergeBudget = %v, want 300s", DefaultMergeBudget)
	}
	if DefaultMergeGoMaxProcs != 2 {
		t.Fatalf("DefaultMergeGoMaxProcs = %d, want 2", DefaultMergeGoMaxProcs)
	}

	const derivedDefault = 120 * time.Second
	for _, tc := range []struct {
		name   string
		policy mergepolicy.Policy
		want   time.Duration
	}{
		{
			name:   "default policy uses 300s budget",
			policy: mergepolicy.Policy{},
			want:   300 * time.Second,
		},
		{
			name: "derived rule without explicit timeout keeps default 300s budget",
			policy: mergepolicy.Policy{
				DerivedArtifacts: []mergepolicy.DerivedArtifactRule{{Command: "gen"}},
			},
			want: 300 * time.Second,
		},
		{
			name: "short explicit checks_sec is floored to DefaultMergeBudget",
			policy: mergepolicy.Policy{
				ChecksTimeout: 90,
			},
			want: 300 * time.Second,
		},
		{
			name: "long explicit checks_sec adds 30s headroom",
			policy: mergepolicy.Policy{
				ChecksTimeout: 480,
			},
			want: 510 * time.Second,
		},
		{
			name: "explicit checks_sec plus derived rules sums sequentially",
			policy: mergepolicy.Policy{
				ChecksTimeout: 480,
				DerivedArtifacts: []mergepolicy.DerivedArtifactRule{
					{Command: "build", TimeoutSec: 60},
					{Command: "gen"},
				},
			},
			want: 690 * time.Second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OperationBudget(tc.policy, derivedDefault); got != tc.want {
				t.Fatalf("OperationBudget() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergeBudgetA4EvalGoMaxProcsAndTimeout(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	head := runGit("rev-parse", "HEAD")

	t.Run("defaults GOMAXPROCS to 2 when unset", func(t *testing.T) {
		outFile := filepath.Join(t.TempDir(), "gomaxprocs-default.txt")
		t.Setenv("GOMAXPROCS", "")
		t.Setenv("VRN_EVAL_GOMAXPROCS", "")
		t.Setenv("VRN_TEST_GM_OUT", outFile)

		suite := Suite{
			ID:        "budget-gm-default-" + head,
			Commands:  []string{`printf '%s' "$GOMAXPROCS" > "$VRN_TEST_GM_OUT"`},
			Scenarios: []string{"unit"},
		}
		if _, err := suite.Run(repo)(t.Context(), head); err != nil {
			t.Fatalf("Suite.Run failed: %v", err)
		}
		raw, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		if got := strings.TrimSpace(string(raw)); got != "2" {
			t.Fatalf("A4 GOMAXPROCS = %q, want \"2\"", got)
		}
	})

	t.Run("preserves explicit GOMAXPROCS", func(t *testing.T) {
		outFile := filepath.Join(t.TempDir(), "gomaxprocs-explicit.txt")
		t.Setenv("GOMAXPROCS", "3")
		t.Setenv("VRN_EVAL_GOMAXPROCS", "")
		t.Setenv("VRN_TEST_GM_OUT", outFile)

		suite := Suite{
			ID:        "budget-gm-explicit-" + head,
			Commands:  []string{`printf '%s' "$GOMAXPROCS" > "$VRN_TEST_GM_OUT"`},
			Scenarios: []string{"unit"},
		}
		if _, err := suite.Run(repo)(t.Context(), head); err != nil {
			t.Fatalf("Suite.Run failed: %v", err)
		}
		raw, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		if got := strings.TrimSpace(string(raw)); got != "3" {
			t.Fatalf("A4 explicit GOMAXPROCS = %q, want \"3\"", got)
		}
	})

	t.Run("timeout produces l4_timeout with budget and checks_sec hint", func(t *testing.T) {
		suite := Suite{
			ID:        "budget-timeout-diag-" + head,
			Timeout:   250 * time.Millisecond,
			Commands:  []string{"echo slow-check; sleep 5"},
			Scenarios: []string{"slow"},
		}
		_, err := suite.Run(repo)(t.Context(), head)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		var ce *CheckError
		if !errors.As(err, &ce) {
			t.Fatalf("expected *CheckError, got %T: %v", err, err)
		}
		if ce.Diagnostic.Code != mergediag.Timeout {
			t.Fatalf("Diagnostic.Code = %q, want %q (diag=%+v)", ce.Diagnostic.Code, mergediag.Timeout, ce.Diagnostic)
		}
		if ce.Diagnostic.BudgetSec != 1 {
			t.Fatalf("Diagnostic.BudgetSec = %d, want 1", ce.Diagnostic.BudgetSec)
		}
		if !ce.Diagnostic.HasArtifact() {
			t.Fatalf("expected l4_timeout diagnostic to have artifact: %+v", ce.Diagnostic)
		}
		formatted := ce.Error()
		for _, want := range []string{mergediag.Timeout, "budget_sec=1", "$limits.checks_sec"} {
			if !strings.Contains(formatted, want) {
				t.Fatalf("formatted diagnostic %q missing %q", formatted, want)
			}
		}
	})
}
