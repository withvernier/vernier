package gitcheck

import (
	"context"

	"vernier/internal/gitcheck/testguard"
)

// TestWeakeningKind classifies one detected test-weakening violation.
type TestWeakeningKind = testguard.TestWeakeningKind

const (
	TestDeleted       = testguard.TestDeleted
	TestSkipped       = testguard.TestSkipped
	AssertionsReduced = testguard.AssertionsReduced
)

// Remediation describes a structured actionable fix attached to test-guard findings.
type Remediation = testguard.Remediation

// TestWeakeningFinding describes one detected weakening inside a test file.
type TestWeakeningFinding = testguard.TestWeakeningFinding

// TestWeakeningReport summarizes AST test-weakening checks across changed test files.
type TestWeakeningReport = testguard.TestWeakeningReport

// CheckTestWeakening compares changed and deleted supported test files between base and head commits.
func (r Repository) CheckTestWeakening(ctx context.Context, base, head string) (TestWeakeningReport, error) {
	return testguard.CheckTestWeakening(ctx, r.cmd(), base, head)
}

// CheckWorktreeTestWeakening compares supported test files between base commit and the live working tree.
func (r Repository) CheckWorktreeTestWeakening(ctx context.Context, base, worktreeRoot string) (TestWeakeningReport, error) {
	return testguard.CheckWorktreeTestWeakening(ctx, r.cmd(), base, worktreeRoot)
}
