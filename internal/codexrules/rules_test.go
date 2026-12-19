package codexrules

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

const defaultRules = `# BEGIN vrn-agent managed rules
# Managed by ctx: allow non-interactive vrn agent commands without confirmation
prefix_rule(pattern=["vrn", "agent"], decision="allow")
prefix_rule(pattern=["./bin/vrn", "agent"], decision="allow")
prefix_rule(pattern=["/usr/local/bin/vrn", "agent"], decision="allow")
prefix_rule(pattern=["vrn-agent"], decision="allow")
prefix_rule(pattern=["./bin/vrn-agent"], decision="allow")
prefix_rule(pattern=["/usr/local/bin/vrn-agent"], decision="allow")
# END vrn-agent managed rules
`

func TestManagedBlock(t *testing.T) {
	for _, home := range []string{"", " \t"} {
		if got := string(ManagedBlock(home)); got != defaultRules {
			t.Fatalf("unexpected default rules for %q: %q", home, got)
		}
	}
	// The path must stay a single quoted argument even when it contains quotes.
	want := strings.Replace(defaultRules, `prefix_rule(pattern=["vrn-agent"]`, `prefix_rule(pattern=["/home/Dev \"A\"/.local/bin/vrn", "agent"], decision="allow")
prefix_rule(pattern=["vrn-agent"]`, 1)
	want = strings.Replace(want, "# END", `prefix_rule(pattern=["/home/Dev \"A\"/.local/bin/vrn-agent"], decision="allow")
# END`, 1)
	if got := string(ManagedBlock(`/home/Dev "A"`)); got != want {
		t.Fatalf("unexpected home-specific rules: %q", got)
	}
}

func TestEvaluate(t *testing.T) {
	const other = "  prefix_rule(pattern=[\"git\", \"status\"], decision=\"prompt\")  \r\n"
	const legacy = `prefix_rule(pattern=["vrn-agent"], decision="allow")` + "\n"
	const before, after = "# сторонние правила\r\n" + other, "\r\n# end without newline"
	const begin, end = "# BEGIN vrn-agent managed rules", "# END vrn-agent managed rules"
	crlf := strings.ReplaceAll(defaultRules, "\n", "\r\n")
	stale := begin + "\n# old\n" + end
	for _, tc := range []struct{ name, input, compared, status, want string }{
		{"current", before + defaultRules + after, defaultRules, "up_to_date", before + defaultRules + after},
		{"CRLF", before + crlf + after, crlf, "drifted", before + defaultRules + after},
		{"end at EOF", before + stale, stale, "drifted", before + defaultRules},
		{"empty", "", "", "drifted", defaultRules},
		{"unmarked", other + legacy, other + legacy, "drifted", defaultRules + "\n" + other},
		{"missing end", begin + "\n" + other, begin + "\n" + other, "drifted", defaultRules + "\n" + other},
		{"missing begin", other + end, other + end, "drifted", defaultRules + "\n" + other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, actual, merged := Evaluate([]byte(tc.input), []byte(defaultRules))
			wantSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.compared)))
			if status != tc.status || actual != wantSHA || string(merged) != tc.want {
				t.Fatalf("got status=%s sha=%s merged=%q, want %s %s %q", status, actual, merged, tc.status, wantSHA, tc.want)
			}
			status, actual, again := Evaluate(merged, []byte(defaultRules))
			if status != "up_to_date" || actual != fmt.Sprintf("%x", sha256.Sum256([]byte(defaultRules))) || string(again) != tc.want {
				t.Fatalf("second evaluation changed result: %s %s %q", status, actual, again)
			}
		})
	}
}
