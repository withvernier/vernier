package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultMaxMutants caps generated mutants per evaluation to keep the gate bounded.
	DefaultMaxMutants   = 16
	maxPerMutantTimeout = 30 * time.Second
	minPerMutantTimeout = 5 * time.Second
)

// MutationKind classifies a single deterministic AST mutation operator.
type MutationKind string

const (
	MutationRelOp    MutationKind = "rel_op"
	MutationBoolOp   MutationKind = "bool_op"
	MutationBoolLit  MutationKind = "bool_lit"
	MutationBoundary MutationKind = "boundary"
)

// MutationStatus classifies the outcome of executing tests against one mutant.
type MutationStatus string

const (
	MutationKilled   MutationStatus = "killed"
	MutationSurvived MutationStatus = "survived"
	MutationError    MutationStatus = "error"
	MutationTimeout  MutationStatus = "timeout"
)

// MutationFinding records one applied mutant and its verification outcome.
type MutationFinding struct {
	File     string         `json:"file,omitempty"`
	Line     int            `json:"line,omitempty"`
	Kind     MutationKind   `json:"kind,omitempty"`
	Original string         `json:"original,omitempty"`
	Mutated  string         `json:"mutated,omitempty"`
	Status   MutationStatus `json:"status,omitempty"`
}

// MutationSummary aggregates diff-scoped mutation testing results.
type MutationSummary struct {
	Enabled          bool              `json:"enabled,omitempty"`
	BaseRef          string            `json:"base_ref,omitempty"`
	MutantsGenerated int               `json:"mutants_generated,omitempty"`
	MutantsTotal     int               `json:"mutants_total,omitempty"`
	MutantsKilled    int               `json:"mutants_killed,omitempty"`
	MutantsSurvived  int               `json:"mutants_survived,omitempty"`
	MutantsTimedOut  int               `json:"mutants_timed_out,omitempty"`
	MutantsErrored   int               `json:"mutants_errored,omitempty"`
	MutantsSkipped   int               `json:"mutants_skipped,omitempty"`
	MutationScore    float64           `json:"mutation_score,omitempty"`
	Incomplete       bool              `json:"incomplete,omitempty"`
	FailureReason    string            `json:"failure_reason,omitempty"`
	Findings         []MutationFinding `json:"findings,omitempty"`
}

func validateMutationRequest(req Request) error {
	if !req.Mutate {
		return nil
	}
	if req.MaxMutants < 0 {
		return fmt.Errorf("eval: max_mutants must be >= 0, got %d", req.MaxMutants)
	}
	if req.MinMutationScore < 0 || req.MinMutationScore > 1 {
		return fmt.Errorf("eval: min_mutation_score must be in [0, 1], got %v", req.MinMutationScore)
	}
	baseRef := strings.TrimSpace(req.MutateBaseRef)
	if baseRef != "" && (strings.HasPrefix(baseRef, "-") || strings.ContainsAny(baseRef, "\x00\r\n")) {
		return fmt.Errorf("eval: invalid mutate base git ref %q", baseRef)
	}
	return nil
}

func runDiffScopedMutations(
	ctx context.Context,
	repoRoot, slotDir, ref, commitSHA string,
	plan bootstrapPlan,
	req Request,
	commands, cmdEnv []string,
	timeout time.Duration,
) (*MutationSummary, error) {
	baseRef := strings.TrimSpace(req.MutateBaseRef)
	if baseRef == "" {
		if ref == "" || ref == "HEAD" {
			baseRef = "HEAD~1"
		} else {
			baseRef = commitSHA + "~1"
		}
	}
	gitCtx := context.WithoutCancel(ctx)
	baseSHA, err := gitOutput(gitCtx, repoRoot, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("eval: resolve mutate base commit for %q: %w", baseRef, err)
	}

	maxMutants := req.MaxMutants
	if maxMutants <= 0 {
		maxMutants = DefaultMaxMutants
	}

	changedLines, err := diffChangedGoLines(gitCtx, repoRoot, baseSHA, commitSHA)
	if err != nil {
		return nil, err
	}
	mutants, err := generateDiffMutants(slotDir, changedLines, maxMutants)
	if err != nil {
		return nil, err
	}
	if len(mutants) == 0 {
		return &MutationSummary{Enabled: true, BaseRef: baseRef, MutationScore: 1.0}, nil
	}

	if ctx.Err() == nil {
		mutBoot, err := plan.prepare(ctx, "", slotDir)
		if err != nil {
			return nil, err
		}
		defer mutBoot.clean()
	}

	perMutant := computeMutantTimeout(timeout)
	return runMutants(ctx, mutants, baseRef, func(runCtx context.Context, m astMutant) (MutationFinding, error) {
		return runSingleMutant(runCtx, slotDir, cmdEnv, commands, perMutant, m)
	})
}

func runMutants(
	ctx context.Context,
	mutants []astMutant,
	baseRef string,
	runOne func(context.Context, astMutant) (MutationFinding, error),
) (*MutationSummary, error) {
	summary := &MutationSummary{
		Enabled:          true,
		BaseRef:          baseRef,
		MutantsGenerated: len(mutants),
	}
	if len(mutants) == 0 {
		summary.MutationScore = 1.0
		return summary, nil
	}

	summary.Findings = make([]MutationFinding, 0, len(mutants))
	for i, m := range mutants {
		if ctxErr := ctx.Err(); ctxErr != nil {
			summary.MutantsSkipped = len(mutants) - i
			summary.Incomplete = true
			if summary.FailureReason == "" {
				summary.FailureReason = mutationContextFailureReason(ctxErr)
			}
			break
		}
		finding, runErr := runOne(ctx, m)
		if runErr != nil {
			return nil, runErr
		}
		summary.MutantsTotal++
		switch finding.Status {
		case MutationKilled:
			summary.MutantsKilled++
		case MutationSurvived:
			summary.MutantsSurvived++
		case MutationTimeout:
			summary.MutantsTimedOut++
		default:
			summary.MutantsErrored++
		}
		summary.Findings = append(summary.Findings, finding)
		if ctxErr := ctx.Err(); ctxErr != nil {
			summary.Incomplete = true
			if summary.FailureReason == "" {
				summary.FailureReason = mutationContextFailureReason(ctxErr)
			}
		}
	}

	finalizeMutationSummary(summary)
	return summary, nil
}

func applyMutationGateOutcome(passed bool, summary *MutationSummary, minScore float64) bool {
	if summary == nil || !summary.Enabled {
		return passed
	}
	if summary.Incomplete {
		passed = false
	}
	if minScore > 0 && summary.MutationScore < minScore {
		passed = false
		if summary.FailureReason == "" {
			summary.FailureReason = fmt.Sprintf(
				"mutation_score %.2f ниже порога %.2f",
				summary.MutationScore, minScore,
			)
		}
	}
	return passed
}

func finalizeMutationSummary(summary *MutationSummary) {
	if summary.MutantsTimedOut > 0 || summary.MutantsSkipped > 0 {
		summary.Incomplete = true
		if summary.FailureReason == "" {
			summary.FailureReason = incompleteMutationReason(summary)
		}
	}
	if summary.MutantsGenerated == 0 {
		summary.MutationScore = 1.0
		return
	}
	denom := summary.MutantsKilled + summary.MutantsSurvived + summary.MutantsTimedOut + summary.MutantsSkipped
	if denom > 0 {
		summary.MutationScore = float64(summary.MutantsKilled) / float64(denom)
		return
	}
	summary.MutationScore = 0.0
	summary.Incomplete = true
	if summary.FailureReason == "" {
		summary.FailureReason = "все мутанты завершились ошибкой сборки или окружения"
	}
}

func mutationContextFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "истёк общий тайм-аут мутационного тестирования"
	case errors.Is(err, context.Canceled):
		return "мутационное тестирование прервано отменой контекста"
	default:
		return fmt.Sprintf("мутационное тестирование прервано: %v", err)
	}
}

func incompleteMutationReason(summary *MutationSummary) string {
	switch {
	case summary.MutantsTimedOut > 0 && summary.MutantsSkipped > 0:
		return fmt.Sprintf("мутационное тестирование не завершено полностью (timed_out=%d, skipped=%d)", summary.MutantsTimedOut, summary.MutantsSkipped)
	case summary.MutantsTimedOut > 0:
		return fmt.Sprintf("часть мутантов превысила тайм-аут (%d из %d)", summary.MutantsTimedOut, summary.MutantsGenerated)
	default:
		return fmt.Sprintf("часть мутантов пропущена (%d из %d)", summary.MutantsSkipped, summary.MutantsGenerated)
	}
}

func computeMutantTimeout(total time.Duration) time.Duration {
	if total <= 0 {
		total = DefaultTimeout
	}
	per := min(total/4, maxPerMutantTimeout)
	if per < minPerMutantTimeout {
		per = min(total, minPerMutantTimeout)
	}
	return per
}

func diffChangedGoLines(ctx context.Context, repoRoot, baseSHA, headSHA string) (map[string]map[int]bool, error) {
	raw, err := gitRaw(ctx, repoRoot, "diff", "-U0", "--no-renames", baseSHA, headSHA, "--", "*.go")
	if err != nil {
		return nil, fmt.Errorf("eval: git diff for mutation targets: %w", err)
	}
	return parseUnifiedDiffAddedLines(raw), nil
}

func runSingleMutant(ctx context.Context, slotDir string, cmdEnv, commands []string, perMutantTimeout time.Duration, m astMutant) (finding MutationFinding, retErr error) {
	finding = MutationFinding{File: m.File, Line: m.Line, Kind: m.Kind, Original: m.Original, Mutated: m.Mutated}
	absPath := filepath.Join(slotDir, filepath.FromSlash(m.File))
	info, err := os.Stat(absPath)
	if err != nil {
		return MutationFinding{}, fmt.Errorf("eval: stat mutant target %q: %w", m.File, err)
	}
	origBytes, err := os.ReadFile(absPath)
	if err != nil {
		return MutationFinding{}, fmt.Errorf("eval: read mutant target %q: %w", m.File, err)
	}
	mutatedBytes, ok := applyByteMutation(origBytes, m)
	if !ok {
		finding.Status = MutationError
		return finding, nil
	}

	perm := info.Mode().Perm()
	if err := os.WriteFile(absPath, mutatedBytes, perm); err != nil {
		return MutationFinding{}, fmt.Errorf("eval: write mutant %q: %w", m.File, err)
	}
	defer func() {
		if restoreErr := os.WriteFile(absPath, origBytes, perm); restoreErr != nil && retErr == nil {
			retErr = fmt.Errorf("eval: restore mutant target %q: %w", m.File, restoreErr)
		}
	}()

	mutCtx, cancel := context.WithTimeout(ctx, perMutantTimeout)
	defer cancel()
	for _, cmdStr := range commands {
		res := runSingleCommand(mutCtx, slotDir, cmdEnv, cmdStr)
		if !res.Passed {
			finding.Status = classifyMutantFailure(res, mutCtx.Err())
			return finding, nil
		}
	}
	finding.Status = MutationSurvived
	return finding, nil
}

func classifyMutantFailure(res CheckResult, ctxErr error) MutationStatus {
	if res.FailureKind == FailureTimeout || errors.Is(ctxErr, context.DeadlineExceeded) {
		return MutationTimeout
	}
	if isMutantBuildError(res) {
		return MutationError
	}
	return MutationKilled
}

var buildErrorNeedles = []string{`"action":"build-fail"`, `"failedbuild":`, "invalid operation:", "mismatched types", "declared and not used", "cannot use "}

func isMutantBuildError(res CheckResult) bool {
	if res.FailureKind == FailureInfra {
		return true
	}
	if res.FactsV1 != nil && res.FactsV1.TestsFailed > 0 {
		return false
	}
	if looksLikeBuildError(res.Output) {
		return true
	}
	lower := strings.ToLower(res.Output)
	for _, needle := range buildErrorNeedles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
