package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

const (
	batchBisectTimeout         = 20 * time.Second
	batchTargetUnchangedSuffix = "Целевая ветка не изменена."
)

// BatchRiskPlan holds a read-only BLRD risk assessment and safe sub-batch partitioning plan.
type BatchRiskPlan struct {
	Assessment  merge.BatchRiskProfile `json:"assessment"`
	SafeBatches []merge.SafeSubBatch   `json:"safeBatches"`
}

// PlanSafeBatches computes a read-only BLRD risk assessment and safe sub-batch split
// for the requested batch without mutating Git refs or database state.
func (a *Service) PlanSafeBatches(ctx context.Context, input MergeBatchRequest) (BatchRiskPlan, error) {
	items, err := input.normalizedPlanItems()
	if err != nil {
		return BatchRiskPlan{}, err
	}
	repo, err := a.ResolveMergeTargetRepo(ctx, input.Repo, input.Target)
	if err != nil {
		return BatchRiskPlan{}, err
	}
	targetHead := strings.TrimSpace(input.TargetHead)
	if targetHead == "" {
		targetHead, err = repo.Head(ctx, repo.Branch)
		if err != nil {
			return BatchRiskPlan{}, problem("Не удалось определить целевой коммит ветки " + repo.Branch + ".")
		}
	}
	var data json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&data); err != nil {
		return BatchRiskPlan{}, err
	}
	if input.Rev > 0 {
		snap, err := merge.ParseSnapshot(data)
		if err != nil {
			return BatchRiskPlan{}, err
		}
		if err := ValidateMergeRevFloor(input.Rev, snap.Rev); err != nil {
			return BatchRiskPlan{}, err
		}
	}
	livePlans := a.Integrations(ctx, data)
	batchInput := merge.BatchInput{
		Target:         input.Target,
		TargetHead:     targetHead,
		UpdateCheckout: input.UpdateCheckout,
	}
	batchItems := toMergeBatchItems(items)
	selected, err := merge.SelectBatchPlans(livePlans, batchInput, batchItems)
	if err != nil {
		return BatchRiskPlan{}, err
	}
	batchPlans, filesBySource, err := collectBatchPlanFiles(ctx, repo, targetHead, selected)
	if err != nil {
		return BatchRiskPlan{}, err
	}
	cfg := merge.DefaultBatchRiskConfig()
	assessment := merge.AssessBatchRisk(batchPlans)
	safeBatches, err := merge.SelectSafeBatches(livePlans, batchInput, batchItems, filesBySource, cfg)
	if err != nil {
		return BatchRiskPlan{}, err
	}
	safeBatches = splitOverlappingSafeBatches(safeBatches, cfg)
	return BatchRiskPlan{
		Assessment:  assessment,
		SafeBatches: safeBatches,
	}, nil
}

// AssessBatchCandidates collects changed paths for selected plans via read-only Git inspection,
// evaluates BLRD risk, and partitions candidates into non-overlapping safe sub-batches.
func AssessBatchCandidates(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
	cfg merge.BatchRiskConfig,
) (BatchRiskPlan, error) {
	if len(selected) == 0 {
		return BatchRiskPlan{Assessment: merge.EvaluateBatchRisk(nil, cfg)}, nil
	}
	batchPlans, _, err := collectBatchPlanFiles(ctx, repo, targetHead, selected)
	if err != nil {
		return BatchRiskPlan{}, err
	}
	var assessment merge.BatchRiskProfile
	if isZeroBatchRiskConfig(cfg) {
		assessment = merge.AssessBatchRisk(batchPlans)
		cfg = merge.DefaultBatchRiskConfig()
	} else {
		assessment = merge.EvaluateBatchRisk(batchPlans, cfg)
	}
	safeBatches := merge.PartitionSafeBatches(batchPlans, cfg)
	safeBatches = splitOverlappingSafeBatches(safeBatches, cfg)
	return BatchRiskPlan{
		Assessment:  assessment,
		SafeBatches: safeBatches,
	}, nil
}

func isZeroBatchRiskConfig(cfg merge.BatchRiskConfig) bool {
	return cfg.MaxBatchRisk == 0 &&
		cfg.MaxBatchFiles == 0 &&
		cfg.MaxBatchSize == 0 &&
		cfg.ElevatedThreshold == 0 &&
		cfg.HighThreshold == 0 &&
		len(cfg.HighRiskZones) == 0
}

func toMergeBatchItems(items []mergeBatchItem) []merge.BatchItem {
	out := make([]merge.BatchItem, len(items))
	for i, item := range items {
		out[i] = merge.BatchItem{Source: item.Source, SHA: item.SHA, SyncHead: item.SyncHead}
	}
	return out
}

func collectBatchPlanFiles(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
) ([]merge.BatchPlan, map[string][]string, error) {
	batchPlans := make([]merge.BatchPlan, 0, len(selected))
	filesBySource := make(map[string][]string, len(selected)*2)
	trimmedTarget := strings.TrimSpace(targetHead)
	for _, plan := range selected {
		paths, err := changedPathsForPlan(ctx, repo, trimmedTarget, plan)
		if err != nil {
			return nil, nil, err
		}
		if plan.Source != "" {
			filesBySource[plan.Source] = paths
		}
		if plan.SHA != "" {
			filesBySource[plan.SHA] = paths
		}
		batchPlans = append(batchPlans, merge.BatchPlan{
			Plan:  plan,
			Files: slices.Clone(paths),
		})
	}
	return batchPlans, filesBySource, nil
}

func changedPathsForPlan(ctx context.Context, repo gitcheck.Repository, targetHead string, plan gitcheck.Integration) ([]string, error) {
	tip := strings.TrimSpace(plan.SyncHead)
	if tip == "" {
		tip = strings.TrimSpace(plan.SHA)
	}
	if tip == "" {
		return nil, nil
	}
	base := ""
	if isValidHexSHA40(targetHead) {
		if mb, err := RunReadOnlyGit(ctx, repo.Path, "merge-base", targetHead, tip); err == nil && isValidHexSHA40(mb) {
			base = mb
		}
	}
	return repo.CommitChangedPaths(ctx, base, tip)
}

func splitOverlappingSafeBatches(batches []merge.SafeSubBatch, cfg merge.BatchRiskConfig) []merge.SafeSubBatch {
	if len(batches) == 0 {
		return nil
	}
	out := make([]merge.SafeSubBatch, 0, len(batches))
	for _, sub := range batches {
		if len(sub.Plans) <= 1 || sub.Risk.OverlapFiles == 0 {
			sub.Index = len(out)
			out = append(out, sub)
			continue
		}
		out = append(out, splitSubBatchOnFileOverlap(sub.Plans, cfg, len(out))...)
	}
	return out
}

func splitSubBatchOnFileOverlap(plans []merge.BatchPlan, cfg merge.BatchRiskConfig, startIdx int) []merge.SafeSubBatch {
	var out []merge.SafeSubBatch
	current := make([]merge.BatchPlan, 0, len(plans))
	usedFiles := make(map[string]struct{})
	flush := func() {
		if len(current) == 0 {
			return
		}
		chunk := slices.Clone(current)
		risk := merge.EvaluateBatchRisk(chunk, cfg)
		out = append(out, merge.SafeSubBatch{
			Index:        startIdx + len(out),
			Plans:        chunk,
			Risk:         risk,
			ExceedsLimit: exceedsSafeBatchLimit(len(chunk), risk, cfg),
		})
		current = current[:0]
		clear(usedFiles)
	}
	for _, bp := range plans {
		if len(current) > 0 && planOverlapsFiles(bp.Files, usedFiles) {
			flush()
		}
		current = append(current, bp)
		for _, f := range bp.Files {
			if clean := cleanBatchPath(f); clean != "" {
				usedFiles[clean] = struct{}{}
			}
		}
	}
	flush()
	return out
}

func planOverlapsFiles(files []string, used map[string]struct{}) bool {
	for _, f := range files {
		if clean := cleanBatchPath(f); clean != "" {
			if _, ok := used[clean]; ok {
				return true
			}
		}
	}
	return false
}

func cleanBatchPath(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(s, "./") || strings.HasPrefix(s, "/") {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "./"), "/")
	}
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func exceedsSafeBatchLimit(size int, risk merge.BatchRiskProfile, cfg merge.BatchRiskConfig) bool {
	if isZeroBatchRiskConfig(cfg) {
		cfg = merge.DefaultBatchRiskConfig()
	}
	maxSize := cfg.MaxBatchSize
	if maxSize <= 0 {
		maxSize = merge.DefaultBatchRiskConfig().MaxBatchSize
	}
	maxFiles := cfg.MaxBatchFiles
	if maxFiles <= 0 {
		maxFiles = merge.DefaultBatchRiskConfig().MaxBatchFiles
	}
	maxRisk := cfg.MaxBatchRisk
	if maxRisk <= 0 {
		maxRisk = merge.DefaultBatchRiskConfig().MaxBatchRisk
	}
	return size > maxSize || risk.TotalFiles > maxFiles || risk.RiskScore > maxRisk
}

func diagnoseFailedBatchWithBisect(
	ctx context.Context,
	selected []gitcheck.Integration,
	probe merge.BisectProbe[gitcheck.Integration],
) (merge.BisectResult[gitcheck.Integration], error) {
	if len(selected) < 2 || probe == nil || ctx.Err() != nil {
		return merge.BisectResult[gitcheck.Integration]{}, nil
	}
	bisectCtx, cancel := context.WithTimeout(ctx, batchBisectTimeout)
	defer cancel()
	return merge.BisectBatch(bisectCtx, selected, probe, merge.BisectOptions{
		InitialFailed: true,
		MaxProbes:     max(8, 2*len(selected)+2),
	})
}

func diagnoseBatchCompatFailure(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
) string {
	if len(selected) < 2 || ctx.Err() != nil {
		return ""
	}
	res, err := diagnoseFailedBatchWithBisect(ctx, selected, func(pCtx context.Context, subset []gitcheck.Integration) (bool, error) {
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		subCompat := repo.CheckBatchCompatibility(pCtx, targetHead, subset)
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		return len(subCompat.Conflicts) == 0 && len(subCompat.Compatible) == len(subset), nil
	})
	return formatBisectDiagnostic(res, err)
}

func diagnoseBatchIntegrationFailure(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	selected []gitcheck.Integration,
	data json.RawMessage,
	transform gitcheck.TreeTransform,
) string {
	if len(selected) < 2 || ctx.Err() != nil {
		return ""
	}
	res, err := diagnoseFailedBatchWithBisect(ctx, selected, func(pCtx context.Context, subset []gitcheck.Integration) (bool, error) {
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		subSuite, suiteErr := BatchIntegrationSuite(pCtx, repo, targetHead, subset, data)
		if suiteErr != nil {
			return false, suiteErr
		}
		_, subCompat, checkErr := repo.CheckBatchIntegrationWithTransform(
			pCtx, targetHead, subset, subSuite.ID, transform, subSuite.Run(repo),
		)
		if pErr := pCtx.Err(); pErr != nil {
			return false, pErr
		}
		if checkErr != nil {
			return false, nil
		}
		return len(subCompat.Conflicts) == 0 && len(subCompat.Compatible) == len(subset), nil
	})
	return formatBisectDiagnostic(res, err)
}

func formatBisectDiagnostic(res merge.BisectResult[gitcheck.Integration], err error) string {
	if len(res.Culprits) == 0 && !res.InteractionConflict {
		if errors.Is(err, merge.ErrBisectProbeLimit) {
			return "Диагностика бисекции остановлена по лимиту проб."
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "Диагностика бисекции остановлена по таймауту."
		}
		return ""
	}
	var parts []string
	if len(res.Culprits) > 0 {
		part := "вероятная причина — " + formatBatchPlanLabels(res.Culprits)
		if len(res.Passed) > 0 {
			part += "; совместимые отдельно: " + formatBatchPlanLabels(res.Passed)
		}
		parts = append(parts, part)
	}
	if res.InteractionConflict {
		parts = append(parts, formatInteractionConflictPart(res))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Диагностика бисекции: " + strings.Join(parts, "; ") + "."
}

func formatInteractionConflictPart(res merge.BisectResult[gitcheck.Integration]) string {
	if len(res.Sequential) == 0 {
		return "конфликт взаимодействия между ветками пачки"
	}
	groups := make([]string, 0, len(res.Sequential))
	for _, group := range res.Sequential {
		if len(group) == 0 {
			continue
		}
		groups = append(groups, "["+formatBatchPlanLabels(group)+"]")
	}
	part := "конфликт взаимодействия между группами " + joinRussianList(groups)
	if len(res.Passed) > 0 && len(res.Culprits) == 0 {
		part += "; совместимые отдельно: " + formatBatchPlanLabels(res.Passed)
	}
	return part
}

func formatBatchPlanLabels(plans []gitcheck.Integration) string {
	labels := make([]string, 0, len(plans))
	for _, p := range plans {
		if lbl := formatBatchPlanLabel(p); lbl != "" {
			labels = append(labels, lbl)
		}
	}
	return strings.Join(labels, ", ")
}

func formatBatchPlanLabel(p gitcheck.Integration) string {
	src := strings.TrimSpace(p.Source)
	if len(p.Tasks) > 0 {
		tasks := strings.Join(p.Tasks, ", ")
		if src != "" {
			return fmt.Sprintf("%s (%s)", tasks, src)
		}
		return tasks
	}
	if src != "" {
		return src
	}
	return strings.TrimSpace(p.SHA)
}

func joinRussianList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " и " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " и " + items[len(items)-1]
	}
}

func formatBatchConflictErrorWithDiagnostic(compat gitcheck.BatchCompatibility, diag string) error {
	base := formatBatchConflictError(compat).Error()
	return formatBatchFailureWithDiagnostic(base, diag)
}

func formatBatchFailureWithDiagnostic(base, diag string) error {
	msg := strings.TrimSpace(base)
	diag = strings.TrimSpace(diag)
	if diag == "" {
		return problem(msg)
	}
	msg = strings.TrimSpace(strings.TrimSuffix(msg, batchTargetUnchangedSuffix))
	if msg != "" && !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	if msg != "" {
		msg += " "
	}
	msg += diag
	if !strings.HasSuffix(msg, batchTargetUnchangedSuffix) {
		msg += " " + batchTargetUnchangedSuffix
	}
	return problem(msg)
}
