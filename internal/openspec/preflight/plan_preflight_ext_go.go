package preflight

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

	"vernier/internal/langast"
)

// ReadGoModulePathBytes parses the module path from raw go.mod bytes via preflight's reader.
func ReadGoModulePathBytes(raw []byte) string {
	return readGoModulePath(&depAnalysisCtx{fileBytes: map[string][]byte{"go.mod": raw}})
}

func isGoPackageDirPath(ctx *depAnalysisCtx, clean string) bool {
	if !ctx.hasDir(clean) {
		return false
	}
	for _, f := range ctx.idx.dirFiles[clean] {
		if strings.HasSuffix(f, ".go") {
			return true
		}
	}
	if !strings.Contains(clean, "/") {
		return false
	}
	prefix := clean + "/"
	for _, f := range ctx.idx.allFiles {
		if strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".go") {
			return true
		}
	}
	return false
}

func analyzeGoPackageDirDeps(ctx *depAnalysisCtx, clean string) []depReason {
	modPath := readGoModulePath(ctx)
	importPath := ""
	if modPath != "" {
		importPath = modPath + "/" + clean
	}
	relPkgRef := "./" + clean
	dirPrefix := clean + "/"

	var deps []depReason
	var expImporters []string
	var otherImporters []string
	scannedGo := 0

	for _, f := range ctx.idx.allFiles {
		if isMakefilePath(f) {
			raw := ctx.readFileCapped(f, maxDepFileReadBytes)
			if containsPathToken(raw, relPkgRef) || (importPath != "" && containsPathToken(raw, importPath)) {
				deps = append(deps, depReason{
					target: f,
					reason: fmt.Sprintf("Makefile ссылается на Go-пакет %s", relPkgRef),
				})
			}
			continue
		}
		if importPath == "" || !strings.HasSuffix(f, ".go") || isGeneratedGoPath(f) || strings.HasPrefix(f, dirPrefix) {
			continue
		}
		if scannedGo >= maxGoPkgScanFiles {
			continue
		}
		scannedGo++
		raw := ctx.readFileCapped(f, maxDepFileReadBytes)
		if len(raw) == 0 || !bytes.Contains(raw, []byte(importPath)) {
			continue
		}
		if !goFileImportsPackage(f, raw, importPath) {
			continue
		}
		if strings.HasPrefix(f, "experiments/") {
			expImporters = append(expImporters, f)
		} else {
			otherImporters = append(otherImporters, f)
		}
	}

	for _, f := range expImporters {
		deps = append(deps, depReason{
			target: f,
			reason: fmt.Sprintf("эксперимент импортирует Go-пакет %s", importPath),
		})
	}
	if len(otherImporters) <= maxGoPkgImporterFanout {
		for _, f := range otherImporters {
			deps = append(deps, depReason{
				target: f,
				reason: fmt.Sprintf("импортирует Go-пакет %s", importPath),
			})
		}
	}
	return deps
}

func readGoModulePath(ctx *depAnalysisCtx) string {
	return langast.GoModulePath(ctx.readFileCapped("go.mod", maxDepFileReadBytes))
}

func isMakefilePath(rel string) bool {
	return rel == "Makefile" || (strings.HasPrefix(rel, "mk/") && strings.HasSuffix(rel, ".mk"))
}

func goFileImportsPackage(relPath string, raw []byte, importPath string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), relPath, raw, parser.ImportsOnly)
	if err != nil {
		return bytes.Contains(raw, []byte(`"`+importPath+`"`)) || bytes.Contains(raw, []byte(`"`+importPath+`/`))
	}
	prefix := importPath + "/"
	for _, imp := range file.Imports {
		val, unqErr := strconv.Unquote(imp.Path.Value)
		if unqErr != nil {
			continue
		}
		if val == importPath || strings.HasPrefix(val, prefix) {
			return true
		}
	}
	return false
}

func containsPathToken(data []byte, tokenStr string) bool {
	if len(data) == 0 || tokenStr == "" {
		return false
	}
	needle := []byte(tokenStr)
	for off := 0; off < len(data); {
		idx := bytes.Index(data[off:], needle)
		if idx < 0 {
			return false
		}
		start, end := off+idx, off+idx+len(needle)
		leftOK := start == 0 || !isPathTokenChar(data[start-1])
		rightOK := end == len(data) || (!isIdentByte(data[end]) && data[end] != '-')
		if leftOK && rightOK {
			return true
		}
		off = end
	}
	return false
}

func isPathTokenChar(b byte) bool {
	return isIdentByte(b) || b == '-' || b == '.' || b == '/'
}
