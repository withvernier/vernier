package coordinator

import (
	"regexp"
	"strings"
)

// Standard text prices in USD per million tokens, using the base context tier.
// Sources: developers.openai.com/api/docs/models, platform.claude.com/docs/en/about-claude/pricing,
// and ai.google.dev/gemini-api/docs/pricing.
type usagePrice struct {
	input, cached, output float64
}

var usagePrices = map[string]usagePrice{
	"gpt-6.3-astra":                      {8, 0.40, 40},
	"gpt-6.3":                            {8, 0.40, 40}, // Telemetry alias for Astra.
	"gpt-6.2-astra":                      {8, 0.40, 40},
	"gpt-6.2-sol":                        {2, 0.10, 10},
	"gpt-6.2":                            {2, 0.10, 10}, // Telemetry alias for Sol.
	"gpt-6.1-terra":                      {1, 0.05, 5},
	"gpt-6-luna":                         {0.10, 0.01, 0.50},
	"gpt-5.6-sol":                        {5, 0.5, 30},
	"gpt-5.6-terra":                      {2, 0.20, 12},
	"gpt-5.6-luna":                       {0.20, 0.02, 1.20},
	"gpt-5.6":                            {5, 0.5, 30},
	"gpt-5.5-pro":                        {60, 60, 270},
	"gpt-5.5":                            {5, 0.5, 30},
	"gpt-5.4-pro":                        {30, 30, 180},
	"gpt-5.4-mini":                       {0.75, 0.075, 4.5},
	"gpt-5.4-nano":                       {0.20, 0.02, 1.25},
	"gpt-5.4":                            {2.50, 0.25, 15},
	"gpt-5.3-codex":                      {1.75, 0.175, 14},
	"gpt-5.3-chat":                       {1.75, 0.175, 14},
	"gpt-5.2-pro":                        {21, 21, 168},
	"gpt-5.2-codex":                      {1.75, 0.175, 14},
	"gpt-5.2-chat":                       {1.75, 0.175, 14},
	"gpt-5.2":                            {1.75, 0.175, 14},
	"gpt-5.1-codex-mini":                 {0.25, 0.025, 2},
	"gpt-5.1-codex-max":                  {1.25, 0.125, 10},
	"gpt-5.1-codex":                      {1.25, 0.125, 10},
	"gpt-5.1-chat":                       {1.25, 0.125, 10},
	"gpt-5.1":                            {1.25, 0.125, 10},
	"gpt-5-pro":                          {15, 15, 120},
	"gpt-5-mini":                         {0.25, 0.025, 2},
	"gpt-5-nano":                         {0.05, 0.005, 0.4},
	"gpt-5-codex":                        {1.25, 0.125, 10},
	"gpt-5-chat":                         {1.25, 0.125, 10},
	"gpt-5":                              {1.25, 0.125, 10},
	"gpt-4.1-mini":                       {0.40, 0.10, 1.60},
	"gpt-4.1-nano":                       {0.10, 0.025, 0.40},
	"gpt-4.1":                            {2, 0.50, 8},
	"o3-deep-research":                   {10, 2.50, 40},
	"o3-pro":                             {20, 20, 80},
	"o3-mini":                            {1.10, 0.55, 4.40},
	"o3":                                 {2, 0.50, 8},
	"o4-mini-deep-research":              {2, 0.50, 8},
	"o4-mini":                            {1.10, 0.275, 4.40},
	"codex-mini":                         {1.50, 0.375, 6},
	"codex":                              {1.75, 0.175, 14}, // CLI alias without an explicit model.
	"claude-opus-5-6":                    {4, 0.20, 20},
	"claude-opus-5-5":                    {4, 0.20, 20},
	"claude-opus-5":                      {5, 0.50, 25},
	"claude-fable-5":                     {10, 1, 50},
	"claude-fable-5-1":                   {10, 0.25, 50},
	"claude-sonnet-5-6":                  {2, 0.10, 10},
	"claude-sonnet-5-5":                  {2, 0.10, 10},
	"claude-sonnet-5":                    {2, 0.20, 10},
	"claude-opus-4-8":                    {5, 0.50, 25},
	"claude-opus-4-7":                    {5, 0.50, 25},
	"claude-opus-4-6":                    {5, 0.50, 25},
	"claude-opus-4-5":                    {5, 0.50, 25},
	"claude-opus-4-1":                    {15, 1.50, 75},
	"claude-opus-4":                      {15, 1.50, 75},
	"claude-sonnet-4-6":                  {3, 0.30, 15},
	"claude-sonnet-4-5":                  {3, 0.30, 15},
	"claude-sonnet-4":                    {3, 0.30, 15},
	"claude-haiku-5-5":                   {0.10, 0.01, 0.50},
	"claude-haiku-4-5":                   {1, 0.10, 5},
	"claude-3-7-sonnet":                  {3, 0.30, 15},
	"claude-3-5-sonnet":                  {3, 0.30, 15},
	"claude-3-5-haiku":                   {0.80, 0.08, 4},
	"claude-3-opus":                      {15, 1.50, 75},
	"claude-3-sonnet":                    {3, 0.30, 15},
	"claude-3-haiku":                     {0.25, 0.025, 1.25},
	"gemini-3.5-flash":                   {1.50, 0.15, 9},
	"gemini-3.5-flash-lite":              {0.30, 0.03, 2.50},
	"gemini-3.1-pro-preview-customtools": {2, 0.20, 12},
	"gemini-3.1-pro":                     {2, 0.20, 12},
	"gemini-3.1-flash-lite":              {0.25, 0.025, 1.50},
	"gemini-3-pro":                       {2, 0.20, 12},
	"gemini-3-flash":                     {0.50, 0.05, 3},
	"gemini-2.5-pro":                     {1.25, 0.125, 10},
	"gemini-2.5-flash-lite":              {0.10, 0.01, 0.40},
	"gemini-2.5-flash":                   {0.30, 0.03, 2.50},
	"gemini-2.0-flash-lite":              {0.075, 0.075, 0.30},
	"gemini-2.0-flash":                   {0.10, 0.025, 0.40},
}

// Providers append dated snapshots and release channel suffixes to model IDs.
var usageModelSuffix = regexp.MustCompile(`(?:-(?:latest|preview|exp)(?:-[0-9]{2}-[0-9]{2})?|-[0-9]{4}-[0-9]{2}-[0-9]{2}|-[0-9]{8}|-[0-9]{3})$`)

// Price unlisted GPT-6 minor revisions using the published rate for their family.
var usageGPT6Family = regexp.MustCompile(`^gpt-6\.[0-9]+-(sol|terra|luna)$`)

var usageGPT6FamilyModel = map[string]string{
	"sol":   "gpt-6.2-sol",
	"terra": "gpt-6.1-terra",
	"luna":  "gpt-6-luna",
}

func lookupUsagePrice(model string) (usagePrice, bool) {
	if price, ok := usagePrices[model]; ok {
		return price, true
	}
	model = usageModelSuffix.ReplaceAllString(model, "")
	if price, ok := usagePrices[model]; ok {
		return price, true
	}
	if family := usageGPT6Family.FindStringSubmatch(model); family != nil {
		price, ok := usagePrices[usageGPT6FamilyModel[family[1]]]
		return price, ok
	}
	return usagePrice{}, false
}

// EstimateUsageCostUSD estimates the base text-token cost of an aggregate
// snapshot. Models without a matching rate return zero. Request-specific tiers
// and fees cannot be determined from run totals.
func EstimateUsageCostUSD(model string, snap UsageSnapshot) float64 {
	model = strings.ToLower(strings.TrimSpace(model))
	model = strings.TrimPrefix(model, "models/")
	price, ok := lookupUsagePrice(model)
	if !ok {
		return 0
	}
	input := max(snap.InputTokens, 0)
	cached := max(snap.CachedTokens, 0)
	output := float64(max(snap.OutputTokens, 0))
	inputCost := float64(max(input-cached, 0)) * price.input
	if strings.HasPrefix(model, "claude-") {
		// Anthropic reports cache reads and writes separately from uncached
		// input. Use the standard five-minute cache write rate.
		inputCost = float64(input)*price.input + float64(max(snap.CacheCreationTokens, 0))*price.input*1.25
	}
	if strings.HasPrefix(model, "gemini-") {
		// Gemini reports thinking separately from candidate output tokens.
		output += float64(max(snap.ThinkingTokens, 0))
	}
	return (inputCost + float64(cached)*price.cached + output*price.output) / 1e6
}
