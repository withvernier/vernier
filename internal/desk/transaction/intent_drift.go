package transaction

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const (
	defaultIntentHistoryLimit   = 200
	defaultIntentHistoryTimeout = 1 * time.Second
)

// IntentDriftQuery configures a read-only Intent Drift advisory lookup over
// Desk's bounded project history.
type IntentDriftQuery struct {
	ProjectKey       string
	RepoKey          string
	RepoPath         string
	TaskPrefix       string
	ExcludeTaskID    string
	Rows             []Criteria
	ExistingWarnings []openspec.PlanPreflightWarning
	RowLimit         int
	Timeout          time.Duration
}

// IntentDriftEvaluation holds structured advisories and their preflight warning
// projection. Degraded is true when historical records could not be read.
type IntentDriftEvaluation struct {
	Advisories []planning.IntentDriftAdvisory
	Warnings   []openspec.PlanPreflightWarning
	Degraded   bool
}

// EvaluateIntentDrift reads bounded repository history on a separate pool
// connection so timeouts never poison the caller's write transaction.
func (s *Services) EvaluateIntentDrift(
	ctx context.Context,
	repoKey string,
	excludeTaskID string,
	rows []Criteria,
	existing []openspec.PlanPreflightWarning,
) IntentDriftEvaluation {
	if s == nil || s.DB == nil || len(rows) == 0 {
		return IntentDriftEvaluation{}
	}
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		repoKey = strings.TrimSpace(s.Project)
	}
	if repoKey == "" {
		return IntentDriftEvaluation{}
	}
	repoPath := ""
	if repo, ok := s.Repos[repoKey]; ok {
		repoPath = strings.TrimSpace(repo.Path)
	}
	taskPrefix := ""
	if repoPath != "" {
		taskPrefix = reviewpolicy.LoadRepoPolicy(repoPath).EffectiveTaskPrefix()
	} else if s.BranchResolver != nil {
		taskPrefix = s.LoadActivePolicy().EffectiveTaskPrefix()
	}
	return EvaluateIntentDriftFromPool(ctx, s.DB, IntentDriftQuery{
		ProjectKey:       strings.TrimSpace(s.Project),
		RepoKey:          repoKey,
		RepoPath:         repoPath,
		TaskPrefix:       taskPrefix,
		ExcludeTaskID:    excludeTaskID,
		Rows:             rows,
		ExistingWarnings: existing,
	})
}

// EvaluateIntentDriftFromPool queries bounded Desk history with a short timeout
// and computes shared Intent Drift advisories without failing open callers.
func EvaluateIntentDriftFromPool(ctx context.Context, db *pgxpool.Pool, req IntentDriftQuery) IntentDriftEvaluation {
	repoKey := strings.TrimSpace(req.RepoKey)
	if db == nil || repoKey == "" || len(req.Rows) == 0 {
		return IntentDriftEvaluation{}
	}
	projectKey := strings.TrimSpace(req.ProjectKey)
	if projectKey == "" {
		projectKey = repoKey
	}
	rowLimit := req.RowLimit
	if rowLimit <= 0 || rowLimit > defaultIntentHistoryLimit {
		rowLimit = defaultIntentHistoryLimit
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultIntentHistoryTimeout
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	hCtx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	rows, err := dbgen.New(db).IntentHistoryListSamples(hCtx, dbgen.IntentHistoryListSamplesParams{
		ProjectKey:    projectKey,
		TaskPrefix:    strings.TrimSpace(req.TaskPrefix),
		Repo:          repoKey,
		ExcludeTaskID: sanitizedUUID(req.ExcludeTaskID),
		RowLimit:      int32(rowLimit),
	})
	if err != nil {
		return IntentDriftEvaluation{Degraded: true}
	}
	if len(rows) == 0 {
		return IntentDriftEvaluation{}
	}

	var arch openspec.Architecture
	if repoPath := strings.TrimSpace(req.RepoPath); repoPath != "" {
		if loaded, loadErr := openspec.LoadArchitecture(repoPath); loadErr == nil {
			arch = loaded
		}
	}
	componentChecks := loadComponentApprovedChecks(repoKey, req.RepoPath, arch)
	advisories := planning.EvaluateIntentDrift(planning.IntentDriftInput{
		Rows:             req.Rows,
		History:          convertIntentHistoryRows(rows),
		Architecture:     arch,
		ExistingWarnings: req.ExistingWarnings,
		ComponentChecks:  componentChecks,
	})
	return IntentDriftEvaluation{
		Advisories: advisories,
		Warnings:   planning.IntentDriftPreflightWarnings(advisories),
	}
}

func (w Work) evaluateIntentDriftWarnings(
	repoKey string,
	excludeTaskID string,
	rows []Criteria,
	existing []openspec.PlanPreflightWarning,
) []openspec.PlanPreflightWarning {
	if w.Services == nil || len(rows) == 0 {
		return nil
	}
	return w.Services.EvaluateIntentDrift(w.Context, repoKey, excludeTaskID, rows, existing).Warnings
}

func convertIntentHistoryRows(rows []dbgen.IntentHistoryListSamplesRow) []planning.IntentHistorySample {
	out := make([]planning.IntentHistorySample, len(rows))
	for i, r := range rows {
		out[i] = planning.IntentHistorySample{
			TaskID:                    r.TaskID,
			PlanRev:                   int(r.PlanRev),
			Part:                      r.Part,
			PreviousPlanRev:           int(r.PreviousPlanRev),
			PlanVerdict:               r.PlanVerdict,
			PlannedPaths:              r.PlannedPaths,
			AddedPaths:                r.AddedPaths,
			RequiredCheckCount:        int(r.RequiredCheckCount),
			PrimaryRunCount:           int(r.PrimaryRunCount),
			TelemetryRunCount:         int(r.TelemetryRunCount),
			TokensIn:                  r.TokensIn,
			TokensOut:                 r.TokensOut,
			DurationMs:                r.DurationMs,
			ResultCount:               int(r.ResultCount),
			ResultApprovals:           int(r.ResultApprovals),
			ResultReturns:             int(r.ResultReturns),
			EvaluatorFailureCount:     int(r.EvaluatorFailureCount),
			CorroboratedFrictionCount: int(r.CorroboratedFrictionCount),
		}
	}
	return out
}

func loadComponentApprovedChecks(repoKey, repoPath string, arch openspec.Architecture) map[string][]string {
	if len(arch.Components) == 0 || strings.TrimSpace(repoKey) == "" {
		return nil
	}
	checks, err := merge.ApprovedChecks(gitcheck.Repository{Key: repoKey, Path: strings.TrimSpace(repoPath)})
	if err != nil || len(checks) == 0 {
		return nil
	}
	byComp := make(map[string][]string)
	for name, check := range checks {
		if check.Holdout || check.Canary || len(check.Paths) == 0 {
			continue
		}
		for _, comp := range arch.Components {
			if len(comp.Code) > 0 && check.MatchesPaths(comp.Code) {
				byComp[comp.ID] = append(byComp[comp.ID], name)
			}
		}
	}
	for id := range byComp {
		slices.Sort(byComp[id])
		byComp[id] = slices.Compact(byComp[id])
	}
	return byComp
}

func sanitizedUUID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) != 36 {
		return ""
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return ""
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return ""
		}
	}
	return s
}
