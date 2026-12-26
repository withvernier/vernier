package research

import (
	"context"
	"reflect"
)

// Provider abstracts external scientific literature backends (in-process Client
// or out-of-process vrn-plugin-research) behind a narrow Core seam.
type Provider interface {
	Search(ctx context.Context, req SearchRequest) (SearchResult, error)
	Fetch(ctx context.Context, rawID string) (FetchResult, error)
}

var _ Provider = (*Client)(nil)

// NewDefaultProvider constructs the default in-process Provider backed by Client.
func NewDefaultProvider() (Provider, error) {
	return NewClient(Config{})
}

// NormalizeProvider converts a nil interface or typed-nil implementation
// (for example (*Client)(nil)) into an untyped nil Provider.
func NormalizeProvider(p Provider) Provider {
	if p == nil {
		return nil
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return nil
		}
	}
	return p
}

// HasProvider reports whether p refers to a non-nil Provider.
func HasProvider(p Provider) bool {
	return NormalizeProvider(p) != nil
}

// SanitizeSearchResult applies server-side 2D IFC sanitization to every paper
// in res and recomputes aggregate IFC labels. Intended for out-of-process
// Provider implementations whose raw payloads must pass Core IFC checks.
func SanitizeSearchResult(ctx context.Context, res SearchResult) SearchResult {
	papers := make([]Paper, len(res.Papers))
	for i, p := range res.Papers {
		papers[i] = sanitizePaperPreservingFlags(ctx, p)
	}
	res.Papers = papers
	res.IFC = aggregateIFCLabels(papers)
	return res
}

// SanitizeFetchResult applies server-side 2D IFC sanitization to res.Paper
// and enforces untrusted external IFC metadata on res.
func SanitizeFetchResult(ctx context.Context, res FetchResult) FetchResult {
	res.Paper = sanitizePaperPreservingFlags(ctx, res.Paper)
	res.IFC = res.Paper.IFC
	return res
}

func sanitizePaperPreservingFlags(ctx context.Context, p Paper) Paper {
	prevTainted := p.IFC.Tainted
	prevBlocked := p.IFC.AuditBlocked
	prevFlags := p.IFC.AuditFlags

	out := SanitizePaper(ctx, p)
	if prevTainted {
		out.IFC.Tainted = true
	}
	if prevBlocked {
		out.IFC.AuditBlocked = true
	}
	if len(prevFlags) > 0 {
		flagSet := make(map[string]bool, len(out.IFC.AuditFlags)+len(prevFlags))
		for _, f := range out.IFC.AuditFlags {
			flagSet[f] = true
		}
		for _, f := range prevFlags {
			flagSet[f] = true
		}
		out.IFC.AuditFlags = sortedKeys(flagSet)
		out.IFC.Tainted = true
	}
	return out
}
