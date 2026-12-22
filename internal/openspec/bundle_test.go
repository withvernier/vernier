package openspec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const proposalBody = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export\n"
const deltaBody = "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"

func TestBundle(t *testing.T) {
	dir := t.TempDir()
	const prefix = "openspec/changes/add-export/"
	files := map[string]string{
		manifest:                      "components:\n  - {id: desk, capabilities: [mail]}\n",
		"docs/adr/ADR-0001-export.md": "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
		prefix + "proposal.md":        proposalBody,
		prefix + "specs/mail/spec.md": deltaBody,
		prefix + "design.md":          "# Design",
		prefix + "tasks.md":           "- [ ] Export",
	}
	for path, body := range files {
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	load := func() Bundle {
		t.Helper()
		b, err := Change(dir, "add-export", "VRN-101")
		if err != nil {
			t.Fatal(err)
		}
		if len(b.Files) != 4 || strings.Contains(b.Markdown(), "tasks.md") || !strings.Contains(b.Markdown(), proposalBody) {
			t.Fatal(b)
		}
		return b
	}
	for _, path := range []string{prefix + "specs/.DS_Store", "docs/adr/.DS_Store"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte("junk"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := load()
	if b.Validate("VRN-102") == nil {
		t.Fatal("different task")
	}
	for _, edit := range []func(*Bundle){
		func(b *Bundle) { b.Change = "../escape" },
		func(b *Bundle) { b.Files = b.Files[1:] },
		func(b *Bundle) { b.Files[0].Body = strings.ReplaceAll(b.Files[0].Body, "[desk]", "[missing]") },
		func(b *Bundle) { b.Files[0].Body = strings.ReplaceAll(b.Files[0].Body, "ADR-0001", "ADR-9000") },
		func(b *Bundle) { b.Files[2].Body = strings.ReplaceAll(proposalBody, "ADR-0001", "ADR-0001, ADR-0001") },
		func(b *Bundle) { b.Files[3].Path = "openspec/changes/other/specs/mail/spec.md" },
		func(b *Bundle) { b.Files[3].Body = strings.Repeat("x", 96<<10) + "\n" + deltaBody },
		func(b *Bundle) { b.Files = append(b.Files, b.Files[3]) },
	} {
		candidate := load()
		edit(&candidate)
		if candidate.Validate("VRN-101") == nil {
			t.Fatal("invalid contract accepted")
		}
	}
	target := filepath.Join(dir, prefix+"proposal.md")
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, prefix+"design.md"), target); err != nil {
		t.Fatal(err)
	}
	if _, err := Change(dir, "add-export", "VRN-101"); err == nil {
		t.Fatal("linked proposal")
	}
}

func TestBundleCustomTaskPrefix(t *testing.T) {
	dir := t.TempDir()
	const prefix = "openspec/changes/add-export/"
	appProposal := strings.Replace(proposalBody, "VRN-101", "APP-101", 1)
	files := map[string]string{
		manifest:                      "components:\n  - {id: desk, capabilities: [mail]}\n",
		"docs/adr/ADR-0001-export.md": "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
		prefix + "proposal.md":        appProposal,
		prefix + "specs/mail/spec.md": deltaBody,
		prefix + "design.md":          "# Design",
		prefix + "tasks.md":           "- [ ] Export",
	}
	for rel, body := range files {
		name := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	b, err := Change(dir, "add-export", "APP-101")
	if err != nil {
		t.Fatalf("Change(APP-101) rejected valid custom prefix: %v", err)
	}
	if err := b.Validate("APP-101"); err != nil {
		t.Fatalf("Validate(APP-101) rejected matching custom prefix: %v", err)
	}
	if _, err := Change(dir, "add-export", ""); err != nil {
		t.Fatalf("Change with empty task rejected custom prefix proposal: %v", err)
	}

	for _, mismatched := range []string{"VRN-101", "APP-102", "A-101", "app-101", "APP-0"} {
		if err := b.Validate(mismatched); err == nil {
			t.Fatalf("Validate(%q) unexpectedly accepted bundle for APP-101", mismatched)
		}
	}
	if _, err := Change(dir, "add-export", "VRN-101"); err == nil {
		t.Fatal("Change(VRN-101) unexpectedly accepted APP-101 proposal")
	}

	if err := os.WriteFile(filepath.Join(dir, prefix+"proposal.md"), []byte(proposalBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Change(dir, "add-export", "APP-101"); err == nil {
		t.Fatal("Change(APP-101) unexpectedly accepted VRN-101 proposal")
	}
}
func TestRequirements(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	body := strings.Replace(deltaBody, "ADDED ", "", 1)
	for _, s := range []string{body, body + "- Test: `missing_test.go#TestMissing`\n", "```\n" + body + "```", strings.Split(body, "#### Scenario")[0], strings.Replace(body, "WHEN", "WHENEVER", 1)} {
		if _, err := requirements(File{"spec.md", s}, false, root); err == nil {
			t.Fatal("invalid scenario accepted", s)
		}
	}
}
func TestRepositoryCatalog(t *testing.T) {
	catalog, err := Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Specs) == 0 || len(catalog.ADRs) == 0 {
		t.Fatal("empty catalog")
	}
	for _, change := range catalog.Changes {
		if _, err := Change("../..", change, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestValidateADRReferences(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("cmd/vrn/main.go", "package main\n")
	write("internal/openspec/bundle.go", "package openspec\n")
	write("web/src/app.tsx", "export const App = () => null;\n")
	write("docs/architecture/c4.md", "# C4\n")
	write("docs/adr/ADR-0001-base.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Base\n")
	write("openspec/architecture.yaml", "components: []\n")

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	validAccepted := File{
		Path: "docs/adr/ADR-0002-valid.md",
		Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0002: Valid\n\n" +
			"Uses `cmd/vrn/main.go`, `internal/openspec/bundle.go#Validate`, `web/src/app.tsx`, `openspec/architecture.yaml`, " +
			"globs `internal/openspec/*.go`, `internal/desk/sql/{migrations,queries}/*.sql`, and links " +
			"[Base](ADR-0001-base.md) and [C4](../architecture/c4.md#section) and [Ext](https://example.com/a.md).\n" +
			"```text\n`internal/nonexistent/fenced.go` [Dead](ADR-9999-fenced.md)\n```\n",
	}
	if warnings, err := ValidateADRReferences(root, validAccepted); err != nil || len(warnings) != 0 {
		t.Fatalf("valid accepted ADR rejected: warnings=%+v err=%v", warnings, err)
	}

	deadPathADR := File{
		Path: "docs/adr/ADR-0003-dead-path.md",
		Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0003: Dead Path\n\nSee `internal/missing/ghost.go` and again `internal/missing/ghost.go`.\n",
	}
	warnings, err := ValidateADRReferences(root, deadPathADR)
	if err != nil {
		t.Fatalf("accepted ADR with missing backtick path must return warning, not error: %v", err)
	}
	if len(warnings) != 1 || warnings[0].Code != "adr.missing-path" || warnings[0].ADR != "ADR-0003" || warnings[0].File != deadPathADR.Path || warnings[0].Path != "internal/missing/ghost.go" {
		t.Fatalf("unexpected warnings for missing backtick path: %+v", warnings)
	}

	traversalBacktickADR := File{
		Path: "docs/adr/ADR-0006-traversal-path.md",
		Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0006: Traversal Path\n\nSee `docs/../../etc/passwd`.\n",
	}
	if _, err := ValidateADRReferences(root, traversalBacktickADR); err == nil {
		t.Fatal("accepted ADR with backtick path traversal must fail")
	}

	deadLinkADR := File{
		Path: "docs/adr/ADR-0004-dead-link.md",
		Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0004: Dead Link\n\nSee [Missing](../architecture/missing.md).\n",
	}
	if _, err := ValidateADRReferences(root, deadLinkADR); err == nil {
		t.Fatal("accepted ADR with dead relative .md link must fail")
	}

	traversalLinkADR := File{
		Path: "docs/adr/ADR-0007-traversal-link.md",
		Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0007: Traversal Link\n\nSee [Escape](../../../escape.md).\n",
	}
	if _, err := ValidateADRReferences(root, traversalLinkADR); err == nil {
		t.Fatal("accepted ADR with relative .md link traversal must fail")
	}

	proposedWithDead := File{
		Path: "docs/adr/ADR-0005-proposed.md",
		Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0005: Proposed\n\nPlanned `internal/future/new.go` and [Future](ADR-9999-future.md).\n",
	}
	if warnings, err := ValidateADRReferences(root, proposedWithDead); err != nil || len(warnings) != 0 {
		t.Fatalf("proposed ADR must not fail or warn on planned paths: warnings=%+v err=%v", warnings, err)
	}
}

func TestValidateBundleTests(t *testing.T) {
	dir := t.TempDir()
	const prefix = "openspec/changes/add-export/"
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(manifest, "components:\n  - {id: desk, capabilities: [mail]}\n")
	write("docs/adr/ADR-0001-export.md", "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n")
	write(prefix+"proposal.md", proposalBody)
	write(prefix+"design.md", "# Design\n")
	write(prefix+"tasks.md", "- [ ] Export\n")
	write("internal/export/export_test.go", "package export\n\nimport \"testing\"\n\nfunc TestExportWorks(t *testing.T) {}\n")

	// 1. Delta spec without - Test: is allowed.
	write(prefix+"specs/mail/spec.md", deltaBody)
	b, err := Change(dir, "add-export", "VRN-101")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateBundleTests(dir, b); err != nil {
		t.Fatalf("delta without - Test: rejected: %v", err)
	}

	// 2. Delta spec with valid - Test: passes.
	write(prefix+"specs/mail/spec.md", deltaBody+"- Test: `internal/export/export_test.go#TestExportWorks`\n")
	b, err = Change(dir, "add-export", "VRN-101")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateBundleTests(dir, b); err != nil {
		t.Fatalf("delta with valid - Test: rejected: %v", err)
	}

	// 3. Delta spec with missing - Test: fails.
	write(prefix+"specs/mail/spec.md", deltaBody+"- Test: `internal/export/export_test.go#TestDoesNotExist`\n")
	b, err = Change(dir, "add-export", "VRN-101")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateBundleTests(dir, b); err == nil {
		t.Fatal("delta with missing - Test: must fail")
	}
}

func TestBundleValidateFSInvariants(t *testing.T) {
	makeBundle := func(specBody string) Bundle {
		return Bundle{
			Change: "add-export",
			Files: []File{
				{
					Path: "docs/adr/ADR-0001-export.md",
					Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
				},
				{
					Path: manifest,
					Body: "components:\n  - {id: desk, capabilities: [mail]}\n",
				},
				{
					Path: "openspec/changes/add-export/proposal.md",
					Body: proposalBody,
				},
				{
					Path: "openspec/changes/add-export/specs/mail/spec.md",
					Body: specBody,
				},
			},
		}
	}

	repoFS := fstest.MapFS{
		"internal/export/export_test.go": &fstest.MapFile{Data: []byte("package export\n")},
	}

	validSpec := deltaBody + strings.Join([]string{
		"",
		"## Invariants",
		"",
		"### Invariant: INV-001 Export file verification",
		"System ALWAYS verifies export bytes.",
		"- Verification: `internal/export/export_test.go` and `go test ./internal/export/...`",
		"",
		"### Invariant: INV-002 Export property",
		"System ALWAYS remains deterministic.",
		"- Property: export(x) == export(x)",
	}, "\n")

	validBundle := makeBundle(validSpec)
	report, err := validBundle.ValidateFS("VRN-101", repoFS)
	if err != nil {
		t.Fatalf("ValidateFS rejected valid invariant paths: %v", err)
	}
	if report.Invariants != 2 || report.Specs != 1 || report.ADRs != 1 {
		t.Fatalf("unexpected ValidateFS report: %+v", report)
	}

	brokenSpec := deltaBody + strings.Join([]string{
		"",
		"## Invariants",
		"",
		"### Invariant: INV-003 Missing verification path",
		"System MUST reference an existing file.",
		"- Verification: `internal/export/missing_test.go`",
	}, "\n")

	brokenBundle := makeBundle(brokenSpec)
	if _, err := brokenBundle.ValidateFS("VRN-101", repoFS); err == nil || !strings.Contains(err.Error(), InvariantIssueVerificationMissingPath) {
		t.Fatalf("expected %s error from ValidateFS, got %v", InvariantIssueVerificationMissingPath, err)
	}
}

func TestValidateCatalogInvariants(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(manifest, `system: {id: vernier, name: Vernier}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: cli, name: CLI}]
components:
  - {id: desk, name: Desk, container: cli, capabilities: [mail], code: [internal/export]}
relations:
  - {from: dev, to: cli, label: Uses}
traces:
  - {component: desk, file: internal/export/export.go, symbol: Run, test: internal/export/export_test.go#TestExportWorks}
`)
	write("docs/adr/ADR-0001-export.md", "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n")
	write("internal/export/export.go", "package export\n\nfunc Run() {}\n")
	write("internal/export/export_test.go", "package export\n\nimport \"testing\"\n\nfunc TestExportWorks(t *testing.T) {}\n")

	baseSpec := "## Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n- Test: `internal/export/export_test.go#TestExportWorks`\n"
	write("openspec/specs/mail/spec.md", baseSpec+"\n## Invariants\n\n### Invariant: INV-001 Valid baseline invariant\nSystem ALWAYS exports.\n- Verification: `internal/export/export_test.go` and `go test ./internal/export/...`\n")

	catalog, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	invs, err := ValidateCatalogInvariants(dir, catalog, nil)
	if err != nil {
		t.Fatalf("ValidateCatalogInvariants failed on valid baseline: %v", err)
	}
	if len(invs) != 1 || invs[0].ID != "INV-001" {
		t.Fatalf("unexpected validated invariants: %+v", invs)
	}

	write("openspec/specs/mail/spec.md", baseSpec+"\n## Invariants\n\n### Invariant: INV-001 Broken baseline invariant\nSystem ALWAYS exports.\n- Verification: `internal/export/missing_test.go`\n")
	catalog, err = Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if _, err := ValidateCatalogInvariants(dir, catalog, nil); err == nil || !strings.Contains(err.Error(), InvariantIssueVerificationMissingPath) {
		t.Fatalf("expected %s error, got %v", InvariantIssueVerificationMissingPath, err)
	}
}
