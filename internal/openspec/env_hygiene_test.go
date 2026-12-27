package openspec

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestEnvHygieneDetectsDomainCalls(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/desk/api.go": &fstest.MapFile{
			Data: []byte("package desk\n\nimport \"os\"\n\nfunc f(k string) {\n\t_ = os.Getenv(\"VRN_MODE\")\n\t_, _ = os.LookupEnv(`VRN_DB`)\n\t_ = os.Setenv(k, \"1\")\n}\n"),
		},
		"internal/rag/embed.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport stdos \"os\"\n\nfunc g() string {\n\treturn stdos.Getenv(\"VRN_RAG_URL\")\n}\n"),
		},
		"internal/eval/slot.go": &fstest.MapFile{
			Data: []byte("package eval\n\nimport . \"os\"\n\nfunc h() string {\n\treturn Getenv(\"VRN_TMPDIR\")\n}\n"),
		},
		"internal/gitcheck/clean.go": &fstest.MapFile{
			Data: []byte("package gitcheck\n\ntype fakeOS struct{}\nfunc (fakeOS) Getenv(string) string { return \"\" }\n\nfunc clean() string {\n\tvar os fakeOS\n\treturn os.Getenv(\"IGNORED\")\n}\n"),
		},
		"internal/coordinator/unrelated.go": &fstest.MapFile{
			Data: []byte("package coordinator\n\nimport \"os\"\n\nfunc stat(p string) error {\n\t_, err := os.Stat(p)\n\treturn err\n}\n"),
		},
	}

	rep, err := CheckEnvHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckEnvHygieneFS: %v", err)
	}
	if rep.OK {
		t.Fatalf("expected OK=false when domain os env calls exist, got %+v", rep)
	}
	if rep.FilesChecked != 5 {
		t.Fatalf("expected FilesChecked=5, got %d", rep.FilesChecked)
	}
	if len(rep.Violations) != 5 {
		t.Fatalf("expected 5 violations, got %d: %+v", len(rep.Violations), rep.Violations)
	}

	want := []struct {
		file    string
		line    int
		call    string
		envVar  string
		snippet string
	}{
		{"internal/desk/api.go", 6, "os.Getenv", "VRN_MODE", `os.Getenv("VRN_MODE")`},
		{"internal/desk/api.go", 7, "os.LookupEnv", "VRN_DB", `os.LookupEnv("VRN_DB")`},
		{"internal/desk/api.go", 8, "os.Setenv", "", `os.Setenv(k, ...)`},
		{"internal/eval/slot.go", 6, "os.Getenv", "VRN_TMPDIR", `os.Getenv("VRN_TMPDIR")`},
		{"internal/rag/embed.go", 6, "os.Getenv", "VRN_RAG_URL", `os.Getenv("VRN_RAG_URL")`},
	}
	for i, w := range want {
		got := rep.Violations[i]
		if got.File != w.file || got.Line != w.line || got.Call != w.call || got.EnvVar != w.envVar || got.Snippet != w.snippet {
			t.Errorf("violation[%d] = %+v, want %+v", i, got, w)
		}
	}
	if rep.Remediation == nil || rep.Remediation.RuleID != RuleEnvHygiene {
		t.Fatalf("expected remediation with rule %q, got %+v", RuleEnvHygiene, rep.Remediation)
	}
}

func TestEnvHygieneExclusions(t *testing.T) {
	envSrc := []byte("package p\n\nimport \"os\"\n\nfunc read() string { return os.Getenv(\"VRN_MODE\") }\n")
	fsys := fstest.MapFS{
		"internal/desk/clean.go":               &fstest.MapFile{Data: []byte("package desk\n\nconst ok = 1\n")},
		"internal/runtimeconfig/config.go":     &fstest.MapFile{Data: envSrc},
		"internal/runtimeconfig/sub/load.go":   &fstest.MapFile{Data: envSrc},
		"internal/processenv/contract.go":      &fstest.MapFile{Data: envSrc},
		"internal/agentcli/deskclient/env.go":  &fstest.MapFile{Data: envSrc},
		"internal/hook/policy.go":              &fstest.MapFile{Data: envSrc},
		"cmd/vrn-desk/main.go":                 &fstest.MapFile{Data: envSrc},
		"internal/desk/api_test.go":            &fstest.MapFile{Data: envSrc},
		"internal/desk/dbgen/queries.sql.go":   &fstest.MapFile{Data: envSrc},
		"internal/desk/desktest/harness.go":    &fstest.MapFile{Data: envSrc},
		"internal/desk/testdata/sample.go":     &fstest.MapFile{Data: envSrc},
		"internal/desk/ui/embed.go":            &fstest.MapFile{Data: envSrc},
		"internal/rag/sub/testdata/fixture.go": &fstest.MapFile{Data: envSrc},
	}

	rep, err := CheckEnvHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckEnvHygieneFS: %v", err)
	}
	if !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("expected clean report for excluded paths, got %+v", rep)
	}
	if rep.FilesChecked != 1 {
		t.Fatalf("expected only 1 checked domain Go file, got %d", rep.FilesChecked)
	}
}

func TestEnvHygieneMissingInternalDir(t *testing.T) {
	rep, err := CheckEnvHygieneFS(fstest.MapFS{
		"cmd/vrn/main.go": &fstest.MapFile{Data: []byte("package main\n")},
	})
	if err != nil {
		t.Fatalf("CheckEnvHygieneFS: %v", err)
	}
	if !rep.OK || rep.FilesChecked != 0 || len(rep.Violations) != 0 {
		t.Fatalf("expected empty OK report when internal/ is absent, got %+v", rep)
	}
}

func TestEnvHygieneOnDisk(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "internal", "rag")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package rag\n\nimport \"os\"\n\nfunc x() string { return os.Getenv(\"VRN_EMBED_URL\") }\n"
	if err := os.WriteFile(filepath.Join(sub, "client.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := CheckEnvHygiene(dir)
	if err != nil {
		t.Fatalf("CheckEnvHygiene: %v", err)
	}
	if rep.OK || len(rep.Violations) != 1 {
		t.Fatalf("expected 1 violation, got %+v", rep)
	}
	formatted := FormatEnvHygieneViolations(rep.Violations)
	want := `internal/rag/client.go:5: os.Getenv("VRN_EMBED_URL")`
	if len(formatted) != 1 || formatted[0] != want {
		t.Fatalf("FormatEnvHygieneViolations = %v, want [%q]", formatted, want)
	}
}

func TestEnvHygieneRatchet(t *testing.T) {
	baseFS := fstest.MapFS{
		"internal/rag/legacy.go": &fstest.MapFile{
			Data: []byte("package rag\n\nimport \"os\"\n\nfunc legacy() {\n\t_ = os.Getenv(\"VRN_OLD_A\")\n\t_, _ = os.LookupEnv(\"VRN_OLD_B\")\n}\n"),
		},
	}

	t.Run("unchanged and line-shifted baseline passes", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/rag/legacy.go": &fstest.MapFile{
				Data: []byte("package rag\n\nimport \"os\"\n\n// comment shifts lines\n// without adding calls\nfunc legacy() {\n\t_ = os.Getenv(\"VRN_OLD_A\")\n\t_, _ = os.LookupEnv(\"VRN_OLD_B\")\n}\n"),
			},
		}
		rep, err := CompareEnvHygieneFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareEnvHygieneFS: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected ratchet PASS on shifted baseline, got %+v", rep)
		}
		if rep.NewCount != 0 || rep.BaselineCount != 2 || rep.ResolvedCount != 0 {
			t.Fatalf("unexpected counts: new=%d baseline=%d resolved=%d", rep.NewCount, rep.BaselineCount, rep.ResolvedCount)
		}
		if len(rep.BaselineViolations) != 2 || rep.BaselineViolations[0].Status != "existing" {
			t.Fatalf("unexpected baseline violations: %+v", rep.BaselineViolations)
		}
	})

	t.Run("removed baseline violation increments resolved count", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/rag/legacy.go": &fstest.MapFile{
				Data: []byte("package rag\n\nimport \"os\"\n\nfunc legacy() {\n\t_ = os.Getenv(\"VRN_OLD_A\")\n}\n"),
			},
		}
		rep, err := CompareEnvHygieneFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareEnvHygieneFS: %v", err)
		}
		if !rep.OK || rep.BaselineCount != 1 || rep.ResolvedCount != 1 {
			t.Fatalf("expected PASS with baseline=1 resolved=1, got %+v", rep)
		}
	})

	t.Run("new domain env call fails ratchet", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/rag/legacy.go": &fstest.MapFile{
				Data: []byte("package rag\n\nimport \"os\"\n\nfunc legacy() {\n\t_ = os.Getenv(\"VRN_OLD_A\")\n\t_, _ = os.LookupEnv(\"VRN_OLD_B\")\n}\n"),
			},
			"internal/eval/new.go": &fstest.MapFile{
				Data: []byte("package eval\n\nimport \"os\"\n\nfunc bad() { _ = os.Setenv(\"VRN_NEW\", \"1\") }\n"),
			},
		}
		rep, err := CompareEnvHygieneFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareEnvHygieneFS: %v", err)
		}
		if rep.OK {
			t.Fatalf("expected ratchet FAIL for new domain env call, got %+v", rep)
		}
		if rep.NewCount != 1 || rep.BaselineCount != 2 || len(rep.Violations) != 1 {
			t.Fatalf("unexpected counts/violations: %+v", rep)
		}
		if rep.Violations[0].File != "internal/eval/new.go" || rep.Violations[0].Status != "new" || rep.Violations[0].Call != "os.Setenv" {
			t.Fatalf("unexpected new violation: %+v", rep.Violations[0])
		}
		if rep.Remediation == nil || rep.Remediation.RuleID != RuleEnvHygiene {
			t.Fatalf("expected remediation, got %+v", rep.Remediation)
		}
	})

	t.Run("duplicate existing call in same file fails ratchet", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/rag/legacy.go": &fstest.MapFile{
				Data: []byte("package rag\n\nimport \"os\"\n\nfunc legacy() {\n\t_ = os.Getenv(\"VRN_OLD_A\")\n\t_ = os.Getenv(\"VRN_OLD_A\")\n\t_, _ = os.LookupEnv(\"VRN_OLD_B\")\n}\n"),
			},
		}
		rep, err := CompareEnvHygieneFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareEnvHygieneFS: %v", err)
		}
		if rep.OK || rep.NewCount != 1 || rep.BaselineCount != 2 {
			t.Fatalf("expected duplicate call to fail ratchet (new=1, baseline=2), got %+v", rep)
		}
	})

	t.Run("nil base enforces strict check", func(t *testing.T) {
		rep, err := CompareEnvHygieneFS(nil, baseFS)
		if err != nil {
			t.Fatalf("CompareEnvHygieneFS: %v", err)
		}
		if rep.OK || len(rep.Violations) != 2 {
			t.Fatalf("expected strict failure with 2 violations when baseFS is nil, got %+v", rep)
		}
	})
}

func TestEnvHygieneCheckedPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"internal/desk/api.go", true},
		{"internal/rag/http_embedder.go", true},
		{"./internal/eval/tmpdir.go", true},
		{"internal/openspec/env_hygiene.go", true},
		{"internal/runtimeconfig/config.go", false},
		{"internal/runtimeconfig/sub/load.go", false},
		{"internal/processenv/env.go", false},
		{"internal/agentcli/deskclient/remote.go", false},
		{"internal/hook/policy.go", false},
		{"cmd/vrn-desk/main.go", false},
		{"internal/desk/api_test.go", false},
		{"internal/desk/dbgen/ops.sql.go", false},
		{"internal/desk/desktest/harness.go", false},
		{"internal/desk/testdata/x.go", false},
		{"internal/desk/ui/assets.go", false},
		{"docs/adr/ADR-0065-unified-layered-configuration.md", false},
	}
	for _, tc := range cases {
		if got := IsEnvHygieneCheckedPath(tc.path); got != tc.want {
			t.Errorf("IsEnvHygieneCheckedPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestEnvHygieneRepoSmoke(t *testing.T) {
	root := filepath.Join("..", "..")
	rep, err := CheckEnvHygiene(root)
	if err != nil {
		t.Fatalf("CheckEnvHygiene(%s): %v", root, err)
	}
	if rep.FilesChecked == 0 {
		t.Fatalf("expected domain files to be scanned in repo root")
	}
	ratchet := CompareEnvHygieneReports(&rep, rep)
	if !ratchet.OK || ratchet.NewCount != 0 || ratchet.ResolvedCount != 0 {
		t.Fatalf("expected identical self-ratchet to pass cleanly, got ok=%v new=%d resolved=%d", ratchet.OK, ratchet.NewCount, ratchet.ResolvedCount)
	}
}

func TestEnvHygieneDetectsEnvironUnsetenvAndFuncValues(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/desk/env_bypass.go": &fstest.MapFile{
			Data: []byte(`package desk

import "os"

func helper(lookup func(string) (string, bool)) {}

func bypass() {
	_ = os.Environ()
	_ = os.Unsetenv("VRN_SECRET")
	helper(os.LookupEnv)
	fn := os.Getenv
	_ = fn
}
`),
		},
		"internal/rag/dot_bypass.go": &fstest.MapFile{
			Data: []byte(`package rag

import . "os"

type S struct { LookupEnv int }

func dotBypass() {
	_ = S{LookupEnv: 1}
	f := LookupEnv
	_ = Environ()
	_ = f
}
`),
		},
		"internal/eval/alias_bypass.go": &fstest.MapFile{
			Data: []byte(`package eval

import stdos "os"

func aliasBypass() any {
	return stdos.Unsetenv
}
`),
		},
	}

	rep, err := CheckEnvHygieneFS(fsys)
	if err != nil {
		t.Fatalf("CheckEnvHygieneFS: %v", err)
	}
	if rep.OK {
		t.Fatalf("expected OK=false, got %+v", rep)
	}
	want := []struct {
		file    string
		call    string
		envVar  string
		snippet string
	}{
		{"internal/desk/env_bypass.go", "os.Environ", "", "os.Environ()"},
		{"internal/desk/env_bypass.go", "os.Unsetenv", "VRN_SECRET", `os.Unsetenv("VRN_SECRET")`},
		{"internal/desk/env_bypass.go", "os.LookupEnv", "", "os.LookupEnv"},
		{"internal/desk/env_bypass.go", "os.Getenv", "", "os.Getenv"},
		{"internal/eval/alias_bypass.go", "os.Unsetenv", "", "os.Unsetenv"},
		{"internal/rag/dot_bypass.go", "os.LookupEnv", "", "os.LookupEnv"},
		{"internal/rag/dot_bypass.go", "os.Environ", "", "os.Environ()"},
	}
	if len(rep.Violations) != len(want) {
		t.Fatalf("got %d violations (%+v), want %d", len(rep.Violations), rep.Violations, len(want))
	}
	for i, w := range want {
		got := rep.Violations[i]
		if got.File != w.file || got.Call != w.call || got.EnvVar != w.envVar || got.Snippet != w.snippet {
			t.Errorf("violation[%d] = %+v, want %+v", i, got, w)
		}
	}
}
