package agentcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/freshness"
)

func checkBinaryFreshness(ctx context.Context, repoRoot string, inGit bool, exePath string) (object, bool) {
	if strings.TrimSpace(exePath) == "" {
		return object{"ok": false, "stale": false, "status": "error", "error": "не удалось определить путь бинарника"}, false
	}
	resolvedExe := exePath
	if eval, err := filepath.EvalSymlinks(exePath); err == nil {
		resolvedExe = eval
	}
	exeInfo, err := os.Stat(resolvedExe)
	if err != nil {
		return object{"ok": false, "stale": false, "status": "error", "binary_path": resolvedExe, "error": err.Error()}, false
	}
	binMtime := exeInfo.ModTime().UTC()
	res := object{
		"ok": true, "stale": false, "status": "fresh",
		"binary_path": resolvedExe, "binary_mtime": binMtime.Format(time.RFC3339),
	}
	sources := freshness.Inspect(ctx, repoRoot, inGit)
	if sources.External {
		res["status"] = "external_repo"
		return res, true
	}

	if sources.NewestFile != "" {
		res["newest_source"] = sources.NewestFile
		res["newest_source_mtime"] = sources.NewestTime.Format(time.RFC3339)
	}
	if sources.HeadSHA != "" {
		res["head_sha"] = sources.HeadSHA
	}
	if !sources.HeadTime.IsZero() {
		res["head_time"] = sources.HeadTime.Format(time.RFC3339)
	}

	switch {
	case sources.Deleted != "":
		res["reason"] = fmt.Sprintf("исходный файл удалён: %s", sources.Deleted)
	case sources.NewestTime.After(binMtime):
		res["reason"] = fmt.Sprintf("бинарник старше исходного файла %s", sources.NewestFile)
	case sources.SourceTime.After(binMtime):
		res["reason"] = "бинарник старше последнего коммита, изменившего исходники или зависимости"
	case !sources.Known:
		res["ok"], res["status"] = false, "unknown"
		res["reason"] = "не удалось определить актуальность по исходникам и метаданным Git"
		return res, false
	default:
		return res, true
	}
	res["ok"], res["stale"], res["status"] = false, true, "stale"
	return res, false
}
