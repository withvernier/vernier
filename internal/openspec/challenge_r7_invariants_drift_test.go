package openspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"pgregory.net/rapid"
)

func TestDiffSummaryIgnoresFencedAndIndentedRequirementHeadings(t *testing.T) {
	cases := []struct {
		name  string
		block string
	}{
		{
			name:  "backtick markdown example",
			block: "```md\n### Requirement: Demo\n```\n",
		},
		{
			name:  "four-tilde fence with nested three-tilde example",
			block: "~~~~markdown\n~~~\n### Requirement: Demo\n~~~\n~~~~\n",
		},
		{
			name:  "four-space indented code block",
			block: "\n    ### Requirement: Demo\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := "### Requirement: Export\n" + tc.block + "System SHALL export CSV.\n"
			after := strings.Replace(before, "CSV", "TSV", 1)
			summary := DiffSummary(before, after)
			if !slices.Contains(summary, "### Requirement: Export") {
				t.Fatalf("DiffSummary(%s) = %q, want heading ### Requirement: Export", tc.name, summary)
			}
			if slices.Contains(summary, "### Requirement: Demo") {
				t.Fatalf("DiffSummary(%s) leaked fenced heading ### Requirement: Demo: %q", tc.name, summary)
			}
		})
	}
}

func TestDiffSummaryAttributesInvariantEditToInvariantNotPreviousRequirement(t *testing.T) {
	const reqHead = "### Requirement: Export"
	const invHead = "### Invariant: INV-001 Export"

	for _, tc := range []struct {
		name string
		sep  string
	}{
		{name: "adjacent invariant without section header", sep: ""},
		{name: "invariant under explicit Invariants section", sep: "## Invariants\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := reqHead + "\nSystem SHALL export data.\n" + tc.sep + invHead + "\n- Property: stable order\n"
			after := strings.Replace(before, "stable order", "stable size", 1)
			summary := DiffSummary(before, after)
			if slices.Contains(summary, reqHead) {
				t.Fatalf("DiffSummary attributed invariant edit to previous requirement %q: %q", reqHead, summary)
			}
			if !slices.Contains(summary, invHead) {
				t.Fatalf("DiffSummary = %q, want invariant heading %q", summary, invHead)
			}
		})
	}
}

func TestValidateInvariantsGoSymbolIgnoresCommentsAndAcceptsInlineComments(t *testing.T) {
	const spec = "### Invariant: INV-001 Export\n- Test: `foo_test.go#TestExport`\n"
	const pkg = "package foo\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n"

	cases := []struct {
		name      string
		extra     string
		wantIssue bool
	}{
		{
			name:      "block commented function does not satisfy symbol check",
			extra:     "/*\nfunc TestExport(t *testing.T) {}\n*/\n",
			wantIssue: true,
		},
		{
			name:      "line commented function does not satisfy symbol check",
			extra:     "// func TestExport(t *testing.T) {}\n",
			wantIssue: true,
		},
		{
			name:      "string literal containing function signature does not satisfy symbol check",
			extra:     "const doc = `\nfunc TestExport(t *testing.T) {}\n`\n",
			wantIssue: true,
		},
		{
			name:      "absent declaration fails",
			extra:     "",
			wantIssue: true,
		},
		{
			name:      "real function declaration passes",
			extra:     "func TestExport(t *testing.T) {}\n",
			wantIssue: false,
		},
		{
			name:      "real function declaration with inline comment passes",
			extra:     "func /* public */ TestExport(t *testing.T) {}\n",
			wantIssue: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{
				"foo_test.go": &fstest.MapFile{Data: []byte(pkg + tc.extra)},
			}
			_, issues := ValidateInvariantsInFS(map[string]string{"demo": spec}, files)
			if tc.wantIssue {
				if len(issues) != 1 || issues[0].Code != InvariantIssueVerificationMissingSymbol {
					t.Fatalf("got issues=%+v, want single %s", issues, InvariantIssueVerificationMissingSymbol)
				}
				return
			}
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues, got %+v", issues)
			}
		})
	}
}

func TestValidateInvariantsTypeScriptTestRequiresExactTitleMatch(t *testing.T) {
	const spec = "### Invariant: INV-001 Export\n- Test: `web/demo.test.ts#exports data`\n"

	cases := []struct {
		name      string
		source    string
		wantIssue bool
	}{
		{
			name:      "longer renamed test title does not match prefix",
			source:    "test('exports data now', () => {});\n",
			wantIssue: true,
		},
		{
			name:      "unrelated test title fails",
			source:    "test('exports rows', () => {});\n",
			wantIssue: true,
		},
		{
			name:      "skipped test does not satisfy verification",
			source:    "test.skip('exports data', () => {});\n",
			wantIssue: true,
		},
		{
			name:      "commented out test does not satisfy verification",
			source:    "// test('exports data', () => {});\n",
			wantIssue: true,
		},
		{
			name:      "exact test title with spaces passes",
			source:    "test('exports data', () => {});\n",
			wantIssue: false,
		},
		{
			name:      "exact it title with double quotes passes",
			source:    "it(\"exports data\", () => {});\n",
			wantIssue: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{
				"web/demo.test.ts": &fstest.MapFile{Data: []byte(tc.source)},
			}
			_, issues := ValidateInvariantsInFS(map[string]string{"demo": spec}, files)
			if tc.wantIssue {
				if len(issues) != 1 || issues[0].Code != InvariantIssueVerificationMissingSymbol {
					t.Fatalf("got issues=%+v, want single %s", issues, InvariantIssueVerificationMissingSymbol)
				}
				return
			}
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues, got %+v", issues)
			}
		})
	}
}

func TestValidateInvariantsChecksExplicitRelativeGoPackagePathsOutsideAllowlist(t *testing.T) {
	cases := []struct {
		name      string
		arg       string
		wantPaths []string
		wantIssue bool
	}{
		{
			name:      "explicit relative path outside allowlist is validated",
			arg:       "./adapters/export",
			wantPaths: []string{"adapters/export"},
			wantIssue: true,
		},
		{
			name:      "explicit relative recursive path outside allowlist is validated",
			arg:       "./adapters/export/...",
			wantPaths: []string{"adapters/export"},
			wantIssue: true,
		},
		{
			name:      "explicit relative internal path is validated",
			arg:       "./internal/export",
			wantPaths: []string{"internal/export"},
			wantIssue: true,
		},
		{
			name:      "bare repo-wide wildcard remains ignored",
			arg:       "./...",
			wantPaths: nil,
			wantIssue: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ver := "go test " + tc.arg
			if got := ExtractVerificationPaths(ver); !slices.Equal(got, tc.wantPaths) {
				t.Fatalf("ExtractVerificationPaths(%q) = %v, want %v", ver, got, tc.wantPaths)
			}
			spec := "### Invariant: INV-001 Export\n- Verification: " + ver + "\n"
			_, issues := ValidateInvariantsInFS(map[string]string{"demo": spec}, fstest.MapFS{})
			if tc.wantIssue {
				if len(issues) != 1 || issues[0].Code != InvariantIssueVerificationMissingPath {
					t.Fatalf("got issues=%+v, want single %s", issues, InvariantIssueVerificationMissingPath)
				}
				return
			}
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues, got %+v", issues)
			}
		})
	}

	existingFS := fstest.MapFS{
		"adapters/export/export.go": &fstest.MapFile{Data: []byte("package export\n")},
	}
	spec := "### Invariant: INV-001 Export\n- Verification: go test ./adapters/export\n"
	if _, issues := ValidateInvariantsInFS(map[string]string{"demo": spec}, existingFS); len(issues) != 0 {
		t.Fatalf("existing ./adapters/export should pass, got %+v", issues)
	}
}

func TestValidateInvariantsExcludesRunFlagArgumentWithCommaFromPaths(t *testing.T) {
	files := fstest.MapFS{
		"internal/foo/foo.go": &fstest.MapFile{Data: []byte("package foo\n")},
	}

	cases := []struct {
		name string
		flag string
	}{
		{name: "separate -run argument containing comma and path-like fragment", flag: "-run TestCSV,internal/extra"},
		{name: "inline -run= argument containing comma and path-like fragment", flag: "-run=TestCSV,internal/extra"},
		{name: "double-dash --run= argument containing comma and path-like fragment", flag: "--run=TestCSV,internal/extra"},
		{name: "quoted -run argument containing space, comma, and path-like fragment", flag: `-run "TestCSV, internal/extra"`},
		{name: "inline quoted -run= argument containing space, comma, and path-like fragment", flag: `-run="TestCSV, internal/extra"`},
		{name: "tags flag with comma-separated path-like fragment", flag: "-tags integration,internal/extra"},
		{name: "simple -run argument control", flag: "-run TestCSV"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ver := "go test " + tc.flag + " ./internal/foo"
			wantPaths := []string{"internal/foo"}
			if got := ExtractVerificationPaths(ver); !slices.Equal(got, wantPaths) {
				t.Fatalf("ExtractVerificationPaths(%q) = %v, want %v", ver, got, wantPaths)
			}
			spec := "### Invariant: INV-001 Export\n- Verification: " + ver + "\n"
			if _, issues := ValidateInvariantsInFS(map[string]string{"demo": spec}, files); len(issues) != 0 {
				t.Fatalf("expected 0 issues for %q, got %+v", ver, issues)
			}
		})
	}
}

func TestKnowledgeGapsDetectsC4RelationProtocolChange(t *testing.T) {
	const (
		specPath  = "openspec/specs/demo/spec.md"
		deltaPath = "openspec/changes/demo/specs/demo/spec.md"
		req       = "### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** client requests export\n- **THEN** export is written\n- Test: `internal/openspec/merge_test.go#TestValidateSpecMarkdown`\n"
		baseSpec  = "# Capability: demo\n## Requirements\n" + req
		deltaSpec = "## MODIFIED Requirements\n" + req
		comps     = "components:\n  - {id: desk, capabilities: [demo]}\n"
		archHTTP  = comps + "relations:\n  - {from: desk, to: db, label: Writes, via: http}\n"
		archMsg   = comps + "relations:\n  - {from: desk, to: db, label: Writes, via: messaging}\n"
		archNoVia = comps + "relations:\n  - {from: desk, to: db, label: Writes}\n"
	)

	bundle := Bundle{
		Change: "demo",
		Files: []File{
			{Path: manifest, Body: archHTTP},
			{Path: deltaPath, Body: deltaSpec},
		},
	}

	t.Run("matching via produces no gaps", func(t *testing.T) {
		gaps, err := KnowledgeGaps(bundle, map[string]string{specPath: baseSpec, manifest: archHTTP})
		if err != nil {
			t.Fatalf("KnowledgeGaps failed: %v", err)
		}
		if len(gaps) != 0 {
			t.Fatalf("expected no gaps for identical protocol, got %v", gaps)
		}
	})

	t.Run("changed via from http to messaging reports relation gap", func(t *testing.T) {
		gaps, err := KnowledgeGaps(bundle, map[string]string{specPath: baseSpec, manifest: archMsg})
		if err != nil {
			t.Fatalf("KnowledgeGaps failed: %v", err)
		}
		joined := strings.Join(gaps, "\n")
		if !strings.Contains(joined, "desk -> db") || !strings.Contains(joined, "http") {
			t.Fatalf("expected C4 relation gap with protocol, got %v", gaps)
		}
	})

	t.Run("cleared via reports relation gap", func(t *testing.T) {
		gaps, err := KnowledgeGaps(bundle, map[string]string{specPath: baseSpec, manifest: archNoVia})
		if err != nil {
			t.Fatalf("KnowledgeGaps failed: %v", err)
		}
		if len(gaps) == 0 || !strings.Contains(strings.Join(gaps, "\n"), "desk -> db") {
			t.Fatalf("expected C4 relation gap when via cleared, got %v", gaps)
		}
	})

	t.Run("removed relation reports relation gap", func(t *testing.T) {
		gaps, err := KnowledgeGaps(bundle, map[string]string{specPath: baseSpec, manifest: comps})
		if err != nil {
			t.Fatalf("KnowledgeGaps failed: %v", err)
		}
		if len(gaps) == 0 || !strings.Contains(strings.Join(gaps, "\n"), "desk -> db") {
			t.Fatalf("expected C4 relation gap when relation removed, got %v", gaps)
		}
	})
}

func TestParseSpecInvariantsIgnoresNestedFenceExamples(t *testing.T) {
	doc := "## Invariants\n~~~~markdown\n~~~\n### Invariant: INV-001 Export\n~~~\n~~~~\n"
	if invs := ParseSpecInvariants("demo", doc); len(invs) != 0 {
		t.Fatalf("nested fence leaked invariant: %+v", invs)
	}
	if _, issues := ValidateInvariants(map[string]string{"demo": doc}); len(issues) != 0 {
		t.Fatalf("nested fence produced validation issues: %+v", issues)
	}
}

func TestRapidGoCommentsNeverSatisfySymbolVerification(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		fnName := "Test" + rapid.StringMatching(`[A-Z][A-Za-z0-9]{1,12}`).Draw(rt, "fnName")
		otherName := "TestOther" + rapid.StringMatching(`[A-Z][A-Za-z0-9]{1,8}`).Draw(rt, "otherName")
		commentKind := rapid.IntRange(0, 2).Draw(rt, "commentKind")

		sig := fmt.Sprintf("func %s(t *testing.T) {}", fnName)
		var commented string
		switch commentKind {
		case 0:
			commented = "/*\n" + sig + "\n*/\n"
		case 1:
			commented = "// " + sig + "\n"
		default:
			commented = "const snippet = `\n" + sig + "\n`\n"
		}
		base := "package demo\n\nimport \"testing\"\n\nfunc " + otherName + "(t *testing.T) {}\n"
		if hasVerificationSymbol("demo_test.go", base+commented, fnName) {
			rt.Fatalf("commented/string declaration satisfied symbol check for %q:\n%s", fnName, base+commented)
		}
		inlineCommentedDecl := fmt.Sprintf("func /* doc */ %s(t *testing.T) {}\n", fnName)
		if !hasVerificationSymbol("demo_test.go", base+inlineCommentedDecl, fnName) {
			rt.Fatalf("real Go declaration with inline comment rejected for %q:\n%s", fnName, base+inlineCommentedDecl)
		}
	})
	if checked == 0 {
		t.Fatal("rapid property executed 0 cases")
	}
}

func TestRapidRunFlagValueNeverExtractedAsPath(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		flagStyle := rapid.SampledFrom([]string{"-run ", "--run ", "-run=", "--run=", "-skip ", "-skip=", "-tags=", "-tags "}).Draw(rt, "flagStyle")
		filterHead := rapid.StringMatching(`Test[A-Z][a-z]{1,8}`).Draw(rt, "filterHead")
		decoyRoot := rapid.SampledFrom([]string{"internal", "adapters", "pkg", "web", "cmd"}).Draw(rt, "decoyRoot")
		decoySeg := rapid.StringMatching(`[a-z]{2,8}`).Draw(rt, "decoySeg")
		pkgRoot := rapid.SampledFrom([]string{"internal", "adapters", "custom"}).Draw(rt, "pkgRoot")
		pkgSeg := rapid.StringMatching(`[a-z]{2,8}`).Draw(rt, "pkgSeg")

		decoy := decoyRoot + "/" + decoySeg
		realPkg := pkgRoot + "/" + pkgSeg
		ver := fmt.Sprintf("go test %s%s,%s ./%s", flagStyle, filterHead, decoy, realPkg)

		got := ExtractVerificationPaths(ver)
		if !slices.Equal(got, []string{realPkg}) {
			rt.Fatalf("ExtractVerificationPaths(%q) = %v, want [%s]", ver, got, realPkg)
		}
	})
	if checked == 0 {
		t.Fatal("rapid property executed 0 cases")
	}
}

func TestRapidInvariantEditsNeverAttributedToPrecedingRequirement(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		reqTitle := rapid.StringMatching(`[A-Z][a-z]{2,10}`).Draw(rt, "reqTitle")
		invNum := rapid.IntRange(1, 999).Draw(rt, "invNum")
		invTitle := rapid.StringMatching(`[A-Z][a-z]{2,10}`).Draw(rt, "invTitle")
		withSection := rapid.Bool().Draw(rt, "withSection")
		oldProp := rapid.StringMatching(`[a-z]{3,8}`).Draw(rt, "oldProp")
		newProp := oldProp + rapid.StringMatching(`[a-z]{1,4}`).Draw(rt, "suffix")

		reqHead := "### Requirement: " + reqTitle
		invHead := fmt.Sprintf("### Invariant: INV-%03d %s", invNum, invTitle)
		section := ""
		if withSection {
			section = "## Invariants\n"
		}
		before := fmt.Sprintf("%s\nSystem SHALL process data.\n%s%s\n- Property: %s\n", reqHead, section, invHead, oldProp)
		after := fmt.Sprintf("%s\nSystem SHALL process data.\n%s%s\n- Property: %s\n", reqHead, section, invHead, newProp)

		summary := DiffSummary(before, after)
		if slices.Contains(summary, reqHead) {
			rt.Fatalf("invariant edit attributed to preceding requirement %q: %q", reqHead, summary)
		}
		if !slices.Contains(summary, invHead) {
			rt.Fatalf("invariant edit missing invariant heading %q: %q", invHead, summary)
		}
	})
	if checked == 0 {
		t.Fatal("rapid property executed 0 cases")
	}
}

func FuzzParseInvariantsAndDrift(f *testing.F) {
	f.Add(
		"### Requirement: Export\n```md\n### Requirement: Demo\n```\nSystem SHALL export CSV.\n### Invariant: INV-001 Export\n- Verification: go test -run TestCSV,internal/extra ./adapters/export\n",
		"### Requirement: Export\n```md\n### Requirement: Demo\n```\nSystem SHALL export TSV.\n### Invariant: INV-001 Export\n- Verification: go test -run=TestCSV,internal/extra ./adapters/export\n",
		"package foo\n/* func TestExport(t *testing.T) {} */\nfunc TestOK(t *testing.T) {}\n",
		"test('exports data now', () => {});\n",
	)
	f.Add(
		"~~~~markdown\n~~~\n### Invariant: INV-001 Fake\n~~~\n~~~~\n",
		"## Invariants\n### Invariant: INV-001 Real\n- Test: `foo_test.go#TestExport`\n- Test: `web/demo.test.ts#exports data`\n",
		"package foo\nfunc /* public */ TestExport(t *testing.T) {}\n",
		"test('exports data', () => {});\n",
	)

	f.Fuzz(func(t *testing.T, beforeDoc, afterDoc, goSrc, tsSrc string) {
		invs := ParseSpecInvariants("fuzz", beforeDoc)
		_, _ = ValidateInvariants(map[string]string{"fuzz": beforeDoc, "after": afterDoc})
		for _, inv := range invs {
			for _, ver := range inv.Verifications {
				paths := ExtractVerificationPaths(ver)
				for _, p := range paths {
					if strings.HasPrefix(p, "-") || p == "." || p == "./..." {
						t.Fatalf("ExtractVerificationPaths(%q) returned invalid path %q", ver, p)
					}
				}
			}
		}

		repoFS := fstest.MapFS{
			"foo_test.go":      &fstest.MapFile{Data: []byte(goSrc)},
			"web/demo.test.ts": &fstest.MapFile{Data: []byte(tsSrc)},
		}
		_, _ = ValidateInvariantsInFS(map[string]string{"fuzz": beforeDoc}, repoFS)

		summary := DiffSummary(beforeDoc, afterDoc)
		if beforeDoc == afterDoc && len(summary) == 0 {
			t.Fatalf("DiffSummary returned empty slice")
		}
	})
}
