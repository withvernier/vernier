package observability

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

// TokenWasteBreakdown reports token usage and waste indicators for a telemetry window.
type TokenWasteBreakdown struct {
	TokenCacheUsage
	Runs              int64                  `json:"runs"`
	TokensOut         int64                  `json:"tokens_out"`
	RunsWithWaste     int64                  `json:"runs_with_waste"`
	TokensOnWasteRuns int64                  `json:"tokens_on_waste_runs"`
	WasteRunShare     float64                `json:"waste_run_share"`
	WasteTokenShare   float64                `json:"waste_token_share" doc:"Fraction of all input and output tokens consumed by runs with at least one waste indicator"`
	Coverage          float64                `json:"coverage" doc:"Fraction of telemetry rows with a nonempty ledger object"`
	AutoCompactions   int64                  `json:"auto_compactions"`
	BySkillSHA        []SkillTokenCacheUsage `json:"by_skill_sha"`
	TopWasteReasons   []TokenWasteReason     `json:"top_waste_reasons"`
}

// TokenCacheUsage uses input tokens as the denominator for both cache metrics.
type TokenCacheUsage struct {
	TokensIn            int64   `json:"tokens_in"`
	CachedTokens        int64   `json:"cached_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheHitRatio       float64 `json:"cache_hit_ratio"`
	UncachedInputShare  float64 `json:"uncached_input_share"`
}

// SkillTokenCacheUsage groups usage by the recorded skill SHA, including the empty SHA.
type SkillTokenCacheUsage struct {
	SkillSHA string `json:"skill_sha"`
	TokenCacheUsage
}

// TokenWasteReason counts flagged runs reporting this code from the given ledger field.
type TokenWasteReason struct {
	Source string `json:"source"`
	Code   string `json:"code"`
	Runs   int64  `json:"runs"`
}

const tokenWasteTelemetry = `
SELECT tokens_in, tokens_out, cached_tokens, cache_creation_tokens, skill_sha, status,
       NULLIF(ledger, '{}'::jsonb)
FROM run_telemetry
WHERE created_at >= $1::timestamptz AND created_at <= $2::timestamptz`

func loadTokenWasteBreakdown(ctx context.Context, db dbgen.DBTX, since, until time.Time) (*TokenWasteBreakdown, error) {
	rows, err := db.Query(ctx, tokenWasteTelemetry, since, until)
	if err != nil {
		return nil, fmt.Errorf("query token waste telemetry: %w", err)
	}
	defer rows.Close()
	var totals tokenWasteTotals
	for rows.Next() {
		var run tokenWasteRun
		if err := rows.Scan(&run.tokensIn, &run.tokensOut, &run.cachedTokens, &run.cacheCreationTokens,
			&run.skillSHA, &run.status, &run.ledger); err != nil {
			return nil, fmt.Errorf("scan token waste telemetry: %w", err)
		}
		totals.add(run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read token waste telemetry: %w", err)
	}
	return totals.breakdown(), nil
}

type tokenWasteRun struct {
	tokensIn, tokensOut, cachedTokens, cacheCreationTokens int64
	skillSHA, status                                       string
	ledger                                                 []byte
}

type tokenWasteLedger struct {
	ToolErrorsTotal int64            `json:"tool_errors_total"`
	DeniedActions   int64            `json:"denied_actions"`
	DenyReasons     map[string]int64 `json:"deny_reasons"`
	EditFailLoops   int64            `json:"edit_fail_loops"`
	AutoCompactions int64            `json:"auto_compactions"`
	RotAborted      bool             `json:"rot_aborted"`
	Rot             struct {
		Code           string `json:"code"`
		IdenticalLoops int64  `json:"identical_loops"`
	} `json:"rot"`
}

func (l tokenWasteLedger) signalsWaste() bool {
	return l.RotAborted || l.EditFailLoops > 0 || l.Rot.IdenticalLoops > 0 ||
		l.ToolErrorsTotal > 0 || l.DeniedActions > 0
}

type tokenWasteReasonKey struct{ source, code string }

type tokenWasteTotals struct {
	report     TokenWasteBreakdown
	ledgerRows int64
	bySkill    map[string]TokenCacheUsage
	reasons    map[tokenWasteReasonKey]int64
}

func (t *tokenWasteTotals) add(run tokenWasteRun) {
	if t.bySkill == nil {
		t.bySkill = make(map[string]TokenCacheUsage)
		t.reasons = make(map[tokenWasteReasonKey]int64)
	}
	t.report.Runs++
	t.report.TokensOut += run.tokensOut
	t.report.TokenCacheUsage.add(run)
	skill := strings.TrimSpace(run.skillSHA)
	usage := t.bySkill[skill]
	usage.add(run)
	t.bySkill[skill] = usage

	var ledger tokenWasteLedger
	if len(run.ledger) > 0 {
		t.ledgerRows++
		if err := json.Unmarshal(run.ledger, &ledger); err != nil {
			// The ledger object is present even when its fields cannot be decoded.
			ledger = tokenWasteLedger{}
		}
	}
	t.report.AutoCompactions += max(0, ledger.AutoCompactions)
	if !ledger.signalsWaste() && run.status != "failed" && run.status != "stopped" {
		return
	}
	// Several indicators can describe the same run. Count its input and output once.
	t.report.RunsWithWaste++
	t.report.TokensOnWasteRuns += run.tokensIn + run.tokensOut
	if code := strings.TrimSpace(ledger.Rot.Code); code != "" {
		t.reasons[tokenWasteReasonKey{"rot.code", code}]++
	}
	for code, count := range ledger.DenyReasons {
		if strings.TrimSpace(code) != "" && count > 0 {
			t.reasons[tokenWasteReasonKey{"deny_reasons", code}]++
		}
	}
}

func (usage *TokenCacheUsage) add(run tokenWasteRun) {
	usage.TokensIn += run.tokensIn
	usage.CachedTokens += run.cachedTokens
	usage.CacheCreationTokens += run.cacheCreationTokens
}

func (usage *TokenCacheUsage) setRatios() {
	// Legacy telemetry can report more cached tokens than input tokens. Keep the
	// observed hit ratio and floor the estimate of uncached input at zero.
	usage.CacheHitRatio = tokenWasteRatio(usage.CachedTokens, usage.TokensIn)
	usage.UncachedInputShare = tokenWasteRatio(max(0, usage.TokensIn-usage.CachedTokens), usage.TokensIn)
}

func (t *tokenWasteTotals) breakdown() *TokenWasteBreakdown {
	if t.report.Runs == 0 {
		return nil
	}
	r := t.report
	r.setRatios()
	r.Coverage = tokenWasteRatio(t.ledgerRows, r.Runs)
	r.WasteRunShare = tokenWasteRatio(r.RunsWithWaste, r.Runs)
	r.WasteTokenShare = tokenWasteRatio(r.TokensOnWasteRuns, r.TokensIn+r.TokensOut)
	r.BySkillSHA = make([]SkillTokenCacheUsage, 0, len(t.bySkill))
	for sha, usage := range t.bySkill {
		usage.setRatios()
		r.BySkillSHA = append(r.BySkillSHA, SkillTokenCacheUsage{SkillSHA: sha, TokenCacheUsage: usage})
	}
	slices.SortFunc(r.BySkillSHA, func(a, b SkillTokenCacheUsage) int { return cmp.Compare(a.SkillSHA, b.SkillSHA) })
	r.TopWasteReasons = topTokenWasteReasons(t.reasons)
	return &r
}

func topTokenWasteReasons(counts map[tokenWasteReasonKey]int64) []TokenWasteReason {
	const limit = 5
	reasons := make([]TokenWasteReason, 0, len(counts))
	for key, count := range counts {
		reasons = append(reasons, TokenWasteReason{Source: key.source, Code: key.code, Runs: count})
	}
	slices.SortFunc(reasons, func(a, b TokenWasteReason) int {
		return cmp.Or(cmp.Compare(b.Runs, a.Runs), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Code, b.Code))
	})
	return reasons[:min(limit, len(reasons))]
}

func tokenWasteRatio(numerator, denominator int64) float64 {
	if denominator == 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}
