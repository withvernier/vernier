package reflexion

import (
	"fmt"
	"strings"

	"vernier/internal/openspec/core"
)

// RemediationForForbiddenImport builds an actionable remediation for an undeclared
// component-to-component dependency discovered by Reflexion analysis.
func RemediationForForbiddenImport(arch core.Architecture, edge ReflexionEdge) *core.Remediation {
	violation := fmt.Sprintf("forbidden/undeclared import from component %q to %q", edge.From, edge.To)
	if len(edge.Samples) > 0 {
		violation += " (" + edge.Samples[0] + ")"
	}
	allowed := arch.AllowedTargets(edge.From)
	boundary := fmt.Sprintf("component %q has no declared outgoing C4 relations in %s", edge.From, core.ManifestPath)
	if len(allowed) > 0 {
		boundary = fmt.Sprintf("component %q may depend only on: %s", edge.From, strings.Join(allowed, ", "))
	}
	hint := fmt.Sprintf("Remove the import from %q to %q (or invert the dependency via an allowed interface); if this edge is intentional, declare it in %s and update the owning ADR.", edge.From, edge.To, core.ManifestPath)
	return &core.Remediation{
		Violation:       violation,
		RuleID:          "arch.forbidden-import",
		AllowedBoundary: boundary,
		RemediationHint: hint,
		NextCmd:         "vrn agent arch check",
	}
}

// ViolationsFromReflexion converts reflexion divergences into structured ArchViolation
// entries with actionable Remediation metadata.
func ViolationsFromReflexion(arch core.Architecture, report ReflexionReport) []core.ArchViolation {
	if len(report.Divergences) == 0 {
		return nil
	}
	out := make([]core.ArchViolation, 0, len(report.Divergences))
	for _, edge := range report.Divergences {
		out = append(out, core.ArchViolation{
			From:        edge.From,
			To:          edge.To,
			Samples:     edge.Samples,
			Remediation: RemediationForForbiddenImport(arch, edge),
		})
	}
	return out
}
