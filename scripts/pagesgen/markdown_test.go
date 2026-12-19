//go:build pagesgen

package pagesgen

import (
	"strings"
	"testing"
)

func TestPortalRewriteLink(t *testing.T) {
	t.Parallel()
	ctx := LinkContext{GitHubRepo: "org/repo", ADRByFile: map[string]string{"ADR-0001.md": "ADR-0001"}, SpecSet: map[string]bool{"mail": true}}
	for _, tc := range []struct {
		raw, want string
		external  bool
	}{
		{"", "", false},
		{"#Путь", "#Путь", false},
		{"mailto:a@example.com", "mailto:a@example.com", false},
		{"https://example.com/a", "https://example.com/a", true},
		{"../../README.md", "../../index.html", false},
		{"../agent.md#план", "../../cli/index.html#план", false},
		{"./ADR-0001.md#why", "../../adr/ADR-0001/index.html#why", false},
		{"../../openspec/specs/mail/spec.md#send", "../../specs/mail/index.html#send", false},
		{"../../../internal/cli.go#L1", "https://github.com/org/repo/blob/main/internal/cli.go#L1", true},
	} {
		got, external := RewriteLink(tc.raw, "docs/adr/README.md", "../../", ctx)
		if got != tc.want || external != tc.external {
			t.Errorf("%q: got (%q,%t), want (%q,%t)", tc.raw, got, external, tc.want, tc.external)
		}
	}
}

func TestPortalInline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ md, want string }{
		{"", ""},
		{"# Heading", "# Heading"},
		{"**Plan `tree_sha`**", "<strong>Plan <code>tree_sha</code></strong>"},
		{"[План `vrn`](agent.md#путь)", `<a href="../cli/index.html#путь">План <code>vrn</code></a>`},
		{"[web](https://example.com/?a=1&b=2)", `<a href="https://example.com/?a=1&amp;b=2" target="_blank" rel="noopener">web</a>`},
		{"<b>example</b>", "&lt;b&gt;example&lt;/b&gt;"},
	} {
		if got := RenderInline(tc.md, "docs/agent.md", "../", LinkContext{}); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.md, got, tc.want)
		}
	}
}

func TestPortalMarkdown(t *testing.T) {
	t.Parallel()
	md := "## **План** `CLI_v2` / [Start](agent.md)\r\n\r\n### !!!\n\n" +
		"> [!WARNING]\n> **Сначала** [план](agent.md#путь)\n\n" +
		"- [x] Done\n- [ ] Todo\n\n" +
		"| A | B |\n|---|---|\n| 1 | *ok* |\n\n" +
		"```sh\necho <cmd>\n```\n\n<script>alert(1)</script>"
	got := RenderMarkdown(md, "docs/agent.md", "../", LinkContext{})
	for _, want := range []string{
		`<h2 id="план-cli-v2-start">`, `<h3 id="section">`,
		`class="callout callout-warning"`, `<strong>Сначала</strong>`, `href="../cli/index.html#путь"`,
		`class="task-done"`, `class="task-todo"`, `class="table-wrap"`, `<td><em>ok</em></td>`,
		`data-copy`, `class="language-sh"`, `echo &lt;cmd&gt;`, `&lt;script&gt;alert(1)&lt;/script&gt;`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}
func TestPortalGoldmark(t *testing.T) {
	t.Parallel()
	md := "> [!TIP] **Note**\n\n> Normal\n\n" +
		"1. Parent\n   - ~~old~~\n\n" +
		"A | B\n---|---\nleft\\|right | ok\n\n" +
		"[ref][id] [DOI](https://doi.org/10.1016/S0378-8733(03)00009-1)\n\n[id]: agent.md#plan\n\n" +
		"![icon](../images/logo.png)"
	got := RenderMarkdown(md, "docs/agent.md", "../", LinkContext{GitHubRepo: "org/repo"})
	for _, want := range []string{
		`class="callout callout-tip"`, "<strong>Note</strong>", "<blockquote>", "<li>Parent\n<ul>", "<del>old</del>",
		"<td>left|right</td>", `href="../cli/index.html#plan"`, `href="https://doi.org/10.1016/S0378-8733(03)00009-1"`,
		`src="https://raw.githubusercontent.com/org/repo/main/images/logo.png"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestPortalUnsafeURLs(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"JaVaScRiPt:alert(1)", "data:text/html,test", "file:///tmp/x", "//example.com", "vbscript:test"} {
		if href, ext := RewriteLink(raw, "README.md", "", LinkContext{}); href != "" || ext {
			t.Errorf("accepted %q as %q", raw, href)
		}
	}
	for _, render := range []func(string, string, string, LinkContext) string{RenderMarkdown, RenderInline} {
		got := render("[one](javascript&#58;alert(1)) <javascript:foo> ![two](data:text/html,bad) <img src=x onerror=run()>", "README.md", "", LinkContext{})
		if strings.Count(got, `href=""`) != 2 || !strings.Contains(got, `src=""`) || strings.Contains(got, "<img src=x") {
			t.Errorf("unsafe output %s", got)
		}
	}
}
