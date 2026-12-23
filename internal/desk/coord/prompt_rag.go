package coord

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/coordinator"
)

const (
	// DefaultPromptRAGTimeout caps live RAG retrieval per prompt so launches stay fail-open.
	DefaultPromptRAGTimeout = 800 * time.Millisecond
	// DefaultPromptRAGMaxBytes matches the coordinator RAG prompt block ceiling.
	DefaultPromptRAGMaxBytes = 3072
	defaultPromptRAGLimit    = 8
	maxPromptRAGTitleRunes   = 200
	maxPromptRAGCriterionRun = 240
	maxPromptRAGPathTerms    = 6
)

// RAGRetriever fetches reference snippets for coordinator prompt enrichment.
type RAGRetriever interface {
	Retrieve(ctx context.Context, query string, limit int) ([]coordinator.RAGContextSnippet, error)
}

// CollectPromptRAGSnippets queries retriever within a fail-open 800ms budget
// and returns ranked snippets that fit within maxBytes.
func CollectPromptRAGSnippets(
	ctx context.Context, retriever RAGRetriever, query string, maxBytes int,
) []coordinator.RAGContextSnippet {
	if retriever == nil {
		return nil
	}
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	budget := maxBytes
	if budget <= 0 || budget > DefaultPromptRAGMaxBytes {
		budget = DefaultPromptRAGMaxBytes
	}

	ragCtx, cancel := context.WithTimeout(ctx, DefaultPromptRAGTimeout)
	defer cancel()

	type retrieveResult struct {
		snippets []coordinator.RAGContextSnippet
		err      error
	}
	done := make(chan retrieveResult, 1)
	go func() {
		snippets, err := retriever.Retrieve(ragCtx, trimmedQuery, defaultPromptRAGLimit)
		done <- retrieveResult{snippets: snippets, err: err}
	}()

	select {
	case <-ragCtx.Done():
		return nil
	case res := <-done:
		if res.err != nil || len(res.snippets) == 0 {
			return nil
		}
		return boundPromptRAGSnippets(res.snippets, budget)
	}
}

// BuildPromptRAGQuery builds a compact retrieval query from task title, criterion, and paths.
func BuildPromptRAGQuery(title, criterion string, paths []string) string {
	cleanTitle := truncatePromptRAGRunes(collapsePromptRAGLine(title), maxPromptRAGTitleRunes)
	cleanCriterion := truncatePromptRAGRunes(collapsePromptRAGLine(criterion), maxPromptRAGCriterionRun)
	switch {
	case cleanTitle != "" && cleanCriterion != "" && !strings.EqualFold(cleanTitle, cleanCriterion):
		return cleanTitle + "\n" + cleanCriterion
	case cleanTitle != "":
		return cleanTitle
	case cleanCriterion != "":
		return cleanCriterion
	default:
		return extractPromptRAGPathTerms(paths)
	}
}

func firstNonNilRAGRetriever(retrievers []RAGRetriever) RAGRetriever {
	for _, r := range retrievers {
		if r != nil {
			return r
		}
	}
	return nil
}

func boundPromptRAGSnippets(raw []coordinator.RAGContextSnippet, maxBytes int) []coordinator.RAGContextSnippet {
	ranked := make([]coordinator.RAGContextSnippet, 0, len(raw))
	for _, snip := range raw {
		snip.Excerpt = strings.TrimSpace(snip.Excerpt)
		if snip.Excerpt == "" {
			continue
		}
		if strings.TrimSpace(snip.Trust) != "trusted" {
			snip.Trust = "untrusted"
		} else {
			snip.Trust = "trusted"
		}
		snip.Excerpt = truncatePromptRAGUTF8Bytes(snip.Excerpt, maxBytes)
		ranked = append(ranked, snip)
	}
	if len(ranked) == 0 {
		return nil
	}
	slices.SortStableFunc(ranked, func(a, b coordinator.RAGContextSnippet) int {
		if order := cmp.Compare(a.Authority, b.Authority); order != 0 {
			return order
		}
		return cmp.Compare(b.Score, a.Score)
	})

	selected := make([]coordinator.RAGContextSnippet, 0, len(ranked))
	prevLen := 0
	for _, snip := range ranked {
		trial := append(selected, snip)
		rendered := coordinator.FormatRAGContextBlock(trial, maxBytes)
		if len(rendered) > prevLen {
			selected = trial
			prevLen = len(rendered)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	return selected
}

func collapsePromptRAGLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func truncatePromptRAGRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:maxRunes]))
}

func truncatePromptRAGUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

func extractPromptRAGPathTerms(paths []string) string {
	seen := make(map[string]struct{}, maxPromptRAGPathTerms)
	terms := make([]string, 0, maxPromptRAGPathTerms)
	for _, raw := range paths {
		clean := strings.Trim(path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")), "./")
		if clean == "" || clean == "." {
			continue
		}
		base := strings.TrimSuffix(path.Base(clean), path.Ext(clean))
		if base == "" {
			continue
		}
		if _, dup := seen[base]; dup {
			continue
		}
		seen[base] = struct{}{}
		terms = append(terms, base)
		if len(terms) == maxPromptRAGPathTerms {
			break
		}
	}
	return strings.Join(terms, " ")
}
