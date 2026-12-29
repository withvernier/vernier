package openspec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestErrorHygieneCheckedPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"internal/desk/api.go", true},
		{"internal/desk/deskkit/errors.go", true},
		{"./internal/schedule/pending.go", true},
		{"cmd/vrn-desk/main.go", true},
		{"pkg/pluginapi/protocol.go", true},
		{"plugins/telegram/bot.go", true},
		{"internal/desk/api_test.go", false},
		{"cmd/vrn/main_test.go", false},
		{"internal/desk/dbgen/queries.sql.go", false},
		{"internal/desk/desktest/harness.go", false},
		{"internal/desk/testdata/fixture.go", false},
		{"internal/desk/ui/embed.go", false},
		{"internal/proto/msg.pb.go", false},
		{"scripts/gen_pages_test.go", false},
		{"docs/adr/ADR-0068.md", false},
	}
	for _, tc := range cases {
		if got := IsErrorHygieneCheckedPath(tc.path); got != tc.want {
			t.Errorf("IsErrorHygieneCheckedPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestErrorHygieneDetectsStringMatchAndRedactionAllowlist(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/desk/bad_match.go": &fstest.MapFile{
			Data: []byte(`package desk

import "strings"

func classify(err error) bool {
	if strings.Contains(err.Error(), "duplicate key") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(err.Error()), "timeout:") {
		return true
	}
	return strings.HasSuffix(err.Error(), "connection refused")
}
`),
		},
		"internal/rag/alias_match.go": &fstest.MapFile{
			Data: []byte(`package rag

import str "strings"

func check(err error) bool {
	return str.Contains(err.Error(), "vector missing")
}
`),
		},
		"internal/rag/redact_allowed.go": &fstest.MapFile{
			Data: []byte(`package rag

import (
	"errors"
	"strings"
)

type cfg struct{ APIKey string }

func redactErr(err error, c cfg) error {
	if err == nil || c.APIKey == "" || !strings.Contains(err.Error(), c.APIKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), c.APIKey, "[REDACTED]"))
}

func wrapInline(err error, secretToken string) error {
	if secretToken != "" && strings.Contains(err.Error(), secretToken) {
		return errors.New("[REDACTED]")
	}
	return err
}
`),
		},
	}

	rep, err := CheckErrorHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckErrorHygieneFS: %v", err)
	}
	if rep.OK || rep.FilesChecked != 3 || len(rep.Violations) != 4 {
		t.Fatalf("expected OK=false, FilesChecked=3, 4 violations; got %+v", rep)
	}
	for _, v := range rep.Violations {
		if v.Kind != ErrorHygieneKindStringMatch {
			t.Errorf("expected kind %q, got %+v", ErrorHygieneKindStringMatch, v)
		}
		if strings.Contains(v.File, "redact_allowed.go") {
			t.Errorf("redaction allowlist file should not trigger violation: %+v", v)
		}
	}
	if rep.Remediation == nil || rep.Remediation.RuleID != RuleErrorHygiene {
		t.Fatalf("expected remediation with rule %q, got %+v", RuleErrorHygiene, rep.Remediation)
	}
}

func TestErrorHygieneDetectsDirectSentinelCompare(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/schedule/errors.go": &fstest.MapFile{
			Data: []byte(`package schedule

import "errors"

var ErrNotFound = errors.New("not found")

type CustomError struct{}

func (CustomError) Error() string        { return "custom" }
func (CustomError) Is(target error) bool { return target == ErrNotFound }
`),
		},
		"internal/schedule/check.go": &fstest.MapFile{
			Data: []byte(`package schedule

import (
	"database/sql"
	"errors"
	"io"
)

func bad(err error) bool {
	if err == ErrNotFound {
		return true
	}
	if sql.ErrNoRows != err {
		return false
	}
	if err == io.EOF {
		return true
	}
	return errors.Is(err, ErrNotFound) && err != nil
}
`),
		},
	}

	rep, err := CheckErrorHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckErrorHygieneFS: %v", err)
	}
	if rep.OK || len(rep.Violations) != 3 {
		t.Fatalf("expected OK=false with 3 violations, got %+v", rep)
	}
	wantSymbols := []string{"ErrNotFound", "sql.ErrNoRows", "io.EOF"}
	for i, wantSym := range wantSymbols {
		got := rep.Violations[i]
		if got.Kind != ErrorHygieneKindDirectCompare || got.Symbol != wantSym {
			t.Errorf("violation[%d] = %+v, want kind=%q symbol=%q", i, got, ErrorHygieneKindDirectCompare, wantSym)
		}
	}
}

func TestErrorHygieneDetectsExportedSentinelOutsideErrorsGo(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/gitcheck/errors.go": &fstest.MapFile{
			Data: []byte(`package gitcheck

import "errors"

var (
	ErrNotGitRepo          = errors.New("not a git repository")
	ErrMissingWorktreePath = errors.New("missing worktree path")
)
`),
		},
		"internal/gitcheck/scope.go": &fstest.MapFile{
			Data: []byte(`package gitcheck

import "errors"

const ErrCodeInvalidScope = -32001

var (
	ErrScopeDenied   = errors.New("scope denied")
	errPrivateHelper = errors.New("private sentinel allowed outside errors.go")
	ErrNumericCode   = -32002
	ErrorPrefix      = "err:"
)
`),
		},
	}

	rep, err := CheckErrorHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckErrorHygieneFS: %v", err)
	}
	if rep.OK || len(rep.Violations) != 1 {
		t.Fatalf("expected exactly 1 violation (ErrScopeDenied), got %+v", rep)
	}
	got := rep.Violations[0]
	if got.File != "internal/gitcheck/scope.go" || got.Kind != ErrorHygieneKindSentinelOutsideErrorsGo || got.Symbol != "ErrScopeDenied" {
		t.Fatalf("unexpected violation: %+v", got)
	}
}

func errorHygieneLegacyBaseFS() fstest.MapFS {
	return fstest.MapFS{
		"internal/rag/legacy.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport (\n\t\"errors\"\n\t\"io\"\n\t\"strings\"\n)\n\nvar ErrLegacy = errors.New(\"legacy\")\n\nfunc legacy(err error) bool {\n\tif err == io.EOF {\n\t\treturn true\n\t}\n\treturn strings.Contains(err.Error(), \"vector type not found\")\n}\n"),
		},
	}
}

func TestErrorHygieneRatchetPassAndResolve(t *testing.T) {
	baseFS := errorHygieneLegacyBaseFS()

	shiftedHead := fstest.MapFS{
		"internal/rag/legacy.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport (\n\t\"errors\"\n\t\"io\"\n\t\"strings\"\n)\n\n// shifted lines\n// second comment\nvar ErrLegacy = errors.New(\"legacy\")\n\nfunc legacy(err error) bool {\n\tif err == io.EOF {\n\t\treturn true\n\t}\n\treturn strings.Contains(err.Error(), \"vector type not found\")\n}\n"),
		},
	}
	rep, err := CompareErrorHygieneFS(baseFS, shiftedHead)
	if err != nil {
		t.Fatalf("CompareErrorHygieneFS(shifted): %v", err)
	}
	if !rep.OK || rep.NewCount != 0 || rep.BaselineCount != 3 || rep.ResolvedCount != 0 {
		t.Fatalf("expected ratchet PASS on shifted baseline, got %+v", rep)
	}
	for _, bv := range rep.BaselineViolations {
		if bv.Status != "existing" {
			t.Errorf("expected status=existing, got %+v", bv)
		}
	}

	resolvedHead := fstest.MapFS{
		"internal/rag/errors.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport \"errors\"\n\nvar ErrLegacy = errors.New(\"legacy\")\n"),
		},
		"internal/rag/legacy.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport (\n\t\"errors\"\n\t\"io\"\n)\n\nfunc legacy(err error) bool {\n\treturn errors.Is(err, io.EOF) || errors.Is(err, ErrLegacy)\n}\n"),
		},
	}
	repResolved, err := CompareErrorHygieneFS(baseFS, resolvedHead)
	if err != nil {
		t.Fatalf("CompareErrorHygieneFS(resolved): %v", err)
	}
	if !repResolved.OK || repResolved.NewCount != 0 || repResolved.BaselineCount != 0 || repResolved.ResolvedCount != 3 {
		t.Fatalf("expected clean PASS with resolved=3, got %+v", repResolved)
	}
}

func TestErrorHygieneRatchetNewAndStrict(t *testing.T) {
	baseFS := errorHygieneLegacyBaseFS()

	headWithNew := fstest.MapFS{
		"internal/rag/legacy.go": baseFS["internal/rag/legacy.go"],
		"internal/desk/new_bad.go": &fstest.MapFile{
			Data: []byte("package desk\n\nimport (\n\t\"errors\"\n\t\"strings\"\n)\n\nvar ErrBadPlace = errors.New(\"bad place\")\n\nfunc check(err error) bool {\n\treturn err == ErrBadPlace || strings.HasPrefix(err.Error(), \"fatal:\")\n}\n"),
		},
	}
	rep, err := CompareErrorHygieneFS(baseFS, headWithNew)
	if err != nil {
		t.Fatalf("CompareErrorHygieneFS(new): %v", err)
	}
	if rep.OK || rep.NewCount != 3 || rep.BaselineCount != 3 || len(rep.Violations) != 3 {
		t.Fatalf("expected FAIL with new=3 baseline=3, got %+v", rep)
	}
	for _, v := range rep.Violations {
		if v.Status != "new" {
			t.Errorf("expected status=new, got %+v", v)
		}
	}
	lines := FormatErrorHygieneViolations(rep.Violations)
	if len(lines) != 3 || !strings.Contains(lines[0], "internal/desk/new_bad.go:") {
		t.Fatalf("unexpected formatted lines: %v", lines)
	}

	strictRep, err := CompareErrorHygieneFS(nil, baseFS)
	if err != nil {
		t.Fatalf("CompareErrorHygieneFS(nil): %v", err)
	}
	if strictRep.OK || len(strictRep.Violations) != 3 {
		t.Fatalf("expected strict failure with 3 violations, got %+v", strictRep)
	}
}

func TestErrorHygieneOnDiskAndRepoSmoke(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "internal", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package sample\n\nimport \"errors\"\n\nvar ErrOutside = errors.New(\"outside\")\n"
	if err := os.WriteFile(filepath.Join(pkgDir, "service.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := CheckErrorHygiene(dir)
	if err != nil {
		t.Fatalf("CheckErrorHygiene(temp): %v", err)
	}
	if rep.OK || len(rep.Violations) != 1 {
		t.Fatalf("expected 1 violation on disk, got %+v", rep)
	}

	root := filepath.Join("..", "..")
	repoRep, err := CheckErrorHygiene(root)
	if err != nil {
		t.Fatalf("CheckErrorHygiene(repo): %v", err)
	}
	if repoRep.FilesChecked == 0 {
		t.Fatal("expected production Go files to be scanned in repository root")
	}
	ratchet := CompareErrorHygieneReports(&repoRep, repoRep)
	if !ratchet.OK || ratchet.NewCount != 0 || ratchet.ResolvedCount != 0 {
		t.Fatalf("expected self-ratchet on repo to pass cleanly, got ok=%v new=%d resolved=%d",
			ratchet.OK, ratchet.NewCount, ratchet.ResolvedCount)
	}
}
