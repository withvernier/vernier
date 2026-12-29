package codecheck

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func checkErrorHygieneGit(ctx context.Context, dir, explicitBase string) (openspec.ErrorHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	explicitBase = strings.TrimSpace(explicitBase)
	if explicitBase != "" && strings.Trim(explicitBase, "0") == "" && len(explicitBase) >= 40 {
		return openspec.ErrorHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", explicitBase)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return openspec.ErrorHygieneReport{}, err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}
	headReport, err := openspec.CheckErrorHygiene(absDir)
	if err != nil || (headReport.OK && explicitBase == "") {
		return headReport, err
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		if explicitBase != "" {
			return openspec.ErrorHygieneReport{}, fmt.Errorf("базовое сравнение error-hygiene недоступно: %w", err)
		}
		return headReport, nil
	}
	ref, baseSHA, err := resolveRatchetBaseRef(ctx, root, explicitBase)
	if err != nil {
		if explicitBase != "" {
			return openspec.ErrorHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен: %w", explicitBase, err)
		}
		return headReport, nil
	}
	if baseSHA == "" || headReport.OK {
		headReport.BaseRef, headReport.BaseSHA = ref, baseSHA
		return headReport, nil
	}
	relSub := "."
	if rel, rerr := filepath.Rel(root, absDir); rerr == nil {
		if rel = filepath.ToSlash(rel); rel != "." && !strings.HasPrefix(rel, "..") {
			relSub = rel
		}
	}
	baseFS, err := gitTreeFSFiltered(ctx, root, baseSHA, "", relSub, openspec.IsErrorHygieneCheckedPath)
	if err != nil {
		return openspec.ErrorHygieneReport{}, fmt.Errorf("не удалось прочитать базовое дерево %s для проверки error-hygiene: %w", baseSHA, err)
	}
	baseReport, err := openspec.CheckErrorHygieneFS(baseFS)
	if err != nil {
		return openspec.ErrorHygieneReport{}, fmt.Errorf("проверка error-hygiene базового коммита %s: %w", baseSHA, err)
	}
	report := openspec.CompareErrorHygieneReports(&baseReport, headReport)
	report.BaseRef, report.BaseSHA = ref, baseSHA
	return report, nil
}

func applyErrorHygieneStrict(out object, report openspec.ErrorHygieneReport, enforce bool) (object, error) {
	if enforce && !report.OK {
		out["ok"] = false
		if out["remediation"] == nil && report.Remediation != nil {
			out["remediation"] = report.Remediation
		}
		return out, formatErrorHygieneError(report)
	}
	return out, nil
}

func formatErrorHygieneError(report openspec.ErrorHygieneReport) error {
	if len(report.Violations) == 0 {
		return fmt.Errorf("нарушение ADR-0068 (%s): нарушение гигиены обработки ошибок в production Go-коде", openspec.RuleErrorHygiene)
	}
	first := report.Violations[0]
	return fmt.Errorf("нарушение ADR-0068 (%s): %d нарушений, первое: %s:%d [%s] %s",
		openspec.RuleErrorHygiene, len(report.Violations), first.File, first.Line, first.Kind, first.Snippet)
}
