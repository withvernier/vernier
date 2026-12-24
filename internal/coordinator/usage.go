package coordinator

import (
	"math"
	"strings"
	"sync"
)

// UsageSnapshot captures deduplicated token, cache, cost, and model totals for a run.
type UsageSnapshot struct {
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CachedTokens        int64   `json:"cached_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	ThinkingTokens      int64   `json:"thinking_tokens,omitempty"`
	StepInputTokens     int64   `json:"step_input_tokens,omitempty"`
	CostUSD             float64 `json:"cost_usd"`
	Model               string  `json:"model,omitempty"`
	EventsCount         int     `json:"events_count"`
	AuthoritativeResult bool    `json:"authoritative_result"`
}

// UsageAccumulator aggregates stream-json token usage across claude, agy, and codex
// without double-counting intermediate assistant turns against cumulative result summaries
// or replayed chunks sharing the same message/turn identifier.
type UsageAccumulator struct {
	mu                  sync.Mutex
	parser              string
	model               string
	prior               UsageSnapshot
	byID                map[string]TokenUsage
	idOrder             []string
	anonSteps           []TokenUsage
	hasCumulative       bool
	cumulative          TokenUsage
	lastStepInputTokens int64
	eventsCount         int
}

// NewUsageAccumulator constructs a thread-safe UsageAccumulator for a parser profile.
func NewUsageAccumulator(parser string) *UsageAccumulator {
	return &UsageAccumulator{
		parser: strings.ToLower(strings.TrimSpace(parser)),
		byID:   make(map[string]TokenUsage),
	}
}

// Observe ingests model and token usage information from a parsed stream event.
func (a *UsageAccumulator) Observe(ev ParsedEvent) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if m := strings.TrimSpace(ev.Model); m != "" {
		a.model = m
	}
	if ev.Usage == nil {
		return
	}
	a.addLocked(*ev.Usage)
}

// Add records a single TokenUsage sample into the current execution segment.
func (a *UsageAccumulator) Add(u TokenUsage) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.addLocked(u)
}

func (a *UsageAccumulator) addLocked(raw TokenUsage) {
	u := sanitizeTokenUsage(raw)
	if u.Model != "" {
		a.model = u.Model
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedTokens == 0 && u.CacheCreationTokens == 0 && u.ThinkingTokens == 0 && u.CostUSD == 0 {
		return
	}
	a.eventsCount++
	if u.Cumulative {
		a.hasCumulative = true
		a.cumulative = mergeCumulativeUsage(a.cumulative, u)
		return
	}
	if id := strings.TrimSpace(u.MessageID); id != "" {
		merged := u
		if prev, ok := a.byID[id]; ok {
			merged = mergeSameMessageUsage(prev, u)
			a.byID[id] = merged
		} else {
			a.byID[id] = merged
			a.idOrder = append(a.idOrder, id)
		}
		if stepIn := stepInputSize(merged); stepIn > 0 {
			a.lastStepInputTokens = stepIn
		}
		return
	}
	a.anonSteps = append(a.anonSteps, u)
	if stepIn := stepInputSize(u); stepIn > 0 {
		a.lastStepInputTokens = stepIn
	}
}

// CommitSegment folds the active process segment into prior totals and resets per-process state.
// Use this when a dispatch launches a fallback/resumed child process in the same run.
func (a *UsageAccumulator) CommitSegment() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	seg := a.pricedSegmentSnapshotLocked()
	a.prior.InputTokens += seg.InputTokens
	a.prior.OutputTokens += seg.OutputTokens
	a.prior.CachedTokens += seg.CachedTokens
	a.prior.CacheCreationTokens += seg.CacheCreationTokens
	a.prior.ThinkingTokens += seg.ThinkingTokens
	if seg.StepInputTokens > 0 {
		a.prior.StepInputTokens = seg.StepInputTokens
	}
	a.prior.CostUSD += seg.CostUSD
	a.prior.EventsCount += seg.EventsCount
	a.prior.AuthoritativeResult = a.prior.AuthoritativeResult || seg.AuthoritativeResult
	if a.model != "" {
		a.prior.Model = a.model
	}
	clear(a.byID)
	a.idOrder = nil
	a.anonSteps = nil
	a.hasCumulative = false
	a.cumulative = TokenUsage{}
	a.lastStepInputTokens = 0
	a.eventsCount = 0
}

// Snapshot returns the combined deduplicated usage across all committed segments and the active segment.
func (a *UsageAccumulator) Snapshot() UsageSnapshot {
	if a == nil {
		return UsageSnapshot{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	seg := a.pricedSegmentSnapshotLocked()
	stepIn := seg.StepInputTokens
	if stepIn == 0 {
		stepIn = a.prior.StepInputTokens
	}
	out := UsageSnapshot{
		InputTokens:         a.prior.InputTokens + seg.InputTokens,
		OutputTokens:        a.prior.OutputTokens + seg.OutputTokens,
		CachedTokens:        a.prior.CachedTokens + seg.CachedTokens,
		CacheCreationTokens: a.prior.CacheCreationTokens + seg.CacheCreationTokens,
		ThinkingTokens:      a.prior.ThinkingTokens + seg.ThinkingTokens,
		StepInputTokens:     stepIn,
		CostUSD:             roundUsageUSD(a.prior.CostUSD + seg.CostUSD),
		Model:               firstNonEmpty(a.model, a.prior.Model),
		EventsCount:         a.prior.EventsCount + seg.EventsCount,
		AuthoritativeResult: a.prior.AuthoritativeResult || seg.AuthoritativeResult,
	}
	return out
}

// TokenUsage returns the accumulated totals as a TokenUsage value.
func (a *UsageAccumulator) TokenUsage() TokenUsage {
	s := a.Snapshot()
	return TokenUsage{
		InputTokens:         s.InputTokens,
		OutputTokens:        s.OutputTokens,
		CachedTokens:        s.CachedTokens,
		CacheCreationTokens: s.CacheCreationTokens,
		ThinkingTokens:      s.ThinkingTokens,
		StepInputTokens:     s.StepInputTokens,
		CostUSD:             s.CostUSD,
		Model:               s.Model,
	}
}

// HasUsage reports whether any non-zero token or cost metric was observed.
func (a *UsageAccumulator) HasUsage() bool {
	s := a.Snapshot()
	return s.InputTokens > 0 || s.OutputTokens > 0 || s.CachedTokens > 0 || s.CacheCreationTokens > 0 || s.ThinkingTokens > 0 || s.CostUSD > 0
}

func (a *UsageAccumulator) pricedSegmentSnapshotLocked() UsageSnapshot {
	snap := a.segmentSnapshotLocked()
	if snap.CostUSD <= 0 {
		snap.CostUSD = EstimateUsageCostUSD(snap.Model, snap)
	}
	return snap
}

func (a *UsageAccumulator) segmentSnapshotLocked() UsageSnapshot {
	var stepIn, stepOut, stepCached, stepCacheCreate, stepThinking int64
	var stepCost float64
	for _, id := range a.idOrder {
		u := a.byID[id]
		stepIn += u.InputTokens
		stepOut += u.OutputTokens
		stepCached += u.CachedTokens
		stepCacheCreate += u.CacheCreationTokens
		stepThinking += u.ThinkingTokens
		stepCost += u.CostUSD
	}
	for _, u := range a.anonSteps {
		stepIn += u.InputTokens
		stepOut += u.OutputTokens
		stepCached += u.CachedTokens
		stepCacheCreate += u.CacheCreationTokens
		stepThinking += u.ThinkingTokens
		stepCost += u.CostUSD
	}
	if !a.hasCumulative {
		return UsageSnapshot{
			InputTokens:         stepIn,
			OutputTokens:        stepOut,
			CachedTokens:        stepCached,
			CacheCreationTokens: stepCacheCreate,
			ThinkingTokens:      stepThinking,
			StepInputTokens:     a.lastStepInputTokens,
			CostUSD:             stepCost,
			Model:               a.model,
			EventsCount:         a.eventsCount,
		}
	}
	// Cumulative result is authoritative for the process segment; fall back to
	// deduplicated step sums only for dimensions absent from the final summary.
	resIn := a.cumulative.InputTokens
	resOut := a.cumulative.OutputTokens
	resCached := a.cumulative.CachedTokens
	resCacheCreate := a.cumulative.CacheCreationTokens
	resThinking := a.cumulative.ThinkingTokens
	hasCumTokens := resIn > 0 || resOut > 0 || resCached > 0 || resCacheCreate > 0 || resThinking > 0
	if !hasCumTokens {
		resIn, resOut, resCached, resCacheCreate, resThinking = stepIn, stepOut, stepCached, stepCacheCreate, stepThinking
	} else {
		if resCached == 0 && stepCached > 0 {
			resCached = stepCached
		}
		if resCacheCreate == 0 && stepCacheCreate > 0 {
			resCacheCreate = stepCacheCreate
		}
		if resThinking == 0 && stepThinking > 0 {
			resThinking = stepThinking
		}
	}
	resCost := a.cumulative.CostUSD
	if resCost == 0 {
		resCost = stepCost
	}
	lastStep := a.lastStepInputTokens
	if lastStep == 0 {
		lastStep = stepInputSize(a.cumulative)
	}
	return UsageSnapshot{
		InputTokens:         resIn,
		OutputTokens:        resOut,
		CachedTokens:        resCached,
		CacheCreationTokens: resCacheCreate,
		ThinkingTokens:      resThinking,
		StepInputTokens:     lastStep,
		CostUSD:             resCost,
		Model:               a.model,
		EventsCount:         a.eventsCount,
		AuthoritativeResult: true,
	}
}

func stepInputSize(u TokenUsage) int64 {
	if u.StepInputTokens > 0 {
		return u.StepInputTokens
	}
	return u.InputTokens
}

func sanitizeTokenUsage(u TokenUsage) TokenUsage {
	if u.InputTokens < 0 {
		u.InputTokens = 0
	}
	if u.OutputTokens < 0 {
		u.OutputTokens = 0
	}
	if u.CachedTokens < 0 {
		u.CachedTokens = 0
	}
	if u.CacheCreationTokens < 0 {
		u.CacheCreationTokens = 0
	}
	if u.ThinkingTokens < 0 {
		u.ThinkingTokens = 0
	}
	if u.StepInputTokens < 0 {
		u.StepInputTokens = 0
	}
	if math.IsNaN(u.CostUSD) || math.IsInf(u.CostUSD, 0) || u.CostUSD < 0 {
		u.CostUSD = 0
	}
	u.Model = strings.TrimSpace(u.Model)
	return u
}

func mergeSameMessageUsage(prev, next TokenUsage) TokenUsage {
	return TokenUsage{
		InputTokens:         max(prev.InputTokens, next.InputTokens),
		OutputTokens:        max(prev.OutputTokens, next.OutputTokens),
		CachedTokens:        max(prev.CachedTokens, next.CachedTokens),
		CacheCreationTokens: max(prev.CacheCreationTokens, next.CacheCreationTokens),
		ThinkingTokens:      max(prev.ThinkingTokens, next.ThinkingTokens),
		StepInputTokens:     max(prev.StepInputTokens, next.StepInputTokens),
		CostUSD:             max(prev.CostUSD, next.CostUSD),
		MessageID:           prev.MessageID,
		Model:               firstNonEmpty(next.Model, prev.Model),
	}
}

func mergeCumulativeUsage(prev, next TokenUsage) TokenUsage {
	out := prev
	if next.InputTokens > 0 {
		out.InputTokens = max(prev.InputTokens, next.InputTokens)
	}
	if next.OutputTokens > 0 {
		out.OutputTokens = max(prev.OutputTokens, next.OutputTokens)
	}
	if next.CachedTokens > 0 {
		out.CachedTokens = max(prev.CachedTokens, next.CachedTokens)
	}
	if next.CacheCreationTokens > 0 {
		out.CacheCreationTokens = max(prev.CacheCreationTokens, next.CacheCreationTokens)
	}
	if next.ThinkingTokens > 0 {
		out.ThinkingTokens = max(prev.ThinkingTokens, next.ThinkingTokens)
	}
	if next.StepInputTokens > 0 {
		out.StepInputTokens = max(prev.StepInputTokens, next.StepInputTokens)
	}
	if next.CostUSD > 0 {
		out.CostUSD = max(prev.CostUSD, next.CostUSD)
	}
	out.Cumulative = true
	out.Model = firstNonEmpty(next.Model, prev.Model)
	return out
}

func roundUsageUSD(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return math.Round(v*1e6) / 1e6
}

func extractTokenUsage(obj map[string]any) *TokenUsage {
	if obj == nil {
		return nil
	}
	u := firstMapField(obj, "usage", "usage_metadata", "usageMetadata", "token_usage")
	inTok, hasIn := firstIntField(u, "input_tokens", "prompt_tokens", "promptTokenCount", "inputTokenCount")
	outTok, hasOut := firstIntField(u, "output_tokens", "completion_tokens", "candidatesTokenCount", "outputTokenCount")
	cachedTok, hasCached := firstIntField(u, "cached_tokens", "cached_input_tokens", "cache_read_input_tokens", "cache_read_tokens", "cachedContentTokenCount")
	cacheCreateTok, hasCacheCreate := firstIntField(u, "cache_creation_input_tokens")
	thinkingTok, hasThinking := firstIntField(u, "thinking_tokens", "thoughtsTokenCount", "reasoning_tokens")
	cost, hasCost := floatField(obj, "total_cost_usd", "cost_usd")
	if !hasCost && u != nil {
		cost, hasCost = floatField(u, "total_cost_usd", "cost_usd")
	}
	if !hasIn && !hasOut && !hasCached && !hasCacheCreate && !hasThinking && !hasCost {
		return nil
	}
	stepIn := max(inTok, 0)
	if _, hasAnthropicRead := intField(u, "cache_read_input_tokens"); hasAnthropicRead || hasCacheCreate {
		stepIn += max(cachedTok, 0) + max(cacheCreateTok, 0)
	}
	return &TokenUsage{
		InputTokens:         max(inTok, 0),
		OutputTokens:        max(outTok, 0),
		CachedTokens:        max(cachedTok, 0),
		CacheCreationTokens: max(cacheCreateTok, 0),
		ThinkingTokens:      max(thinkingTok, 0),
		StepInputTokens:     stepIn,
		CostUSD:             max(cost, 0),
		Model:               extractEventModel(obj),
	}
}

func extractEventModel(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if m := firstNonEmpty(stringField(obj, "model"), stringField(mapField(obj, "usage"), "model")); m != "" {
		return m
	}
	if mu := mapField(obj, "modelUsage"); len(mu) == 1 {
		for k := range mu {
			if trimmed := strings.TrimSpace(k); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func firstMapField(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if sub := mapField(m, k); sub != nil {
			return sub
		}
	}
	return nil
}

func firstIntField(m map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		if v, ok := intField(m, k); ok {
			return v, true
		}
	}
	return 0, false
}
