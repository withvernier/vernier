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

type DeferredBatchPlan struct {
	Source string
	SHA    string
	Reason string
}

type BatchSelection struct {
	Plans           []gitcheck.Integration
	SkippedMerged   []BatchItem
	DeferredBlocked []DeferredBatchPlan
	TargetHead      string
	TargetAdvanced  bool
}

func matchesBatchItemIdentity(plan gitcheck.Integration, it BatchItem) bool {
	if it.SHA != "" && (plan.SHA != it.SHA || plan.SyncHead != it.SyncHead) {
		return false
	}
	if it.SHA == "" && it.SyncHead != "" && plan.SyncHead != it.SyncHead {
		return false
	}
	return true
}

func validateBatchPlan(plan gitcheck.Integration, input BatchInput) error {
	if plan.UpdateCheckout != input.UpdateCheckout {
		return deskkit.Problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите пакетное слияние.")
	}
	if len(plan.Warnings) > 0 {
		return deskkit.Problem(plan.Warnings[0])
	}
	if plan.MergeBlocked != "" {
		return deskkit.Problem(plan.MergeBlocked)
	}
	if len(plan.Conflicts) > 0 {
		return deskkit.Problem("Ветка " + plan.Source + " конфликтует с целевой веткой. Пакетное слияние отменено.")
	}
	if !plan.CanMerge {
		return deskkit.Stale
	}
	return nil
}

func resolveEffectiveBatchTargetHead(
	livePlans []gitcheck.Integration,
	target, requestedHead, liveTargetHead string,
) (string, error) {
	if liveTargetHead != "" {
		return liveTargetHead, nil
	}
	var inferred string
	for _, plan := range livePlans {
		if plan.Target != target || plan.TargetHead == "" {
			continue
		}
		if inferred == "" {
			inferred = plan.TargetHead
			continue
		}
		if inferred != plan.TargetHead {
			return "", deskkit.Problem("Целевая ветка " + target + " изменилась во время проверки. Обновите письмо и сверьте Git.")
		}
	}
	if inferred != "" {
		return inferred, nil
	}
	return requestedHead, nil
}

func matchBatchItemForTargetHead(
	livePlans []gitcheck.Integration,
	input BatchInput,
	effectiveHead string,
	it BatchItem,
) (*gitcheck.Integration, bool, error) {
	sourceSeen := false
	for _, plan := range livePlans {
		if plan.Target != input.Target || plan.Source != it.Source {
			continue
		}
		sourceSeen = true
		if plan.TargetHead != effectiveHead || !matchesBatchItemIdentity(plan, it) {
			continue
		}
		if err := validateBatchPlan(plan, input); err != nil {
			return nil, true, err
		}
		p := plan
		return &p, true, nil
	}
	return nil, sourceSeen, nil
}

func SelectBatchPlans(livePlans []gitcheck.Integration, input BatchInput, items []BatchItem) ([]gitcheck.Integration, error) {
	selected := make([]gitcheck.Integration, 0, len(items))
	for _, it := range items {
		var matched *gitcheck.Integration
		for _, plan := range livePlans {
			if plan.Target != input.Target || plan.Source != it.Source || plan.TargetHead != input.TargetHead {
				continue
			}
			if !matchesBatchItemIdentity(plan, it) {
				continue
			}
			if err := validateBatchPlan(plan, input); err != nil {
				return nil, err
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

// SelectBatchPlansWithTargetAdvance selects batch merge plans against livePlans
// while tolerating a concurrent advance of input.Target (e.g. background A4 merge).
// When the effective TargetHead differs from input.TargetHead, branches absent from
// livePlans are skipped if isAlreadyMerged confirms they are already in the new target,
// while remaining branches must keep unchanged SHA/SyncHead and merge cleanly.
func SelectBatchPlansWithTargetAdvance(
	livePlans []gitcheck.Integration,
	input BatchInput,
	items []BatchItem,
	liveTargetHead string,
	isAlreadyMerged func(item BatchItem, targetHead string) bool,
) (BatchSelection, error) {
	effectiveHead, err := resolveEffectiveBatchTargetHead(livePlans, input.Target, input.TargetHead, liveTargetHead)
	if err != nil {
		return BatchSelection{}, err
	}
	targetAdvanced := effectiveHead != "" && effectiveHead != input.TargetHead
	if !targetAdvanced {
		selected, err := SelectBatchPlans(livePlans, input, items)
		if err != nil {
			return BatchSelection{}, err
		}
		return BatchSelection{
			Plans:          selected,
			TargetHead:     input.TargetHead,
			TargetAdvanced: false,
		}, nil
	}

	selected := make([]gitcheck.Integration, 0, len(items))
	var skipped []BatchItem
	for _, it := range items {
		matched, sourceSeen, err := matchBatchItemForTargetHead(livePlans, input, effectiveHead, it)
		if err != nil {
			return BatchSelection{}, err
		}
		if matched != nil {
			selected = append(selected, *matched)
			continue
		}
		if !sourceSeen && isAlreadyMerged != nil && isAlreadyMerged(it, effectiveHead) {
			skipped = append(skipped, it)
			continue
		}
		return BatchSelection{}, deskkit.Problem("Состав пакетного слияния или ветка " + it.Source + " изменились. Обновите письмо и сверьте Git.")
	}
	return BatchSelection{
		Plans:          selected,
		SkippedMerged:  skipped,
		TargetHead:     effectiveHead,
		TargetAdvanced: true,
	}, nil
}

func batchPlanBlockedReason(plan gitcheck.Integration) (string, bool) {
	if plan.MergeBlocked != "" {
		return plan.MergeBlocked, true
	}
	if len(plan.Conflicts) > 0 {
		return "Ветка " + plan.Source + " конфликтует с целевой веткой.", true
	}
	if len(plan.Warnings) > 0 {
		return plan.Warnings[0], true
	}
	if !plan.CanMerge {
		return "Ветка " + plan.Source + " не готова к слиянию.", true
	}
	return "", false
}

// FilterReadyBatchPlans splits live integration plans into merge-ready plans
// and deferred plans that are MergeBlocked, have conflicts/warnings, or cannot
// currently merge. Relative order is preserved in both slices.
func FilterReadyBatchPlans(plans []gitcheck.Integration) (ready []gitcheck.Integration, deferred []DeferredBatchPlan) {
	for _, plan := range plans {
		if reason, blocked := batchPlanBlockedReason(plan); blocked {
			deferred = append(deferred, DeferredBatchPlan{
				Source: plan.Source,
				SHA:    plan.SHA,
				Reason: reason,
			})
			continue
		}
		ready = append(ready, plan)
	}
	return ready, deferred
}

func matchReadyBatchItem(
	livePlans []gitcheck.Integration,
	input BatchInput,
	effectiveHead string,
	it BatchItem,
) (*gitcheck.Integration, *DeferredBatchPlan, bool, error) {
	sourceSeen := false
	for _, plan := range livePlans {
		if plan.Target != input.Target || plan.Source != it.Source {
			continue
		}
		sourceSeen = true
		if plan.TargetHead != effectiveHead || !matchesBatchItemIdentity(plan, it) {
			continue
		}
		if plan.UpdateCheckout != input.UpdateCheckout {
			return nil, nil, true, deskkit.Problem("Изменился режим обновления рабочей копии. Перезагрузите страницу и заново подтвердите пакетное слияние.")
		}
		if reason, blocked := batchPlanBlockedReason(plan); blocked {
			return nil, &DeferredBatchPlan{Source: plan.Source, SHA: plan.SHA, Reason: reason}, true, nil
		}
		p := plan
		return &p, nil, true, nil
	}
	return nil, nil, sourceSeen, nil
}

// SelectReadyBatchPlansWithTargetAdvance selects merge-ready batch plans while
// deferring items whose live integration plan is MergeBlocked or not mergeable,
// allowing the remaining ready tasks to merge in one click. Target-head advance
// and already-merged skipping follow the same safety rules as
// SelectBatchPlansWithTargetAdvance.
func SelectReadyBatchPlansWithTargetAdvance(
	livePlans []gitcheck.Integration,
	input BatchInput,
	items []BatchItem,
	liveTargetHead string,
	isAlreadyMerged func(item BatchItem, targetHead string) bool,
) (BatchSelection, error) {
	effectiveHead, err := resolveEffectiveBatchTargetHead(livePlans, input.Target, input.TargetHead, liveTargetHead)
	if err != nil {
		return BatchSelection{}, err
	}
	targetAdvanced := effectiveHead != "" && effectiveHead != input.TargetHead

	selected := make([]gitcheck.Integration, 0, len(items))
	var skipped []BatchItem
	var deferred []DeferredBatchPlan
	for _, it := range items {
		matched, def, sourceSeen, err := matchReadyBatchItem(livePlans, input, effectiveHead, it)
		if err != nil {
			return BatchSelection{}, err
		}
		if def != nil {
			deferred = append(deferred, *def)
			continue
		}
		if matched != nil {
			selected = append(selected, *matched)
			continue
		}
		if targetAdvanced && !sourceSeen && isAlreadyMerged != nil && isAlreadyMerged(it, effectiveHead) {
			skipped = append(skipped, it)
			continue
		}
		return BatchSelection{}, deskkit.Problem("Состав пакетного слияния или ветка " + it.Source + " изменились. Обновите письмо и сверьте Git.")
	}
	return BatchSelection{
		Plans:           selected,
		SkippedMerged:   skipped,
		DeferredBlocked: deferred,
		TargetHead:      effectiveHead,
		TargetAdvanced:  targetAdvanced,
	}, nil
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
