package codexrules

import (
	"crypto/sha256"
	"errors"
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

func stubBinaryDiscovery(t *testing.T, lookPath func(string) (string, error), executable func() (string, error)) {
	t.Helper()
	origLookPath := lookPathFn
	origExecutable := executableFn
	lookPathFn = lookPath
	executableFn = executable
	t.Cleanup(func() {
		lookPathFn = origLookPath
		executableFn = origExecutable
	})
}

func TestManagedBlock(t *testing.T) {
	stubBinaryDiscovery(
		t,
		func(string) (string, error) { return "", errors.New("not found") },
		func() (string, error) { return "/tmp/codexrules.test", nil },
	)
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

func TestManagedBlockDiscoveredBinaries(t *testing.T) {
	t.Run("includes lookpath and executable vrn without duplicates", func(t *testing.T) {
		stubBinaryDiscovery(
			t,
			func(name string) (string, error) {
				if name == "vrn" {
					return "/opt/homebrew/bin/vrn", nil
				}
				return "/opt/homebrew/bin/vrn-agent", nil
			},
			func() (string, error) { return "/custom/bin/vrn", nil },
		)
		got := string(ManagedBlock("/Users/dev"))
		for _, wantLine := range []string{
			`prefix_rule(pattern=["/usr/local/bin/vrn", "agent"], decision="allow")`,
			`prefix_rule(pattern=["/Users/dev/.local/bin/vrn", "agent"], decision="allow")`,
			`prefix_rule(pattern=["/opt/homebrew/bin/vrn", "agent"], decision="allow")`,
			`prefix_rule(pattern=["/custom/bin/vrn", "agent"], decision="allow")`,
			`prefix_rule(pattern=["/opt/homebrew/bin/vrn-agent"], decision="allow")`,
		} {
			if !strings.Contains(got, wantLine+"\n") {
				t.Fatalf("missing expected rule %s in:\n%s", wantLine, got)
			}
		}
	})

	t.Run("deduplicates existing static and home binary paths", func(t *testing.T) {
		stubBinaryDiscovery(
			t,
			func(name string) (string, error) {
				if name == "vrn" {
					return "/Users/dev/.local/bin/vrn", nil
				}
				return "/usr/local/bin/vrn-agent", nil
			},
			func() (string, error) { return "/Users/dev/.local/bin/vrn", nil },
		)
		got := string(ManagedBlock("/Users/dev"))
		vrnLine := `prefix_rule(pattern=["/Users/dev/.local/bin/vrn", "agent"], decision="allow")`
		if count := strings.Count(got, vrnLine); count != 1 {
			t.Fatalf("expected 1 occurrence of %s, got %d in:\n%s", vrnLine, count, got)
		}
		agentLine := `prefix_rule(pattern=["/usr/local/bin/vrn-agent"], decision="allow")`
		if count := strings.Count(got, agentLine); count != 1 {
			t.Fatalf("expected 1 occurrence of %s, got %d in:\n%s", agentLine, count, got)
		}
	})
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
