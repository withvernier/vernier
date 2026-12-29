package codecheck

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func checkDeskVendorHygieneGit(ctx context.Context, dir, explicitBase string) (openspec.DeskVendorHygieneReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	explicitBase = strings.TrimSpace(explicitBase)
	if explicitBase != "" && strings.Trim(explicitBase, "0") == "" && len(explicitBase) >= 40 {
		return openspec.DeskVendorHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", explicitBase)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return openspec.DeskVendorHygieneReport{}, err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}
	headReport, err := openspec.CheckDeskVendorHygiene(absDir)
	if err != nil || (headReport.OK && explicitBase == "") {
		return headReport, err
	}
	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		if explicitBase != "" {
			return openspec.DeskVendorHygieneReport{}, fmt.Errorf("базовое сравнение desk-vendor-hygiene недоступно: %w", err)
		}
		return headReport, nil
	}
	ref, baseSHA, err := resolveRatchetBaseRef(ctx, root, explicitBase)
	if err != nil {
		if explicitBase != "" {
			return openspec.DeskVendorHygieneReport{}, fmt.Errorf("базовый коммит %q недоступен: %w", explicitBase, err)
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
	baseFS, err := gitTreeFSFiltered(ctx, root, baseSHA, "internal/desk", relSub, openspec.IsDeskVendorHygieneCheckedPath)
	if err != nil {
		return openspec.DeskVendorHygieneReport{}, fmt.Errorf("не удалось прочитать базовое дерево %s для проверки desk-vendor-hygiene: %w", baseSHA, err)
	}
	baseReport, err := openspec.CheckDeskVendorHygieneFS(baseFS)
	if err != nil {
		return openspec.DeskVendorHygieneReport{}, fmt.Errorf("проверка desk-vendor-hygiene базового коммита %s: %w", baseSHA, err)
	}
	report := openspec.CompareDeskVendorHygieneReports(&baseReport, headReport)
	report.BaseRef, report.BaseSHA = ref, baseSHA
	return report, nil
}

func formatDeskVendorHygieneError(report openspec.DeskVendorHygieneReport) error {
	if len(report.Violations) == 0 {
		return fmt.Errorf("нарушение ADR-0067 (%s): прямое упоминание вендора плагина в ядре Desk", openspec.RuleDeskVendorHygiene)
	}
	first := report.Violations[0]
	return fmt.Errorf("нарушение ADR-0067 (%s): %d нарушений, первое: %s:%d [%s] %s %q",
		openspec.RuleDeskVendorHygiene, len(report.Violations), first.File, first.Line, first.Vendor, first.Kind, first.Symbol)
}
