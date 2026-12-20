package gitcheck

import "vernier/internal/gitcheck/testguard"

// AnalyzeTestPair compares the AST of one supported test file (Go, TS/TSX/JS, Python, Java, Swift)
// before and after a change using the polyglot analyzers in internal/gitcheck/testguard.
func AnalyzeTestPair(file string, beforeSrc, afterSrc []byte) ([]TestWeakeningFinding, error) {
	return testguard.AnalyzeTestPair(file, beforeSrc, afterSrc)
}

// ComputeTestWeakeningDigest returns a deterministic SHA-256 hex digest of findings.
func ComputeTestWeakeningDigest(findings []TestWeakeningFinding) string {
	return testguard.ComputeTestWeakeningDigest(findings)
}
