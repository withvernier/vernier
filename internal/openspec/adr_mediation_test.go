package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeMediationRepoFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClassifyADRStatusENRUAndInactive(t *testing.T) {
	cases := []struct {
		status string
		want   ADRStatusClass
	}{
		{"accepted", ADRStatusAccepted},
		{"ACCEPTED", ADRStatusAccepted},
		{"amended", ADRStatusAccepted},
		{"принято", ADRStatusAccepted},
		{"Принят", ADRStatusAccepted},
		{"утверждено", ADRStatusAccepted},
		{"действует", ADRStatusAccepted},
		{"proposed", ADRStatusProposed},
		{"Proposed", ADRStatusProposed},
		{"draft", ADRStatusProposed},
		{"предложено", ADRStatusProposed},
		{"Черновик", ADRStatusProposed},
		{"на рассмотрении", ADRStatusProposed},
		{"superseded", ADRStatusInactive},
		{"Superseded by ADR-0002", ADRStatusInactive},
		{"deprecated", ADRStatusInactive},
		{"rejected", ADRStatusInactive},
		{"заменено", ADRStatusInactive},
		{"устарело", ADRStatusInactive},
		{"отклонено", ADRStatusInactive},
		{"", ADRStatusInactive},
		{"unknown", ADRStatusInactive},
	}
	for _, tc := range cases {
		if got := ClassifyADRStatus(tc.status); got != tc.want {
			t.Errorf("ClassifyADRStatus(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}
}

func TestADRMediationThreeStatesAndInactiveExclusion(t *testing.T) {
	dir := t.TempDir()
	writeMediationRepoFiles(t, dir, map[string]string{
		"openspec/architecture.yaml": `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: core, name: Core, container: app, code: [internal/core], capabilities: [mail]}
  - {id: search, name: Search, container: app, code: [internal/search], capabilities: [rag]}
  - {id: legacy, name: Legacy, container: app, code: [internal/legacy], capabilities: [billing]}
  - {id: deprecated-comp, name: Old, container: app, code: [internal/old], capabilities: [billing]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: core, file: internal/core/core.go, symbol: Run, test: internal/core/core_test.go#TestCore}
`,
		"openspec/specs/mail/spec.md":    "## Requirements\n\n### Requirement: Mail\nSystem SHALL deliver mail.\n#### Scenario: Send\n- **WHEN** sent\n- **THEN** delivered\n- Test: `internal/core/core_test.go#TestCore`\n",
		"openspec/specs/rag/spec.md":     "## Requirements\n\n### Requirement: RAG\nSystem SHALL search documents.\n#### Scenario: Search\n- **WHEN** queried\n- **THEN** returns hits\n- Test: `internal/core/core_test.go#TestCore`\n",
		"openspec/specs/billing/spec.md": "## Requirements\n\n### Requirement: Billing\nSystem SHALL invoice accounts.\n#### Scenario: Invoice\n- **WHEN** billed\n- **THEN** creates invoice\n- Test: `internal/core/core_test.go#TestCore`\n",
		"internal/core/core.go":          "package core\n\nfunc Run() {}\n",
		"internal/core/core_test.go":     "package core\n\nimport \"testing\"\n\nfunc TestCore(t *testing.T) {}\n",
		"internal/search/s.go":           "package search\n",
		"internal/legacy/l.go":           "package legacy\n",
		"internal/old/o.go":              "package old\n",
		// RU accepted status governs core + mail
		"docs/adr/ADR-0001-core.md": "---\nstatus: Принято\naffects_c4: [core]\ncapabilities: [mail]\n---\n# ADR-0001: Core\n",
		// RU proposed status gives proposed_only for search + rag
		"docs/adr/ADR-0002-search.md": "---\nstatus: Предложено\naffects_c4: [search]\ncapabilities: [rag]\n---\n# ADR-0002: Search\n",
		// Superseded and deprecated ADRs MUST NOT count as governing coverage!
		"docs/adr/ADR-0003-superseded.md": "---\nstatus: superseded\naffects_c4: [legacy]\ncapabilities: [billing]\n---\n# ADR-0003: Superseded Legacy\n",
		"docs/adr/ADR-0004-deprecated.md": "---\nstatus: deprecated\naffects_c4: [deprecated-comp]\ncapabilities: [billing]\n---\n# ADR-0004: Deprecated Old\n",
	})

	rep, err := ValidateCatalog(dir, "")
	if err != nil {
		t.Fatalf("ValidateCatalog must remain backward-compatible for brownfield unmediated repos: %v", err)
	}
	if !rep.Valid {
		t.Fatalf("expected Valid=true, got %+v", rep)
	}

	m := rep.ADRMediation
	if m.OK {
		t.Fatalf("expected ADRMediation.OK=false with unmediated items, got %+v", m)
	}
	if m.ComponentsTotal != 4 || m.ComponentsGoverned != 1 || m.ComponentsProposedOnly != 1 || m.ComponentsUnmediated != 2 {
		t.Fatalf("unexpected component counts: %+v", m)
	}
	if m.PairsTotal != 4 || m.PairsGoverned != 1 || m.PairsProposedOnly != 1 || m.PairsUnmediated != 2 {
		t.Fatalf("unexpected pair counts: %+v", m)
	}
	if m.SpecsTotal != 3 || m.SpecsGoverned != 1 || m.SpecsProposedOnly != 1 || m.SpecsUnmediated != 1 {
		t.Fatalf("unexpected spec counts: %+v", m)
	}
	if !slices.Equal(m.UnmediatedComponents, []string{"deprecated-comp", "legacy"}) {
		t.Fatalf("unexpected unmediated_components: %v", m.UnmediatedComponents)
	}
	if !slices.Equal(m.ProposedOnlyComponents, []string{"search"}) {
		t.Fatalf("unexpected proposed_only_components: %v", m.ProposedOnlyComponents)
	}
	if !slices.Equal(m.UnmediatedSpecs, []string{"billing"}) {
		t.Fatalf("unexpected unmediated_specs: %v", m.UnmediatedSpecs)
	}
	if !slices.Equal(m.ProposedOnlySpecs, []string{"rag"}) {
		t.Fatalf("unexpected proposed_only_specs: %v", m.ProposedOnlySpecs)
	}
}

func TestADRMediationAllFourRuleCodes(t *testing.T) {
	dir := t.TempDir()
	writeMediationRepoFiles(t, dir, map[string]string{
		"openspec/architecture.yaml": `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: api, name: API, container: app, code: [internal/api], capabilities: [mail, billing]}
  - {id: worker, name: Worker, container: app, code: [internal/worker], capabilities: [billing]}
  - {id: orphan, name: Orphan, container: app, code: [internal/orphan], capabilities: [audit]}
relations:
  - {from: dev, to: app, label: Uses}
traces:
  - {component: api, file: internal/api/api.go, symbol: Serve, test: internal/api/api_test.go#TestServe}
`,
		"openspec/specs/mail/spec.md":    "## Requirements\n\n### Requirement: Mail\nSystem SHALL send mail.\n#### Scenario: Send\n- **WHEN** triggered\n- **THEN** sends\n- Test: `internal/api/api_test.go#TestServe`\n",
		"openspec/specs/billing/spec.md": "## Requirements\n\n### Requirement: Billing\nSystem SHALL bill.\n#### Scenario: Bill\n- **WHEN** billed\n- **THEN** charges\n- Test: `internal/api/api_test.go#TestServe`\n",
		"openspec/specs/audit/spec.md":   "## Requirements\n\n### Requirement: Audit\nSystem SHALL log.\n#### Scenario: Log\n- **WHEN** called\n- **THEN** logs\n- Test: `internal/api/api_test.go#TestServe`\n",
		"internal/api/api.go":            "package api\n\nfunc Serve() {}\n",
		"internal/api/api_test.go":       "package api\n\nimport \"testing\"\n\nfunc TestServe(t *testing.T) {}\n",
		"internal/worker/w.go":           "package worker\n",
		"internal/orphan/o.go":           "package orphan\n",
		// ADR-0001 covers (api, mail); ADR-0002 covers (worker, billing).
		// Pair (api, billing) has NO shared active ADR -> c4.unmediated-capability!
		// Component orphan has no ADR -> c4.missing-adr!
		// Spec audit has no ADR -> spec.missing-adr!
		"docs/adr/ADR-0001-mail.md":    "---\nstatus: accepted\naffects_c4: [api]\ncapabilities: [mail]\n---\n# ADR-0001: Mail\n",
		"docs/adr/ADR-0002-billing.md": "---\nstatus: accepted\naffects_c4: [worker]\ncapabilities: [billing]\n---\n# ADR-0002: Billing\n",
		// Active change modifies billing, but proposal only lists ADR-0001 (which covers mail, NOT billing) -> change.unmediated-capability!
		"openspec/changes/fix-billing/proposal.md":           "---\ntask: VRN-99\nadrs: [ADR-0001]\n---\n# Fix billing\n",
		"openspec/changes/fix-billing/design.md":             "# Design\n",
		"openspec/changes/fix-billing/tasks.md":              "- [ ] Fix\n",
		"openspec/changes/fix-billing/specs/billing/spec.md": "## ADDED Requirements\n\n### Requirement: Retry billing\nSystem SHALL retry billing.\n#### Scenario: Retry\n- **WHEN** transient failure occurs\n- **THEN** retries once\n",
	})

	rep, err := ValidateCatalog(dir, "")
	if err != nil {
		t.Fatalf("ValidateCatalog failed: %v", err)
	}
	m := rep.ADRMediation
	if m.OK || m.ChangesUnmediated != 1 {
		t.Fatalf("expected OK=false and ChangesUnmediated=1, got %+v", m)
	}

	gotCodes := map[string][]ADRMediationFinding{}
	for _, f := range m.Findings {
		gotCodes[f.Code] = append(gotCodes[f.Code], f)
	}
	for _, wantCode := range []string{
		RuleC4MissingADR,
		RuleSpecMissingADR,
		RuleC4UnmediatedCapability,
		RuleChangeUnmediatedCapability,
	} {
		if len(gotCodes[wantCode]) == 0 {
			t.Fatalf("expected finding with code %q, got findings: %+v", wantCode, m.Findings)
		}
	}

	// Verify the cross-ADR pair (api -> billing) specifically triggered c4.unmediated-capability.
	foundCrossPair := false
	for _, f := range gotCodes[RuleC4UnmediatedCapability] {
		if f.Component == "api" && f.Capability == "billing" {
			foundCrossPair = true
		}
	}
	if !foundCrossPair {
		t.Fatalf("expected cross-ADR pair (api -> billing) in c4.unmediated-capability findings, got %+v", gotCodes[RuleC4UnmediatedCapability])
	}

	// Verify change.unmediated-capability identifies fix-billing + billing.
	cf := gotCodes[RuleChangeUnmediatedCapability][0]
	if cf.Change != "fix-billing" || cf.Capability != "billing" {
		t.Fatalf("unexpected change.unmediated-capability finding: %+v", cf)
	}

	// Verify text formatting includes summary and rule codes.
	text := FormatValidationReportText(rep)
	for _, needle := range []string{"adr_mediation: WARN", RuleC4MissingADR, RuleSpecMissingADR, RuleC4UnmediatedCapability, RuleChangeUnmediatedCapability} {
		if !strings.Contains(text, needle) {
			t.Fatalf("expected %q in text output:\n%s", needle, text)
		}
	}
}

func TestCheckNewComponentADRRatchet(t *testing.T) {
	baseArch := &Architecture{
		Components: []Component{
			{ID: "legacy-unmediated", Capabilities: []string{"mail"}},
			{ID: "core", Capabilities: []string{"mail"}},
		},
	}
	// Existing brownfield unmediated component must NOT fail ratchet.
	catalogExisting := Catalog{
		Architecture: *baseArch,
		ADRs: []ADR{
			{ID: "ADR-0001", Status: "accepted", Affects: []string{"core"}, Capabilities: []string{"mail"}},
		},
	}
	if r := CheckNewComponentADRRatchet(baseArch, catalogExisting); !r.OK {
		t.Fatalf("existing brownfield unmediated component must pass ratchet, got %+v", r)
	}
	if r := CheckNewComponentADRRatchet(nil, catalogExisting); !r.OK {
		t.Fatalf("nil base architecture must pass ratchet, got %+v", r)
	}

	// Adding a new component covered only by a superseded ADR must FAIL ratchet.
	catalogNewUnmediated := Catalog{
		Architecture: Architecture{
			Components: append(slices.Clone(baseArch.Components), Component{ID: "billing", Capabilities: []string{"mail"}}),
		},
		ADRs: []ADR{
			{ID: "ADR-0001", Status: "accepted", Affects: []string{"core"}, Capabilities: []string{"mail"}},
			{ID: "ADR-0002", Status: "superseded", Affects: []string{"billing"}, Capabilities: []string{"mail"}},
		},
	}
	failRep := CheckNewComponentADRRatchet(baseArch, catalogNewUnmediated)
	if failRep.OK || !slices.Equal(failRep.NewUnmediatedComponents, []string{"billing"}) {
		t.Fatalf("expected ratchet failure for new unmediated component billing, got %+v", failRep)
	}
	if failRep.Remediation == nil || failRep.Remediation.RuleID != RuleC4MissingADR {
		t.Fatalf("expected c4.missing-adr remediation, got %+v", failRep.Remediation)
	}

	// Adding an active (proposed or accepted) ADR covering billing must PASS ratchet.
	catalogNewMediated := Catalog{
		Architecture: catalogNewUnmediated.Architecture,
		ADRs: []ADR{
			{ID: "ADR-0001", Status: "accepted", Affects: []string{"core"}, Capabilities: []string{"mail"}},
			{ID: "ADR-0003", Status: "proposed", Affects: []string{"billing"}, Capabilities: []string{"mail"}},
		},
	}
	if passRep := CheckNewComponentADRRatchet(baseArch, catalogNewMediated); !passRep.OK {
		t.Fatalf("expected ratchet pass when new component is covered by active ADR, got %+v", passRep)
	}
}

func TestPlanPreflightMissingADRForNewC4(t *testing.T) {
	repo := setupPreflightRepo(t)

	// New code dir + architecture.yaml WITHOUT docs/adr/ triggers missing_adr_for_c4.
	w1 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/billing/invoice.go", "openspec/architecture.yaml"}},
	}, PlanPreflightOptions{})
	found := false
	for _, w := range w1 {
		if w.Code == "missing_adr_for_c4" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing_adr_for_c4 warning when architecture.yaml is edited for new dir without docs/adr/, got %+v", w1)
	}

	// Including a docs/adr/ file suppresses missing_adr_for_c4.
	w2 := RunPlanPreflight(repo, []PlanPreflightPart{
		{Part: "R1", Paths: []string{"internal/billing/invoice.go", "openspec/architecture.yaml", "docs/adr/ADR-0002-billing.md"}},
	}, PlanPreflightOptions{})
	for _, w := range w2 {
		if w.Code == "missing_adr_for_c4" {
			t.Fatalf("expected no missing_adr_for_c4 when docs/adr/ path is included, got %+v", w2)
		}
	}
}

func TestCurrentRepoADRMediation100Percent(t *testing.T) {
	rep, err := ValidateCatalog("../..", "")
	if err != nil {
		t.Fatalf("ValidateCatalog on Vernier repo failed: %v", err)
	}
	m := rep.ADRMediation
	if !m.OK || m.ComponentsUnmediated != 0 || m.PairsUnmediated != 0 || m.SpecsUnmediated != 0 || m.ChangesUnmediated != 0 {
		t.Fatalf("expected 100%% ADR mediation on Vernier repo, got %+v", m)
	}
	if m.ComponentsTotal == 0 || m.PairsTotal == 0 || m.SpecsTotal == 0 {
		t.Fatalf("expected non-zero totals on Vernier repo, got %+v", m)
	}
}
