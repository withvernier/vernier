package openspec

import (
	"io/fs"

	"vernier/internal/openspec/reflexion"
)

type (
	ReflexionEdge        = reflexion.ReflexionEdge
	ReflexionReport      = reflexion.ReflexionReport
	ReflexionDiagnostic  = reflexion.ReflexionDiagnostic
	StructuralDiagnostic = reflexion.StructuralDiagnostic
	componentPrefix      = reflexion.ComponentPrefix
)

// CheckReflexion verifies declared C4 component relations against repository code.
func CheckReflexion(rootDir string, arch Architecture) (ReflexionReport, error) {
	return reflexion.CheckReflexion(rootDir, arch)
}

// CheckReflexionFS verifies declared C4 component relations against fsys.
func CheckReflexionFS(fsys fs.FS, arch Architecture) (ReflexionReport, error) {
	return reflexion.CheckReflexionFS(fsys, arch)
}

func readGoModuleFS(fsys fs.FS) (string, error) {
	return reflexion.ReadGoModuleFS(fsys)
}

// reflexionCollector wraps reflexion.Collector for white-box observation tests.
type reflexionCollector struct {
	inner             *reflexion.Collector
	gaps              map[string]map[string]string
	instrumentedComps map[string]bool
}

func newReflexionCollector(fsys fs.FS, goModule string, prefixes []componentPrefix) *reflexionCollector {
	inner := reflexion.NewCollector(fsys, goModule, prefixes)
	return &reflexionCollector{
		inner:             inner,
		gaps:              inner.Gaps(),
		instrumentedComps: inner.InstrumentedComps(),
	}
}

func (c *reflexionCollector) analyzeGoFile(rel, fromComp string) {
	c.inner.AnalyzeGoFile(rel, fromComp)
}
