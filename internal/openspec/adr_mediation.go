package openspec

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
)

// ADRStatusClass categorizes an ADR status for mediation governance.
type ADRStatusClass string

const (
	ADRStatusAccepted ADRStatusClass = "accepted"
	ADRStatusProposed ADRStatusClass = "proposed"
	ADRStatusInactive ADRStatusClass = "inactive"
)

// GovernanceState describes ADR mediation coverage for a C4 component, spec, or pair.
type GovernanceState string

const (
	GovernanceStateGoverned     GovernanceState = "governed"
	GovernanceStateProposedOnly GovernanceState = "proposed_only"
	GovernanceStateUnmediated   GovernanceState = "unmediated"
)

const (
	RuleC4MissingADR               = "c4.missing-adr"
	RuleSpecMissingADR             = "spec.missing-adr"
	RuleC4UnmediatedCapability     = "c4.unmediated-capability"
	RuleChangeUnmediatedCapability = "change.unmediated-capability"
)

var acceptedADRStatuses = []string{
	"accepted", "amended",
	"принято", "принят", "принята", "приняты",
	"утверждено", "утвержден", "утверждён",
	"действует", "изменено",
}

var proposedADRStatuses = []string{
	"proposed", "draft",
	"предложено", "предложен", "предложена",
	"черновик", "на рассмотрении",
}

var inactiveADRStatuses = []string{
	"superseded", "deprecated", "rejected",
	"заменено", "заменен", "заменён",
	"устарело", "устаревшее", "устаревший",
	"отклонено", "отклонен", "отклонён",
}

func isValidADRStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return slices.Contains(acceptedADRStatuses, s) ||
		slices.Contains(proposedADRStatuses, s) ||
		slices.Contains(inactiveADRStatuses, s)
}

func matchesStatusToken(normalized string, tokens []string) bool {
	for _, tok := range tokens {
		if normalized == tok ||
			strings.HasPrefix(normalized, tok+" ") ||
			strings.HasPrefix(normalized, tok+":") ||
			strings.HasPrefix(normalized, tok+"-") {
			return true
		}
	}
	return false
}

// ClassifyADRStatus maps EN and RU ADR status strings (case-insensitive) into
// accepted, proposed, or inactive governance classes. Superseded, deprecated,
// and rejected statuses are always inactive and never count as coverage.
func ClassifyADRStatus(status string) ADRStatusClass {
	s := strings.ToLower(strings.TrimSpace(status))
	if s == "" || matchesStatusToken(s, inactiveADRStatuses) {
		return ADRStatusInactive
	}
	if matchesStatusToken(s, acceptedADRStatuses) {
		return ADRStatusAccepted
	}
	if matchesStatusToken(s, proposedADRStatuses) {
		return ADRStatusProposed
	}
	return ADRStatusInactive
}

// ADRMediationPair represents one declared (component, capability) link from openspec/architecture.yaml.
type ADRMediationPair struct {
	Component  string          `json:"component"`
	Capability string          `json:"capability"`
	State      GovernanceState `json:"state"`
	ADRs       []string        `json:"adrs,omitempty"`
}

// ADRMediationFinding describes a single deterministic ADR mediation gap.
type ADRMediationFinding struct {
	Code       string          `json:"code"`
	Severity   string          `json:"severity"`
	State      GovernanceState `json:"state,omitempty"`
	Component  string          `json:"component,omitempty"`
	Capability string          `json:"capability,omitempty"`
	Change     string          `json:"change,omitempty"`
	ADRs       []string        `json:"adrs,omitempty"`
	Message    string          `json:"message"`
}

// ADRMediationReport summarizes deterministic ADR governance across C4 components,
// OpenSpec capabilities, (component, capability) pairs, and active changes.
type ADRMediationReport struct {
	OK      bool   `json:"ok"`
	Summary string `json:"summary,omitempty"`

	ComponentsTotal        int `json:"components_total"`
	ComponentsGoverned     int `json:"components_governed"`
	ComponentsProposedOnly int `json:"components_proposed_only"`
	ComponentsUnmediated   int `json:"components_unmediated"`

	PairsTotal        int `json:"pairs_total"`
	PairsGoverned     int `json:"pairs_governed"`
	PairsProposedOnly int `json:"pairs_proposed_only"`
	PairsUnmediated   int `json:"pairs_unmediated"`

	SpecsTotal        int `json:"specs_total"`
	SpecsGoverned     int `json:"specs_governed"`
	SpecsProposedOnly int `json:"specs_proposed_only"`
	SpecsUnmediated   int `json:"specs_unmediated"`

	ChangesUnmediated int `json:"changes_unmediated"`

	UnmediatedComponents   []string           `json:"unmediated_components,omitempty"`
	ProposedOnlyComponents []string           `json:"proposed_only_components,omitempty"`
	UnmediatedSpecs        []string           `json:"unmediated_specs,omitempty"`
	ProposedOnlySpecs      []string           `json:"proposed_only_specs,omitempty"`
	UnmediatedPairs        []ADRMediationPair `json:"unmediated_pairs,omitempty"`
	ProposedOnlyPairs      []ADRMediationPair `json:"proposed_only_pairs,omitempty"`

	Findings []ADRMediationFinding `json:"findings,omitempty"`
}

// ValidationReport is the structured result of validating an OpenSpec catalog
// and active changes, including deterministic ADR mediation coverage.
type ValidationReport struct {
	Valid        bool                  `json:"valid"`
	Specs        int                   `json:"specs"`
	Requirements int                   `json:"requirements"`
	Scenarios    int                   `json:"scenarios"`
	ADRs         int                   `json:"adrs"`
	Components   int                   `json:"components"`
	Traces       int                   `json:"traces"`
	Changes      int                   `json:"changes"`
	ADRMediation ADRMediationReport    `json:"adr_mediation"`
	Warnings     []ADRReferenceWarning `json:"warnings,omitempty"`
}

// ADRMediationRatchetReport reports newly added C4 components compared to a base
// architecture manifest that are not covered by any active ADR.
type ADRMediationRatchetReport struct {
	OK                      bool                  `json:"ok"`
	BaseRef                 string                `json:"base_ref,omitempty"`
	BaseSHA                 string                `json:"base_sha,omitempty"`
	NewComponents           []string              `json:"new_components,omitempty"`
	NewUnmediatedComponents []string              `json:"new_unmediated_components,omitempty"`
	Findings                []ADRMediationFinding `json:"findings,omitempty"`
	Remediation             *Remediation          `json:"remediation,omitempty"`
}

type adrPairKey struct {
	component  string
	capability string
}

type adrCoverageIndex struct {
	compAccepted map[string][]string
	compProposed map[string][]string
	specAccepted map[string][]string
	specProposed map[string][]string
	pairAccepted map[adrPairKey][]string
	pairProposed map[adrPairKey][]string
	activeByID   map[string]ADR
}

func buildADRCoverageIndex(adrs []ADR) adrCoverageIndex {
	idx := adrCoverageIndex{
		compAccepted: map[string][]string{},
		compProposed: map[string][]string{},
		specAccepted: map[string][]string{},
		specProposed: map[string][]string{},
		pairAccepted: map[adrPairKey][]string{},
		pairProposed: map[adrPairKey][]string{},
		activeByID:   map[string]ADR{},
	}
	for _, a := range adrs {
		class := ClassifyADRStatus(a.Status)
		if class == ADRStatusInactive {
			continue
		}
		idx.activeByID[a.ID] = a
		compMap, specMap, pairMap := idx.compProposed, idx.specProposed, idx.pairProposed
		if class == ADRStatusAccepted {
			compMap, specMap, pairMap = idx.compAccepted, idx.specAccepted, idx.pairAccepted
		}
		for _, comp := range a.Affects {
			compMap[comp] = appendUniqueStr(compMap[comp], a.ID)
		}
		for _, capName := range a.Capabilities {
			specMap[capName] = appendUniqueStr(specMap[capName], a.ID)
		}
		for _, comp := range a.Affects {
			for _, capName := range a.Capabilities {
				k := adrPairKey{component: comp, capability: capName}
				pairMap[k] = appendUniqueStr(pairMap[k], a.ID)
			}
		}
	}
	return idx
}

func appendUniqueStr(items []string, value string) []string {
	if slices.Contains(items, value) {
		return items
	}
	return append(items, value)
}

func resolveGovernanceState(accepted, proposed []string) (GovernanceState, []string) {
	if len(accepted) > 0 {
		out := append([]string(nil), accepted...)
		slices.Sort(out)
		return GovernanceStateGoverned, out
	}
	if len(proposed) > 0 {
		out := append([]string(nil), proposed...)
		slices.Sort(out)
		return GovernanceStateProposedOnly, out
	}
	return GovernanceStateUnmediated, nil
}

// AuditADRMediation evaluates ADR mediation for the given catalog and active changes under dir.
func AuditADRMediation(dir string, catalog Catalog, changes []string) ADRMediationReport {
	idx := buildADRCoverageIndex(catalog.ADRs)
	report := auditCatalogMediation(catalog, idx)
	if dir != "" && len(changes) > 0 {
		root, err := os.OpenRoot(dir)
		if err == nil {
			defer root.Close()
			sortedChanges := slices.Clone(changes)
			slices.Sort(sortedChanges)
			for _, changeName := range sortedChanges {
				auditChangeDirMediation(root, changeName, idx.activeByID, &report)
			}
		}
	}
	finalizeMediationReport(&report)
	return report
}

// AuditADRMediationWithBundles evaluates ADR mediation for catalog and already-loaded change bundles.
func AuditADRMediationWithBundles(catalog Catalog, bundles []Bundle) ADRMediationReport {
	idx := buildADRCoverageIndex(catalog.ADRs)
	report := auditCatalogMediation(catalog, idx)
	sorted := slices.Clone(bundles)
	slices.SortFunc(sorted, func(a, b Bundle) int { return strings.Compare(a.Change, b.Change) })
	for _, b := range sorted {
		auditChangeBundleMediation(b, idx.activeByID, &report)
	}
	finalizeMediationReport(&report)
	return report
}

func auditCatalogMediation(catalog Catalog, idx adrCoverageIndex) ADRMediationReport {
	var report ADRMediationReport

	comps := slices.Clone(catalog.Architecture.Components)
	slices.SortFunc(comps, func(a, b Component) int { return strings.Compare(a.ID, b.ID) })
	for _, c := range comps {
		report.ComponentsTotal++
		state, _ := resolveGovernanceState(idx.compAccepted[c.ID], idx.compProposed[c.ID])
		switch state {
		case GovernanceStateGoverned:
			report.ComponentsGoverned++
		case GovernanceStateProposedOnly:
			report.ComponentsProposedOnly++
			report.ProposedOnlyComponents = append(report.ProposedOnlyComponents, c.ID)
		default:
			report.ComponentsUnmediated++
			report.UnmediatedComponents = append(report.UnmediatedComponents, c.ID)
			report.Findings = append(report.Findings, ADRMediationFinding{
				Code:      RuleC4MissingADR,
				Severity:  "warning",
				State:     GovernanceStateUnmediated,
				Component: c.ID,
				Message:   fmt.Sprintf("C4 component %q is not listed in affects_c4 of any active ADR", c.ID),
			})
		}

		caps := slices.Clone(c.Capabilities)
		slices.Sort(caps)
		for _, capName := range caps {
			report.PairsTotal++
			k := adrPairKey{component: c.ID, capability: capName}
			pState, pADRs := resolveGovernanceState(idx.pairAccepted[k], idx.pairProposed[k])
			switch pState {
			case GovernanceStateGoverned:
				report.PairsGoverned++
			case GovernanceStateProposedOnly:
				report.PairsProposedOnly++
				report.ProposedOnlyPairs = append(report.ProposedOnlyPairs, ADRMediationPair{
					Component: c.ID, Capability: capName, State: pState, ADRs: pADRs,
				})
			default:
				report.PairsUnmediated++
				report.UnmediatedPairs = append(report.UnmediatedPairs, ADRMediationPair{
					Component: c.ID, Capability: capName, State: pState,
				})
				report.Findings = append(report.Findings, ADRMediationFinding{
					Code:       RuleC4UnmediatedCapability,
					Severity:   "warning",
					State:      GovernanceStateUnmediated,
					Component:  c.ID,
					Capability: capName,
					Message:    fmt.Sprintf("C4->OpenSpec pair (%s -> %s) has no shared active ADR listing both in affects_c4 and capabilities", c.ID, capName),
				})
			}
		}
	}

	specs := slices.Clone(catalog.Specs)
	slices.SortFunc(specs, func(a, b Spec) int { return strings.Compare(a.Name, b.Name) })
	for _, s := range specs {
		report.SpecsTotal++
		state, _ := resolveGovernanceState(idx.specAccepted[s.Name], idx.specProposed[s.Name])
		switch state {
		case GovernanceStateGoverned:
			report.SpecsGoverned++
		case GovernanceStateProposedOnly:
			report.SpecsProposedOnly++
			report.ProposedOnlySpecs = append(report.ProposedOnlySpecs, s.Name)
		default:
			report.SpecsUnmediated++
			report.UnmediatedSpecs = append(report.UnmediatedSpecs, s.Name)
			report.Findings = append(report.Findings, ADRMediationFinding{
				Code:       RuleSpecMissingADR,
				Severity:   "warning",
				State:      GovernanceStateUnmediated,
				Capability: s.Name,
				Message:    fmt.Sprintf("OpenSpec capability %q (%s) is not covered in capabilities of any active ADR", s.Name, s.Path),
			})
		}
	}

	return report
}

func auditChangeDirMediation(root *os.Root, changeName string, activeByID map[string]ADR, report *ADRMediationReport) {
	if !IsValidChangeSlug(changeName) {
		return
	}
	prefix := "openspec/changes/" + changeName + "/"
	pfile, err := read(root, prefix+"proposal.md")
	if err != nil {
		return
	}
	var p proposal
	if _, err := front(pfile.Body, &p); err != nil {
		return
	}
	dirs, err := entries(root, prefix+"specs")
	if err != nil {
		return
	}
	var caps []string
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") || !d.IsDir() || !slug.MatchString(d.Name()) {
			continue
		}
		if _, err := sourceInfo(root, prefix+"specs/"+d.Name()+"/spec.md"); err == nil {
			caps = append(caps, d.Name())
		}
	}
	recordChangeCapabilityFindings(changeName, p.ADRs, caps, activeByID, report)
}

func auditChangeBundleMediation(b Bundle, activeByID map[string]ADR, report *ADRMediationReport) {
	prefix := "openspec/changes/" + b.Change + "/"
	var p proposal
	var caps []string
	for _, f := range b.Files {
		switch {
		case f.Path == prefix+"proposal.md":
			_, _ = front(f.Body, &p)
		case strings.HasPrefix(f.Path, prefix+"specs/") && strings.HasSuffix(f.Path, "/spec.md"):
			capName := path.Base(path.Dir(f.Path))
			if slug.MatchString(capName) {
				caps = append(caps, capName)
			}
		}
	}
	recordChangeCapabilityFindings(b.Change, p.ADRs, caps, activeByID, report)
}

func recordChangeCapabilityFindings(changeName string, proposalADRs, deltaCaps []string, activeByID map[string]ADR, report *ADRMediationReport) {
	slices.Sort(deltaCaps)
	deltaCaps = slices.Compact(deltaCaps)
	for _, capName := range deltaCaps {
		covered := false
		for _, id := range proposalADRs {
			if a, ok := activeByID[id]; ok && slices.Contains(a.Capabilities, capName) {
				covered = true
				break
			}
		}
		if !covered {
			report.ChangesUnmediated++
			adrList := strings.Join(proposalADRs, ", ")
			if adrList == "" {
				adrList = "none"
			}
			report.Findings = append(report.Findings, ADRMediationFinding{
				Code:       RuleChangeUnmediatedCapability,
				Severity:   "warning",
				State:      GovernanceStateUnmediated,
				Change:     changeName,
				Capability: capName,
				ADRs:       slices.Clone(proposalADRs),
				Message:    fmt.Sprintf("change %q modifies specs/%s/spec.md, but none of its active proposal ADRs (%s) covers capability %q", changeName, capName, adrList, capName),
			})
		}
	}
}

func finalizeMediationReport(report *ADRMediationReport) {
	report.OK = report.ComponentsUnmediated == 0 &&
		report.PairsUnmediated == 0 &&
		report.SpecsUnmediated == 0 &&
		report.ChangesUnmediated == 0
	report.Summary = report.FormatSummary()
}
