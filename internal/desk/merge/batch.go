package merge

import (
	"slices"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

type BatchItem struct{ Source, SHA, SyncHead string }
type BatchInput struct {
	Target, TargetHead string
	UpdateCheckout     bool
}

func SelectBatchPlans(livePlans []gitcheck.Integration, input BatchInput, items []BatchItem) ([]gitcheck.Integration, error) {
	selected := make([]gitcheck.Integration, 0, len(items))
	for _, it := range items {
		var matched *gitcheck.Integration
		for _, plan := range livePlans {
			if plan.Target != input.Target || plan.Source != it.Source || plan.TargetHead != input.TargetHead {
				continue
			}
			if it.SHA != "" && (plan.SHA != it.SHA || plan.SyncHead != it.SyncHead) {
				continue
			}
			if it.SHA == "" && it.SyncHead != "" && plan.SyncHead != it.SyncHead {
				continue
			}
			if plan.UpdateCheckout != input.UpdateCheckout {
				return nil, deskkit.Problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите пакетное слияние.")
			}
			if len(plan.Warnings) > 0 {
				return nil, deskkit.Problem(plan.Warnings[0])
			}
			if plan.MergeBlocked != "" {
				return nil, deskkit.Problem(plan.MergeBlocked)
			}
			if len(plan.Conflicts) > 0 {
				return nil, deskkit.Problem("Ветка " + plan.Source + " конфликтует с целевой веткой. Пакетное слияние отменено.")
			}
			if !plan.CanMerge {
				return nil, deskkit.Stale
			}
			p := plan
			matched = &p
			break
		}
		if matched == nil {
			return nil, deskkit.Problem("Состав пакетного слияния или ветка " + it.Source + " изменились. Обновите письмо и сверьте Git.")
		}
		selected = append(selected, *matched)
	}
	return selected, nil
}

// AssessBatchRisk computes the BLRD risk profile for a set of batch plans
// using the default batch risk configuration.
func AssessBatchRisk(plans []BatchPlan) BatchRiskProfile {
	return EvaluateBatchRisk(plans, DefaultBatchRiskConfig())
}

// SelectSafeBatches validates and selects candidate plans via SelectBatchPlans,
// attaches changed file paths from filesBySource (keyed by source branch or SHA),
// and deterministically partitions the batch into BLRD-safe sub-batches.
func SelectSafeBatches(
	livePlans []gitcheck.Integration,
	input BatchInput,
	items []BatchItem,
	filesBySource map[string][]string,
	cfg BatchRiskConfig,
) ([]SafeSubBatch, error) {
	selected, err := SelectBatchPlans(livePlans, input, items)
	if err != nil {
		return nil, err
	}
	batchPlans := make([]BatchPlan, len(selected))
	for i, plan := range selected {
		var files []string
		if filesBySource != nil {
			files = filesBySource[plan.Source]
			if len(files) == 0 && plan.SHA != "" {
				files = filesBySource[plan.SHA]
			}
		}
		batchPlans[i] = BatchPlan{
			Plan:  plan,
			Files: slices.Clone(files),
		}
	}
	return PartitionSafeBatches(batchPlans, cfg), nil
}
