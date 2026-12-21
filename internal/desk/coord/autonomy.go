package coord

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
)

const (
	ControlLevelA0             = "a0"
	ControlLevelA1             = "a1"
	ControlLevelA2             = "a2"
	ControlLevelA3             = "a3"
	ControlLevelA4             = "a4"
	AutonomyModeStrict         = "strict"
	AutonomyModeSemiAuto       = "semi_auto"
	AutonomyModeGreenAutopilot = "green_autopilot"
)

// AutonomyCalibrationStats summarizes delegation and override telemetry for control-level calibration.
type AutonomyCalibrationStats struct {
	DelegatedCount   int     `json:"delegated_count"`
	OverrideCount    int     `json:"override_count"`
	OverrideRate     float64 `json:"override_rate"`
	A1FollowedCount  int     `json:"a1_followed_count"`
	A1TotalCount     int     `json:"a1_total_count"`
	SuggestedLevel   string  `json:"suggested_level,omitempty"`
	SuggestionReason string  `json:"suggestion_reason,omitempty"`
}

// NormalizeControlLevel normalizes canonical A0/A1/A2/A3/A4 and legacy autonomy_mode values.
func NormalizeControlLevel(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ControlLevelA0, AutonomyModeStrict:
		return ControlLevelA0, true
	case ControlLevelA1:
		return ControlLevelA1, true
	case ControlLevelA2, AutonomyModeSemiAuto:
		return ControlLevelA2, true
	case ControlLevelA3:
		return ControlLevelA3, true
	case ControlLevelA4, AutonomyModeGreenAutopilot:
		return ControlLevelA4, true
	default:
		return "", false
	}
}

// ValidControlLevel reports whether level is a valid canonical or legacy control level.
func ValidControlLevel(level string) bool {
	_, ok := NormalizeControlLevel(level)
	return ok
}

// ControlLevelToLegacyMode maps a canonical control level to the synchronized autonomy_mode column value.
func ControlLevelToLegacyMode(level string) string {
	norm, ok := NormalizeControlLevel(level)
	if !ok {
		return AutonomyModeStrict
	}
	switch norm {
	case ControlLevelA1:
		return ControlLevelA1
	case ControlLevelA2:
		return AutonomyModeSemiAuto
	case ControlLevelA3:
		return ControlLevelA3
	case ControlLevelA4:
		return AutonomyModeGreenAutopilot
	default:
		return AutonomyModeStrict
	}
}

func ControlLevelRank(level string) int {
	switch level {
	case ControlLevelA0:
		return 0
	case ControlLevelA1:
		return 1
	case ControlLevelA2:
		return 2
	case ControlLevelA3:
		return 3
	case ControlLevelA4:
		return 4
	default:
		return -1
	}
}

func ComputeAutonomyCalibration(curLevel string, counts dbgen.AutonomyCalibrationCountsRow) AutonomyCalibrationStats {
	norm, ok := NormalizeControlLevel(curLevel)
	if !ok {
		norm = ControlLevelA0
	}
	stats := AutonomyCalibrationStats{
		DelegatedCount:  int(counts.DelegatedCount),
		OverrideCount:   int(counts.OverrideCount),
		A1FollowedCount: int(counts.A1FollowedCount),
		A1TotalCount:    int(counts.A1TotalCount),
		SuggestedLevel:  norm,
	}
	if stats.DelegatedCount > 0 {
		stats.OverrideRate = float64(stats.OverrideCount) / float64(stats.DelegatedCount)
	}
	if stats.DelegatedCount >= 5 && stats.OverrideRate >= 0.25 {
		switch norm {
		case ControlLevelA4:
			stats.SuggestedLevel = ControlLevelA3
		case ControlLevelA3:
			stats.SuggestedLevel = ControlLevelA2
		case ControlLevelA2:
			stats.SuggestedLevel = ControlLevelA1
		case ControlLevelA1:
			stats.SuggestedLevel = ControlLevelA0
		}
		if stats.SuggestedLevel != norm {
			stats.SuggestionReason = fmt.Sprintf("Высокая доля переопределений (%.0f%%): рекомендуется снизить уровень до %s", stats.OverrideRate*100, strings.ToUpper(stats.SuggestedLevel))
		}
		return stats
	}
	if stats.DelegatedCount >= 10 && stats.OverrideCount == 0 {
		switch norm {
		case ControlLevelA0:
			stats.SuggestedLevel = ControlLevelA1
		case ControlLevelA1:
			stats.SuggestedLevel = ControlLevelA2
		case ControlLevelA2:
			stats.SuggestedLevel = ControlLevelA3
		case ControlLevelA3:
			stats.SuggestedLevel = ControlLevelA4
		}
		if stats.SuggestedLevel != norm {
			stats.SuggestionReason = fmt.Sprintf("Серия из %d %s без переопределений: можно повысить уровень до %s", stats.DelegatedCount, pluralRu(stats.DelegatedCount, "решения", "решений", "решений"), strings.ToUpper(stats.SuggestedLevel))
		}
	}
	return stats
}

type AutonomySettings struct {
	ControlLevel     string    `json:"control_level"`
	AutonomyMode     string    `json:"autonomy_mode"`
	AuditSamplePct   int       `json:"audit_sample_pct"`
	MergeVetoSeconds int       `json:"merge_veto_seconds"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}
type AutonomyGateInput struct {
	Stage             string           `json:"stage"`
	ItemKind          string           `json:"item_kind,omitempty"`
	TaskID            string           `json:"task_id"`
	TaskKey           string           `json:"task_key,omitempty"`
	PartKey           string           `json:"part_key,omitempty"`
	PlanVersion       int              `json:"plan_version"`
	RequestID         int64            `json:"request_id,omitempty"`
	LetterID          int64            `json:"letter_id,omitempty"`
	Risk              deskkit.RiskTier `json:"risk"`
	Paths             []string         `json:"paths,omitempty"`
	DiffLOC           int              `json:"diff_loc"`
	Tainted           bool             `json:"tainted"`
	HasOpenA1         bool             `json:"has_open_a1,omitempty"`
	HasOpenL1         bool             `json:"has_open_l1,omitempty"`
	CoordinatorActor  bool             `json:"coordinator_actor,omitempty"`
	SourceUntrusted   bool             `json:"source_untrusted,omitempty"`
	Answer            string           `json:"answer,omitempty"`
	AnswerValid       *bool            `json:"answer_valid,omitempty"`
	PreflightWarnings int              `json:"preflight_warnings"`
	PreflightFailed   bool             `json:"preflight_failed,omitempty"`
	EvaluatorPassed   *bool            `json:"evaluator_passed,omitempty"`
	TreeSHAMatched    *bool            `json:"tree_sha_matched,omitempty"`
	TestGuardPassed   *bool            `json:"test_guard_passed,omitempty"`
	ReflexionPassed   *bool            `json:"reflexion_passed,omitempty"`
	ErosionPassed     *bool            `json:"erosion_passed,omitempty"`
	MergeChecksPassed *bool            `json:"merge_checks_passed,omitempty"`
	DirtyPaths        []string         `json:"dirty_paths,omitempty"`
}
type AutonomyGateSnapshot struct {
	AutonomyGateInput
	ControlLevel   string   `json:"control_level"`
	Mode           string   `json:"autonomy_mode"`
	AuditSamplePct int      `json:"audit_sample_pct"`
	AuditBucket    int      `json:"audit_bucket"`
	AuditSampled   bool     `json:"audit_sampled"`
	Blockers       []string `json:"blockers,omitempty"`
}
type AutonomyDecision struct {
	Allowed      bool                 `json:"allowed"`
	AuditSampled bool                 `json:"audit_sampled"`
	AuditBucket  int                  `json:"audit_bucket"`
	Reason       string               `json:"reason"`
	Blockers     []string             `json:"blockers,omitempty"`
	GateSnapshot AutonomyGateSnapshot `json:"gate_snapshot"`
}

const (
	RiskLow                   = deskkit.RiskLow
	RiskMedium                = deskkit.RiskMedium
	AutonomyMaxAutoLOC        = 350
	AutonomyAuditSampleReason = "Выборочный аудит (антидрейф)"
)

func IsProtectedPerimeterPath(raw string) bool { return riskpath.Protected(raw) }
func AutonomyAuditBucket(taskID string, planVersion int) int {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", strings.TrimSpace(taskID), planVersion)))
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}
func ShouldAutonomyAuditSample(taskID string, planVersion, auditSamplePct, diffLOC int) (bool, int, string) {
	b := AutonomyAuditBucket(taskID, planVersion)
	if diffLOC > AutonomyMaxAutoLOC || (auditSamplePct > 0 && b < auditSamplePct) {
		return true, b, AutonomyAuditSampleReason
	}
	return false, b, ""
}

func effectiveControlLevel(cfg AutonomySettings) (string, bool) {
	if strings.TrimSpace(cfg.ControlLevel) != "" {
		return NormalizeControlLevel(cfg.ControlLevel)
	}
	if strings.TrimSpace(cfg.AutonomyMode) != "" {
		return NormalizeControlLevel(cfg.AutonomyMode)
	}
	return "", false
}

// EvaluateControlGate is the canonical alias for EvaluateAutonomyGate.
func EvaluateControlGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	return EvaluateAutonomyGate(cfg, in)
}

func EvaluateAutonomyGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	in.ItemKind = strings.ToLower(strings.TrimSpace(in.ItemKind))
	in.Paths = riskpath.Normalize(in.Paths)
	stage, stageOK := deskkit.NormalizeGateStage(in.Stage)
	if stageOK {
		in.Stage = stage
	} else {
		in.Stage = strings.ToUpper(strings.TrimSpace(in.Stage))
	}
	ctrlLevel, levelOK := effectiveControlLevel(cfg)
	legacyMode := ControlLevelToLegacyMode(ctrlLevel)
	if !levelOK {
		legacyMode = cfg.AutonomyMode
	}
	bucket := AutonomyAuditBucket(in.TaskID, in.PlanVersion)
	snap := AutonomyGateSnapshot{
		AutonomyGateInput: in,
		ControlLevel:      ctrlLevel,
		Mode:              legacyMode,
		AuditSamplePct:    cfg.AuditSamplePct,
		AuditBucket:       bucket,
	}
	if !levelOK || ctrlLevel == ControlLevelA0 {
		snap.Blockers = []string{"Уровень контроля A0: требуется подтверждение оператора"}
		return AutonomyDecision{AuditBucket: bucket, Reason: snap.Blockers[0], Blockers: snap.Blockers, GateSnapshot: snap}
	}
	if blockers := collectAutonomyBlockers(ctrlLevel, in, stageOK); len(blockers) > 0 {
		snap.Blockers = blockers
		return AutonomyDecision{AuditBucket: bucket, Reason: strings.Join(blockers, "; "), Blockers: blockers, GateSnapshot: snap}
	}
	sampleDiffLOC := in.DiffLOC
	if ControlLevelRank(ctrlLevel) >= ControlLevelRank(ControlLevelA3) {
		sampleDiffLOC = 0
	}
	if sampled, b, reason := ShouldAutonomyAuditSample(in.TaskID, in.PlanVersion, cfg.AuditSamplePct, sampleDiffLOC); sampled {
		snap.AuditSampled, snap.Blockers = true, []string{reason}
		return AutonomyDecision{AuditSampled: true, AuditBucket: b, Reason: reason, Blockers: snap.Blockers, GateSnapshot: snap}
	}
	return AutonomyDecision{Allowed: true, AuditBucket: bucket, Reason: "Принято автоматически (100% зелёные гейты)", GateSnapshot: snap}
}

// EvaluateAutonomyGateWithHedwig evaluates the autonomy gate and enforces fail-closed Anti-Rubber-Stamp protection.
func EvaluateAutonomyGateWithHedwig(cfg AutonomySettings, in AutonomyGateInput, sig HedwigSignals, touchedPaths []string) (AutonomyDecision, AntiRubberStampCheck) {
	dec := EvaluateAutonomyGate(cfg, in)
	paths := make([]string, 0, len(in.Paths)+len(touchedPaths))
	paths = append(paths, in.Paths...)
	paths = append(paths, touchedPaths...)

	gate := dec.GateSnapshot.Stage
	if strings.EqualFold(strings.TrimSpace(in.ItemKind), "critical") {
		gate = "A3"
	}
	check := EvaluateAntiRubberStamp(sig, string(in.Risk), gate, paths)
	if dec.Allowed && check.BlockAutoDelegation {
		blocker := AntiRubberStampGuardReasonCode
		if check.PromptReason != "" {
			blocker = fmt.Sprintf("%s: %s", AntiRubberStampGuardReasonCode, check.PromptReason)
		}
		dec.Allowed = false
		dec.Reason = blocker
		dec.Blockers = append(dec.Blockers, blocker)
		dec.GateSnapshot.Blockers = append(dec.GateSnapshot.Blockers, blocker)
	}
	return dec, check
}

func collectAutonomyBlockers(ctrlLevel string, in AutonomyGateInput, stageOK bool) []string {
	var b, perim []string
	add := func(cond bool, msg string) {
		if cond {
			b = append(b, msg)
		}
	}
	allowA3 := ControlLevelRank(ctrlLevel) >= ControlLevelRank(ControlLevelA3)
	add(!stageOK || in.Stage == "A0", "Неизвестная или недопустимая стадия: fail-closed эскалация")
	if !allowA3 {
		add(in.Stage == "A3" || in.ItemKind == "critical", "Гейт A3 (критические изменения) доступен с уровня контроля A3")
		add(in.Tainted, "Активен IFC taint")
		add(in.SourceUntrusted, "Недоверенный источник (integrity=untrusted) требует решения оператора")
		for _, p := range in.Paths {
			if IsProtectedPerimeterPath(p) {
				perim = append(perim, p)
			}
		}
		add(len(perim) > 0, "Затронут защищённый периметр: "+strings.Join(perim, ", "))
		add(in.Risk != RiskLow && in.Risk != RiskMedium, "Риск high или не классифицирован")
	}

	isA1Kind := in.ItemKind == "ask" || in.ItemKind == "proposal"
	switch {
	case in.Stage == "A1" || isA1Kind:
		add(in.Stage != "A1", "Уточнения и предложения допускаются только через гейт A1")
		add(ControlLevelRank(ctrlLevel) < ControlLevelRank(ControlLevelA1), "Делегирование A1 доступно с уровня контроля A1")
		add(in.ItemKind != "proposal" && !in.CoordinatorActor, "Делегирование A1 разрешено только Агенту-Координатору (fail-closed)")
		add(!allowA3 && in.Risk != RiskLow, "Делегирование A1 допускается только при risk=low")
		if in.ItemKind == "ask" {
			add(strings.TrimSpace(in.Answer) == "", "Для A1-ответа требуется непустой выбранный вариант")
			add(in.AnswerValid != nil && !*in.AnswerValid, "Выбранный вариант ответа не совпадает с вариантами вопроса")
		}
		if in.ItemKind == "proposal" {
			add(in.PreflightFailed || (!allowA3 && in.PreflightWarnings > 0), "Предупреждения или ошибки Plan Preflight")
		}
	case in.Stage == "A3" || in.ItemKind == "critical":
		add(!allowA3, "Делегирование A3 доступно с уровня контроля A3")
		add(in.PreflightFailed, "Ошибки Plan Preflight")
		if in.ItemKind == "submit" {
			appendA0CheckBlockers(&b, in)
		}
	case in.Stage == "A2":
		add(ControlLevelRank(ctrlLevel) < ControlLevelRank(ControlLevelA2), "Делегирование A2 доступно с уровня контроля A2")
		add(in.HasOpenA1 || in.HasOpenL1, "Открыт A1/A3-блокер задачи")
		add(in.PreflightFailed || (!allowA3 && in.PreflightWarnings > 0), "Предупреждения или ошибки Plan Preflight")
		if in.ItemKind == "submit" {
			appendA0CheckBlockers(&b, in)
		}
	case in.Stage == "A4":
		add(ctrlLevel != ControlLevelA4, "Автослияние A4 доступно только на уровне контроля A4")
		add(in.HasOpenA1 || in.HasOpenL1, "Открыт A1/A3-блокер задачи")
		add(in.PreflightFailed || (!allowA3 && in.PreflightWarnings > 0), "Предупреждения или ошибки Plan Preflight")
		appendA0CheckBlockers(&b, in)
		add(in.MergeChecksPassed == nil || !*in.MergeChecksPassed, "Отсутствуют или не пройдены проверки слияния A4")
		add(len(in.DirtyPaths) > 0, "Целевая ветка содержит dirtyPaths: "+strings.Join(in.DirtyPaths, ", "))
	}
	return b
}

func appendA0CheckBlockers(b *[]string, in AutonomyGateInput) {
	add := func(cond bool, msg string) {
		if cond {
			*b = append(*b, msg)
		}
	}
	add(in.EvaluatorPassed == nil || !*in.EvaluatorPassed, "Отсутствует или не пройден A0 Evaluator / ScenarioEvidence")
	add(in.TreeSHAMatched == nil || !*in.TreeSHAMatched, "Отсутствует или не совпадает tree_sha в ScenarioEvidence")
	add(in.TestGuardPassed == nil || !*in.TestGuardPassed, "Отсутствует или не пройден A0 test-guard")
	add(in.ReflexionPassed == nil || !*in.ReflexionPassed, "Отсутствует или не пройдена проверка A0 reflexion")
	add(in.ErosionPassed == nil || !*in.ErosionPassed, "Отсутствует или не пройдена проверка A0 erosion")
}
