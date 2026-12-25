package deskcmd_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/vernieruri"
)

func TestURICommandRoundTrip(t *testing.T) {
	raw := "VERNIER://DESK.EXAMPLE.ORG:443/teams/platform/-/repos/api/files/docs/%d1%82.md?view=preview&tier=l2&ref=refs/heads/main#intro"
	wantURI := "vernier://desk.example.org/teams/platform/-/repos/api/files/docs/%D1%82.md?ref=refs/heads/main&tier=l2&view=preview#intro\n"
	wantJSON := `{"authority":{"kind":"dns","value":"desk.example.org"},"project":"teams/platform","repository":"api","kind":"file","object_id":{"path":["docs","т.md"]},"revision":{"kind":"git_ref","value":"refs/heads/main"},"tier":"l2","view":"preview","fragment":"intro"}` + "\n"

	parsed := requireURIOutput(t, "", "parse", raw)
	if parsed != wantJSON {
		t.Errorf("parse = %s, want %s", parsed, wantJSON)
	}
	pretty := requireURIOutput(t, "", "parse", "--pretty", raw)
	if !strings.HasPrefix(pretty, "{\n  ") {
		t.Errorf("parse --pretty = %s", pretty)
	}
	for _, args := range [][]string{{"format", parsed}, {"format", "-"}} {
		if got := requireURIOutput(t, pretty, args...); got != wantURI {
			t.Errorf("format = %q, want %q", got, wantURI)
		}
	}
	if got := requireURIOutput(t, "", "normalize", raw); got != wantURI {
		t.Errorf("normalize = %q, want %q", got, wantURI)
	}
	if got := requireURIOutput(t, "", "normalize", strings.TrimSuffix(wantURI, "\n")); got != wantURI {
		t.Errorf("second normalize = %q, want %q", got, wantURI)
	}
}

func TestURICommandValidate(t *testing.T) {
	for _, raw := range []string{
		"vernier://self/this/-/tasks/VRN-1126",
		"vernier://c-726bd2aa5ae7017bd0ad69d09e783167/-/results/QA-17/revisions/3",
		"vernier://unregistered.example.org/team/project/-/tasks/1",
	} {
		if got := requireURIOutput(t, "", "validate", raw); got != "{\"valid\":true}\n" {
			t.Errorf("validate %q = %s", raw, got)
		}
	}
}

func TestURICommandRejectsInvalidInput(t *testing.T) {
	for _, command := range []string{"parse", "validate", "normalize"} {
		t.Run(command, func(t *testing.T) {
			for _, raw := range []string{
				"vernier://self/this/-/files/a%2Fb",
				" vernier://self/this/-/tasks/1",
				"vernier://show",
			} {
				requireInvalidURI(t, "", command, raw)
			}
		})
	}

	t.Run("format", func(t *testing.T) {
		for _, raw := range []string{
			`{`,
			`{"authority":{"kind":"self"},"kind":"task","object_id":{"number":0}}`,
			`{"authority":{"kind":"self"},"kind":"task","object_id":{"number":1},"unexpected":true}`,
			`{"authority":{"kind":"self"},"kind":"task","object_id":{"number":1}} {}`,
		} {
			requireInvalidURI(t, "", "format", raw)
		}
		requireInvalidURI(t, "", "format", "-")
	})
}

func requireURIOutput(t *testing.T, input string, args ...string) string {
	t.Helper()
	got, err := runURICommand(t, input, args)
	if err != nil {
		t.Fatalf("%s failed: %v", args[0], err)
	}
	return got
}

func requireInvalidURI(t *testing.T, input string, args ...string) {
	t.Helper()
	got, err := runURICommand(t, input, args)
	if got != "" || !errors.Is(err, vernieruri.InvalidURI) {
		t.Errorf("%v returned (%q, %v), want empty output and invalid_uri", args, got, err)
	}
}

func runURICommand(t *testing.T, input string, args []string) (string, error) {
	t.Helper()
	var cli struct {
		Pretty bool           `name:"pretty"`
		URI    deskcmd.URICmd `cmd:"" name:"uri"`
	}
	var out bytes.Buffer
	parser, err := kong.New(
		&cli,
		kong.Writers(&out, io.Discard),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		return "", err
	}
	kctx, err := parser.Parse(append([]string{"uri"}, args...))
	if err != nil {
		return "", err
	}
	err = kctx.Run(&deskcmd.Context{
		Ctx:    t.Context(),
		In:     strings.NewReader(input),
		Out:    &out,
		Pretty: cli.Pretty,
	})
	return out.String(), err
}
