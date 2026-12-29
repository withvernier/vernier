package hook

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"vernier/internal/openspec"
)

// ArchCheckSkippedNoOpenSpec is the canonical output excerpt when openspec/ is absent.
const ArchCheckSkippedNoOpenSpec = "skipped: no_openspec"

// HasOpenSpecDir safely checks whether workRoot contains a real openspec/ directory
// without following symlinks or escaping workRoot.
// It returns (false, nil) only when openspec does not exist in workRoot.
// If workRoot cannot be validated/opened or openspec is a symlink or non-directory,
// it returns an error (fail-closed).
func HasOpenSpecDir(workRoot string) (bool, error) {
	rootPath, err := validateWorkRoot(workRoot)
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return false, err
	}
	defer root.Close()

	info, err := root.Lstat("openspec")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("openspec: символическая ссылка не допускается")
	}
	if !info.IsDir() {
		return false, errors.New("openspec: ожидается каталог")
	}
	return true, nil
}

// DefaultArchCheck validates the OpenSpec catalog, C4 architecture manifest, and Reflexion AST in workRoot.
// When workRoot has no openspec/ directory, it returns ArchCheckSkippedNoOpenSpec without error.
// When openspec/ exists (or is a symlink/non-directory), validation remains strictly fail-closed.
func DefaultArchCheck(_ context.Context, workRoot string) (string, error) {
	hasOpenSpec, err := HasOpenSpecDir(workRoot)
	if err != nil {
		return "", err
	}
	if !hasOpenSpec {
		return ArchCheckSkippedNoOpenSpec, nil
	}
	catalog, err := openspec.Load(workRoot)
	if err != nil {
		return "", err
	}
	summary := fmt.Sprintf(
		"openspec C4 valid: %d specs, %d adrs, %d components, %d traces",
		len(catalog.Specs), len(catalog.ADRs), len(catalog.Architecture.Components), len(catalog.Architecture.Traces),
	)
	if len(catalog.Architecture.Components) > 0 {
		rep, err := openspec.CheckReflexion(workRoot, catalog.Architecture)
		if err != nil {
			return summary, fmt.Errorf("reflexion check failed: %w", err)
		}
		if !rep.OK {
			parts := make([]string, 0, len(rep.Divergences))
			for _, d := range rep.Divergences {
				parts = append(parts, fmt.Sprintf("%s->%s", d.From, d.To))
			}
			return summary, fmt.Errorf("openspec reflexion divergence (%d): %s", len(rep.Divergences), strings.Join(parts, ", "))
		}
		summary = fmt.Sprintf("%s; reflexion ok (%d edges)", summary, rep.ObservedEdges)
	}
	return summary, nil
}

func runStopGateArchCheck(ctx context.Context, root string, archFn ArchCheckFunc) (CheckResult, bool) {
	if archFn == nil {
		archFn = DefaultArchCheck
	}
	archStart := time.Now()
	archOut, archErr := archFn(ctx, root)
	archDuration := time.Since(archStart).Milliseconds()
	if archErr != nil {
		msg := strings.TrimSpace(archOut)
		if msg != "" {
			msg = msg + "\n" + archErr.Error()
		} else {
			msg = archErr.Error()
		}
		return makeCheckResult("arch_check", true, false, 1, archDuration, msg), false
	}
	trimmed := strings.TrimSpace(archOut)
	if trimmed == "" {
		archOut = "arch_check passed"
	}
	res := makeCheckResult("arch_check", true, true, 0, archDuration, archOut)
	if trimmed == ArchCheckSkippedNoOpenSpec || strings.HasPrefix(trimmed, "skipped:") {
		res.Skipped = true
	}
	return res, true
}
