package openspec

import (
	"fmt"
	"slices"
	"strings"
)

// FormatSummary returns a single-line deterministic summary of ADR mediation counts.
func (r ADRMediationReport) FormatSummary() string {
	compMediated := r.ComponentsTotal - r.ComponentsUnmediated
	pairMediated := r.PairsTotal - r.PairsUnmediated
	specMediated := r.SpecsTotal - r.SpecsUnmediated
	base := fmt.Sprintf(
		"components %d/%d mediated (%d governed, %d proposed_only, %d unmediated); pairs %d/%d mediated (%d governed, %d proposed_only, %d unmediated); specs %d/%d mediated (%d governed, %d proposed_only, %d unmediated)",
		compMediated, r.ComponentsTotal, r.ComponentsGoverned, r.ComponentsProposedOnly, r.ComponentsUnmediated,
		pairMediated, r.PairsTotal, r.PairsGoverned, r.PairsProposedOnly, r.PairsUnmediated,
		specMediated, r.SpecsTotal, r.SpecsGoverned, r.SpecsProposedOnly, r.SpecsUnmediated,
	)
	if r.ChangesUnmediated > 0 {
		base += fmt.Sprintf("; changes_unmediated %d", r.ChangesUnmediated)
	}
	return base
}

// FormatADRMediationText renders a concise plain-text view of ADR mediation status and findings.
func FormatADRMediationText(r ADRMediationReport) string {
	var b strings.Builder
	status := "OK"
	if !r.OK {
		status = "WARN"
	}
	summary := r.Summary
	if summary == "" {
		summary = r.FormatSummary()
	}
	fmt.Fprintf(&b, "adr_mediation: %s (%s)\n", status, summary)
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "  [%s] %s: %s\n", f.Severity, f.Code, f.Message)
	}
	return b.String()
}

// FormatValidationReportText renders a concise plain-text report for spec validate --text.
func FormatValidationReportText(r ValidationReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "spec validate: valid=%t specs=%d requirements=%d scenarios=%d adrs=%d components=%d traces=%d changes=%d\n",
		r.Valid, r.Specs, r.Requirements, r.Scenarios, r.ADRs, r.Components, r.Traces, r.Changes)
	b.WriteString(FormatADRMediationText(r.ADRMediation))
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "  [warning] %s: %s\n", w.Code, w.Message)
	}
	return b.String()
}

// ParseArchitecture decodes an openspec/architecture.yaml document string.
func ParseArchitecture(yamlBody string) (Architecture, error) {
	var arch Architecture
	if err := decode(yamlBody, &arch); err != nil {
		return Architecture{}, fmt.Errorf("%s: %w", manifest, err)
	}
	return arch, nil
}

// CheckNewComponentADRRatchet enforces the brownfield ADR mediation ratchet:
// existing components already present in baseArch are allowed as brownfield warnings,
// while any newly added C4 component without an active ADR covering it fails the check.
func CheckNewComponentADRRatchet(baseArch *Architecture, catalog Catalog) ADRMediationRatchetReport {
	if baseArch == nil {
		return ADRMediationRatchetReport{OK: true}
	}
	baseIDs := make(map[string]bool, len(baseArch.Components))
	for _, c := range baseArch.Components {
		baseIDs[c.ID] = true
	}
	idx := buildADRCoverageIndex(catalog.ADRs)

	comps := slices.Clone(catalog.Architecture.Components)
	slices.SortFunc(comps, func(a, b Component) int { return strings.Compare(a.ID, b.ID) })

	report := ADRMediationRatchetReport{OK: true}
	for _, c := range comps {
		if baseIDs[c.ID] {
			continue
		}
		report.NewComponents = append(report.NewComponents, c.ID)
		state, _ := resolveGovernanceState(idx.compAccepted[c.ID], idx.compProposed[c.ID])
		if state == GovernanceStateUnmediated {
			report.NewUnmediatedComponents = append(report.NewUnmediatedComponents, c.ID)
			report.Findings = append(report.Findings, ADRMediationFinding{
				Code:      RuleC4MissingADR,
				Severity:  "error",
				State:     GovernanceStateUnmediated,
				Component: c.ID,
				Message:   fmt.Sprintf("new C4 component %q added in openspec/architecture.yaml without any active ADR covering it in affects_c4", c.ID),
			})
		}
	}
	if len(report.NewUnmediatedComponents) > 0 {
		report.OK = false
		joined := strings.Join(report.NewUnmediatedComponents, ", ")
		report.Remediation = &Remediation{
			Violation:       fmt.Sprintf("new unmediated C4 component(s) added without an active ADR: %s", joined),
			RuleID:          RuleC4MissingADR,
			AllowedBoundary: "every newly added C4 component in openspec/architecture.yaml must be listed in affects_c4 of at least one active (accepted or proposed) ADR in docs/adr/",
			RemediationHint: fmt.Sprintf("Add a new active ADR (or update an existing active ADR) in docs/adr/ listing %s in affects_c4 and its capabilities, then re-run `vrn agent spec validate` and `vrn agent arch check -reflexion -strict`.", joined),
			NextCmd:         "vrn agent spec validate",
		}
	}
	return report
}

// ValidateCatalog validates the OpenSpec baseline, accepted ADR references,
// active changes, and computes deterministic ADR mediation metrics.
func ValidateCatalog(dir, changeSlug string) (ValidationReport, error) {
	if changeSlug != "" && !IsValidChangeSlug(changeSlug) {
		baseErr := fmt.Errorf("%s: некорректное имя изменения", changeSlug)
		return ValidationReport{}, WrapRemediation(baseErr, RemediationForSpecValidate(changeSlug, baseErr))
	}
	catalog, err := Load(dir)
	if err != nil {
		return ValidationReport{}, err
	}
	warnings, err := ValidateAcceptedADRPaths(dir, catalog.ADRs)
	if err != nil {
		return ValidationReport{}, err
	}
	changes := catalog.Changes
	if changeSlug != "" {
		changes = []string{changeSlug}
	}
	bundles := make([]Bundle, 0, len(changes))
	for _, name := range changes {
		b, cerr := Change(dir, name, "")
		if cerr == nil {
			cerr = ValidateBundleTests(dir, b)
		}
		if cerr != nil {
			baseErr := fmt.Errorf("%s: %w", name, cerr)
			return ValidationReport{}, WrapRemediation(baseErr, RemediationForSpecValidate(name, baseErr))
		}
		bundles = append(bundles, b)
	}
	total, scenarios := 0, 0
	for _, s := range catalog.Specs {
		total += len(s.Requirements)
		for _, r := range s.Requirements {
			scenarios += len(r.Scenarios)
		}
	}
	mediation := AuditADRMediationWithBundles(catalog, bundles)
	return ValidationReport{
		Valid:        true,
		Specs:        len(catalog.Specs),
		Requirements: total,
		Scenarios:    scenarios,
		ADRs:         len(catalog.ADRs),
		Components:   len(catalog.Architecture.Components),
		Traces:       len(catalog.Architecture.Traces),
		Changes:      len(changes),
		ADRMediation: mediation,
		Warnings:     warnings,
	}, nil
}
