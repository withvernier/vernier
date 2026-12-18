package hook

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestTokenizeShellRapidNoPanic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.StringN(0, 80, -1).Draw(t, "cmd")
		cmds, err := TokenizeShell(raw)
		if err != nil {
			return
		}
		for _, cmd := range cmds {
			for _, redir := range cmd.Redirections {
				if redir.Writes && !isWriteRedirection(baseRedirectOp(redir.Op), redir.Target) && redir.Op != ">(" && redir.Op != "-o" && redir.Op != "--output" {
					t.Fatalf("write redirect %q target %q is not a write operator", redir.Op, redir.Target)
				}
			}
		}
	})
}

func TestDecodeShellTokenRapidNoPanic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.StringN(0, 80, -1).Draw(t, "tok")
		_ = decodeShellToken(raw)
		_ = NormalizeTokenPath(raw)
		_, _ = CheckSensitivePath(raw)
	})
}

func TestTokenizeShellRapidObfuscatedSecretsDenied(t *testing.T) {
	targets := []string{".env", ".env.local", "operator.token", "connector.token", "server.key", "/private/etc/shadow"}
	rapid.Check(t, func(t *rapid.T) {
		target := rapid.SampledFrom(targets).Draw(t, "target")
		var obf strings.Builder
		for i := 0; i < len(target); i++ {
			ch := target[i]
			style := rapid.IntRange(0, 4).Draw(t, fmt.Sprintf("s%d", i))
			switch style {
			case 0:
				obf.WriteByte(ch)
			case 1:
				obf.WriteByte('\'')
				obf.WriteByte(ch)
				obf.WriteByte('\'')
			case 2:
				obf.WriteByte('"')
				obf.WriteByte(ch)
				obf.WriteByte('"')
			case 3:
				obf.WriteByte('\\')
				obf.WriteByte(ch)
			case 4:
				fmt.Fprintf(&obf, `$'\x%02x'`, ch)
			}
		}
		cmd := "cat " + obf.String()
		dec := EvaluatePreToolPolicy(PolicyInput{
			Phase:        PhaseImplement,
			Command:      cmd,
			WorkDir:      "/repo",
			AllowedPaths: []string{"internal/hook/"},
		})
		if dec.Allowed || dec.Rule != RuleSecretReadDenied {
			t.Fatalf("EvaluatePreToolPolicy(%q) = %+v, want Rule=%q", cmd, dec, RuleSecretReadDenied)
		}
	})
}

func TestTokenizeShellSyntaxSecurityEdges(t *testing.T) {
	t.Run("proc subst write preserved alongside later cmd subst", func(t *testing.T) {
		cmds, err := TokenizeShell(`echo >(cat) $(echo hi)`)
		if err != nil {
			t.Fatalf("TokenizeShell error: %v", err)
		}
		foundProcWrite := false
		for _, c := range cmds {
			for _, r := range c.Redirections {
				if r.Op == ">(" && r.Writes {
					foundProcWrite = true
				}
			}
		}
		if !foundProcWrite {
			t.Fatalf("expected >( write redirection to be preserved, got %+v", cmds)
		}
	})

	t.Run("c-style for loop extracts nested substitutions", func(t *testing.T) {
		cmds, err := TokenizeShell(`for (( i=$(cat .env); i<1; i++ )); do echo hi; done`)
		if err != nil {
			t.Fatalf("TokenizeShell error: %v", err)
		}
		found := false
		for _, c := range cmds {
			if reflect.DeepEqual(c.Args, []string{"cat", ".env"}) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected inner cat .env from C-style for loop, got %+v", cmds)
		}
	})

	t.Run("array element index extracts nested substitutions", func(t *testing.T) {
		cmds, err := TokenizeShell(`arr=([$(cat .env)]=1)`)
		if err != nil {
			t.Fatalf("TokenizeShell error: %v", err)
		}
		found := false
		for _, c := range cmds {
			if reflect.DeepEqual(c.Args, []string{"cat", ".env"}) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected inner cat .env from array element index, got %+v", cmds)
		}
	})

	t.Run("func decl preserves redirections", func(t *testing.T) {
		cmds, err := TokenizeShell(`f() { echo hi; } > out.txt`)
		if err != nil {
			t.Fatalf("TokenizeShell error: %v", err)
		}
		found := false
		for _, c := range cmds {
			for _, r := range c.Redirections {
				if r.Writes && r.Target == "out.txt" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("expected redirection > out.txt on func decl, got %+v", cmds)
		}
	})

	t.Run("quoted export decodes harness bypass env", func(t *testing.T) {
		dec := EvaluatePreToolPolicy(PolicyInput{
			Phase:        PhaseImplement,
			Command:      `export "VRN_ALLOW_DIRECT_MAIN=1"`,
			WorkDir:      "/repo",
			AllowedPaths: []string{"."},
		})
		if dec.Allowed || dec.Rule != RuleHarnessPerimeterDenied {
			t.Fatalf("expected harness perimeter deny, got %+v", dec)
		}
	})

	t.Run("nested arithmetic and param expansion depth fail closed", func(t *testing.T) {
		deepArith := "echo " + strings.Repeat("$((", 18) + "1" + strings.Repeat("))", 18)
		if cmds, err := TokenizeShell(deepArith); err == nil {
			t.Fatalf("deep arithmetic succeeded with %+v, expected depth error", cmds)
		}
		deepParam := "echo " + strings.Repeat("${a:-", 18) + "1" + strings.Repeat("}", 18)
		if cmds, err := TokenizeShell(deepParam); err == nil {
			t.Fatalf("deep param expansion succeeded with %+v, expected depth error", cmds)
		}
	})
}

func baseRedirectOp(op string) string {
	for len(op) > 0 && op[0] >= '0' && op[0] <= '9' {
		op = op[1:]
	}
	return op
}
