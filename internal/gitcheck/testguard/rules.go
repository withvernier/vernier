package testguard

import "fmt"

func buildTestGuardRemediation(f TestWeakeningFinding) *Remediation {
	switch f.Kind {
	case TestDeleted:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.deleted-test",
			AllowedBoundary: fmt.Sprintf("preserve existing test %s in %s", f.Function, f.File),
			RemediationHint: fmt.Sprintf("Restore test function %s in %s instead of deleting it, and fix the production code to satisfy the test.", f.Function, f.File),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	case TestSkipped:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.skipped-test",
			AllowedBoundary: fmt.Sprintf("do not introduce new test skips in %s (%s)", f.Function, f.File),
			RemediationHint: fmt.Sprintf("Remove the added skip call in %s (%s:%d) and resolve the failure so the test runs.", f.Function, f.File, f.Line),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	case AssertionsReduced:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.weakened-assertion",
			AllowedBoundary: fmt.Sprintf("%s:%s must retain assertion coverage (before=%d, after=%d)", f.File, f.Function, f.BeforeCount, f.AfterCount),
			RemediationHint: fmt.Sprintf("Restore assertions in %s (%s) so check count is not cut from %d to %d (or keep equivalent assertions in a local helper).", f.Function, f.File, f.BeforeCount, f.AfterCount),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	default:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.weakened-test",
			AllowedBoundary: fmt.Sprintf("preserve test strength in %s", f.File),
			RemediationHint: fmt.Sprintf("Restore test strength in %s (%s) and re-run test-guard.", f.Function, f.File),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	}
}

func isAssertionMethod(name string) bool {
	switch name {
	case "Fatal", "Fatalf", "FailNow", "Fail", "Error", "Errorf":
		return true
	default:
		return false
	}
}

func isSkipMethod(name string) bool {
	switch name {
	case "Skip", "Skipf", "SkipNow":
		return true
	default:
		return false
	}
}
