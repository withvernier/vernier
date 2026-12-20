package rag_test

import (
	"errors"
	"strings"
	"testing"

	"vernier/internal/rag"
)

const scope = "viking://resources/project/"

func TestValidateQueryBoundaries(t *testing.T) {
	if err := rag.ValidateQuery("формат CSV"); err != nil {
		t.Fatalf("valid query rejected: %v", err)
	}
	if err := rag.ValidateQuery(strings.Repeat("a", 1000)); err != nil {
		t.Fatalf("1000-byte query rejected: %v", err)
	}
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"empty", ""},
		{"whitespace", "   \t\n  "},
		{"oversized", strings.Repeat("x", 1001)},
		{"nul byte", "hello\x00world"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := rag.ValidateQuery(tc.query); !errors.Is(err, rag.ErrBadQuery) {
				t.Fatalf("ValidateQuery(%q) = %v, want ErrBadQuery", tc.query, err)
			}
		})
	}
}

func TestValidateResourceURIPathTraversal(t *testing.T) {
	for _, tc := range []struct{ uri, scope string }{
		{"viking://resources/project/doc.md", scope}, {"viking://resources/project/docs/adr/ADR-0004-inbox-recovery.md", scope},
		{"viking://resources/project/спека.md", scope}, {"viking://resources/project/", ""},
		{"vernier://resources/project/doc.md", "vernier://resources/project/"},
		{"vernier://resources/project/docs/adr/ADR-0004-inbox-recovery.md", "vernier://resources/project/"},
		{"vernier://resources/project/", ""},
	} {
		if err := rag.ValidateResourceURI(tc.uri, tc.scope); err != nil {
			t.Errorf("ValidateResourceURI(%q, %q) unexpected error: %v", tc.uri, tc.scope, err)
		}
	}
	for _, tc := range []struct{ name, uri, scope string }{
		{"empty", "", scope}, {"wrong scheme", "https://resources/project/doc", scope},
		{"non-resources namespace", "viking://user/private/doc", scope}, {"root only", "viking://resources/", ""},
		{"vernier non-resources namespace", "vernier://user/private/doc", "vernier://resources/project/"},
		{"vernier root only", "vernier://resources/", ""},
		{"vernier dotdot segment", "vernier://resources/project/../secret", "vernier://resources/project/"},
		{"cross-scheme scope mismatch", "vernier://resources/project/doc.md", scope},
		{"dotdot segment", "viking://resources/project/../secret", scope}, {"dot segment", "viking://resources/project/./doc", scope},
		{"percent encoded dotdot", "viking://resources/project/%2e%2e/secret", scope}, {"uppercase percent encoded dotdot", "viking://resources/project/%2E%2E/secret", scope},
		{"percent encoded slash", "viking://resources/project/dir%2fsecret", scope}, {"double percent encoded dotdot", "viking://resources/project/%252e%252e/secret", scope},
		{"triple percent encoded", "viking://resources/project/%25252e%25252e/secret", scope}, {"invalid percent encoding", "viking://resources/project/%ZZ/doc", scope},
		{"backslash", `viking://resources/project/a\b`, scope}, {"percent encoded backslash", "viking://resources/project/a%5cb", scope},
		{"double slash", "viking://resources/project//doc", scope}, {"nul byte", "viking://resources/project/doc\x00.md", scope},
		{"encoded nul", "viking://resources/project/doc%00.md", scope}, {"crlf", "viking://resources/project/doc\r\n", scope},
		{"query string", "viking://resources/project/doc?all=1", scope}, {"fragment", "viking://resources/project/doc#section", scope},
		{"sibling prefix escape", "viking://resources/project2/doc", scope}, {"different scope", "viking://resources/other/doc", scope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := rag.ValidateResourceURI(tc.uri, tc.scope); !errors.Is(err, rag.ErrInvalidResourceURI) {
				t.Fatalf("ValidateResourceURI(%q, %q) = %v, want ErrInvalidResourceURI", tc.uri, tc.scope, err)
			}
		})
	}
}
