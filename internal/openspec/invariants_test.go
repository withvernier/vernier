package openspec

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestParseSpecInvariantsValidAndFenced(t *testing.T) {
	md := strings.Join([]string{
		"# Billing",
		"",
		"## Requirements",
		"",
		"### Requirement: Ledger",
		"System SHALL record every entry.",
		"",
		"```markdown",
		"### Invariant: INV-999 Ignored inside code fence",
		"System MUST ignore fenced examples.",
		"- Property: ignored",
		"```",
		"",
		"## Invariants",
		"",
		"### Invariant: INV-001 Monotonic ledger sequence",
		"System ALWAYS assigns strictly increasing sequence numbers.",
		"- Test: `internal/ledger/seq_test.go#TestMonotonicSeq`",
		"- Test: internal/ledger/seq_fuzz_test.go#FuzzSeq",
		"",
		"### Invariant: INV-002 Non-negative balance",
		"Account balance NEVER becomes negative after settlement.",
		"- Property: balance >= 0 across arbitrary valid transfers",
		"",
		"### Invariant: INV-1000 Idempotent replay",
		"Replaying the same event MUST produce identical state.",
		"- **Property**: apply(apply(s, e), e) == apply(s, e)",
		"- **Test**: `internal/ledger/replay_test.go#TestIdempotentReplay`",
		"",
		"### Requirement: Trailing section",
		"System SHALL stop invariant parsing at next heading.",
		"- Test: `internal/ledger/other_test.go#TestNotPartOfInvariant`",
	}, "\r\n")

	invs := ParseSpecInvariants("billing", md)
	if len(invs) != 3 {
		t.Fatalf("got %d invariants, want 3: %+v", len(invs), invs)
	}

	if invs[0].ID != "INV-001" || invs[0].Title != "Monotonic ledger sequence" || invs[0].Spec != "billing" || invs[0].Line != 16 {
		t.Fatalf("unexpected inv[0]: %+v", invs[0])
	}
	if invs[0].HasProperty {
		t.Fatalf("inv[0] should not have HasProperty=true: %+v", invs[0])
	}
	wantTests0 := []string{"internal/ledger/seq_test.go#TestMonotonicSeq", "internal/ledger/seq_fuzz_test.go#FuzzSeq"}
	if !slices.Equal(invs[0].Tests, wantTests0) {
		t.Fatalf("inv[0].Tests = %v, want %v", invs[0].Tests, wantTests0)
	}

	if invs[1].ID != "INV-002" || !invs[1].HasProperty || len(invs[1].Tests) != 0 || invs[1].Line != 21 {
		t.Fatalf("unexpected inv[1]: %+v", invs[1])
	}

	if invs[2].ID != "INV-1000" || !invs[2].HasProperty || !slices.Equal(invs[2].Tests, []string{"internal/ledger/replay_test.go#TestIdempotentReplay"}) {
		t.Fatalf("unexpected inv[2]: %+v", invs[2])
	}
}

func TestValidateInvariantsBackwardCompatibility(t *testing.T) {
	invs, issues := ValidateInvariants(nil)
	if len(invs) != 0 || len(issues) != 0 {
		t.Fatalf("nil specs must return empty result: invs=%+v issues=%+v", invs, issues)
	}

	specs := map[string]string{
		"empty":   "",
		"regular": "## Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Basic\n- **WHEN** called\n- **THEN** returns data\n",
	}
	invs, issues = ValidateInvariants(specs)
	if len(invs) != 0 || len(issues) != 0 {
		t.Fatalf("specs without invariants must return empty result: invs=%+v issues=%+v", invs, issues)
	}
}

func TestValidateInvariantsDuplicateIDAndMissingVerification(t *testing.T) {
	specs := map[string]string{
		"alpha": strings.Join([]string{
			"## Invariants",
			"### Invariant: INV-001 Unique state transitions",
			"System MUST never skip states.",
			"- Test: `internal/alpha/state_test.go#TestUnique`",
			"",
			"### Invariant: INV-002 Unverified property",
			"System ALWAYS stays consistent.",
			"- Test: ``",
			"- Property:   ",
		}, "\n"),
		"beta": strings.Join([]string{
			"## Invariants",
			"### Invariant: INV-001 Colliding identifier",
			"System NEVER leaks secrets.",
			"- Property: zero secret tokens in logs",
		}, "\n"),
	}

	invs, issues := ValidateInvariants(specs)
	if len(invs) != 3 {
		t.Fatalf("got %d invariants, want 3: %+v", len(invs), invs)
	}
	if len(issues) != 2 {
		t.Fatalf("got %d issues, want 2: %+v", len(issues), issues)
	}

	if issues[0].Code != InvariantIssueMissingVerification || issues[0].ID != "INV-002" || issues[0].Spec != "alpha" || issues[0].Line != 6 {
		t.Fatalf("unexpected issues[0]: %+v", issues[0])
	}
	if issues[1].Code != InvariantIssueDuplicateID || issues[1].ID != "INV-001" || issues[1].Spec != "beta" || issues[1].Line != 2 {
		t.Fatalf("unexpected issues[1]: %+v", issues[1])
	}
	if !strings.Contains(issues[1].Message, "alpha:2") {
		t.Fatalf("duplicate issue should reference first declaration alpha:2, got %q", issues[1].Message)
	}
}

func TestBundleValidateChecksInvariants(t *testing.T) {
	makeBundle := func(mailSpec string, extraSpecs map[string]string) Bundle {
		files := []File{
			{
				Path: "docs/adr/ADR-0001-export.md",
				Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail, audit]\n---\n# ADR-0001: Export\n",
			},
			{
				Path: manifest,
				Body: "components:\n  - {id: desk, capabilities: [mail, audit]}\n",
			},
			{
				Path: "openspec/changes/add-export/proposal.md",
				Body: proposalBody,
			},
			{
				Path: "openspec/changes/add-export/specs/mail/spec.md",
				Body: mailSpec,
			},
		}
		for capName, body := range extraSpecs {
			files = append(files, File{
				Path: "openspec/changes/add-export/specs/" + capName + "/spec.md",
				Body: body,
			})
		}
		slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
		return Bundle{Change: "add-export", Files: files}
	}

	validSpec := deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Export determinism\nSystem ALWAYS produces identical bytes for identical inputs.\n- Property: export(x) == export(x)\n"
	validBundle := makeBundle(validSpec, nil)
	if err := validBundle.Validate("VRN-101"); err != nil {
		t.Fatalf("valid bundle with INV-001 failed validation: %v", err)
	}

	missingBindingSpec := deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Missing binding\nSystem MUST preserve ordering.\n"
	missingBundle := makeBundle(missingBindingSpec, nil)
	err := missingBundle.Validate("VRN-101")
	if err == nil || !strings.Contains(err.Error(), InvariantIssueMissingVerification) {
		t.Fatalf("expected %s error, got %v", InvariantIssueMissingVerification, err)
	}

	dupBundle := makeBundle(validSpec, map[string]string{
		"audit": deltaBody + "\n## Invariants\n\n### Invariant: INV-001 Duplicate across specs\nSystem NEVER drops audit records.\n- Test: `internal/audit/audit_test.go#TestNeverDrops`\n",
	})
	err = dupBundle.Validate("VRN-101")
	if err == nil || !strings.Contains(err.Error(), InvariantIssueDuplicateID) {
		t.Fatalf("expected %s error, got %v", InvariantIssueDuplicateID, err)
	}
}

func TestExtractVerificationPaths(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "backticked files and package dir",
			input: "See `internal/foo/bar_test.go#TestBar`, `web/src/App.tsx`, `macos/Vernier/App.swift`, `scripts/check.sh`, and `go test -race -run TestBar/Sub ./internal/foo/...`.",
			want:  []string{"internal/foo/bar_test.go", "web/src/App.tsx", "macos/Vernier/App.swift", "scripts/check.sh", "internal/foo"},
		},
		{
			name:  "ignores urls flags test names bare wildcard and prose",
			input: "go test -race -count=1 -run TestFoo/Sub ./... https://example.com/internal/foo/bar.go http://localhost:8080/web/app.ts manual holdout/canary GET /api/v1/tasks",
			want:  nil,
		},
		{
			name:  "extracts unsafe paths for rejection",
			input: "Check `../outside/secret.go`, `internal/foo/../../etc/passwd`, and `/etc/passwd`",
			want:  []string{"../outside/secret.go", "internal/foo/../../etc/passwd", "/etc/passwd"},
		},
		{
			name:  "deduplicates paths and strips line numbers",
			input: "`internal/foo/bar_test.go:42` and `internal/foo/bar_test.go#TestFoo`",
			want:  []string{"internal/foo/bar_test.go"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractVerificationPaths(tc.input)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ExtractVerificationPaths(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

func TestValidateInvariantsInFSExistingAndMissingPaths(t *testing.T) {
	repoFS := fstest.MapFS{
		"internal/foo/bar_test.go": &fstest.MapFile{Data: []byte("package foo\n\nimport \"testing\"\n\nfunc TestBar(t *testing.T) {}\n")},
		"web/src/app.tsx":          &fstest.MapFile{Data: []byte("export {}\n")},
	}

	t.Run("existing file and package produce zero issues", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-001 Existing verification targets",
				"System ALWAYS verifies through existing file and package.",
				"- Verification: `internal/foo/bar_test.go` and `go test -race -run TestBar ./internal/foo/...`",
				"- Test: `internal/foo/bar_test.go#TestBar`",
			}, "\n"),
		}
		invs, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(invs) != 1 {
			t.Fatalf("got %d invariants, want 1", len(invs))
		}
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues for existing paths, got %+v", issues)
		}
	})

	t.Run("missing file reports invariant_verification_missing_path", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-002 Missing file reference",
				"System MUST point to existing test file.",
				"- Verification: `internal/foo/missing_test.go`",
			}, "\n"),
		}
		_, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(issues) != 1 {
			t.Fatalf("expected 1 issue, got %+v", issues)
		}
		if issues[0].Code != InvariantIssueVerificationMissingPath || issues[0].ID != "INV-002" {
			t.Fatalf("unexpected issue: %+v", issues[0])
		}
		if !strings.Contains(issues[0].Message, "internal/foo/missing_test.go") {
			t.Fatalf("expected missing path in message, got %q", issues[0].Message)
		}
	})

	t.Run("missing go package reports invariant_verification_missing_path", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-003 Missing package reference",
				"System MUST point to existing package directory.",
				"- Verification: go test ./internal/doesnotexist/...",
			}, "\n"),
		}
		_, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(issues) != 1 {
			t.Fatalf("expected 1 issue, got %+v", issues)
		}
		if issues[0].Code != InvariantIssueVerificationMissingPath || issues[0].ID != "INV-003" {
			t.Fatalf("unexpected issue: %+v", issues[0])
		}
		if !strings.Contains(issues[0].Message, "internal/doesnotexist") {
			t.Fatalf("expected missing package path in message, got %q", issues[0].Message)
		}
	})

	t.Run("text-only verification without paths is backward compatible", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-004 Text-only property",
				"Account balance NEVER becomes negative.",
				"- Property: balance >= 0 across arbitrary valid transfers (checked via go test ./...)",
				"- Verification: ручная проверка holdout/canary и https://example.com/docs/spec.md",
			}, "\n"),
		}
		invs, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(invs) != 1 || len(issues) != 0 {
			t.Fatalf("expected 1 invariant and 0 issues, got invs=%+v issues=%+v", invs, issues)
		}
	})

	t.Run("rejects traversal and absolute paths", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-005 Unsafe paths",
				"System MUST reject path traversal and absolute paths.",
				"- Verification: `../outside/bar_test.go` and `/etc/passwd`",
			}, "\n"),
		}
		_, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(issues) != 2 {
			t.Fatalf("expected 2 issues for traversal and absolute path, got %+v", issues)
		}
		for _, issue := range issues {
			if issue.Code != InvariantIssueVerificationMissingPath {
				t.Fatalf("expected code %s, got %+v", InvariantIssueVerificationMissingPath, issue)
			}
		}
	})
}

func TestValidateInvariantsInFSSymbolVerification(t *testing.T) {
	repoFS := fstest.MapFS{
		"foo_test.go": &fstest.MapFile{Data: []byte("package foo\n\nimport \"testing\"\n\ntype suite struct{}\n\nfunc TestExists(t *testing.T) {}\nfunc (s *suite) TestMethodExists(t *testing.T) {}\n")},
		"web/test/sample.test.ts": &fstest.MapFile{Data: []byte("test('handles invariant check', () => {});\n")},
	}

	t.Run("existing Go and TS symbols pass", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-010 Valid symbols",
				"- Property: symbols exist",
				"- Test: `foo_test.go#TestExists`",
				"- Test: `foo_test.go#TestMethodExists`",
				"- Test: `web/test/sample.test.ts#handles invariant check`",
			}, "\n"),
		}
		_, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues for existing symbols, got %+v", issues)
		}
	})

	t.Run("missing Go and TS symbols are rejected with INV-ID, file, and #symbol", func(t *testing.T) {
		specs := map[string]string{
			"openspec/specs/foo/spec.md": strings.Join([]string{
				"## Invariants",
				"### Invariant: INV-011 Broken symbols",
				"- Property: renamed tests must fail validation",
				"- Test: `foo_test.go#TestDoesNotExist`",
				"- Test: `foo_test.go#TestExist`",
				"- Test: `web/test/sample.test.ts#missing scenario name`",
			}, "\n"),
		}
		_, issues := ValidateInvariantsInFS(specs, repoFS)
		if len(issues) != 3 {
			t.Fatalf("expected 3 missing symbol issues, got %+v", issues)
		}
		wantSyms := []string{"#TestDoesNotExist", "#TestExist", "#missing scenario name"}
		for i, wantSym := range wantSyms {
			if issues[i].Code != InvariantIssueVerificationMissingSymbol || issues[i].ID != "INV-011" {
				t.Fatalf("issues[%d] = %+v, want code=%s id=INV-011", i, issues[i], InvariantIssueVerificationMissingSymbol)
			}
			if !strings.Contains(issues[i].Message, wantSym) || !strings.Contains(issues[i].Message, "INV-011") {
				t.Fatalf("issues[%d].Message = %q, want %q and INV-011", i, issues[i].Message, wantSym)
			}
		}
	})
}

func TestReadLibraryPopulatesSpecDocumentInvariants(t *testing.T) {
	files := map[string]string{
		manifest: strings.Join([]string{
			"system: {id: demo, name: Demo}",
			"people: [{id: user, name: User}]",
			"external: [{id: db, name: DB}]",
			"containers: [{id: app, name: App}]",
			"components:",
			"  - id: desk",
			"    name: Desk",
			"    container: app",
			"    code: [internal/desk]",
			"    capabilities: [mail, plain]",
			"relations:",
			"  - {from: user, to: app, label: Uses}",
			"  - {from: desk, to: db, label: Persists}",
			"traces:",
			"  - {component: desk, file: internal/desk/http.go, symbol: New, test: internal/desk/http_test.go#TestDeskPostgres}",
		}, "\n") + "\n",
		"openspec/specs/mail/spec.md": strings.Join([]string{
			"# mail Specification",
			"",
			"## Requirements",
			"",
			"### Requirement: Delivery",
			"Desk SHALL deliver messages.",
			"",
			"#### Scenario: Basic",
			"- **WHEN** message arrives",
			"- **THEN** message is stored",
			"- Test: `internal/desk/http_test.go#TestDeskPostgres`",
			"",
			"## Invariants",
			"",
			"### Invariant: INV-001 Monotonic message IDs",
			"- Property: Message IDs are strictly increasing.",
			"- Test: `internal/desk/http_test.go#TestDeskPostgres`",
		}, "\n"),
		"openspec/specs/plain/spec.md": strings.Join([]string{
			"# plain Specification",
			"",
			"## Requirements",
			"",
			"### Requirement: Plain",
			"Desk SHALL keep plain specs backward compatible.",
			"",
			"#### Scenario: Basic",
			"- **WHEN** plain spec is read",
			"- **THEN** invariants stay empty",
			"- Test: `internal/desk/http_test.go#TestDeskPostgres`",
		}, "\n"),
	}

	lib, err := ReadLibrary(files)
	if err != nil {
		t.Fatalf("ReadLibrary failed: %v", err)
	}
	if len(lib.Specs) != 2 {
		t.Fatalf("got %d specs, want 2", len(lib.Specs))
	}

	mailDoc := lib.Specs[0]
	if mailDoc.Name != "mail" || len(mailDoc.Invariants) != 1 {
		t.Fatalf("unexpected mail spec invariants: %+v", mailDoc)
	}
	inv := mailDoc.Invariants[0]
	if inv.ID != "INV-001" || inv.Spec != "mail" || !inv.HasProperty || !slices.Equal(inv.Tests, []string{"internal/desk/http_test.go#TestDeskPostgres"}) {
		t.Fatalf("unexpected parsed invariant: %+v", inv)
	}

	plainDoc := lib.Specs[1]
	if plainDoc.Name != "plain" || len(plainDoc.Invariants) != 0 {
		t.Fatalf("expected 0 invariants for plain spec, got %+v", plainDoc.Invariants)
	}

	rawPlain, err := json.Marshal(plainDoc)
	if err != nil {
		t.Fatalf("json.Marshal(plainDoc) failed: %v", err)
	}
	if strings.Contains(string(rawPlain), `"invariants"`) {
		t.Fatalf("empty SpecDocument.Invariants must be omitted in JSON, got %s", rawPlain)
	}
}

func TestRepositorySpecsInvariantsValidatedInFS(t *testing.T) {
	root, err := os.OpenRoot("../..")
	if err != nil {
		t.Fatalf("os.OpenRoot repo failed: %v", err)
	}
	defer root.Close()
	repoFS := root.FS()

	docs := make(map[string]string)
	specBodies := make(map[string]string)
	for _, dir := range []string{"openspec", "docs/adr"} {
		err = fs.WalkDir(repoFS, dir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !IsDocument(p) {
				return nil
			}
			raw, readErr := fs.ReadFile(repoFS, p)
			if readErr != nil {
				return readErr
			}
			body := string(raw)
			docs[p] = body
			if specPath.MatchString(p) {
				specBodies[p] = body
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s failed: %v", dir, err)
		}
	}

	invs, issues := ValidateInvariantsInFS(specBodies, repoFS)
	if len(issues) != 0 {
		t.Fatalf("ValidateInvariantsInFS reported issues: %+v", issues)
	}
	if len(invs) != 16 {
		t.Fatalf("ValidateInvariantsInFS got %d invariants, want 16", len(invs))
	}

	wantIDs := make([]string, 16)
	for i := range wantIDs {
		wantIDs[i] = fmt.Sprintf("INV-%03d", i+1)
	}
	gotIDs := make([]string, 0, len(invs))
	for _, inv := range invs {
		if !inv.HasProperty || len(inv.Tests) == 0 {
			t.Fatalf("invariant %s must declare both - Property: and - Test:, got %+v", inv.ID, inv)
		}
		gotIDs = append(gotIDs, inv.ID)
	}
	slices.Sort(gotIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("invariant IDs = %v, want %v", gotIDs, wantIDs)
	}

	lib, err := ReadLibrary(docs)
	if err != nil {
		t.Fatalf("ReadLibrary(repo) failed: %v", err)
	}
	if len(lib.Specs) != 8 {
		t.Fatalf("ReadLibrary(repo) got %d specs, want 8", len(lib.Specs))
	}
	totalFromLibrary := 0
	for _, doc := range lib.Specs {
		if len(doc.Invariants) != 2 {
			t.Fatalf("spec %s has %d invariants in ReadLibrary, want 2", doc.Name, len(doc.Invariants))
		}
		totalFromLibrary += len(doc.Invariants)
	}
	if totalFromLibrary != 16 {
		t.Fatalf("ReadLibrary(repo) total invariants = %d, want 16", totalFromLibrary)
	}
}
