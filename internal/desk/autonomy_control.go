package desk

import (
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

const (
	ControlLevelA0           = "a0"
	ControlLevelA1           = "a1"
	ControlLevelA2           = "a2"
	ControlLevelA4           = "a4"
	AutonomyActorCoordinator = "coordinator:chief"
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

// NormalizeControlLevel normalizes control levels and legacy modes.
func NormalizeControlLevel(raw string) (string, bool) { return coord.NormalizeControlLevel(raw) }
func ValidControlLevel(level string) bool             { return coord.ValidControlLevel(level) }
func ControlLevelToLegacyMode(level string) string    { return coord.ControlLevelToLegacyMode(level) }
func NormalizeGateStage(raw string) (string, bool)    { return coord.NormalizeGateStage(raw) }
func controlLevelRank(level string) int               { return coord.ControlLevelRank(level) }

func EvaluateControlGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	return EvaluateAutonomyGate(cfg, in)
}
func EvaluateAutonomyGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	c := coord.AutonomySettings{ControlLevel: cfg.ControlLevel, AutonomyMode: cfg.AutonomyMode, AuditSamplePct: cfg.AuditSamplePct, MergeVetoSeconds: cfg.MergeVetoSeconds, UpdatedAt: cfg.UpdatedAt}
	v := coord.EvaluateAutonomyGate(c, coord.AutonomyGateInput{Stage: in.Stage, ItemKind: in.ItemKind, TaskID: in.TaskID, TaskKey: in.TaskKey, PartKey: in.PartKey, PlanVersion: in.PlanVersion, RequestID: in.RequestID, LetterID: in.LetterID, Risk: string(in.Risk), Paths: in.Paths, DiffLOC: in.DiffLOC, Tainted: in.Tainted, HasOpenA1: in.HasOpenA1, HasOpenL1: in.HasOpenL1, CoordinatorActor: in.CoordinatorActor, SourceUntrusted: in.SourceUntrusted, Answer: in.Answer, AnswerValid: in.AnswerValid, PreflightWarnings: in.PreflightWarnings, PreflightFailed: in.PreflightFailed, EvaluatorPassed: in.EvaluatorPassed, TreeSHAMatched: in.TreeSHAMatched, TestGuardPassed: in.TestGuardPassed, ReflexionPassed: in.ReflexionPassed, ErosionPassed: in.ErosionPassed, MergeChecksPassed: in.MergeChecksPassed, DirtyPaths: in.DirtyPaths})
	normalized := in
	normalized.Stage = v.GateSnapshot.Stage
	normalized.ItemKind = v.GateSnapshot.ItemKind
	normalized.Paths = v.GateSnapshot.Paths
	return AutonomyDecision{Allowed: v.Allowed, AuditSampled: v.AuditSampled, AuditBucket: v.AuditBucket, Reason: v.Reason, Blockers: v.Blockers, GateSnapshot: AutonomyGateSnapshot{AutonomyGateInput: normalized, ControlLevel: v.GateSnapshot.ControlLevel, Mode: v.GateSnapshot.Mode, AuditSamplePct: v.GateSnapshot.AuditSamplePct, AuditBucket: v.GateSnapshot.AuditBucket, AuditSampled: v.GateSnapshot.AuditSampled, Blockers: v.GateSnapshot.Blockers}}
}
func computeAutonomyCalibration(level string, counts dbgen.AutonomyCalibrationCountsRow) AutonomyCalibrationStats {
	v := coord.ComputeAutonomyCalibration(level, counts)
	return AutonomyCalibrationStats{DelegatedCount: v.DelegatedCount, OverrideCount: v.OverrideCount, OverrideRate: v.OverrideRate, A1FollowedCount: v.A1FollowedCount, A1TotalCount: v.A1TotalCount, SuggestedLevel: v.SuggestedLevel, SuggestionReason: v.SuggestionReason}
}
