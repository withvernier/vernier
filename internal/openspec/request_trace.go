package openspec

import (
	"io/fs"

	"vernier/internal/openspec/reflexion"
)

const (
	TraceEvidenceCodeSymbol    = reflexion.TraceEvidenceCodeSymbol
	TraceEvidenceDIWiring      = reflexion.TraceEvidenceDIWiring
	TraceResolutionImport      = reflexion.TraceResolutionImport
	TraceResolutionReflexion   = reflexion.TraceResolutionReflexion
	TraceGapMissingDIWiring    = reflexion.TraceGapMissingDIWiring
	TraceGapUnsupportedStack   = reflexion.TraceGapUnsupportedStack
	TraceGapCmdPackageMain     = reflexion.TraceGapCmdPackageMain
	TraceGapMissingExposedSpec = reflexion.TraceGapMissingExposedSpec
)

type (
	RequestTraceQuery  = reflexion.RequestTraceQuery
	RequestTraceReport = reflexion.RequestTraceReport
	TraceCodeSymbol    = reflexion.TraceCodeSymbol
	TraceDIWiring      = reflexion.TraceDIWiring
	TraceCallEdge      = reflexion.TraceCallEdge
	TraceResolution    = reflexion.TraceResolution
	TraceGap           = reflexion.TraceGap
	CmdEntryCheck      = reflexion.CmdEntryCheck
	ExposedSpecCheck   = reflexion.ExposedSpecCheck
)

// TraceRequest analyzes changed files under rootDir and builds a request trace report.
func TraceRequest(rootDir string, arch Architecture, query RequestTraceQuery) (RequestTraceReport, error) {
	return reflexion.TraceRequest(rootDir, arch, query)
}

// TraceRequestFS separates Go AST interface calls, DI wiring, non-call resolutions, gaps, cmd/main, and exposed specs.
func TraceRequestFS(fsys fs.FS, arch Architecture, query RequestTraceQuery) (RequestTraceReport, error) {
	return reflexion.TraceRequestFS(fsys, arch, query)
}
