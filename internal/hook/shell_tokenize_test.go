package hook

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func containsEnvRead(cmds []ShellCommand) bool {
	return slices.ContainsFunc(cmds, func(cmd ShellCommand) bool {
		return slices.Equal(cmd.Args, []string{"cat", ".env"})
	})
}

func TestTokenizeShellQuotesAndConcatenation(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantArgs []string
	}{
		{
			name:     "single quotes literal",
			input:    `cat '.env'`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "double quotes with escapes",
			input:    `echo "hello \"world\" \\ \$foo"`,
			wantArgs: []string{"echo", `hello "world" \ $foo`},
		},
		{
			name:     "concatenated double quotes",
			input:    `cat ".e""nv"`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "concatenated single and bare",
			input:    `cat '.'env`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "concatenated empty quotes inside word",
			input:    `cat .""env`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "backslash escape outside quotes",
			input:    `cat .\env`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "ansi-c hex escape",
			input:    `cat $'\x2eenv'`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "ansi-c full hex escape",
			input:    `cat $'\x2e\x65\x6e\x76'`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "ansi-c unicode and octal escape",
			input:    `cat $'\u002e'$'\145\156\166'`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "ansi-c octal leading zero",
			input:    `cat $'\056env'`,
			wantArgs: []string{"cat", ".env"},
		},
		{
			name:     "ansi-c control escapes",
			input:    `printf $'a\tb\nc\'\\d'`,
			wantArgs: []string{"printf", "a\tb\nc'\\d"},
		},
		{
			name:     "sed macos empty arg",
			input:    `sed -i '' 's/a/b/' main.go`,
			wantArgs: []string{"sed", "-i", "", "s/a/b/", "main.go"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := TokenizeShell(tc.input)
			if err != nil {
				t.Fatalf("TokenizeShell(%q) unexpected error: %v", tc.input, err)
			}
			if len(cmds) != 1 {
				t.Fatalf("expected 1 command, got %d: %+v", len(cmds), cmds)
			}
			if diff := cmp.Diff(tc.wantArgs, cmds[0].Args); diff != "" {
				t.Fatalf("args (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTokenizeShellRedirections(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantArgs   []string
		wantRedirs []Redirection
	}{
		{
			name:     "output redirect after args",
			input:    `echo data > file.txt`,
			wantArgs: []string{"echo", "data"},
			wantRedirs: []Redirection{
				{Op: ">", Raw: "file.txt", Target: "file.txt", Writes: true},
			},
		},
		{
			name:     "append redirect before args",
			input:    `>> out.log echo hi`,
			wantArgs: []string{"echo", "hi"},
			wantRedirs: []Redirection{
				{Op: ">>", Raw: "out.log", Target: "out.log", Writes: true},
			},
		},
		{
			name:     "redirect between args",
			input:    `echo > "out.txt" hello`,
			wantArgs: []string{"echo", "hello"},
			wantRedirs: []Redirection{
				{Op: ">", Raw: `"out.txt"`, Target: "out.txt", Writes: true},
			},
		},
		{
			name:     "stderr to dev null is non-writing",
			input:    `go test ./... 2>/dev/null`,
			wantArgs: []string{"go", "test", "./..."},
			wantRedirs: []Redirection{
				{Op: "2>", Raw: "/dev/null", Target: "/dev/null", Writes: false},
			},
		},
		{
			name:     "fd dup 2>&1 is non-writing",
			input:    `go test ./... 2>&1`,
			wantArgs: []string{"go", "test", "./..."},
			wantRedirs: []Redirection{
				{Op: "2>&", Raw: "1", Target: "1", Writes: false},
			},
		},
		{
			name:     "bash >&file writes file",
			input:    `echo hi >&out.txt`,
			wantArgs: []string{"echo", "hi"},
			wantRedirs: []Redirection{
				{Op: ">&", Raw: "out.txt", Target: "out.txt", Writes: true},
			},
		},
		{
			name:     "combined &> and &>> write",
			input:    `cmd &>a.log &>>b.log`,
			wantArgs: []string{"cmd"},
			wantRedirs: []Redirection{
				{Op: "&>", Raw: "a.log", Target: "a.log", Writes: true},
				{Op: "&>>", Raw: "b.log", Target: "b.log", Writes: true},
			},
		},
		{
			name:     "clobber >| and read-write <>",
			input:    `cat >|a.txt <>b.txt`,
			wantArgs: []string{"cat"},
			wantRedirs: []Redirection{
				{Op: ">|", Raw: "a.txt", Target: "a.txt", Writes: true},
				{Op: "<>", Raw: "b.txt", Target: "b.txt", Writes: true},
			},
		},
		{
			name:     "input redirect < .env is non-writing but captures target",
			input:    `cat < ".e""nv"`,
			wantArgs: []string{"cat"},
			wantRedirs: []Redirection{
				{Op: "<", Raw: `".e""nv"`, Target: ".env", Writes: false},
			},
		},
		{
			name:     "standalone truncate redirect",
			input:    `> truncated.txt`,
			wantArgs: nil,
			wantRedirs: []Redirection{
				{Op: ">", Raw: "truncated.txt", Target: "truncated.txt", Writes: true},
			},
		},
		{
			name:     "here-string",
			input:    `cat <<< "hello"`,
			wantArgs: []string{"cat"},
			wantRedirs: []Redirection{
				{Op: "<<<", Raw: `"hello"`, Target: "hello", Writes: false},
			},
		},
		{name: "closed quoted dash heredoc", input: "cat <<-'EOF'\n\thello\n\tEOF", wantArgs: []string{"cat"}, wantRedirs: []Redirection{{Op: "<<-", Raw: "'EOF'", Target: "EOF"}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := TokenizeShell(tc.input)
			if err != nil {
				t.Fatalf("TokenizeShell(%q) error: %v", tc.input, err)
			}
			if len(cmds) != 1 {
				t.Fatalf("got %d cmds, want 1: %+v", len(cmds), cmds)
			}
			if diff := cmp.Diff(tc.wantArgs, cmds[0].Args); diff != "" {
				t.Errorf("args (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantRedirs, cmds[0].Redirections); diff != "" {
				t.Errorf("redirections (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTokenizeShellPipelinesListsAndSubstitutions(t *testing.T) {
	t.Run("pipeline and logical list", func(t *testing.T) {
		cmds, err := TokenizeShell("git status && git log | head -n 5 || echo fail; pwd\nls")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var got [][]string
		for _, c := range cmds {
			got = append(got, c.Args)
		}
		want := [][]string{
			{"git", "status"},
			{"git", "log"},
			{"head", "-n", "5"},
			{"echo", "fail"},
			{"pwd"},
			{"ls"},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("commands (-want +got):\n%s", diff)
		}
	})

	t.Run("command substitution inside double quotes", func(t *testing.T) {
		cmds, err := TokenizeShell(`echo "val=$(cat .env)"`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cmds) != 2 {
			t.Fatalf("expected 2 commands (inner + outer), got %d: %+v", len(cmds), cmds)
		}
		if !cmds[0].HasSubshell {
			t.Error("missing subshell flag")
		}
		if diff := cmp.Diff([]string{"cat", ".env"}, cmds[0].Args); diff != "" {
			t.Errorf("args (-want +got):\n%s", diff)
		}
		if !cmds[1].HasSubshell || cmds[1].Args[0] != "echo" {
			t.Errorf("outer cmd = %+v", cmds[1])
		}
	})

	t.Run("backtick substitution", func(t *testing.T) {
		cmds, err := TokenizeShell("echo `sed -i 's/a/b/' foo.go`")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cmds) != 2 {
			t.Fatalf("expected 2 commands, got %d: %+v", len(cmds), cmds)
		}
		if diff := cmp.Diff([]string{"sed", "-i", "s/a/b/", "foo.go"}, cmds[0].Args); diff != "" {
			t.Errorf("args (-want +got):\n%s", diff)
		}
	})

	t.Run("process substitution and subshell group", func(t *testing.T) {
		cmds, err := TokenizeShell(`cat <(cat .env) && (echo hi) > out.txt`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		foundWrite := false
		for _, c := range cmds {
			for _, r := range c.Redirections {
				if r.Writes && r.Target == "out.txt" {
					foundWrite = true
				}
			}
		}
		if foundEnv := containsEnvRead(cmds); !foundEnv || !foundWrite {
			t.Fatalf("foundEnv=%v foundWrite=%v cmds=%+v", foundEnv, foundWrite, cmds)
		}
	})

	t.Run("heredoc with unquoted substitution", func(t *testing.T) {
		input := "cat <<EOF > out.txt\nhello $(cat .env)\nEOF\n"
		cmds, err := TokenizeShell(input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !containsEnvRead(cmds) {
			t.Fatalf("expected heredoc substitution command to be extracted, got %+v", cmds)
		}
	})

	t.Run("arithmetic expansion extracts nested substitutions", func(t *testing.T) {
		for _, input := range []string{`echo $(( $(cat .env) ))`, `echo $(( 1 + $(( $(cat .env) )) ))`} {
			cmds, err := TokenizeShell(input)
			if err != nil {
				t.Fatalf("TokenizeShell(%q) error: %v", input, err)
			}
			if !containsEnvRead(cmds) {
				t.Fatalf("TokenizeShell(%q) missed inner command: %+v", input, cmds)
			}
		}
	})
}

func TestUnwrapCommandWrappers(t *testing.T) {
	tests := commandWrapperTestCases()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := TokenizeShell(tc.input)
			if err != nil {
				t.Fatalf("TokenizeShell(%q) error: %v", tc.input, err)
			}
			var got []ShellCommand
			for _, c := range cmds {
				u, err := UnwrapCommand(c)
				if err != nil {
					t.Fatalf("UnwrapCommand(%+v) error: %v", c, err)
				}
				got = append(got, u...)
			}
			if len(got) != len(tc.wantArgs) {
				t.Fatalf("got %d unwrapped cmds, want %d: %+v", len(got), len(tc.wantArgs), got)
			}
			for i := range tc.wantArgs {
				if diff := cmp.Diff(tc.wantArgs[i], got[i].Args); diff != "" {
					t.Errorf("cmd[%d].Args (-want +got):\n%s", i, diff)
				}
			}
			if tc.wantUnwrappedFrom != nil {
				if diff := cmp.Diff(tc.wantUnwrappedFrom, got[0].UnwrappedFrom); diff != "" {
					t.Errorf("wrapper (-want +got):\n%s", diff)
				}
			}
			if tc.wantEnvAssigns != nil {
				if diff := cmp.Diff(tc.wantEnvAssigns, got[0].EnvAssigns); diff != "" {
					t.Errorf("environment (-want +got):\n%s", diff)
				}
			}
		})
	}
}

type commandWrapperTestCase struct {
	name              string
	input             string
	wantArgs          [][]string
	wantUnwrappedFrom []string
	wantEnvAssigns    []string
}

func commandWrapperTestCases() []commandWrapperTestCase {
	return []commandWrapperTestCase{
		{
			name:              "env -S single quoted arg",
			input:             `env -S "cat .env"`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"env"},
		},
		{
			name:              "env -S separate args",
			input:             `env -S cat .env`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"env"},
		},
		{
			name:              "env --split-string=",
			input:             `env -i -u HOME --split-string="head -n 5 .env"`,
			wantArgs:          [][]string{{"head", "-n", "5", ".env"}},
			wantUnwrappedFrom: []string{"env"},
		},
		{
			name:              "sudo flags and env assign after --",
			input:             `sudo -E -n -u root -- FOO=bar cat server.key`,
			wantArgs:          [][]string{{"cat", "server.key"}},
			wantUnwrappedFrom: []string{"sudo"},
			wantEnvAssigns:    []string{"FOO=bar"},
		},
		{
			name:              "sudo flags and env assign without --",
			input:             `sudo -u root FOO=bar cat server.key`,
			wantArgs:          [][]string{{"cat", "server.key"}},
			wantUnwrappedFrom: []string{"sudo"},
			wantEnvAssigns:    []string{"FOO=bar"},
		},
		{
			name:              "command wrapper",
			input:             `command -p cat .env`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"command"},
		},
		{
			name:              "nohup wrapper",
			input:             `nohup -- head .env`,
			wantArgs:          [][]string{{"head", ".env"}},
			wantUnwrappedFrom: []string{"nohup"},
		},
		{
			name:              "nice -n and numeric flag",
			input:             `nice -n 10 cat id_rsa`,
			wantArgs:          [][]string{{"cat", "id_rsa"}},
			wantUnwrappedFrom: []string{"nice"},
		},
		{
			name:              "nice numeric shorthand",
			input:             `nice -5 cat id_rsa`,
			wantArgs:          [][]string{{"cat", "id_rsa"}},
			wantUnwrappedFrom: []string{"nice"},
		},
		{
			name:              "time wrapper",
			input:             `time -p command cat .env`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"time", "command"},
		},
		{
			name:              "timeout wrapper",
			input:             `timeout -s TERM -k 5s --foreground 10s cat .env`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"timeout"},
		},
		{
			name:              "stdbuf wrapper",
			input:             `stdbuf -oL -e 0 cat .env`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"stdbuf"},
		},
		{
			name:              "xargs wrapper",
			input:             `xargs -0 -I{} sed -i 's/a/b/' {}`,
			wantArgs:          [][]string{{"sed", "-i", "s/a/b/", "{}"}},
			wantUnwrappedFrom: []string{"xargs"},
		},
		{
			name:              "sh -c nested pipeline",
			input:             `sh -c 'git status && cat .env'`,
			wantArgs:          [][]string{{"git", "status"}, {"cat", ".env"}},
			wantUnwrappedFrom: []string{"sh"},
		},
		{
			name:              "bash -lc nested",
			input:             `bash -lc 'zsh -c "cat server.key"'`,
			wantArgs:          [][]string{{"cat", "server.key"}},
			wantUnwrappedFrom: []string{"bash", "zsh"},
		},
		{
			name:              "multi-layer wrapper chain",
			input:             `sudo -u root env -i -S "nohup nice -n 5 time command cat .env"`,
			wantArgs:          [][]string{{"cat", ".env"}},
			wantUnwrappedFrom: []string{"sudo", "env", "nohup", "nice", "time", "command"},
		},
		{
			name:     "sh script without -c stays sh",
			input:    `sh script.sh`,
			wantArgs: [][]string{{"sh", "script.sh"}},
		},
	}
}

func TestUnwrapSpecialRedirections(t *testing.T) {
	t.Run("time -o captures write redirection", func(t *testing.T) {
		cmds, err := TokenizeShell(`time -o timing.txt ls`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnwrapCommand(cmds[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got[0].Redirections) != 1 || !got[0].Redirections[0].Writes || got[0].Redirections[0].Target != "timing.txt" {
			t.Fatalf("expected write redirection to timing.txt, got %+v", got)
		}
	})

	t.Run("xargs -a captures input file", func(t *testing.T) {
		cmds, err := TokenizeShell(`xargs -a .env echo`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnwrapCommand(cmds[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got[0].Redirections) != 1 || got[0].Redirections[0].Target != ".env" {
			t.Fatalf("expected input redirection from .env, got %+v", got)
		}
	})

	t.Run("sh -c preserves trailing positional args", func(t *testing.T) {
		cmds, err := TokenizeShell(`sh -c 'cat "$1"' _ .env`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnwrapCommand(cmds[0])
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range got[0].EnvAssigns {
			if strings.HasSuffix(a, "=.env") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected trailing positional .env in EnvAssigns, got %+v", got[0].EnvAssigns)
		}
	})
}

func TestTokenizeAndUnwrapFailClosedErrors(t *testing.T) {
	parseErrors := []struct {
		name  string
		input string
	}{
		{"empty string", ""},
		{"whitespace only", "   \t\n  "},
		{"comment only", "# just a comment"},
		{"nul byte", "echo a\x00b"},
		{"unterminated single quote", `cat 'foo`},
		{"unterminated double quote", `echo "hello`},
		{"unterminated ansi-c quote", `cat $'\x2eenv`},
		{"trailing backslash", `echo hello\`},
		{"unterminated cmd sub", `echo $(cat .env`},
		{"unterminated backtick", "echo `cat .env"},
		{"unterminated param expansion", `echo ${FOO`},
		{"unterminated subshell", `(git status`},
		{"unterminated heredoc", "cat <<EOF\nhello\n"},
		{"unterminated dash heredoc", "cat <<-EOF\n\thello\n"},
		{"leading pipe", `| cat`},
		{"trailing pipe", `git status |`},
		{"trailing and", `git status &&`},
		{"double semicolon", `echo a ;; echo b`},
		{"missing redirect target", `echo hi >`},
		{"missing redirect target before pipe", `echo hi > | cat`},
		{"recursion depth exceeded", strings.Repeat("$(", 18) + "echo hi" + strings.Repeat(")", 18)},
	}

	for _, tc := range parseErrors {
		t.Run("parse/"+tc.name, func(t *testing.T) {
			if cmds, err := TokenizeShell(tc.input); err == nil {
				t.Fatalf("TokenizeShell(%q) succeeded with %+v, expected fail-closed error", tc.input, cmds)
			}
		})
	}

	unwrapErrors := []struct {
		name  string
		input string
	}{
		{"unwrap depth exceeded env chain", strings.Repeat("env ", 17) + "ls"},
		{"unwrap depth exceeded sh -c", func() string {
			s := "ls"
			for i := 0; i < 6; i++ {
				s = "env env sh -c '" + strings.ReplaceAll(s, "'", `'\''`) + "'"
			}
			return s
		}()},
		{"env -S missing arg", `env -S`},
		{"env -S empty string", `env -S ""`},
		{"env unknown flag", `env -Z ls`},
		{"sudo unknown flag", `sudo -Z ls`},
		{"timeout missing command", `timeout 10s`},
		{"stdbuf missing command", `stdbuf -oL`},
		{"nohup missing command", `nohup`},
		{"sh -c missing script", `sh -c`},
		{"sh -c invalid inner syntax", `sh -c 'echo "unterminated'`},
	}

	for _, tc := range unwrapErrors {
		t.Run("unwrap/"+tc.name, func(t *testing.T) {
			cmds, err := TokenizeShell(tc.input)
			if err != nil {
				// Already failed closed at tokenize stage.
				return
			}
			var unwrapErr error
			for _, c := range cmds {
				if _, err := UnwrapCommand(c); err != nil {
					unwrapErr = err
					break
				}
			}
			if unwrapErr == nil {
				t.Fatalf("UnwrapCommand(%q) succeeded, expected fail-closed error", tc.input)
			}
		})
	}
}
