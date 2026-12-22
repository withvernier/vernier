package coord

import (
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
)

const (
	AutoStageManual = "manual"
	AutoStageTriage = "triage"
	AutoStageReview = "review"
	AutoStageMerge  = "merge"

	AutoRiskLow      = "low"
	AutoRiskStandard = "standard"
	AutoRiskElevated = "elevated"
	AutoRiskAll      = "all"

	MergeTargetMain        = "main"
	MergeTargetShiftBranch = "shift_branch"

	HedwigPolicyOff   = "off"
	HedwigPolicyWarn  = "warn"
	HedwigPolicyPause = "pause"
)

// NormalizeAutoStage normalizes the stage axis (manual/triage/review/merge).
func NormalizeAutoStage(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AutoStageManual:
		return AutoStageManual, true
	case AutoStageTriage:
		return AutoStageTriage, true
	case AutoStageReview:
		return AutoStageReview, true
	case AutoStageMerge:
		return AutoStageMerge, true
	default:
		return "", false
	}
}

// NormalizeAutoRisk normalizes the risk ceiling axis (low/standard/elevated/all).
func NormalizeAutoRisk(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AutoRiskLow:
		return AutoRiskLow, true
	case AutoRiskStandard:
		return AutoRiskStandard, true
	case AutoRiskElevated:
		return AutoRiskElevated, true
	case AutoRiskAll:
		return AutoRiskAll, true
	default:
		return "", false
	}
}

// NormalizeMergeTargetMode normalizes the A4 merge target mode (main/shift_branch).
func NormalizeMergeTargetMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MergeTargetMain:
		return MergeTargetMain, true
	case MergeTargetShiftBranch:
		return MergeTargetShiftBranch, true
	default:
		return "", false
	}
}

// NormalizeHedwigPolicy normalizes the Hedwig enforcement policy (off/warn/pause).
func NormalizeHedwigPolicy(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case HedwigPolicyOff:
		return HedwigPolicyOff, true
	case HedwigPolicyWarn:
		return HedwigPolicyWarn, true
	case HedwigPolicyPause:
		return HedwigPolicyPause, true
	default:
		return "", false
	}
}

func AutoStageRank(stage string) int {
	switch stage {
	case AutoStageManual:
		return 0
	case AutoStageTriage:
		return 1
	case AutoStageReview:
		return 2
	case AutoStageMerge:
		return 3
	default:
		return -1
	}
}

func AutoRiskRank(risk string) int {
	switch risk {
	case AutoRiskLow:
		return 0
	case AutoRiskStandard:
		return 1
	case AutoRiskElevated:
		return 2
	case AutoRiskAll:
		return 3
	default:
		return -1
	}
}

// ControlLevelToAxes maps legacy/canonical A0..A4 levels onto orthogonal stage and risk axes.
func ControlLevelToAxes(level string) (stage, risk string, ok bool) {
	norm, valid := NormalizeControlLevel(level)
	if !valid {
		return "", "", false
	}
	switch norm {
	case ControlLevelA0:
		return AutoStageManual, AutoRiskLow, true
	case ControlLevelA1:
		return AutoStageTriage, AutoRiskLow, true
	case ControlLevelA2:
		return AutoStageReview, AutoRiskStandard, true
	case ControlLevelA3:
		return AutoStageReview, AutoRiskAll, true
	case ControlLevelA4:
		return AutoStageMerge, AutoRiskAll, true
	default:
		return "", "", false
	}
}

// AxesToControlLevel computes the closest legacy A0..A4 control level for orthogonal stage and risk axes.
func AxesToControlLevel(stage, risk string) string {
	normStage, ok := NormalizeAutoStage(stage)
	if !ok {
		return ControlLevelA0
	}
	normRisk, _ := NormalizeAutoRisk(risk)
	switch normStage {
	case AutoStageManual:
		return ControlLevelA0
	case AutoStageTriage:
		return ControlLevelA1
	case AutoStageReview:
		if normRisk == AutoRiskAll {
			return ControlLevelA3
		}
		return ControlLevelA2
	case AutoStageMerge:
		return ControlLevelA4
	default:
		return ControlLevelA0
	}
}

// EffectiveAutonomyAxes resolves active orthogonal autonomy settings with backward compatibility and lease expiry.
func EffectiveAutonomyAxes(cfg AutonomySettings, now time.Time) (stage, risk, targetMode, hedwigPolicy string, leaseExpired bool, ok bool) {
	baseStage, baseRisk, hasBase := "", "", false
	if ctrl, ctrlOK := effectiveControlLevel(cfg); ctrlOK {
		baseStage, baseRisk, hasBase = ControlLevelToAxes(ctrl)
	}

	rawStage := strings.TrimSpace(cfg.AutoStage)
	rawRisk := strings.TrimSpace(cfg.MaxAutoRisk)
	if rawStage != "" {
		norm, valid := NormalizeAutoStage(rawStage)
		if !valid {
			return "", "", "", "", false, false
		}
		stage = norm
	}
	if rawRisk != "" {
		norm, valid := NormalizeAutoRisk(rawRisk)
		if !valid {
			return "", "", "", "", false, false
		}
		risk = norm
	}
	if rawStage == "" && rawRisk == "" {
		if !hasBase {
			return "", "", "", "", false, false
		}
		stage, risk = baseStage, baseRisk
	} else {
		if stage == "" {
			if hasBase {
				stage = baseStage
			} else {
				stage = AutoStageManual
			}
		}
		if risk == "" {
			if hasBase {
				risk = baseRisk
			} else {
				risk = AutoRiskLow
			}
		}
	}

	targetMode = MergeTargetMain
	if rawTarget := strings.TrimSpace(cfg.MergeTargetMode); rawTarget != "" {
		norm, valid := NormalizeMergeTargetMode(rawTarget)
		if !valid {
			return "", "", "", "", false, false
		}
		targetMode = norm
	}

	hedwigPolicy = HedwigPolicyPause
	if rawPolicy := strings.TrimSpace(cfg.HedwigPolicy); rawPolicy != "" {
		norm, valid := NormalizeHedwigPolicy(rawPolicy)
		if !valid {
			return "", "", "", "", false, false
		}
		hedwigPolicy = norm
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if cfg.LeaseUntil != nil && !cfg.LeaseUntil.IsZero() && now.After(*cfg.LeaseUntil) {
		leaseExpired = true
		if AutoStageRank(stage) > AutoStageRank(AutoStageReview) {
			stage = AutoStageReview
		}
		if AutoRiskRank(risk) > AutoRiskRank(AutoRiskStandard) {
			risk = AutoRiskStandard
		}
	}
	return stage, risk, targetMode, hedwigPolicy, leaseExpired, true
}

// ClassifyGateRisk classifies an autonomy gate input onto the risk ceiling axis.
func ClassifyGateRisk(in AutonomyGateInput) string {
	stage := strings.ToUpper(strings.TrimSpace(in.Stage))
	if norm, ok := deskkit.NormalizeGateStage(stage); ok {
		stage = norm
	}
	kind := strings.ToLower(strings.TrimSpace(in.ItemKind))
	if stage == "A3" || kind == "critical" || in.Tainted || in.SourceUntrusted || hasProtectedPerimeter(in.Paths) {
		return AutoRiskAll
	}
	if (in.Risk != RiskLow && in.Risk != RiskMedium) || in.DiffLOC > AutonomyMaxAutoLOC || in.PreflightWarnings > 0 {
		return AutoRiskElevated
	}
	if in.Risk == RiskMedium {
		return AutoRiskStandard
	}
	return AutoRiskLow
}

func hasProtectedPerimeter(paths []string) bool {
	for _, p := range riskpath.Normalize(paths) {
		if IsProtectedPerimeterPath(p) {
			return true
		}
	}
	return false
}

func collectProtectedPerimeterPaths(paths []string) []string {
	var perim []string
	for _, p := range paths {
		if IsProtectedPerimeterPath(p) {
			perim = append(perim, p)
		}
	}
	return perim
}

func collectRiskAxisBlockers(maxRisk string, in AutonomyGateInput) []string {
	var b []string
	add := func(cond bool, msg string) {
		if cond {
			b = append(b, msg)
		}
	}
	allowAll := AutoRiskRank(maxRisk) >= AutoRiskRank(AutoRiskAll)
	allowElevated := AutoRiskRank(maxRisk) >= AutoRiskRank(AutoRiskElevated)
	allowStandard := AutoRiskRank(maxRisk) >= AutoRiskRank(AutoRiskStandard)

	if !allowAll {
		add(in.Stage == "A3" || in.ItemKind == "critical", "Гейт A3 (критические изменения) доступен с уровня контроля A3 / max_auto_risk=all")
		add(in.Tainted, "Активен IFC taint")
		add(in.SourceUntrusted, "Недоверенный источник (integrity=untrusted) требует решения оператора")
		if perim := collectProtectedPerimeterPaths(in.Paths); len(perim) > 0 {
			add(true, "Затронут защищённый периметр: "+strings.Join(perim, ", "))
		}
	}
	if !allowElevated {
		add(in.Risk != RiskLow && in.Risk != RiskMedium, "Риск high или не классифицирован")
		add(in.PreflightWarnings > 0, "Предупреждения или ошибки Plan Preflight")
	}
	if !allowStandard {
		add(in.Risk == RiskMedium, "Риск medium превышает max_auto_risk=low")
	}
	return b
}

func collectAutonomyBlockersByAxes(autoStage, maxRisk string, in AutonomyGateInput, stageOK bool) []string {
	var b []string
	add := func(cond bool, msg string) {
		if cond {
			b = append(b, msg)
		}
	}
	add(!stageOK || in.Stage == "A0", "Неизвестная или недопустимая стадия: fail-closed эскалация")
	b = append(b, collectRiskAxisBlockers(maxRisk, in)...)

	stageRank := AutoStageRank(autoStage)
	riskRank := AutoRiskRank(maxRisk)
	isA1Kind := in.ItemKind == "ask" || in.ItemKind == "proposal"
	switch {
	case in.Stage == "A1" || isA1Kind:
		add(in.Stage != "A1", "Уточнения и предложения допускаются только через гейт A1")
		add(stageRank < AutoStageRank(AutoStageTriage), "Делегирование A1 доступно с уровня контроля A1 / auto_stage=triage")
		add(in.ItemKind != "proposal" && !in.CoordinatorActor, "Делегирование A1 разрешено только Агенту-Координатору (fail-closed)")
		add(riskRank < AutoRiskRank(AutoRiskElevated) && in.Risk != RiskLow, "Делегирование A1 допускается только при risk=low")
		if in.ItemKind == "ask" {
			add(strings.TrimSpace(in.Answer) == "", "Для A1-ответа требуется непустой выбранный вариант")
			add(in.AnswerValid != nil && !*in.AnswerValid, "Выбранный вариант ответа не совпадает с вариантами вопроса")
		}
		if in.ItemKind == "proposal" {
			add(in.PreflightFailed, "Ошибки Plan Preflight")
		}
	case in.Stage == "A3" || in.ItemKind == "critical":
		add(stageRank < AutoStageRank(AutoStageReview), "Делегирование A3 доступно с auto_stage=review")
		add(riskRank < AutoRiskRank(AutoRiskAll), "Делегирование A3 доступно с уровня контроля A3 / max_auto_risk=all")
		add(in.PreflightFailed, "Ошибки Plan Preflight")
		if in.ItemKind == "submit" {
			appendA0CheckBlockers(&b, in)
		}
	case in.Stage == "A2":
		add(stageRank < AutoStageRank(AutoStageReview), "Делегирование A2 доступно с уровня контроля A2 / auto_stage=review")
		add(in.HasOpenA1 || in.HasOpenL1, "Открыт A1/A3-блокер задачи")
		add(in.PreflightFailed, "Ошибки Plan Preflight")
		if in.ItemKind == "submit" {
			appendA0CheckBlockers(&b, in)
		}
	case in.Stage == "A4":
		add(stageRank < AutoStageRank(AutoStageMerge), "Автослияние A4 доступно только при auto_stage=merge / уровне A4")
		add(in.HasOpenA1 || in.HasOpenL1, "Открыт A1/A3-блокер задачи")
		add(in.PreflightFailed, "Ошибки Plan Preflight")
		appendA0CheckBlockers(&b, in)
		add(in.MergeChecksPassed == nil || !*in.MergeChecksPassed, "Отсутствуют или не пройдены проверки слияния A4")
		add(len(in.DirtyPaths) > 0, "Целевая ветка содержит dirtyPaths: "+strings.Join(in.DirtyPaths, ", "))
	}
	return b
}

func applyHedwigPolicy(dec AutonomyDecision, check AgentReliabilityCheck, policy string) AutonomyDecision {
	if !dec.Allowed || !check.BlockAutoDelegation {
		return dec
	}
	switch policy {
	case HedwigPolicyOff:
		return dec
	case HedwigPolicyWarn:
		warn := AgentReliabilityGuardReasonCode
		if check.Reason != "" {
			warn = fmt.Sprintf("%s: %s", AgentReliabilityGuardReasonCode, check.Reason)
		}
		dec.Reason = fmt.Sprintf("%s (предупреждение Hedwig: %s)", dec.Reason, warn)
		return dec
	default:
		blocker := AgentReliabilityGuardReasonCode
		if check.Reason != "" {
			blocker = fmt.Sprintf("%s: %s", AgentReliabilityGuardReasonCode, check.Reason)
		}
		dec.Allowed = false
		dec.Reason = blocker
		dec.Blockers = append(dec.Blockers, blocker)
		dec.GateSnapshot.Blockers = append(dec.GateSnapshot.Blockers, blocker)
		return dec
	}
}

// CheckA4MergeTarget validates the A4 merge target branch against merge_target_mode fail-closed.
func CheckA4MergeTarget(targetMode, targetBranch, baseBranch string) string {
	mode, ok := NormalizeMergeTargetMode(targetMode)
	if !ok {
		return "Недопустимый merge_target_mode: fail-closed эскалация"
	}
	if mode == MergeTargetMain {
		return ""
	}
	target := strings.TrimSpace(targetBranch)
	base := strings.TrimSpace(baseBranch)
	if target == "" {
		return "Режим merge_target_mode=shift_branch требует целевую ветку смены (целевая ветка не определена)"
	}
	if base == "" {
		return "Режим merge_target_mode=shift_branch требует известную базовую ветку для проверки цели слияния"
	}
	if target == base {
		return fmt.Sprintf("Режим merge_target_mode=shift_branch запрещает A4 автослияние в базовую ветку %q", base)
	}
	return ""
}

// ApplyMergeTargetBlocker enforces merge_target_mode on A4 gate decisions.
func ApplyMergeTargetBlocker(dec AutonomyDecision, targetMode, targetBranch, baseBranch string) AutonomyDecision {
	if !strings.EqualFold(strings.TrimSpace(dec.GateSnapshot.Stage), "A4") {
		return dec
	}
	blocker := CheckA4MergeTarget(targetMode, targetBranch, baseBranch)
	if blocker == "" {
		return dec
	}
	wasAllowed := dec.Allowed
	dec.Allowed = false
	dec.Blockers = append(dec.Blockers, blocker)
	dec.GateSnapshot.Blockers = append(dec.GateSnapshot.Blockers, blocker)
	if wasAllowed || strings.TrimSpace(dec.Reason) == "" {
		dec.Reason = blocker
	} else {
		dec.Reason = strings.Join(dec.Blockers, "; ")
	}
	return dec
}

// EvaluateAutonomyGateByAxes evaluates the autonomy gate including A4 merge_target_mode enforcement.
func EvaluateAutonomyGateByAxes(cfg AutonomySettings, in AutonomyGateInput, targetBranch, baseBranch string) AutonomyDecision {
	dec := EvaluateAutonomyGate(cfg, in)
	_, _, targetMode, _, _, axesOK := EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if !axesOK {
		return dec
	}
	return ApplyMergeTargetBlocker(dec, targetMode, targetBranch, baseBranch)
}
