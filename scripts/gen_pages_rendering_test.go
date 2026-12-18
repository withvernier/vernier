//go:build pagesgen

package main

import (
	"strings"
	"testing"
)

func TestRewriteLinkAndMarkdownRendering(t *testing.T) {
	t.Parallel()

	lctx := linkContext{
		GitHubRepo: defaultGitHubRepo,
		ADRByFile: map[string]string{
			"ADR-0005-versioned-contracts.md": "ADR-0005",
		},
		SpecSet: map[string]bool{
			"spec-governance": true,
		},
	}

	cases := []struct {
		raw        string
		srcRel     string
		rootPrefix string
		wantHref   string
		wantExt    bool
	}{
		{
			raw:        "../../../docs/adr/ADR-0005-versioned-contracts.md",
			srcRel:     "openspec/specs/spec-governance/spec.md",
			rootPrefix: "../../",
			wantHref:   "../../adr/ADR-0005/index.html",
			wantExt:    false,
		},
		{
			raw:        "../../openspec/architecture.yaml",
			srcRel:     "docs/adr/ADR-0001-git-and-decisions.md",
			rootPrefix: "../../",
			wantHref:   "../../architecture/index.html",
			wantExt:    false,
		},
		{
			raw:        "../../internal/desk/merge.go",
			srcRel:     "docs/adr/ADR-0001-git-and-decisions.md",
			rootPrefix: "../../",
			wantHref:   "https://github.com/withvernier/vernier/blob/main/internal/desk/merge.go",
			wantExt:    true,
		},
		{
			raw:        "docs/agent.md#план-с-openspec",
			srcRel:     "README.md",
			rootPrefix: "",
			wantHref:   "cli/index.html#план-с-openspec",
			wantExt:    false,
		},
	}

	for _, tc := range cases {
		gotHref, gotExt := rewriteLink(tc.raw, tc.srcRel, tc.rootPrefix, lctx)
		if gotHref != tc.wantHref || gotExt != tc.wantExt {
			t.Errorf("rewriteLink(%q, %q) = (%q, %v), want (%q, %v)",
				tc.raw, tc.srcRel, gotHref, gotExt, tc.wantHref, tc.wantExt)
		}
	}

	md := "## План с OpenSpec\n\nТекст с `tree_sha` и **жирным**.\n\n> [!NOTE]\n> Важная заметка.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n"
	htmlOut := renderMarkdown(md, "docs/agent.md", "../", lctx)
	for _, want := range []string{
		`id="план-с-openspec"`,
		`<code>tree_sha</code>`,
		`<strong>жирным</strong>`,
		`class="callout callout-note"`,
		`<table>`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("renderMarkdown output missing %q:\n%s", want, htmlOut)
		}
	}
}

func TestRenderInlineBoldWithCodeAndVueTagEscaping(t *testing.T) {
	t.Parallel()

	lctx := linkContext{GitHubRepo: defaultGitHubRepo}
	htmlOut := renderInline("**Двухконтурная проверка по точному `tree_sha`:** текст", "docs/adr/ADR-0008.md", "../../", lctx)
	wantHTML := "<strong>Двухконтурная проверка по точному <code>tree_sha</code>:</strong> текст"
	if htmlOut != wantHTML {
		t.Errorf("renderInline bold+code =\n  %q\nwant:\n  %q", htmlOut, wantHTML)
	}

	md := "Вне кода <thought> и <dir>, но в коде `<thought>` и бейдж <Badge type=\"tip\" text=\"ok\" />.\n```sh\necho <cmd>\n```\n"
	escaped := escapeVueTagsOutsideCode(md)
	for _, want := range []string{
		"&lt;thought&gt;",
		"&lt;dir&gt;",
		"`<thought>`",
		`<Badge type="tip" text="ok" />`,
		"echo <cmd>",
	} {
		if !strings.Contains(escaped, want) {
			t.Errorf("escapeVueTagsOutsideCode output missing %q:\n%s", want, escaped)
		}
	}
}
