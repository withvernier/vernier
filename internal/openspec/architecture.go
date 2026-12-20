package openspec

import (
	"io/fs"
	"os"

	"vernier/internal/openspec/core"
)

type (
	Architecture = core.Architecture
	Entity       = core.Entity
	Component    = core.Component
	Relation     = core.Relation
	Trace        = core.Trace
)

var c4ID = core.C4IDRegex

// CheckTest resolves a scenario's exact test in a supported language without executing code.
func CheckTest(root *os.Root, ref string) error {
	return core.CheckTest(root, ref)
}

func archRemediationErr(err error, ruleID, boundary, hint string) error {
	return core.ArchRemediationErr(err, ruleID, boundary, hint)
}

func sourceInfo(root *os.Root, name string) (fs.FileInfo, error) {
	return core.SourceInfo(root, name)
}

func sourceBytes(root *os.Root, name string) ([]byte, error) {
	return core.SourceBytes(root, name)
}
