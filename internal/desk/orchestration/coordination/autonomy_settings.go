package coordination

import (
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func autonomySettingsFromRow(s dbgen.AutonomyGetSettingsRow) AutonomySettings {
	ctrlLevel, ok := NormalizeControlLevel(s.ControlLevel)
	if !ok {
		ctrlLevel, _ = NormalizeControlLevel(s.AutonomyMode)
	}
	if ctrlLevel == "" {
		ctrlLevel = ControlLevelA0
	}
	autoStage, maxRisk, _ := coord.ControlLevelToAxes(ctrlLevel)
	if norm, valid := coord.NormalizeAutoStage(s.AutoStage); valid {
		autoStage = norm
	}
	if norm, valid := coord.NormalizeAutoRisk(s.MaxAutoRisk); valid {
		maxRisk = norm
	}
	targetMode := coord.MergeTargetMain
	if norm, valid := coord.NormalizeMergeTargetMode(s.MergeTargetMode); valid {
		targetMode = norm
	}
	hedwigPolicy := coord.HedwigPolicyPause
	if norm, valid := coord.NormalizeHedwigPolicy(s.HedwigPolicy); valid {
		hedwigPolicy = norm
	}
	return AutonomySettings{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     ControlLevelToLegacyMode(ctrlLevel),
		AutoStage:        autoStage,
		MaxAutoRisk:      maxRisk,
		MergeTargetMode:  targetMode,
		HedwigPolicy:     hedwigPolicy,
		LeaseUntil:       s.LeaseUntil,
		AuditSamplePct:   int(s.AuditSamplePct),
		MergeVetoSeconds: int(s.MergeVetoSeconds),
		UpdatedAt:        s.UpdatedAt,
	}
}

func resolveAutonomyAxesUpdate(cur AutonomySettings, req CoordinatorAutonomyUpdateRequest) (ctrlLevel, autoStage, maxRisk string, err error) {
	ctrlLevel, autoStage, maxRisk = cur.ControlLevel, cur.AutoStage, cur.MaxAutoRisk
	if req.ControlLevel != nil {
		next, valid := NormalizeControlLevel(*req.ControlLevel)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый control_level (разрешены: a0, a1, a2, a3, a4)")
		}
		ctrlLevel = next
		autoStage, maxRisk, _ = coord.ControlLevelToAxes(ctrlLevel)
	} else if req.AutonomyMode != nil {
		next, valid := NormalizeControlLevel(*req.AutonomyMode)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый autonomy_mode (strict/a0, a1, semi_auto/a2, a3, green_autopilot/a4)")
		}
		ctrlLevel = next
		autoStage, maxRisk, _ = coord.ControlLevelToAxes(ctrlLevel)
	}
	if req.AutoStage != nil {
		next, valid := coord.NormalizeAutoStage(*req.AutoStage)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый auto_stage (разрешены: manual, triage, review, merge)")
		}
		autoStage = next
	}
	if req.MaxAutoRisk != nil {
		next, valid := coord.NormalizeAutoRisk(*req.MaxAutoRisk)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый max_auto_risk (разрешены: low, standard, elevated, all)")
		}
		maxRisk = next
	}
	if req.AutoStage != nil || req.MaxAutoRisk != nil {
		ctrlLevel = coord.AxesToControlLevel(autoStage, maxRisk)
	}
	return ctrlLevel, autoStage, maxRisk, nil
}

func resolveAutonomyUpdateParams(cur dbgen.AutonomyGetSettingsRow, req CoordinatorAutonomyUpdateRequest) (dbgen.AutonomyUpdateSettingsParams, error) {
	base := autonomySettingsFromRow(cur)
	ctrlLevel, autoStage, maxRisk, err := resolveAutonomyAxesUpdate(base, req)
	if err != nil {
		return dbgen.AutonomyUpdateSettingsParams{}, err
	}
	targetMode, hedwigPolicy := base.MergeTargetMode, base.HedwigPolicy
	leaseUntil := base.LeaseUntil
	samplePct, vetoSec := base.AuditSamplePct, base.MergeVetoSeconds
	if req.MergeTargetMode != nil {
		next, valid := coord.NormalizeMergeTargetMode(*req.MergeTargetMode)
		if !valid {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("Недопустимый merge_target_mode (разрешены: main, shift_branch)")
		}
		targetMode = next
	}
	if req.HedwigPolicy != nil {
		next, valid := coord.NormalizeHedwigPolicy(*req.HedwigPolicy)
		if !valid {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("Недопустимый hedwig_policy (разрешены: off, warn, pause)")
		}
		hedwigPolicy = next
	}
	if req.ClearLease {
		leaseUntil = nil
	} else if req.LeaseUntil != nil {
		if req.LeaseUntil.IsZero() {
			leaseUntil = nil
		} else {
			t := req.LeaseUntil.UTC()
			leaseUntil = &t
		}
	}
	if req.AuditSamplePct != nil {
		if samplePct = *req.AuditSamplePct; samplePct < 0 || samplePct > AutonomyAuditSampleMax {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("audit_sample_pct должен быть от 0 до 50")
		}
	}
	if req.MergeVetoSeconds != nil {
		if vetoSec = *req.MergeVetoSeconds; vetoSec < 0 || vetoSec > AutonomyVetoSecondsMax {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("merge_veto_seconds должен быть от 0 до 60")
		}
	}
	return dbgen.AutonomyUpdateSettingsParams{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     ControlLevelToLegacyMode(ctrlLevel),
		AuditSamplePct:   int32(samplePct),
		MergeVetoSeconds: int32(vetoSec),
		AutoStage:        autoStage,
		MaxAutoRisk:      maxRisk,
		MergeTargetMode:  targetMode,
		HedwigPolicy:     hedwigPolicy,
		LeaseUntil:       leaseUntil,
	}, nil
}
