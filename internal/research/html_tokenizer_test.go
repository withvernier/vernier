package research

import (
	"context"
	"strings"
	"testing"
)

func TestHTMLTokenizerSanitizePreservesMathAndStripsComplexTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "math_inequalities_preserved",
			raw:  "Effects at p<0.05 and a<b and c>d and x < y > z with n>10.",
			want: "Effects at p<0.05 and a<b and c>d and x < y > z with n>10.",
		},
		{
			name: "quoted_angle_bracket_in_attribute",
			raw:  `<a href="https://example.org/a>b" title="x>y">Paper Title</a>`,
			want: "Paper Title",
		},
		{
			name: "multiline_tags_and_comments",
			raw:  "<h1>Red\n<!-- hidden\ncomment -->\n<br/>Green</h1>",
			want: "Red Green",
		},
		{
			name: "double_encoded_html_stripped",
			raw:  "&lt;b&gt;Bold&lt;/b&gt; &amp; clear",
			want: "Bold & clear",
		},
		{
			name: "script_tag_stripped_text_preserved_for_audit",
			raw:  "Intro <script type=\"text/javascript\">note()</script> outro",
			want: "Intro note() outro",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _, blocked := SanitizeText(ctx, "abstract", tc.raw, 0)
			if blocked {
				t.Fatalf("unexpected block for %q: %q", tc.raw, got)
			}
			if got != tc.want {
				t.Fatalf("SanitizeText(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestStripSafeHTMLNeverDropsPlainInequalities(t *testing.T) {
	t.Parallel()
	got := strings.TrimSpace(multiSpaceRe.ReplaceAllString(stripSafeHTML("a < b and c > d and p<0.01"), " "))
	want := "a < b and c > d and p<0.01"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
